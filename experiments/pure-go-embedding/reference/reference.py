#!/usr/bin/env python3
"""Produce a local CPU ONNX reference using the pinned official model files."""

import argparse
import hashlib
import json
import os
import resource
import struct
import time
from pathlib import Path

os.environ["HF_HUB_OFFLINE"] = "1"
os.environ["TRANSFORMERS_OFFLINE"] = "1"
os.environ["HF_DATASETS_OFFLINE"] = "1"

import numpy as np
import onnxruntime as ort
import tokenizers
import transformers
from transformers import AutoTokenizer

ort.disable_telemetry_events()

MODEL_ID = "ibm-granite/granite-embedding-97m-multilingual-r2"
MODEL_REVISION = "d0638e6c9b1f30388df3fd3187951b547c422883"
MAXIMUM_TOKENS = 32768
OUTPUT_NAME = "last_hidden_state"
BOUNDARY_TEXT = "token " * (MAXIMUM_TOKENS - 3)
OVERLONG_TEXT = "token " * 33000
NEAR_LIMIT_TEXT = "Token\u00a0\u00a0word" + " token" * (MAXIMUM_TOKENS - 5)


def load_cases(path: Path) -> list[dict[str, str]]:
    cases = json.loads(path.read_text(encoding="utf-8"))
    if not cases:
        raise ValueError("synthetic case list must not be empty")
    ids = [case["id"] for case in cases]
    if len(ids) != len(set(ids)):
        raise ValueError("synthetic case IDs must be unique")
    return cases


def verify_model_artifacts(model_dir: Path, manifest_path: Path) -> str:
    manifest_bytes = manifest_path.read_bytes()
    manifest = json.loads(manifest_bytes)
    if manifest.get("model_id") != MODEL_ID or manifest.get("revision") != MODEL_REVISION:
        raise ValueError("model artifact manifest does not pin the expected model revision")
    artifacts = manifest.get("files", [])
    if not artifacts:
        raise ValueError("model artifact manifest has no file hashes")
    for artifact in artifacts:
        relative = Path(artifact["path"])
        if relative.is_absolute() or ".." in relative.parts:
            raise ValueError(f"model artifact path is not local to the model directory: {relative}")
        path = model_dir / relative
        if not path.is_file():
            raise FileNotFoundError(f"required local artifact is missing: {relative}")
        with path.open("rb") as source:
            digest = hashlib.file_digest(source, "sha256").hexdigest()
        if digest != artifact["sha256"]:
            raise ValueError(f"model artifact SHA-256 mismatch: {relative}")
    return hashlib.sha256(manifest_bytes).hexdigest()


def l2_normalize_cls(hidden_states: np.ndarray) -> np.ndarray:
    cls = hidden_states[:, 0, :]
    norms = np.linalg.norm(cls, axis=1, keepdims=True)
    return cls / np.maximum(norms, np.float32(1e-12))


def nearest_rank_percentile(samples: list[float], fraction: float) -> float:
    ordered = sorted(samples)
    index = max(0, min(int(np.ceil(fraction * len(ordered))) - 1, len(ordered) - 1))
    return ordered[index]


def encode_batch(tokenizer, texts: list[str]) -> dict[str, np.ndarray]:
    return tokenizer(
        texts,
        add_special_tokens=True,
        padding=True,
        truncation=True,
        max_length=MAXIMUM_TOKENS,
        return_attention_mask=True,
        return_tensors="np",
    )


def case_encodings(encoded: dict[str, np.ndarray]) -> list[dict[str, list[int]]]:
    rows = []
    for ids, mask in zip(encoded["input_ids"], encoded["attention_mask"], strict=True):
        active = mask.astype(bool)
        rows.append(
            {
                "input_ids": ids[active].astype(np.int64).tolist(),
                "attention_mask": mask[active].astype(np.int64).tolist(),
            }
        )
    return rows


def tokenizer_probes(tokenizer) -> tuple[dict[str, object], dict[str, object], dict[str, object]]:
    boundary = tokenizer(
        BOUNDARY_TEXT,
        add_special_tokens=True,
        padding=False,
        truncation=False,
        return_attention_mask=True,
    )
    if len(boundary["input_ids"]) != MAXIMUM_TOKENS:
        raise ValueError(f"boundary token count is {len(boundary['input_ids'])}, expected {MAXIMUM_TOKENS}")
    overlong = tokenizer(
        OVERLONG_TEXT,
        add_special_tokens=True,
        padding=False,
        truncation=False,
        return_attention_mask=True,
    )
    near_limit = tokenizer(
        NEAR_LIMIT_TEXT,
        add_special_tokens=True,
        padding=False,
        truncation=False,
        return_attention_mask=True,
    )
    boundary_ids = boundary["input_ids"]
    overlong_ids = overlong["input_ids"]
    near_limit_ids = near_limit["input_ids"]
    boundary_raw = b"".join(struct.pack("<I", value) for value in boundary_ids)
    overlong_raw = b"".join(struct.pack("<I", value) for value in overlong_ids)
    near_limit_raw = b"".join(struct.pack("<I", value) for value in near_limit_ids)
    return (
        {
            "input_characters": len(BOUNDARY_TEXT),
            "maximum_tokens": MAXIMUM_TOKENS,
            "token_count": len(boundary_ids),
            "input_ids": boundary_ids,
            "attention_mask": boundary["attention_mask"],
            "token_ids_sha256": hashlib.sha256(boundary_raw).hexdigest(),
        },
        {
            "input_characters": len(OVERLONG_TEXT),
            "maximum_tokens": MAXIMUM_TOKENS,
            "raw_token_count": len(overlong_ids),
            "would_reject": len(overlong_ids) > MAXIMUM_TOKENS,
            "raw_token_ids_sha256": hashlib.sha256(overlong_raw).hexdigest(),
        },
        {
            "input_characters": len(NEAR_LIMIT_TEXT),
            "maximum_tokens": MAXIMUM_TOKENS,
            "raw_token_count": len(near_limit_ids),
            "would_reject": len(near_limit_ids) > MAXIMUM_TOKENS,
            "raw_token_ids_sha256": hashlib.sha256(near_limit_raw).hexdigest(),
        },
    )


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--model-dir", required=True, type=Path)
    parser.add_argument("--manifest", type=Path, default=Path("testdata/model-manifest.json"))
    parser.add_argument(
        "--cases",
        type=Path,
        default=Path("testdata/cases.json"),
    )
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()

    model_dir = args.model_dir.expanduser().resolve(strict=True)
    manifest_hash = verify_model_artifacts(model_dir, args.manifest)
    model_path = model_dir / "onnx" / "model.onnx"
    for required in (
        model_dir / "config.json",
        model_dir / "tokenizer.json",
        model_dir / "modules.json",
        model_dir / "1_Pooling" / "config.json",
        model_path,
    ):
        if not required.is_file():
            raise FileNotFoundError(f"required local artifact is missing: {required.name}")

    cases = load_cases(args.cases)
    texts = [case["text"] for case in cases]
    load_started = time.perf_counter()
    tokenizer = AutoTokenizer.from_pretrained(
        model_dir,
        local_files_only=True,
        trust_remote_code=False,
    )
    session = ort.InferenceSession(
        str(model_path),
        providers=["CPUExecutionProvider"],
    )
    load_seconds = time.perf_counter() - load_started
    graph_inputs = {item.name for item in session.get_inputs()}
    if graph_inputs != {"input_ids", "attention_mask"}:
        raise ValueError(f"unexpected ONNX inputs: {sorted(graph_inputs)}")

    first_started = time.perf_counter()
    inputs = encode_batch(tokenizer, texts)
    output_values = session.run(
        [OUTPUT_NAME],
        {
            "input_ids": inputs["input_ids"],
            "attention_mask": inputs["attention_mask"],
        },
    )
    first_inference_seconds = time.perf_counter() - first_started
    hidden_states = output_values[0]
    if hidden_states.ndim != 3 or hidden_states.shape[-1] != 384:
        raise ValueError(f"unexpected ONNX output shape: {hidden_states.shape}")
    embeddings = l2_normalize_cls(hidden_states)

    for _ in range(2):
        warm_inputs = encode_batch(tokenizer, texts)
        session.run(
            [OUTPUT_NAME],
            {
                "input_ids": warm_inputs["input_ids"],
                "attention_mask": warm_inputs["attention_mask"],
            },
        )
    warm_single_ms = []
    for _ in range(2):
        warm_single_inputs = encode_batch(tokenizer, [texts[0]])
        session.run(
            [OUTPUT_NAME],
            {
                "input_ids": warm_single_inputs["input_ids"],
                "attention_mask": warm_single_inputs["attention_mask"],
            },
        )
    for _ in range(31):
        started = time.perf_counter()
        single_inputs = encode_batch(tokenizer, [texts[0]])
        session.run(
            [OUTPUT_NAME],
            {
                "input_ids": single_inputs["input_ids"],
                "attention_mask": single_inputs["attention_mask"],
            },
        )
        warm_single_ms.append((time.perf_counter() - started) * 1000)
    batch_started = time.perf_counter()
    for _ in range(10):
        batch_inputs = encode_batch(tokenizer, texts)
        session.run(
            [OUTPUT_NAME],
            {
                "input_ids": batch_inputs["input_ids"],
                "attention_mask": batch_inputs["attention_mask"],
            },
        )
    batch_seconds = time.perf_counter() - batch_started

    pooling = json.loads((model_dir / "1_Pooling" / "config.json").read_text(encoding="utf-8"))
    if not pooling.get("pooling_mode_cls_token") or pooling.get("pooling_mode_mean_tokens"):
        raise ValueError("official Sentence Transformers pooling config is not CLS-only")
    if len(embeddings) != len(cases) or not np.isfinite(embeddings).all():
        raise ValueError("reference embeddings are incomplete or non-finite")
    boundary_probe, overlong_probe, near_limit_probe = tokenizer_probes(tokenizer)

    result = {
        "model": {
            "id": MODEL_ID,
            "revision": MODEL_REVISION,
            "artifact_manifest_sha256": manifest_hash,
            "reference": "ONNX Runtime CPUExecutionProvider",
            "onnxruntime_version": ort.__version__,
            "transformers_version": transformers.__version__,
            "tokenizers_version": tokenizers.__version__,
            "python_version": os.sys.version.split()[0],
            "providers": session.get_providers(),
            "inputs": [
                {"name": item.name, "type": item.type, "shape": item.shape}
                for item in session.get_inputs()
            ],
            "outputs": [
                {"name": item.name, "type": item.type, "shape": item.shape}
                for item in session.get_outputs()
            ],
            "pooling": "Sentence Transformers CLS token followed by L2 normalization",
            "pooling_config": pooling,
            "maximum_tokens": MAXIMUM_TOKENS,
            "offline": True,
        },
        "timings": {
            "cold_model_load_seconds": load_seconds,
            "first_batch_inference_ms": first_inference_seconds * 1000,
            "first_batch_output_shape": list(hidden_states.shape),
            "warm_single_inference_ms": warm_single_ms,
            "warm_single_p50_ms": nearest_rank_percentile(warm_single_ms, 0.50),
            "warm_single_p95_ms": nearest_rank_percentile(warm_single_ms, 0.95),
            "batch_size": len(cases),
            "batch_repetitions": 10,
            "batch_total_ms": batch_seconds * 1000,
            "batch_documents_per_second": len(cases) * 10 / batch_seconds,
        },
        "memory": {
            "maximum_resident_set_bytes": (
                resource.getrusage(resource.RUSAGE_SELF).ru_maxrss
                if os.sys.platform == "darwin"
                else resource.getrusage(resource.RUSAGE_SELF).ru_maxrss * 1024
            ),
        },
        "cases": [
            {
                "id": case["id"],
                **encoding,
                "embedding": embedding.astype(np.float32).tolist(),
            }
            for case, encoding, embedding in zip(
                cases,
                case_encodings(inputs),
                embeddings,
                strict=True,
            )
        ],
        "tokenizer_boundary": boundary_probe,
        "tokenizer_overlong": overlong_probe,
        "tokenizer_near_limit": near_limit_probe,
    }
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
