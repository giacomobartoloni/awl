"""Run the frozen recall-eval protocol against an explicit AWL executable."""
from __future__ import annotations

from collections import defaultdict
import argparse
from datetime import datetime, timezone
import importlib.metadata
import json
import os
from pathlib import Path
import platform
import random
import re
import sqlite3
import statistics
import subprocess
import tempfile
import time
from types import ModuleType
from typing import Any, Callable

from recall_eval import (
    DATASET_REVISION,
    MAX_AWL_QUERY_TERM_BYTES,
    MAX_AWL_QUERY_TERMS,
    PROTOCOL_ID,
    comparison_sample,
    MAX_AWL_RESULTS,
    safe_document_path,
    sha256_bytes,
    sha256_file,
    stable_session_path,
    verify_dataset,
)
from recall_eval_metrics import (
    FatalRunError,
    _arm_summary,
    _map_response,
    _official_stats,
    _verify_official_visibility,
    measure_source_evidence,
    reconstruct_context,
    session_level_qrels,
)

HERE = Path(__file__).resolve().parent
REPOSITORY_ROOT = HERE.parent
ARMS: dict[str, list[str]] = {
    "literal": [],
    "sections": ["--sections"],
    "ranked": ["--ranked"],
    "full-text": ["--full-text"],
    "fts5": ["--fts5"],
}
UNSUPPORTED_ARMS = {
    "fts5-related": "not applicable: funes-memory supplies no AWL relations; no links are generated",
}
CONTEXT_BUDGETS = (2048, 8192)
SEARCH_LIMIT = MAX_AWL_RESULTS
SEARCH_TIMEOUT_SECONDS = 60
CONTEXT_TIMEOUT_SECONDS = 60
READ_TIMEOUT_SECONDS = 30
APPLY_TIMEOUT_SECONDS = 180
INDEX_TIMEOUT_SECONDS = 660
APPLY_MAX_OPERATIONS = 100
APPLY_MAX_REQUEST_BYTES = 7 << 20
RANDOM_SEED = 20261214


def _read_jsonl(path: Path) -> list[dict[str, Any]]:
    records: list[dict[str, Any]] = []
    with path.open(encoding="utf-8") as source:
        for line_number, line in enumerate(source, 1):
            if not line.strip():
                continue
            try:
                value = json.loads(line)
            except json.JSONDecodeError as error:
                raise ValueError(f"invalid JSON in {path.name}:{line_number}: {error}") from error
            if not isinstance(value, dict):
                raise ValueError(f"expected object in {path.name}:{line_number}")
            records.append(value)
    return records


def _write_jsonl_row(output: Any, row: dict[str, Any]) -> None:
    output.write(json.dumps(row, ensure_ascii=False, sort_keys=True, separators=(",", ":")))
    output.write("\n")
    output.flush()


def load_prepared(prepared_root: Path) -> dict[str, Any]:
    """Validate the immutable preparation directory and build local lookup maps."""
    root = prepared_root.resolve(strict=True)
    manifest_path = root / "manifest.json"
    if manifest_path.is_symlink() or not manifest_path.is_file():
        raise ValueError("prepared manifest must be a regular file")
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    if not isinstance(manifest, dict):
        raise ValueError("prepared manifest must be an object")
    if manifest.get("protocol_id") != PROTOCOL_ID or manifest.get("dataset_revision") != DATASET_REVISION:
        raise ValueError("prepared corpus protocol or revision does not match the frozen protocol")

    required_files = {
        "source-map.jsonl", "session-metadata.jsonl", "prepared-queries.jsonl", "evidence-groups.jsonl",
    }
    files = manifest.get("files")
    if not isinstance(files, dict) or set(files) != required_files:
        raise ValueError("prepared manifest file set is invalid")
    for name, expected in files.items():
        path = root / name
        if path.is_symlink() or not path.is_file() or sha256_file(path) != expected:
            raise ValueError(f"prepared input hash mismatch: {name}")

    representation = manifest.get("representation")
    if not isinstance(representation, dict):
        raise ValueError("prepared manifest has no representation object")
    document_rows = representation.get("documents")
    if (not isinstance(document_rows, list) or not document_rows
            or any(not isinstance(row, dict) for row in document_rows)):
        raise ValueError("prepared manifest has no documents")
    expected_paths = {row.get("path") for row in document_rows}
    if (len(expected_paths) != len(document_rows) or None in expected_paths
            or any(not safe_document_path(path) for path in expected_paths)):
        raise ValueError("prepared manifest contains an unsafe document path")
    session_ids: set[str] = set()
    for row in document_rows:
        session_id = row.get("session_id")
        if (not isinstance(session_id, str) or not session_id or session_id in session_ids
                or row.get("path") != stable_session_path(session_id)
                or not isinstance(row.get("messages"), int) or isinstance(row.get("messages"), bool)
                or row["messages"] < 0):
            raise ValueError("prepared manifest contains an invalid session mapping")
        session_ids.add(session_id)
    corpus_root = root / "corpus"
    if corpus_root.is_symlink() or not corpus_root.is_dir():
        raise ValueError("prepared corpus must be a regular directory")
    corpus_entries = list(corpus_root.rglob("*"))
    if any(path.is_symlink() for path in corpus_entries):
        raise ValueError("prepared corpus must not contain symlinks")
    actual_paths = {path.relative_to(corpus_root).as_posix() for path in corpus_entries if path.is_file()}
    if expected_paths != actual_paths:
        raise ValueError("prepared corpus files differ from the manifest")

    documents: dict[str, bytes] = {}
    for row in document_rows:
        path = row["path"]
        data = (root / "corpus" / path).read_bytes()
        if len(data) != row["bytes"] or sha256_bytes(data) != row["sha256"]:
            raise ValueError(f"prepared document hash mismatch: {path}")
        documents[path] = data

    source_rows = _read_jsonl(root / "source-map.jsonl")
    maps_by_path: dict[str, list[dict[str, Any]]] = defaultdict(list)
    maps_by_identity: dict[tuple[str, int], dict[str, Any]] = {}
    for entry in source_rows:
        path = entry.get("document_path")
        if not isinstance(path, str) or path not in documents:
            raise ValueError("source map refers to an unknown document")
        body_range = entry.get("generated_byte_range")
        source_range = entry.get("source_text_byte_range")
        if (not isinstance(body_range, list) or len(body_range) != 2
                or any(not isinstance(value, int) or isinstance(value, bool) for value in body_range)
                or not isinstance(source_range, list) or len(source_range) != 2
                or any(not isinstance(value, int) or isinstance(value, bool) for value in source_range)):
            raise ValueError("source map has invalid byte ranges")
        start, end = body_range
        data = documents[path]
        if not 0 <= start <= end <= len(data) or source_range != [0, end - start]:
            raise ValueError("source map byte range is out of bounds")
        body = data[start:end]
        if sha256_bytes(body) != entry.get("derived_text_sha256"):
            raise ValueError("source map derived-text hash mismatch")
        body.decode("utf-8")
        identity = (entry.get("session_id"), entry.get("message_index"))
        if (not isinstance(identity[0], str) or not isinstance(identity[1], int)
                or isinstance(identity[1], bool) or identity[1] < 0
                or stable_session_path(identity[0]) != path or identity in maps_by_identity):
            raise ValueError("source map has a duplicate or invalid message identity")
        maps_by_identity[identity] = entry
        maps_by_path[path].append(entry)

    for path, entries in maps_by_path.items():
        entries.sort(key=lambda row: row["generated_byte_range"][0])
        previous_end = -1
        for entry in entries:
            start, end = entry["generated_byte_range"]
            if start < previous_end:
                raise ValueError(f"overlapping source-map ranges in {path}")
            previous_end = end

    if len(source_rows) != manifest["representation"].get("message_section_count"):
        raise ValueError("source-map message count differs from the prepared manifest")
    counts_by_session: dict[str, int] = defaultdict(int)
    for session_id, _ in maps_by_identity:
        counts_by_session[session_id] += 1
    if counts_by_session != manifest.get("message_count_by_session"):
        raise ValueError("source-map session/message counts differ from the manifest")

    query_rows = _read_jsonl(root / "prepared-queries.jsonl")
    evidence_rows = _read_jsonl(root / "evidence-groups.jsonl")
    queries = {row.get("question_id"): row for row in query_rows}
    evidence = {row.get("question_id"): row for row in evidence_rows}
    if (any(not isinstance(row.get("question_id"), str) or not row["question_id"] for row in query_rows)
            or any(not isinstance(row.get("question_id"), str) or not row["question_id"] for row in evidence_rows)
            or None in queries or len(queries) != len(query_rows)
            or set(queries) != set(evidence) or len(evidence) != len(evidence_rows)):
        raise ValueError("query and evidence identities differ or contain duplicates")
    for query_id, query in queries.items():
        if "gold" in query or not isinstance(query.get("query_terms"), list):
            raise ValueError(f"prepared query {query_id} leaks gold or lacks terms")
        terms = query["query_terms"]
        if (len(terms) > MAX_AWL_QUERY_TERMS or any(
            not isinstance(term, str) or not term.strip()
            or len(term.encode("utf-8")) > MAX_AWL_QUERY_TERM_BYTES
            or any(char in term for char in "\r\n\x00") for term in terms
        )):
            raise ValueError(f"prepared query {query_id} violates the AWL query contract")
        if not terms:
            raise ValueError(f"prepared query {query_id} has no usable AWL terms")
        if len({term.casefold() for term in terms}) != len(terms):
            raise ValueError(f"prepared query {query_id} contains duplicate AWL terms")

    for query_id, group in evidence.items():
        alternatives = group.get("alternatives")
        if not isinstance(alternatives, list) or not alternatives:
            raise ValueError(f"query {query_id} has no gold alternatives")
        seen: set[tuple[str, int]] = set()
        for alternative in alternatives:
            if not isinstance(alternative, dict):
                raise ValueError(f"query {query_id} has a malformed gold alternative")
            identity = (alternative.get("session_id"), alternative.get("message"))
            if (not isinstance(identity[0], str) or not identity[0]
                    or not isinstance(identity[1], int) or isinstance(identity[1], bool)
                    or identity[1] < 0 or identity not in maps_by_identity or identity in seen):
                raise ValueError(f"query {query_id} has an invalid or duplicate gold message")
            seen.add(identity)

    question_meta = [
        {"id": row["question_id"], "kind": row["kind"]}
        for row in query_rows
    ]
    sample = comparison_sample(question_meta)
    if sample != manifest.get("selection"):
        raise ValueError("prepared query selection differs from the frozen deterministic sample")

    return {
        "root": root,
        "manifest": manifest,
        "documents": documents,
        "maps_by_path": dict(maps_by_path),
        "maps_by_identity": maps_by_identity,
        "queries": queries,
        "evidence": evidence,
        "question_meta": question_meta,
        "selection": sample,
    }


def _serialize_apply_request(operations: list[dict[str, str]]) -> tuple[str, bytes]:
    operation_bytes = json.dumps(
        operations, ensure_ascii=False, sort_keys=True, separators=(",", ":")
    ).encode("utf-8")
    request_id = "recall-eval-" + sha256_bytes(operation_bytes)[:32]
    payload = json.dumps(
        {"request_id": request_id, "operations": operations},
        ensure_ascii=False, sort_keys=True, separators=(",", ":"),
    ).encode("utf-8")
    return request_id, payload


def plan_apply_batches(documents: dict[str, bytes]) -> list[dict[str, Any]]:
    """Plan deterministic public-API imports below AWL's operation/body limits."""
    operations: list[dict[str, str]] = []
    for index, (path, body) in enumerate(sorted(documents.items()), 1):
        if not safe_document_path(path):
            raise ValueError(f"unsafe AWL create path: {path!r}")
        operations.append({
            "id": f"document-{index:06d}",
            "op": "create",
            "path": path,
            "content": body.decode("utf-8"),
        })

    batches: list[dict[str, Any]] = []
    current: list[dict[str, str]] = []
    for operation in operations:
        candidate = current + [operation]
        _, payload = _serialize_apply_request(candidate)
        if current and (len(candidate) > APPLY_MAX_OPERATIONS or len(payload) > APPLY_MAX_REQUEST_BYTES):
            request_id, payload = _serialize_apply_request(current)
            batches.append({"request_id": request_id, "payload": payload, "operations": current})
            current = [operation]
            _, payload = _serialize_apply_request(current)
        else:
            current = candidate
        if len(current) > APPLY_MAX_OPERATIONS or len(payload) > APPLY_MAX_REQUEST_BYTES:
            raise ValueError(f"single create operation exceeds AWL apply limits: {operation['path']}")
    if current:
        request_id, payload = _serialize_apply_request(current)
        batches.append({"request_id": request_id, "payload": payload, "operations": current})
    return batches


def isolated_env(root: Path) -> dict[str, str]:
    env = {
        key: value for key, value in os.environ.items()
        if not key.upper().startswith(("GIT_", "AWL_", "XDG_"))
    }
    for name in ("home", "data", "config", "cache"):
        (root / name).mkdir()
    env.update(
        HOME=str(root / "home"), USERPROFILE=str(root / "home"),
        XDG_DATA_HOME=str(root / "data"), XDG_CONFIG_HOME=str(root / "config"),
        XDG_CACHE_HOME=str(root / "cache"), GIT_CONFIG_NOSYSTEM="1",
        GIT_CONFIG_GLOBAL=os.devnull, GIT_TERMINAL_PROMPT="0",
    )
    return env


def invoke(argv: list[str], cwd: Path, env: dict[str, str], data: bytes | None = None,
           timeout: float = 60) -> dict[str, Any]:
    start = time.perf_counter_ns()
    try:
        proc = subprocess.run(
            argv, cwd=cwd, env=env, input=data, capture_output=True,
            timeout=timeout, check=False,
        )
        return {
            "returncode": proc.returncode,
            "stdout": proc.stdout,
            "stderr": proc.stderr,
            "elapsed_ms": (time.perf_counter_ns() - start) / 1e6,
            "timed_out": False,
        }
    except subprocess.TimeoutExpired as error:
        stdout = error.stdout or b""
        stderr = error.stderr or b""
        if isinstance(stdout, str):
            stdout = stdout.encode()
        if isinstance(stderr, str):
            stderr = stderr.encode()
        return {
            "returncode": None,
            "stdout": stdout,
            "stderr": stderr,
            "elapsed_ms": (time.perf_counter_ns() - start) / 1e6,
            "timed_out": True,
        }


def _bounded_text(data: bytes, limit: int = 4096) -> str:
    return data[:limit].decode("utf-8", errors="replace")


def _json_response(capture: dict[str, Any]) -> tuple[dict[str, Any] | None, str | None]:
    if capture["timed_out"]:
        return None, "timeout"
    if capture["returncode"] != 0:
        try:
            response = json.loads(capture["stdout"])
        except (json.JSONDecodeError, UnicodeDecodeError):
            return None, "process_exit"
        if isinstance(response, dict):
            return response, "process_exit"
        return None, "process_exit"
    try:
        response = json.loads(capture["stdout"])
    except (json.JSONDecodeError, UnicodeDecodeError):
        return None, "malformed_json"
    if not isinstance(response, dict):
        return None, "malformed_json"
    return response, None


def load_official_scorer(dataset_root: Path) -> Any:
    """Execute the inspected scorer in memory without touching the acquisition."""
    score_path = dataset_root.resolve(strict=True) / "score.py"
    expected = verify_dataset(dataset_root)["score.py"]
    raw_source = score_path.read_bytes()
    if sha256_bytes(raw_source) != expected:
        raise ValueError("official recall-eval scorer hash changed")
    module = ModuleType("_pinned_recall_eval_score")
    module.__file__ = str(score_path)
    exec(compile(raw_source, str(score_path), "exec"), module.__dict__)
    if getattr(module, "K", None) != SEARCH_LIMIT or not callable(getattr(module, "rank", None)):
        raise ValueError("unexpected official scorer contract")
    return module


def _capture_step(
    step: str, capture: dict[str, Any], command: str, *, include_output_excerpt: bool = True,
) -> dict[str, Any]:
    record = {
        "step": step,
        "command": command,
        "elapsed_ms": capture["elapsed_ms"],
        "returncode": capture["returncode"],
        "timed_out": capture["timed_out"],
        "stdout_bytes": len(capture["stdout"]),
        "stderr_bytes": len(capture["stderr"]),
    }
    if include_output_excerpt:
        record["stdout_excerpt"] = _bounded_text(capture["stdout"])
        record["stderr_excerpt"] = _bounded_text(capture["stderr"])
    return record


def _source_repo_clean(stdout: bytes) -> bool:
    """Allow only the expected local AWL project binding in the disposable repo."""
    return stdout in (b"", b"?? .awl/project.yaml\n")


def _fatal_if_failed(step_record: dict[str, Any]) -> None:
    if step_record["timed_out"] or step_record["returncode"] != 0:
        raise FatalRunError(f"setup step {step_record['step']} failed")


def _json_step(
    step: str,
    capture: dict[str, Any],
    command: str,
    save_failure: Callable[[dict[str, Any]], None] | None = None,
) -> tuple[dict[str, Any], dict[str, Any]]:
    record = _capture_step(step, capture, command)
    response, failure = _json_response(capture)
    if failure or response is None or response.get("status") not in ("initialized", "applied", "ok", "current"):
        record["failure_class"] = failure or "unexpected_status"
        if save_failure is not None:
            save_failure(record)
        raise FatalRunError(f"setup step {step} returned {record['failure_class']}")
    return response, record


def _tree_bytes(path: Path) -> int:
    if not path.exists():
        return 0
    if path.is_file():
        return path.stat().st_size
    return sum(item.stat().st_size for item in path.rglob("*") if item.is_file() and not item.is_symlink())


def _environment(binary: Path, env: dict[str, str], cwd: Path) -> dict[str, Any]:
    def command_output(args: list[str]) -> str | None:
        try:
            result = subprocess.run(args, cwd=cwd, env=env, capture_output=True, timeout=30, check=False)
        except (OSError, subprocess.TimeoutExpired):
            return None
        if result.returncode:
            return None
        return result.stdout.decode("utf-8", errors="replace").strip()

    build_info = command_output(["go", "version", "-m", str(binary)])
    source_commit = command_output(["git", "rev-parse", "HEAD"])
    go_version = command_output(["go", "version"])
    git_version = command_output(["git", "--version"])
    awl_version = command_output([str(binary), "--version"])
    sqlite_driver = re.search(r"^\s*modernc\.org/sqlite\s+(\S+)",
                              (REPOSITORY_ROOT / "go.mod").read_text(encoding="utf-8"), re.MULTILINE)
    embedded_commit = None
    if build_info:
        match = re.search(r"(?:^|\s)vcs\.revision=(\S+)", build_info)
        if match:
            embedded_commit = match.group(1).strip('"')
    result = {
        "repository_commit": source_commit,
        "awl_embedded_source_commit": embedded_commit,
        "awl_build_info": build_info,
        "awl_version": awl_version,
        "awl_binary_sha256": sha256_file(binary),
        "go_version": go_version,
        "git_version": git_version,
        "python_version": platform.python_version(),
        "ir_measures_version": importlib.metadata.version("ir-measures"),
        "pyarrow_version": importlib.metadata.version("pyarrow"),
        "python_sqlite_version": sqlite3.sqlite_version,
        "awl_sqlite_driver_module": f"modernc.org/sqlite@{sqlite_driver.group(1)}" if sqlite_driver else None,
        "operating_system": platform.platform(),
        "cpu_architecture": platform.machine(),
        "cpu_processor": platform.processor() or None,
    }
    if not result["go_version"] or not result["git_version"] or not result["awl_version"]:
        raise FatalRunError("could not record required Go, Git, or AWL version")
    return result


def _parse_search_observation(
    capture: dict[str, Any],
    *,
    query_id: str,
    kind: str,
    terms: list[str],
    arm: str,
    arm_args: list[str],
    repeat_index: int,
    observation_role: str,
    order_index: int,
    revision: str,
    prepared: dict[str, Any],
    gold_refs: list[dict[str, Any]],
    timing_query: bool,
) -> tuple[dict[str, Any], dict[str, Any] | None]:
    row: dict[str, Any] = {
        "query_id": query_id,
        "kind": kind,
        "query_terms": terms,
        "arm": arm,
        "arm_args": arm_args,
        "limit": SEARCH_LIMIT,
        "repeat_index": repeat_index,
        "observation_role": observation_role,
        "order_index": order_index,
        "timing_query": timing_query,
        "elapsed_ms": capture["elapsed_ms"],
        "response_bytes": len(capture["stdout"]),
        "stderr_bytes": len(capture["stderr"]),
        "exit_status": capture["returncode"],
        "status": "failed",
    }
    response, failure = _json_response(capture)
    if failure or response is None:
        row["failure_class"] = failure or "malformed_json"
        if response is not None:
            row["error"] = response.get("error")
        row["stdout_excerpt"] = _bounded_text(capture["stdout"])
        row["stderr_excerpt"] = _bounded_text(capture["stderr"])
        return row, None
    row["response"] = response
    if response.get("status") != "ok":
        row["failure_class"] = "search_status"
        row["error"] = response.get("error")
        return row, None
    if response.get("revision") != revision:
        row["failure_class"] = "unexpected_revision"
        return row, None
    if not isinstance(response.get("matches"), list):
        row["failure_class"] = "malformed_response"
        return row, None
    try:
        mapped = _map_response(response, prepared, gold_refs)
    except FatalRunError as error:
        row["failure_class"] = "invalid_excerpt_or_path"
        row["error"] = str(error)
        return row, response
    row.update(mapped)
    row["status"] = "ok"
    return row, response


def _context_observation(
    capture: dict[str, Any],
    *,
    query_id: str,
    kind: str,
    terms: list[str],
    budget: int,
    order_index: int,
    revision: str,
    direct_response: dict[str, Any],
    prepared: dict[str, Any],
    gold_refs: list[dict[str, Any]],
) -> dict[str, Any]:
    row: dict[str, Any] = {
        "query_id": query_id,
        "kind": kind,
        "query_terms": terms,
        "arm": "fts5-context",
        "limit": SEARCH_LIMIT,
        "context_budget_bytes": budget,
        "observation_role": "context",
        "order_index": order_index,
        "elapsed_ms": capture["elapsed_ms"],
        "response_bytes": len(capture["stdout"]),
        "stderr_bytes": len(capture["stderr"]),
        "exit_status": capture["returncode"],
        "status": "failed",
    }
    response, failure = _json_response(capture)
    if failure or response is None:
        row["failure_class"] = failure or "malformed_json"
        row["stdout_excerpt"] = _bounded_text(capture["stdout"])
        row["stderr_excerpt"] = _bounded_text(capture["stderr"])
        return row
    row["response"] = response
    if response.get("status") != "ok":
        row["failure_class"] = "context_status"
        row["error"] = response.get("error")
        return row
    if response.get("revision") != revision:
        row["failure_class"] = "unexpected_revision"
        return row
    try:
        reconstructed = reconstruct_context(direct_response, budget)
    except (FatalRunError, KeyError, TypeError, ValueError) as error:
        row["failure_class"] = "context_reconstruction_error"
        row["error"] = str(error)
        return row
    actual = response.get("context")
    if not isinstance(actual, str):
        row["failure_class"] = "malformed_context"
        return row
    actual_bytes = actual.encode("utf-8")
    expected_bytes = reconstructed["context_bytes"]
    counter_names = ("included_items", "omitted_items", "duplicate_items", "unanchored_items")
    counters_match = all(type(response.get(name)) is int and response[name] == reconstructed[name]
                         for name in counter_names)
    context_byte_count = response.get("context_bytes")
    context_budget = response.get("context_budget_bytes")
    if (actual_bytes != expected_bytes or type(context_byte_count) is not int
            or context_byte_count != len(actual_bytes)
            or len(actual_bytes) > budget or type(context_budget) is not int or context_budget != budget
            or not counters_match):
        row["failure_class"] = "context_reconstruction_mismatch"
        row["expected_context_bytes"] = len(expected_bytes)
        row["actual_context_bytes"] = len(actual_bytes)
        row["expected_counters"] = {name: reconstructed[name] for name in counter_names}
        row["actual_counters"] = {name: response.get(name) for name in counter_names}
        return row

    included = [direct_response["matches"][index]
                for index in reconstructed["included_hit_indexes"]]
    try:
        mapped = _map_response({"matches": included}, prepared, gold_refs)
    except FatalRunError as error:
        row["failure_class"] = "invalid_context_excerpt"
        row["error"] = str(error)
        return row
    row.update(mapped)
    row["status"] = "ok"
    row["context_bytes"] = len(actual_bytes)
    row["included_items"] = response["included_items"]
    row["omitted_items"] = response["omitted_items"]
    source_evidence = row["source_evidence"]
    source_evidence["context_bytes"] = len(actual_bytes)
    source_evidence["density_denominator_bytes"] = len(actual_bytes)
    source_evidence["redundant_or_generated_bytes"] = (
        len(actual_bytes) - source_evidence["unique_original_source_bytes"]
    )
    source_evidence["evidence_density"] = (
        source_evidence["unique_non_whitespace_source_bytes"] / len(actual_bytes)
        if actual_bytes else None
    )
    return row


def _write_manifest(path: Path, manifest: dict[str, Any]) -> None:
    path.write_text(json.dumps(manifest, ensure_ascii=False, sort_keys=True, indent=2) + "\n", encoding="utf-8")


def _relative_to_either(output: Path, prepared: Path, dataset: Path) -> None:
    for input_root in (prepared.resolve(strict=True), dataset.resolve(strict=True)):
        if output == input_root or input_root in output.parents or output in input_root.parents:
            raise ValueError("output directory must be separate from dataset and prepared inputs")


def run_evaluation(binary_path: Path, dataset_root: Path, prepared_root: Path, output_root: Path) -> dict[str, Any]:
    binary = binary_path.resolve(strict=True)
    if not binary.is_file() or not os.access(binary, os.X_OK):
        raise ValueError("--awl must name an executable file")
    dataset = dataset_root.resolve(strict=True)
    input_hashes = verify_dataset(dataset)
    prepared = load_prepared(prepared_root)
    if prepared["manifest"].get("dataset_file_sha256") != input_hashes:
        raise ValueError("prepared corpus and selected dataset acquisition hashes differ")
    score_module = load_official_scorer(dataset)

    output = output_root.resolve()
    if output.exists():
        raise FileExistsError(f"output directory already exists: {output}")
    _relative_to_either(output, prepared["root"], dataset)
    output.mkdir(parents=True, exist_ok=False)

    qids = list(prepared["queries"])
    evidence = prepared["evidence"]
    comparison_ids = prepared["selection"]["comparison_ids"]
    timing_ids = set(prepared["selection"]["timing_ids"])
    sample_set = set(comparison_ids)
    session_qrels = session_level_qrels(evidence)

    qrels_path = output / "qrels.tsv"
    with qrels_path.open("w", encoding="utf-8", newline="\n") as qrels_file:
        for query_id in sorted(session_qrels):
            session_id, relevance = next(iter(session_qrels[query_id].items()))
            qrels_file.write(f"{query_id}\t0\t{session_id}\t{relevance}\n")

    manifest: dict[str, Any] = {
        "run_status": "running",
        "started_at_utc": datetime.now(timezone.utc).isoformat(),
        "protocol_id": PROTOCOL_ID,
        "dataset": "huggingface/recall-eval:funes-memory",
        "dataset_revision": DATASET_REVISION,
        "dataset_file_sha256": input_hashes,
        "prepared_files": prepared["manifest"]["files"],
        "prepared_manifest_sha256": sha256_file(prepared["root"] / "manifest.json"),
        "requirements_public_lock_sha256": sha256_file(HERE / "requirements-public.lock"),
        "repository_commit": None,
        "environment": {},
        "workload": {
            "comparison_query_ids": comparison_ids,
            "timing_query_ids": sorted(timing_ids),
            "full_fts5_query_count": len(qids),
            "query_ids": sorted(qids),
            "limit": SEARCH_LIMIT,
            "arms": ARMS,
            "unsupported_arms": UNSUPPORTED_ARMS,
            "context_budgets_bytes": list(CONTEXT_BUDGETS),
            "random_seed": RANDOM_SEED,
            "search_timeout_seconds": SEARCH_TIMEOUT_SECONDS,
            "context_timeout_seconds": CONTEXT_TIMEOUT_SECONDS,
            "import_max_operations": APPLY_MAX_OPERATIONS,
            "import_max_request_bytes": APPLY_MAX_REQUEST_BYTES,
            "session_qrels_query_count": len(session_qrels),
            "session_qrels_excluded_cross_session_or_count": len(qids) - len(session_qrels),
        },
    }
    _write_manifest(output / "manifest.json", manifest)
    step_log = (output / "run-steps.jsonl").open("w", encoding="utf-8")
    run_log = (output / "runs.jsonl").open("w", encoding="utf-8")
    all_rows: list[dict[str, Any]] = []

    def save_step(row: dict[str, Any]) -> None:
        _write_jsonl_row(step_log, row)

    def save_run(row: dict[str, Any]) -> None:
        _write_jsonl_row(run_log, row)
        all_rows.append(row)

    try:
        with tempfile.TemporaryDirectory(prefix="awl-recall-eval-") as temporary:
            root = Path(temporary).resolve()
            env = isolated_env(root)
            source = root / "source"
            source.mkdir()
            for name, argv in (
                ("git-init", ["git", "init", "-q", "-b", "main"]),
                ("git-user-name", ["git", "config", "user.name", "AWL Public Evaluation"]),
                ("git-user-email", ["git", "config", "user.email", "evaluation@example.invalid"]),
            ):
                capture = invoke(argv, source, env, timeout=30)
                record = _capture_step(name, capture, " ".join(argv))
                save_step(record)
                _fatal_if_failed(record)

            revision, init_record = _json_step(
                "awl-init",
                invoke([str(binary), "init", "--slug", "recall-eval", "--repo-dir", str(root / "managed.git"),
                       "--no-update-gitignore", "--json"], source, env, timeout=60),
                "awl init",
                save_failure=save_step,
            )
            save_step(init_record)

            batches = plan_apply_batches(prepared["documents"])
            manifest["import"] = {
                "documents": len(prepared["documents"]),
                "batches": len(batches),
                "batch_sizes": [len(batch["payload"]) for batch in batches],
                "completed_batches": 0,
                "elapsed_ms": 0.0,
            }
            apply_elapsed_ms = 0.0
            for number, batch in enumerate(batches, 1):
                capture = invoke([str(binary), "apply", "--json"], source, env,
                                 data=batch["payload"], timeout=APPLY_TIMEOUT_SECONDS)
                apply_elapsed_ms += capture["elapsed_ms"]
                manifest["import"]["elapsed_ms"] = apply_elapsed_ms
                _write_manifest(output / "manifest.json", manifest)
                record = _capture_step(f"awl-apply-{number}", capture, "awl apply --json")
                record.update({
                    "request_id": batch["request_id"],
                    "request_bytes": len(batch["payload"]),
                    "operation_count": len(batch["operations"]),
                    "paths": [operation["path"] for operation in batch["operations"]],
                })
                response, failure = _json_response(capture)
                if failure or response is None:
                    record["failure_class"] = failure or "malformed_json"
                    save_step(record)
                    raise FatalRunError(f"AWL import batch {number} failed: {record['failure_class']}")
                record["status"] = response.get("status")
                members = response.get("members")
                record["member_count"] = len(members) if isinstance(members, list) else None
                if (capture["returncode"] != 0 or response.get("status") != "applied"
                        or not isinstance(members, list)
                        or len(members) != len(batch["operations"])
                        or any(not isinstance(member, dict) for member in members)):
                    record["failure_class"] = "partial_or_invalid_apply"
                    save_step(record)
                    raise FatalRunError(f"AWL import batch {number} was partial or invalid")
                for expected, member in zip(batch["operations"], members):
                    if (member.get("id") != expected["id"] or member.get("path") != expected["path"]
                            or member.get("status") != "applied"):
                        record["failure_class"] = "apply_member_mismatch"
                        save_step(record)
                        raise FatalRunError(f"AWL import batch {number} member mismatch")
                save_step(record)
                manifest["import"].update({
                    "completed_batches": number,
                    "elapsed_ms": apply_elapsed_ms,
                })
                _write_manifest(output / "manifest.json", manifest)

            exact_read_ms = 0.0
            exact_read_bytes = 0
            for path, expected in sorted(prepared["documents"].items()):
                capture = invoke([str(binary), "read", path], source, env, timeout=READ_TIMEOUT_SECONDS)
                record = _capture_step("awl-read", capture, "awl read", include_output_excerpt=False)
                record["path"] = path
                if capture["returncode"] != 0 or capture["timed_out"] or capture["stdout"] != expected:
                    record["failure_class"] = "exact_read_mismatch"
                    save_step(record)
                    raise FatalRunError(f"AWL changed imported source bytes: {path}")
                exact_read_ms += capture["elapsed_ms"]
                exact_read_bytes += len(capture["stdout"])
                save_step(record)

            before, before_record = _json_step(
                "awl-ls-before-index",
                invoke([str(binary), "ls", "--json"], source, env, timeout=30),
                "awl ls --json",
                save_failure=save_step,
            )
            if set(before.get("paths") or []) != set(prepared["documents"]):
                before_record["failure_class"] = "managed_paths_mismatch"
                save_step(before_record)
                raise FatalRunError("managed paths differ from the prepared corpus")
            revision = before.get("revision")
            if not isinstance(revision, str) or not revision:
                before_record["failure_class"] = "missing_managed_revision"
                save_step(before_record)
                raise FatalRunError("AWL ls returned no managed revision")
            save_step(before_record)

            index_capture = invoke([str(binary), "index", "--refresh", "--json"], source, env,
                                   timeout=INDEX_TIMEOUT_SECONDS)
            index, index_record = _json_step(
                "awl-index-refresh", index_capture, "awl index --refresh --json", save_failure=save_step
            )
            if (index.get("status") != "current" or index.get("revision") != revision
                    or type(index.get("sections")) is not int
                    or index["sections"] != prepared["manifest"]["counts"]["messages"]
                    or index.get("rebuilt") is not True):
                index_record["failure_class"] = "index_gate_failed"
                index_record["expected_sections"] = prepared["manifest"]["counts"]["messages"]
                save_step(index_record)
                raise FatalRunError("FTS5 index status, revision, or section count is invalid")
            save_step(index_record)

            git_remotes = invoke(["git", "remote", "-v"], source, env, timeout=30)
            git_status = invoke(
                ["git", "status", "--porcelain", "--untracked-files=all"], source, env, timeout=30
            )
            isolation_record = _capture_step("git-isolation-check", {
                **git_status,
                "stdout": git_status["stdout"],
                "stderr": git_status["stderr"],
                "elapsed_ms": git_status["elapsed_ms"] + git_remotes["elapsed_ms"],
            }, "git remote/status")
            if (git_remotes["returncode"] != 0 or git_remotes["stdout"]
                    or git_status["returncode"] != 0 or not _source_repo_clean(git_status["stdout"])):
                isolation_record["failure_class"] = "repository_isolation_failed"
                isolation_record["remote_stdout_excerpt"] = _bounded_text(git_remotes["stdout"])
                save_step(isolation_record)
                raise FatalRunError("isolated source repository has an unexpected change or remote")
            save_step(isolation_record)

            manifest["environment"] = _environment(binary, env, REPOSITORY_ROOT)
            manifest["repository_commit"] = manifest["environment"]["repository_commit"]
            manifest["managed_revision"] = revision
            manifest["index"] = {
                "refresh_elapsed_ms": index_capture["elapsed_ms"],
                "response": {key: value for key, value in index.items() if key != "database_path"},
                "exact_read_elapsed_ms": exact_read_ms,
                "exact_read_bytes": exact_read_bytes,
                "storage_bytes_after_index": {
                    "managed_git": _tree_bytes(root / "managed.git"),
                    "awl_data_home": _tree_bytes(root / "data"),
                    "search_index": _tree_bytes(source / ".git" / "awl" / "search-index-v1"),
                    "source_git": _tree_bytes(source / ".git"),
                },
            }
            _write_manifest(output / "manifest.json", manifest)

            rng = random.Random(RANDOM_SEED)
            order_index = 0
            first_responses: dict[str, dict[str, Any]] = {}
            for query_id in comparison_ids:
                query = prepared["queries"][query_id]
                arm_order = list(ARMS)
                rng.shuffle(arm_order)
                for arm in arm_order:
                    order_index += 1
                    argv = [str(binary), "search", "--json", "--limit", str(SEARCH_LIMIT)]
                    argv.extend(f"--query={term}" for term in query["query_terms"])
                    argv.extend(ARMS[arm])
                    capture = invoke(argv, source, env, timeout=SEARCH_TIMEOUT_SECONDS)
                    gold_refs = evidence[query_id]["alternatives"]
                    row, response = _parse_search_observation(
                        capture, query_id=query_id, kind=query["kind"], terms=query["query_terms"], arm=arm,
                        arm_args=ARMS[arm], repeat_index=1, observation_role="quality",
                        order_index=order_index, revision=revision, prepared=prepared,
                        gold_refs=gold_refs, timing_query=query_id in timing_ids,
                    )
                    save_run(row)
                    if row.get("failure_class") == "unexpected_revision":
                        raise FatalRunError(f"managed revision changed during query {query_id}/{arm}")
                    if row.get("failure_class") == "invalid_excerpt_or_path":
                        raise FatalRunError(row.get("error", "source verification failed"))
                    if arm == "fts5" and response is not None and row["status"] == "ok":
                        first_responses[query_id] = response

            remaining = sorted(set(qids) - sample_set)
            rng.shuffle(remaining)
            for query_id in remaining:
                query = prepared["queries"][query_id]
                order_index += 1
                argv = [str(binary), "search", "--json", "--limit", str(SEARCH_LIMIT)]
                argv.extend(f"--query={term}" for term in query["query_terms"])
                argv.extend(ARMS["fts5"])
                capture = invoke(argv, source, env, timeout=SEARCH_TIMEOUT_SECONDS)
                row, response = _parse_search_observation(
                    capture, query_id=query_id, kind=query["kind"], terms=query["query_terms"], arm="fts5",
                    arm_args=ARMS["fts5"], repeat_index=1, observation_role="quality",
                    order_index=order_index, revision=revision, prepared=prepared,
                    gold_refs=evidence[query_id]["alternatives"], timing_query=query_id in timing_ids,
                )
                save_run(row)
                if row.get("failure_class") == "unexpected_revision":
                    raise FatalRunError(f"managed revision changed during FTS5 query {query_id}")
                if row.get("failure_class") == "invalid_excerpt_or_path":
                    raise FatalRunError(row.get("error", "source verification failed"))
                if response is not None and row["status"] == "ok":
                    first_responses[query_id] = response

            for repeat_index in (2, 3):
                for query_id in sorted(timing_ids):
                    query = prepared["queries"][query_id]
                    arm_order = list(ARMS)
                    rng.shuffle(arm_order)
                    for arm in arm_order:
                        order_index += 1
                        argv = [str(binary), "search", "--json", "--limit", str(SEARCH_LIMIT)]
                        argv.extend(f"--query={term}" for term in query["query_terms"])
                        argv.extend(ARMS[arm])
                        capture = invoke(argv, source, env, timeout=SEARCH_TIMEOUT_SECONDS)
                        row, response = _parse_search_observation(
                            capture, query_id=query_id, kind=query["kind"], terms=query["query_terms"], arm=arm,
                            arm_args=ARMS[arm], repeat_index=repeat_index,
                            observation_role="timing_repeat", order_index=order_index,
                            revision=revision, prepared=prepared,
                            gold_refs=evidence[query_id]["alternatives"], timing_query=True,
                        )
                        save_run(row)
                        if row.get("failure_class") == "unexpected_revision":
                            raise FatalRunError(f"managed revision changed during timing repeat {query_id}/{arm}")
                        if row.get("failure_class") == "invalid_excerpt_or_path":
                            raise FatalRunError(row.get("error", "source verification failed"))

            for query_id in comparison_ids:
                query = prepared["queries"][query_id]
                direct = first_responses.get(query_id)
                for budget in CONTEXT_BUDGETS:
                    order_index += 1
                    if direct is None:
                        save_run({
                            "query_id": query_id, "query_terms": query["query_terms"],
                            "arm": "fts5-context", "context_budget_bytes": budget,
                            "observation_role": "context", "order_index": order_index,
                            "status": "failed", "failure_class": "direct_fts5_unavailable",
                            "elapsed_ms": 0.0,
                        })
                        continue
                    argv = [str(binary), "search", "--json", "--limit", str(SEARCH_LIMIT)]
                    argv.extend(f"--query={term}" for term in query["query_terms"])
                    argv.extend(ARMS["fts5"])
                    argv.extend(["--context-bytes", str(budget)])
                    capture = invoke(argv, source, env, timeout=CONTEXT_TIMEOUT_SECONDS)
                    row = _context_observation(
                        capture, query_id=query_id, kind=query["kind"], terms=query["query_terms"], budget=budget,
                        order_index=order_index, revision=revision, direct_response=direct,
                        prepared=prepared, gold_refs=evidence[query_id]["alternatives"],
                    )
                    save_run(row)
                    if row.get("failure_class") in ("unexpected_revision", "context_reconstruction_mismatch",
                                                      "invalid_context_excerpt", "context_reconstruction_error"):
                        raise FatalRunError(f"context validation failed for {query_id}/{budget}: {row.get('failure_class')}")

            after, after_record = _json_step(
                "awl-ls-after-search",
                invoke([str(binary), "ls", "--json"], source, env, timeout=30),
                "awl ls --json",
                save_failure=save_step,
            )
            if after != before:
                after_record["failure_class"] = "managed_revision_changed"
                save_step(after_record)
                raise FatalRunError("managed revision or paths changed during retrieval")
            save_step(after_record)
            manifest["storage_bytes_after_retrieval"] = {
                "managed_git": _tree_bytes(root / "managed.git"),
                "awl_data_home": _tree_bytes(root / "data"),
                "search_index": _tree_bytes(source / ".git" / "awl" / "search-index-v1"),
                "source_git": _tree_bytes(source / ".git"),
            }
            _write_manifest(output / "manifest.json", manifest)

        _verify_official_visibility(all_rows, evidence, score_module)
        quality_by_arm = {
            arm: _arm_summary(all_rows, arm, comparison_ids, evidence, score_module, session_qrels)
            for arm in ARMS
        }
        common_ids = [
            query_id for query_id in comparison_ids
            if all(any(row.get("query_id") == query_id and row.get("arm") == arm
                       and row.get("observation_role") == "quality" and row.get("status") == "ok"
                       for row in all_rows) for arm in ARMS)
        ]
        common_by_arm = {
            arm: _arm_summary(all_rows, arm, common_ids, evidence, score_module, session_qrels)
            for arm in ARMS
        }
        fts5_full = _arm_summary(all_rows, "fts5", qids, evidence, score_module, session_qrels)
        context_summary: dict[str, Any] = {}
        for budget in CONTEXT_BUDGETS:
            context_rows = [row for row in all_rows if row.get("arm") == "fts5-context"
                            and row.get("context_budget_bytes") == budget]
            successful = [row for row in context_rows if row.get("status") == "ok"]
            qids_for_context = [row["query_id"] for row in context_rows]
            # Context observations are scored with the same official message-level OR evaluator.
            context_summary[str(budget)] = {
                "attempted_queries": len(context_rows),
                "successful_queries": len(successful),
                "failed_query_ids": [row["query_id"] for row in context_rows if row.get("status") != "ok"],
                "official_message_metrics": _official_stats(
                    [dict(row, observation_role="quality") for row in context_rows],
                    qids_for_context, evidence, score_module,
                ),
                "evidence": _payload_aggregate(context_rows),
                "median_actual_context_bytes": statistics.median(
                    row["context_bytes"] for row in successful
                ) if successful else None,
                "median_elapsed_ms": statistics.median(
                    row["elapsed_ms"] for row in successful
                ) if successful else None,
            }

        summary = {
            "run_status": "completed" if all(row.get("status") == "ok" for row in all_rows) else "partial",
            "comparison": {
                "query_count": len(comparison_ids),
                "common_success_query_ids": common_ids,
                "arms": quality_by_arm,
                "common_success_arms": common_by_arm,
            },
            "fts5_full_corpus": {
                "query_count": len(qids),
                "arm": fts5_full,
            },
            "context": context_summary,
            "unsupported_arms": UNSUPPORTED_ARMS,
            "failure_observations": [
                {
                    "query_id": row.get("query_id"), "arm": row.get("arm"),
                    "context_budget_bytes": row.get("context_budget_bytes"),
                    "repeat_index": row.get("repeat_index"),
                    "failure_class": row.get("failure_class"),
                    "exit_status": row.get("exit_status"),
                    "elapsed_ms": row.get("elapsed_ms"),
                }
                for row in all_rows if row.get("status") != "ok"
            ],
            "interpretation": [
                "Exploratory adapted run; not an official recall-eval submission or independent holdout.",
                "Message-level results count source-mapped message identities only where original non-whitespace bytes were returned.",
                "Byte coverage measures delivery overlap, not whether the fragment contains the answer.",
                "Session qrels exclude cross-session OR alternatives; denominators are explicit.",
                "Latency includes process startup and Git validation; no cold-cache or peak-RSS claim.",
            ],
        }
        summary_path = output / "summary.json"
        summary_path.write_text(json.dumps(summary, ensure_ascii=False, sort_keys=True, indent=2) + "\n", encoding="utf-8")
        run_log.flush()
        step_log.flush()
        manifest["run_status"] = summary["run_status"]
        manifest["completed_at_utc"] = datetime.now(timezone.utc).isoformat()
        manifest["output_sha256"] = {
            "qrels.tsv": sha256_file(qrels_path),
            "runs.jsonl": sha256_file(output / "runs.jsonl"),
            "run-steps.jsonl": sha256_file(output / "run-steps.jsonl"),
            "summary.json": sha256_file(summary_path),
        }
        manifest["observation_count"] = len(all_rows)
        manifest["successful_observation_count"] = sum(row.get("status") == "ok" for row in all_rows)
        manifest["failed_observation_count"] = sum(row.get("status") != "ok" for row in all_rows)
        _write_manifest(output / "manifest.json", manifest)
        return summary
    except Exception as error:
        manifest["run_status"] = "failed"
        manifest["failure"] = {"type": type(error).__name__, "message": str(error)}
        _write_manifest(output / "manifest.json", manifest)
        raise
    finally:
        run_log.close()
        step_log.close()


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--awl", required=True, type=Path, help="explicit AWL executable")
    parser.add_argument("--dataset-root", required=True, type=Path)
    parser.add_argument("--prepared", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    args = parser.parse_args()
    summary = run_evaluation(args.awl, args.dataset_root, args.prepared, args.out)
    print(json.dumps(summary, ensure_ascii=False, sort_keys=True, indent=2))


if __name__ == "__main__":
    main()
