#!/usr/bin/env python3
"""Recreate pinned official ONNX inputs and export them for raw GoMLX parity."""

import argparse
import json
import os
from pathlib import Path

os.environ["HF_HUB_OFFLINE"] = "1"
os.environ["TRANSFORMERS_OFFLINE"] = "1"
os.environ["HF_DATASETS_OFFLINE"] = "1"

import numpy as np
import onnxruntime as ort
from transformers import AutoTokenizer

from reference import (
    MODEL_ID,
    MODEL_REVISION,
    OUTPUT_NAME,
    case_encodings,
    encode_batch,
    l2_normalize_cls,
    load_cases,
    verify_model_artifacts,
)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--model-dir", required=True, type=Path)
    parser.add_argument("--manifest", type=Path, default=Path("testdata/model-manifest.json"))
    parser.add_argument("--cases", required=True, type=Path)
    parser.add_argument("--reference", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()

    model_dir = args.model_dir.expanduser().resolve(strict=True)
    manifest_hash = verify_model_artifacts(model_dir, args.manifest)
    cases = load_cases(args.cases)
    expected = json.loads(args.reference.read_text(encoding="utf-8"))
    if expected["model"]["id"] != MODEL_ID or expected["model"]["revision"] != MODEL_REVISION:
        raise ValueError("reference is not for the pinned Granite R2 model revision")
    if expected["model"]["artifact_manifest_sha256"] != manifest_hash:
        raise ValueError("reference and local model artifact manifest hashes differ")
    if [case["id"] for case in cases] != [case["id"] for case in expected["cases"]]:
        raise ValueError("cases do not match the official reference case order")

    tokenizer = AutoTokenizer.from_pretrained(
        model_dir,
        local_files_only=True,
        trust_remote_code=False,
    )
    session = ort.InferenceSession(
        str(model_dir / "onnx" / "model.onnx"),
        providers=["CPUExecutionProvider"],
    )
    encoded = encode_batch(tokenizer, [case["text"] for case in cases])
    official_encodings = case_encodings(encoded)
    for case, actual, prior in zip(cases, official_encodings, expected["cases"], strict=True):
        if actual["input_ids"] != prior["input_ids"]:
            raise ValueError(f"official tokenizer IDs changed for {case['id']}")
        if actual["attention_mask"] != prior["attention_mask"]:
            raise ValueError(f"official attention mask changed for {case['id']}")

    raw_ids = encoded["input_ids"].astype(np.int64)
    raw_mask = encoded["attention_mask"].astype(np.int64)
    hidden = session.run(
        [OUTPUT_NAME],
        {"input_ids": raw_ids, "attention_mask": raw_mask},
    )[0]
    embeddings = l2_normalize_cls(hidden)
    cases_out = []
    errors = []
    for case, encoding, prior, embedding in zip(
        cases,
        official_encodings,
        expected["cases"],
        embeddings,
        strict=True,
    ):
        wanted = np.asarray(prior["embedding"], dtype=np.float32)
        maximum_absolute = float(np.max(np.abs(embedding - wanted)))
        errors.append(maximum_absolute)
        cases_out.append(
            {
                "id": case["id"],
                "input_ids": encoding["input_ids"],
                "attention_mask": encoding["attention_mask"],
                "onnx_embedding": embedding.astype(np.float32).tolist(),
                "maximum_absolute_difference_from_saved_reference": maximum_absolute,
            }
        )

    if max(errors, default=0.0) > 1e-6:
        raise ValueError(f"recreated ONNX reference differs from saved reference: max abs {max(errors)}")

    result = {
        "format": "awl-granite-reference-tensors-v1",
        "model": {
            "id": MODEL_ID,
            "revision": MODEL_REVISION,
            "artifact_manifest_sha256": manifest_hash,
            "reference": "ONNX Runtime CPUExecutionProvider",
            "onnxruntime_version": ort.__version__,
            "input_source": "pinned Hugging Face AutoTokenizer with add_special_tokens and right padding",
            "pooling": "CLS token followed by L2 normalization",
        },
        "shape": list(raw_ids.shape),
        "case_ids": [case["id"] for case in cases],
        "input_ids": raw_ids.tolist(),
        "attention_mask": raw_mask.tolist(),
        "maximum_absolute_difference_from_saved_reference": max(errors, default=0.0),
        "cases": cases_out,
    }
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
