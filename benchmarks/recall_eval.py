"""Deterministic adapter for the pinned recall-eval funes-memory release."""
from __future__ import annotations

from collections import Counter
import hashlib
import json
from pathlib import Path, PurePosixPath
import re
from typing import Any

PROTOCOL_ID = "funes-memory-awl-v1"
DATASET_REVISION = "dde312766314aa0e9b52a0066cad8b7bb8a21533"
EXPECTED_COUNTS = {"sessions": 139, "questions": 240, "messages": 38703}
MAX_AWL_RESULTS = 8
MAX_AWL_QUERY_TERMS = 16
MAX_AWL_QUERY_TERM_BYTES = 256
MAX_MARKDOWN_DOCUMENT_BYTES = 4 << 20

PINNED_HASHES = {
    "README.md": "389f0fa04b1b5d5cbffbb8b4141d024159a09167c2e712b52ef6e1096806141c",
    "funes-memory/questions.jsonl": "d9e26fac2d93baafdbc4549d826dacc6b0c8d5dfcd9171f8d23fd6d66ed3901a",
    "funes-memory/sessions.jsonl": "b7bd3a719929f1a75cbf1029961879f9a627cd1d338604107572f36636d57db7",
    "funes-memory/traces.parquet": "c5cebd1956f0cdc98c388fa0380fec6821b3b864439c0c829e8c57757134ec1d",
    "baseline.py": "c276050b16ea0c3eeed58258509548891f6d9fc811428d6cb127c9416f21d62b",
    "score.py": "9a1bf21ada9b387b62715d28a3ca5a2fae5055e49bb53b7ba93a128eed47adb5",
}
DATA_HASH_PATHS = (
    "funes-memory/questions.jsonl",
    "funes-memory/sessions.jsonl",
    "funes-memory/traces.parquet",
)

_CJK = "぀-ヿ㐀-䶿一-鿿豈-﫿"
_BASELINE_TOKEN = re.compile(f"[{_CJK}]+|[^\\W_{_CJK}]+")
_CJK_RUN = re.compile(f"[{_CJK}]+")
_COMPOUND = re.compile(
    r"(?<![A-Za-z0-9_])[A-Za-z0-9]+(?:[-._/\\][A-Za-z0-9]+)+(?![A-Za-z0-9_])"
)
_TILDES = re.compile(rb"~+")


def sha256_bytes(value: bytes) -> str:
    return hashlib.sha256(value).hexdigest()


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for block in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def verify_dataset(dataset_root: Path) -> dict[str, str]:
    """Verify the existing acquisition against hashes pinned in this adapter."""
    root = dataset_root.resolve(strict=True)
    revision_path = root / "REVISION"
    if not revision_path.is_file() or revision_path.read_text(encoding="utf-8").strip() != DATASET_REVISION:
        raise ValueError(f"REVISION must contain pinned commit {DATASET_REVISION}")

    actual: dict[str, str] = {}
    for relative, expected in PINNED_HASHES.items():
        path = root / relative
        if not path.is_file():
            raise ValueError(f"missing pinned dataset file: {relative}")
        digest = sha256_file(path)
        if digest != expected:
            raise ValueError(f"SHA-256 mismatch for {relative}: {digest}")
        actual[relative] = digest

    sidecar = root / "SHA256SUMS"
    if sidecar.exists():
        listed: dict[str, str] = {}
        for number, line in enumerate(sidecar.read_text(encoding="utf-8").splitlines(), 1):
            if not line.strip():
                continue
            parts = line.split()
            if len(parts) != 2 or not re.fullmatch(r"[0-9a-f]{64}", parts[0]):
                raise ValueError(f"invalid SHA256SUMS line {number}")
            digest, relative = parts
            if relative in listed or relative not in DATA_HASH_PATHS:
                raise ValueError(f"unexpected or duplicate SHA256SUMS path: {relative}")
            listed[relative] = digest
        if listed != {path: PINNED_HASHES[path] for path in DATA_HASH_PATHS}:
            raise ValueError("local SHA256SUMS does not match the pinned data hashes")

    return actual


def baseline_text(message: dict[str, Any]) -> str:
    """Reproduce the pinned baseline.py text_of() representation."""
    if not isinstance(message, dict) or not isinstance(message.get("role"), str):
        raise ValueError("message must be an object with a string role")
    parts: list[Any] = [message.get("reasoning_content"), message.get("content")]
    calls = message.get("tool_calls") or []
    if not isinstance(calls, list):
        raise ValueError("message tool_calls must be a list")
    for call in calls:
        if not isinstance(call, dict):
            raise ValueError("tool call must be an object")
        function = call.get("function") or {}
        if not isinstance(function, dict):
            raise ValueError("tool call function must be an object")
        parts.extend((function.get("name"), function.get("arguments")))
    return "\n".join(
        part if isinstance(part, str) else json.dumps(part, ensure_ascii=False)
        for part in parts if part
    )


def baseline_tokens(text: str) -> list[str]:
    """Use the upstream baseline tokenizer, including its CJK bigrams."""
    output: list[str] = []
    for token in _BASELINE_TOKEN.findall(text.lower()):
        if _CJK_RUN.fullmatch(token):
            output.extend(token[index:index + 2] for index in range(len(token) - 1))
            if len(token) == 1:
                output.append(token)
        else:
            output.append(token)
    return output


def prepare_query(question: str) -> dict[str, Any]:
    """Create the frozen compound-first query and retain every cap decision."""
    if not isinstance(question, str) or not question.strip():
        raise ValueError("question must be a nonblank string")

    ordered: list[dict[str, str]] = []
    seen: set[str] = set()
    discarded: list[dict[str, str]] = []

    def add(term: str, source: str) -> None:
        if not term.strip() or any(char in term for char in "\r\n\x00"):
            discarded.append({"term": term, "source": source, "reason": "invalid_term"})
            return
        if len(term.encode("utf-8")) > MAX_AWL_QUERY_TERM_BYTES:
            discarded.append({"term": term, "source": source, "reason": "term_too_long"})
            return
        folded = term.casefold()
        if folded in seen:
            return
        seen.add(folded)
        ordered.append({"term": term, "source": source})

    for match in _COMPOUND.finditer(question):
        add(match.group(0), "compound")
    for term in sorted(set(baseline_tokens(question))):
        add(term, "baseline")

    selected = ordered[:MAX_AWL_QUERY_TERMS]
    discarded.extend(
        {**candidate, "reason": "term_limit"}
        for candidate in ordered[MAX_AWL_QUERY_TERMS:]
    )
    return {
        "original_question": question,
        "compound_terms": [item["term"] for item in ordered if item["source"] == "compound"],
        "baseline_terms": [item["term"] for item in ordered if item["source"] == "baseline"],
        "candidate_terms": ordered,
        "query_terms": [item["term"] for item in selected],
        "discarded_terms": discarded,
    }


def stable_session_path(session_id: str) -> str:
    if not isinstance(session_id, str) or not session_id:
        raise ValueError("session_id must be a nonempty string")
    return f"sessions/{sha256_bytes(session_id.encode('utf-8'))}.md"


def safe_document_path(value: str) -> bool:
    """Accept only the adapter's hash-derived two-component Markdown paths."""
    if not isinstance(value, str):
        return False
    path = PurePosixPath(value)
    return bool(
        path.as_posix() == value and value.endswith(".md") and not value.startswith("-")
        and "\\" not in value and ":" not in value and not any(char.isspace() for char in value)
        and all(part not in ("", ".", "..", ".git", ".awl") for part in path.parts)
        and len(path.parts) == 2 and path.parts[0] == "sessions"
        and re.fullmatch(r"[0-9a-f]{64}\.md", path.parts[1]) is not None
    )


def _canonical_message_hash(message: dict[str, Any]) -> str:
    raw = json.dumps(message, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode("utf-8")
    return sha256_bytes(raw)


def render_session(
    session_id: str,
    parquet_row: int,
    messages: list[dict[str, Any]],
    trace: list[dict[str, Any]],
) -> tuple[bytes, list[dict[str, Any]]]:
    """Render exact baseline message text as fenced sections and source map."""
    if len(messages) != len(trace):
        raise ValueError(f"trace/message length mismatch for session {session_id!r}")
    path = stable_session_path(session_id)
    output = bytearray()
    line_number = 1
    source_map: list[dict[str, Any]] = []

    def append(value: bytes) -> None:
        nonlocal line_number
        output.extend(value)
        line_number += value.count(b"\n")

    for message_index, (message, trace_item) in enumerate(zip(messages, trace)):
        if not isinstance(trace_item, dict) or not isinstance(trace_item.get("role"), str):
            raise ValueError(f"trace item {message_index} in {session_id!r} lacks a string role")
        if not isinstance(trace_item.get("seq"), int) or isinstance(trace_item.get("seq"), bool):
            raise ValueError(f"trace item {message_index} in {session_id!r} lacks an integer seq")

        text = baseline_text(message)
        text_bytes = text.encode("utf-8")
        longest = max((len(match.group(0)) for match in _TILDES.finditer(text_bytes)), default=0)
        fence = b"~" * max(3, longest + 1)

        append(b"##\n")
        append(fence + b"\n")
        body_start = len(output)
        body_start_line = line_number
        append(text_bytes)
        body_end = len(output)
        body_end_line = body_start_line + max(
            0, text_bytes.count(b"\n") - int(bool(text_bytes) and text_bytes.endswith(b"\n"))
        )
        if not text_bytes.endswith(b"\n"):
            append(b"\n")
        append(fence + b"\n")

        source_map.append({
            "session_id": session_id,
            "parquet_row": parquet_row,
            "message_index": message_index,
            "message_role": message["role"],
            "trace_role": trace_item["role"],
            "trace_seq": trace_item["seq"],
            "trace_timestamp": trace_item.get("ts"),
            "document_path": path,
            "source_message_sha256": _canonical_message_hash(message),
            "derived_text_sha256": sha256_bytes(text_bytes),
            "generated_byte_range": [body_start, body_end],
            "generated_line_range": [body_start_line, body_end_line],
            "source_text_byte_range": [0, len(text_bytes)],
        })

    document = bytes(output)
    if len(document) >= MAX_MARKDOWN_DOCUMENT_BYTES:
        raise ValueError(
            f"generated document {path} reaches AWL's 4 MiB parser guard ({len(document)} bytes)"
        )
    return document, source_map


def validate_questions(questions: list[dict[str, Any]], message_counts: dict[str, int]) -> None:
    ids: set[str] = set()
    for question in questions:
        if not isinstance(question, dict):
            raise ValueError("question row must be an object")
        question_id = question.get("id")
        if not isinstance(question_id, str) or not question_id:
            raise ValueError("question id must be a nonempty string")
        if question_id in ids:
            raise ValueError(f"duplicate question id: {question_id}")
        ids.add(question_id)
        if not isinstance(question.get("question"), str) or not question["question"].strip():
            raise ValueError(f"question {question_id} has no question text")
        if not isinstance(question.get("kind"), str) or not question["kind"]:
            raise ValueError(f"question {question_id} has no kind")
        gold = question.get("gold")
        if not isinstance(gold, list) or not gold:
            raise ValueError(f"question {question_id} has no gold alternatives")
        seen_refs: set[tuple[str, int]] = set()
        for ref in gold:
            if not isinstance(ref, dict):
                raise ValueError(f"question {question_id} has malformed gold reference")
            session_id = ref.get("session_id")
            message_index = ref.get("message")
            if not isinstance(session_id, str) or not session_id:
                raise ValueError(f"question {question_id} has invalid gold session")
            if not isinstance(message_index, int) or isinstance(message_index, bool):
                raise ValueError(f"question {question_id} has invalid gold message index")
            if session_id not in message_counts:
                raise ValueError(f"question {question_id} gold session is not in the corpus: {session_id}")
            if not 0 <= message_index < message_counts[session_id]:
                raise ValueError(f"question {question_id} gold message is out of range: {session_id}/{message_index}")
            identity = (session_id, message_index)
            if identity in seen_refs:
                raise ValueError(f"question {question_id} has duplicate gold reference {identity}")
            seen_refs.add(identity)


def comparison_sample(questions: list[dict[str, Any]]) -> dict[str, list[str]]:
    """Choose fixed per-kind comparison and timing IDs without retrieval outcomes."""
    expected_kinds = ("decision", "investigation", "verdict")
    grouped: dict[str, list[str]] = {kind: [] for kind in expected_kinds}
    for question in questions:
        kind = question.get("kind")
        if kind not in grouped:
            raise ValueError(f"unexpected question kind: {kind!r}")
        grouped[kind].append(question["id"])

    comparison_ids: list[str] = []
    timing_ids: list[str] = []
    for kind in expected_kinds:
        ordered = sorted(
            grouped[kind],
            key=lambda question_id: hashlib.sha256(
                f"{PROTOCOL_ID}\0{question_id}".encode("utf-8")
            ).hexdigest(),
        )
        if len(ordered) < 10:
            raise ValueError(f"kind {kind!r} has fewer than ten questions")
        comparison_ids.extend(ordered[:10])
        timing_ids.extend(ordered[:2])
    return {"comparison_ids": comparison_ids, "timing_ids": timing_ids}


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


def _decode_json(value: Any, label: str) -> Any:
    if isinstance(value, str):
        try:
            return json.loads(value)
        except json.JSONDecodeError as error:
            raise ValueError(f"invalid nested JSON for {label}: {error}") from error
    return value


def _read_parquet(dataset_root: Path) -> tuple[list[dict[str, Any]], str]:
    try:
        import pyarrow
        import pyarrow.parquet as parquet
    except ImportError as error:
        raise RuntimeError("public preparation requires pinned PyArrow; see requirements-public.lock") from error

    table = parquet.read_table(
        dataset_root / "funes-memory" / "traces.parquet",
        columns=["session_id", "messages", "trace", "harness", "file_path", "sent_at",
                 "num_user_messages", "num_tool_calls"],
        use_threads=False,
    )
    sessions: list[dict[str, Any]] = []
    for parquet_row, row in enumerate(table.to_pylist()):
        session_id = row.get("session_id")
        if not isinstance(session_id, str) or not session_id:
            raise ValueError(f"Parquet row {parquet_row} has invalid session_id")
        messages_value = row.get("messages")
        messages = _decode_json(messages_value, f"{session_id}/messages")
        trace = _decode_json(row.get("trace"), f"{session_id}/trace")
        if not isinstance(messages, list) or not isinstance(trace, list):
            raise ValueError(f"Parquet row {parquet_row} messages and trace must be lists")
        messages = [_decode_json(item, f"{session_id}/message/{index}")
                    for index, item in enumerate(messages)]
        trace = [_decode_json(item, f"{session_id}/trace/{index}")
                 for index, item in enumerate(trace)]
        sessions.append({
            "session_id": session_id,
            "parquet_row": parquet_row,
            "messages": messages,
            "trace": trace,
            "harness": row.get("harness"),
            "file_path": row.get("file_path"),
            "sent_at": row.get("sent_at"),
            "num_user_messages": row.get("num_user_messages"),
            "num_tool_calls": row.get("num_tool_calls"),
        })
    return sessions, pyarrow.__version__


def _write_jsonl(path: Path, records: list[dict[str, Any]]) -> None:
    with path.open("w", encoding="utf-8", newline="\n") as output:
        for record in records:
            output.write(json.dumps(record, ensure_ascii=False, sort_keys=True, separators=(",", ":")))
            output.write("\n")


def _safe_output_path(dataset_root: Path, output_root: Path) -> Path:
    root = dataset_root.resolve(strict=True)
    if output_root.is_symlink():
        raise ValueError("output directory must not be a symlink")
    target = output_root.resolve()
    if target.exists():
        raise FileExistsError(f"output directory already exists: {target}")
    if target == root or root in target.parents or target in root.parents:
        raise ValueError("dataset and output directories must not contain one another")
    return target


def prepare_dataset(dataset_root: Path, output_root: Path) -> dict[str, Any]:
    """Verify and deterministically prepare Markdown, queries, gold and maps."""
    root = dataset_root.resolve(strict=True)
    target = _safe_output_path(root, output_root)
    input_hashes = verify_dataset(root)
    questions = _read_jsonl(root / "funes-memory" / "questions.jsonl")
    session_list = _read_jsonl(root / "funes-memory" / "sessions.jsonl")
    sessions, pyarrow_version = _read_parquet(root)

    session_ids = [session["session_id"] for session in sessions]
    if len(set(session_ids)) != len(session_ids):
        raise ValueError("duplicate session IDs in Parquet")
    listed_ids = [item.get("session_id") for item in session_list]
    if any(not isinstance(value, str) or not value for value in listed_ids):
        raise ValueError("session list contains invalid session_id")
    if len(set(listed_ids)) != len(listed_ids):
        raise ValueError("duplicate session IDs in session list")
    if set(listed_ids) != set(session_ids):
        raise ValueError("session list and Parquet session IDs differ")
    session_records = {item["session_id"]: item for item in session_list}
    for item in session_list:
        if (item.get("repo") != "huggingface/recall-eval"
                or item.get("path") != "funes-memory/traces.parquet"
                or item.get("revision") is not None):
            raise ValueError(f"unexpected session-list source for {item['session_id']!r}")

    message_counts = {session["session_id"]: len(session["messages"]) for session in sessions}
    validate_questions(questions, message_counts)
    sample = comparison_sample(questions)
    sessions_by_id = {session["session_id"]: session for session in sessions}
    message_roles: Counter[str] = Counter()
    trace_roles: Counter[str] = Counter()
    message_trace_role_pairs: Counter[str] = Counter()
    message_shapes: Counter[str] = Counter()
    tool_argument_types: Counter[str] = Counter()
    message_sizes: list[int] = []
    session_text_sizes: list[int] = []
    role_mismatches = 0
    timestamped_messages = 0
    for session in sessions:
        session_size = 0
        for message, trace_item in zip(session["messages"], session["trace"]):
            text = baseline_text(message)
            message_sizes.append(len(text.encode("utf-8")))
            session_size += len(text.encode("utf-8"))
            message_roles[message["role"]] += 1
            trace_roles[trace_item.get("role", "<missing>")] += 1
            message_trace_role_pairs[f"{message['role']}->{trace_item.get('role', '<missing>')}"] += 1
            message_shapes[",".join(sorted(message))] += 1
            role_mismatches += message["role"] != trace_item.get("role")
            timestamped_messages += trace_item.get("ts") is not None
            for call in message.get("tool_calls") or []:
                function = call.get("function") or {}
                arguments = function.get("arguments")
                if arguments is not None:
                    tool_argument_types[type(arguments).__name__] += 1
        session_text_sizes.append(session_size)
    gold_refs = [
        (ref["session_id"], ref["message"])
        for question in questions for ref in question["gold"]
    ]
    gold_session_count = {
        question["id"]: len({ref["session_id"] for ref in question["gold"]})
        for question in questions
    }
    quote_checks = 0
    quote_contained_checks = 0
    for question in questions:
        quote = question.get("quote")
        first_ref = question["gold"][0]
        if isinstance(quote, str):
            source_message = sessions_by_id[first_ref["session_id"]]["messages"][first_ref["message"]]
            source_text = baseline_text(source_message)
            quote_checks += source_text.startswith(quote)
            quote_contained_checks += quote in source_text
    questions_by_kind = Counter(question["kind"] for question in questions)
    documents: list[dict[str, Any]] = []
    rendered_documents: list[tuple[str, bytes]] = []
    source_map: list[dict[str, Any]] = []
    session_metadata: list[dict[str, Any]] = []
    corpus_bytes = 0

    for session_id in sorted(session_ids):
        session = sessions_by_id[session_id]
        document, entries = render_session(
            session_id, session["parquet_row"], session["messages"], session["trace"]
        )
        path = stable_session_path(session_id)
        if any(entry["document_path"] != path for entry in entries):
            raise AssertionError("source-map path mismatch")
        for entry in entries:
            if entry["message_index"] >= len(session["messages"]):
                raise AssertionError("source-map message index out of range")
        rendered_documents.append((path, document))
        documents.append({
            "session_id": session_id,
            "path": path,
            "sha256": sha256_bytes(document),
            "bytes": len(document),
            "messages": len(entries),
        })
        source_map.extend(entries)
        source_record = session_records[session_id]
        session_metadata.append({
            "session_id": session_id,
            "parquet_row": session["parquet_row"],
            "source_repo": source_record["repo"],
            "source_revision": source_record["revision"],
            "source_parquet_path": source_record["path"],
            "harness": session["harness"],
            "source_file_path": session["file_path"],
            "sent_at": session["sent_at"],
            "num_user_messages": session["num_user_messages"],
            "num_tool_calls": session["num_tool_calls"],
        })
        corpus_bytes += len(document)

    prepared_queries: list[dict[str, Any]] = []
    evidence_groups: list[dict[str, Any]] = []
    for question in sorted(questions, key=lambda row: row["id"]):
        query = prepare_query(question["question"])
        prepared_queries.append({
            "question_id": question["id"],
            "kind": question["kind"],
            **query,
        })
        evidence_groups.append({
            "question_id": question["id"],
            "kind": question["kind"],
            "alternatives": [
                {"session_id": ref["session_id"], "message": ref["message"]}
                for ref in question["gold"]
            ],
        })

    if (len(sessions) != EXPECTED_COUNTS["sessions"]
            or len(questions) != EXPECTED_COUNTS["questions"]
            or sum(message_counts.values()) != EXPECTED_COUNTS["messages"]):
        raise ValueError("pinned dataset counts differ from the verified release")

    target.mkdir(parents=True, exist_ok=False)
    for path, document in rendered_documents:
        destination = target / "corpus" / path
        destination.parent.mkdir(parents=True, exist_ok=True)
        destination.write_bytes(document)
    _write_jsonl(target / "source-map.jsonl", source_map)
    _write_jsonl(target / "session-metadata.jsonl", session_metadata)
    _write_jsonl(target / "prepared-queries.jsonl", prepared_queries)
    _write_jsonl(target / "evidence-groups.jsonl", evidence_groups)

    term_counts = [
        (len(row["baseline_terms"]), len(row["query_terms"]), len(row["discarded_terms"]))
        for row in prepared_queries
    ]
    manifest = {
        "protocol_id": PROTOCOL_ID,
        "dataset": "huggingface/recall-eval:funes-memory",
        "dataset_revision": DATASET_REVISION,
        "dataset_file_sha256": input_hashes,
        "license": "Apache-2.0 as declared by the pinned release README",
        "pyarrow_version": pyarrow_version,
        "counts": {
            "sessions": len(sessions),
            "messages": sum(message_counts.values()),
            "questions": len(questions),
            "questions_without_gold": sum(not row["gold"] for row in questions),
        },
        "dataset_profile": {
            "questions_by_kind": dict(sorted(questions_by_kind.items())),
            "gold_references": len(gold_refs),
            "unique_gold_messages": len(set(gold_refs)),
            "questions_with_multiple_alternatives": sum(len(row["gold"]) > 1 for row in questions),
            "questions_with_cross_session_alternatives": sum(count > 1 for count in gold_session_count.values()),
            "max_alternatives_per_question": max(len(row["gold"]) for row in questions),
            "first_gold_quote_exact_prefix_count": quote_checks,
            "first_gold_quote_contained_count": quote_contained_checks,
            "first_gold_quote_count": sum(isinstance(row.get("quote"), str) for row in questions),
            "message_roles": dict(sorted(message_roles.items())),
            "trace_roles": dict(sorted(trace_roles.items())),
            "message_trace_role_mismatches": role_mismatches,
            "message_trace_role_pairs": dict(sorted(message_trace_role_pairs.items())),
            "messages_with_trace_timestamps": timestamped_messages,
            "message_key_shapes": dict(sorted(message_shapes.items())),
            "tool_argument_types": dict(sorted(tool_argument_types.items())),
            "min_messages_per_session": min(message_counts.values()),
            "max_messages_per_session": max(message_counts.values()),
            "min_session_text_bytes": min(session_text_sizes),
            "mean_session_text_bytes": sum(session_text_sizes) / len(session_text_sizes),
            "max_session_text_bytes": max(session_text_sizes),
            "max_message_text_bytes": max(message_sizes),
        },
        "query_profile": {
            "questions_over_awl_term_limit": sum(count > MAX_AWL_QUERY_TERMS for count, _, _ in term_counts),
            "max_upstream_unique_terms": max(count for count, _, _ in term_counts),
            "max_selected_terms": max(count for _, count, _ in term_counts),
            "questions_without_usable_terms": sum(count == 0 for _, count, _ in term_counts),
            "discarded_candidate_terms": sum(discarded for _, _, discarded in term_counts),
        },
        "message_count_by_session": message_counts,
        "representation": {
            "version": 1,
            "document_count": len(documents),
            "message_section_count": sum(document["messages"] for document in documents),
            "source_bytes": sum(entry["source_text_byte_range"][1] for entry in source_map),
            "generated_document_bytes": corpus_bytes,
            "max_document_bytes": max(document["bytes"] for document in documents),
            "documents": documents,
        },
        "selection": sample,
        "files": {
            "source-map.jsonl": sha256_file(target / "source-map.jsonl"),
            "session-metadata.jsonl": sha256_file(target / "session-metadata.jsonl"),
            "prepared-queries.jsonl": sha256_file(target / "prepared-queries.jsonl"),
            "evidence-groups.jsonl": sha256_file(target / "evidence-groups.jsonl"),
        },
    }
    manifest_path = target / "manifest.json"
    manifest_path.write_text(json.dumps(manifest, ensure_ascii=False, sort_keys=True, indent=2) + "\n", encoding="utf-8")
    return manifest


def _line_start(document: bytes, line: int) -> int:
    if not isinstance(line, int) or isinstance(line, bool) or line < 1:
        raise ValueError("invalid one-based source line")
    offset = 0
    for _ in range(line - 1):
        newline = document.find(b"\n", offset)
        if newline < 0:
            raise ValueError("source line out of range")
        offset = newline + 1
    return offset


def _has_non_whitespace(data: bytes) -> bool:
    return any(not char.isspace() for char in data.decode("utf-8"))


def map_match_to_messages(
    document_path: str,
    hit: dict[str, Any],
    document: bytes,
    source_map: list[dict[str, Any]],
) -> tuple[tuple[int, int], list[tuple[str, int]]]:
    """Verify a returned excerpt and map only overlapping original message bytes."""
    section_value = hit.get("section")
    if section_value is not None and not isinstance(section_value, dict):
        raise ValueError("invalid excerpt section metadata")
    section = section_value or {}
    line = section.get("excerpt_start_line", hit.get("line"))
    end_line = section.get("excerpt_end_line", line)
    anchor_line = hit.get("line")
    column = hit.get("excerpt_start_byte")
    excerpt = hit.get("excerpt")
    if (not isinstance(line, int) or isinstance(line, bool) or line < 1
            or not isinstance(end_line, int) or isinstance(end_line, bool) or end_line < line
            or not isinstance(anchor_line, int) or isinstance(anchor_line, bool) or anchor_line < 1
            or not line <= anchor_line <= end_line):
        raise ValueError("invalid excerpt line range")
    if not isinstance(column, int) or isinstance(column, bool) or column < 1:
        raise ValueError("invalid excerpt byte coordinate")
    if not isinstance(excerpt, str) or not excerpt:
        raise ValueError("empty or invalid direct excerpt")
    line_start = _line_start(document, line)
    newline = document.find(b"\n", line_start)
    line_end = len(document) if newline < 0 else newline
    content_end = line_end - 1 if line_end > line_start and document[line_end - 1] == 13 else line_end
    line_content_bytes = content_end - line_start
    column_offset = column - 1
    if (column_offset > line_content_bytes
            or line_content_bytes > 0 and column_offset == line_content_bytes):
        raise ValueError("excerpt byte coordinate is beyond its physical line")
    start = line_start + column_offset
    end = start + len(excerpt.encode("utf-8"))
    if end > len(document) or document[start:end] != excerpt.encode("utf-8"):
        raise ValueError(f"non-verbatim excerpt at {document_path}:{line}:{column}")
    excerpt_bytes = document[start:end]
    actual_end_line = line + excerpt_bytes.count(b"\n") - int(excerpt_bytes.endswith(b"\n"))
    if actual_end_line != end_line:
        raise ValueError("excerpt bytes do not match the declared final line")

    identities: list[tuple[str, int]] = []
    for entry in source_map:
        if entry["document_path"] != document_path:
            continue
        body_start, body_end = entry["generated_byte_range"]
        overlap_start, overlap_end = max(start, body_start), min(end, body_end)
        if overlap_start >= overlap_end:
            continue
        body = document[body_start:body_end]
        local_start, local_end = overlap_start - body_start, overlap_end - body_start
        # Decode complete code points and count only original non-whitespace bytes.
        offset = 0
        visible = False
        for char in body.decode("utf-8"):
            char_end = offset + len(char.encode("utf-8"))
            if (not char.isspace() and offset < local_end and char_end > local_start):
                visible = True
                break
            offset = char_end
        if visible:
            identities.append((entry["session_id"], entry["message_index"]))
    return (start, end), identities
