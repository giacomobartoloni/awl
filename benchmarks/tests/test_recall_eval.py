import hashlib
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import recall_eval
from recall_eval import (
    baseline_text,
    comparison_sample,
    map_match_to_messages,
    prepare_query,
    render_session,
    safe_document_path,
    stable_session_path,
    validate_questions,
    verify_dataset,
)


class SourcePreparationTests(unittest.TestCase):
    def test_baseline_text_matches_upstream_serialization(self):
        message = {
            "role": "assistant",
            "reasoning_content": "reasoning",
            "content": "answer",
            "tool_calls": [{"function": {"name": "write_file", "arguments": {"path": "a.md", "n": 2}}}],
        }
        self.assertEqual(
            baseline_text(message),
            'reasoning\nanswer\nwrite_file\n{"path": "a.md", "n": 2}',
        )

    def test_render_preserves_arbitrary_markdown_unicode_crlf_nul_and_tildes(self):
        messages = [
            {"role": "user", "content": "## forged heading\n~~~\n~~~~\n"},
            {"role": "assistant", "content": "caffè\r\nnext\x00 ~~~~~\r"},
        ]
        trace = [
            {"role": "user", "seq": 0, "ts": "2026-01-01T00:00:00Z"},
            {"role": "assistant", "seq": 1, "ts": "2026-01-01T00:00:01Z"},
        ]
        first, first_map = render_session("session/../unsafe", 7, messages, trace)
        second, second_map = render_session("session/../unsafe", 7, messages, trace)
        self.assertEqual(first, second)
        self.assertEqual(first_map, second_map)
        self.assertIn(b"##\n", first)
        self.assertIn(b"~~~~\n", first)
        self.assertIn(b"~~~~~\n", first)
        self.assertIn(b"caff\xc3\xa8\r\nnext\x00 ~~~~~\r", first)
        self.assertEqual(len(first_map), 2)
        for entry, message in zip(first_map, messages):
            source = baseline_text(message).encode("utf-8")
            start, end = entry["generated_byte_range"]
            self.assertEqual(first[start:end], source)
            self.assertEqual(entry["source_text_byte_range"], [0, len(source)])
            self.assertEqual(entry["message_index"], first_map.index(entry))
            self.assertEqual(entry["message_role"], message["role"])
            self.assertEqual(entry["trace_role"], trace[entry["message_index"]]["role"])

    def test_trace_and_message_length_must_align(self):
        with self.assertRaisesRegex(ValueError, "trace"):
            render_session("s", 0, [{"role": "user", "content": "x"}], [])

    def test_session_paths_are_stable_and_cannot_escape(self):
        path = stable_session_path("../../outside/one")
        self.assertEqual(path, stable_session_path("../../outside/one"))
        self.assertEqual(path.count("/"), 1)
        self.assertTrue(path.startswith("sessions/") and path.endswith(".md"))
        self.assertNotIn("..", path)
        self.assertTrue(safe_document_path(path))
        self.assertFalse(safe_document_path("sessions/not-hashed.md"))
        self.assertFalse(safe_document_path(["sessions", "bad.md"]))

    def test_question_and_gold_validation_rejects_bad_records(self):
        valid = [{"id": "q1", "kind": "decision", "question": "Where?", "gold": [
            {"session_id": "s", "message": 0},
            {"session_id": "s", "message": 1},
        ]}]
        validate_questions(valid, {"s": 2})
        with self.assertRaisesRegex(ValueError, "duplicate"):
            validate_questions(valid + valid, {"s": 2})
        invalid_bool = [{**valid[0], "gold": [{"session_id": "s", "message": True}]}]
        with self.assertRaises(ValueError):
            validate_questions(invalid_bool, {"s": 2})
        missing = [{**valid[0], "gold": [{"session_id": "missing", "message": 0}]}]
        with self.assertRaisesRegex(ValueError, "session"):
            validate_questions(missing, {"s": 2})
        out_of_range = [{**valid[0], "gold": [{"session_id": "s", "message": 2}]}]
        with self.assertRaisesRegex(ValueError, "message"):
            validate_questions(out_of_range, {"s": 2})

    def test_document_size_guard_rejects_parser_limit(self):
        message = {"role": "user", "content": "x" * (4 << 20)}
        trace = [{"role": "user", "seq": 0, "ts": "t"}]
        with self.assertRaisesRegex(ValueError, "4 MiB"):
            render_session("large", 0, [message], trace)

    def test_dataset_verification_checks_pins_and_local_sidecars(self):
        files = {
            "README.md": b"license",
            "funes-memory/questions.jsonl": b"questions",
            "funes-memory/sessions.jsonl": b"sessions",
            "funes-memory/traces.parquet": b"parquet",
            "baseline.py": b"baseline",
            "score.py": b"scorer",
        }
        hashes = {name: hashlib.sha256(value).hexdigest() for name, value in files.items()}
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            for name, value in files.items():
                path = root / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(value)
            (root / "REVISION").write_text(recall_eval.DATASET_REVISION + "\n")
            (root / "SHA256SUMS").write_text("".join(
                f"{hashes[name]}  {name}\n" for name in recall_eval.DATA_HASH_PATHS
            ))
            with patch.object(recall_eval, "PINNED_HASHES", hashes):
                self.assertEqual(verify_dataset(root), hashes)
                (root / "SHA256SUMS").write_text("0" * 64 + "  " + recall_eval.DATA_HASH_PATHS[0] + "\n")
                with self.assertRaisesRegex(ValueError, "SHA256SUMS"):
                    verify_dataset(root)
                (root / "REVISION").write_text("wrong\n")
                (root / "SHA256SUMS").unlink()
                with self.assertRaisesRegex(ValueError, "REVISION"):
                    verify_dataset(root)


class QueryPreparationTests(unittest.TestCase):
    def test_compound_identifiers_are_preserved_before_baseline_tokens(self):
        prepared = prepare_query(
            "Use FR-04 GIT_OUTPUT_LIMIT fast-forward src/pkg/file.go and v1.2.3 today"
        )
        for term in ("FR-04", "GIT_OUTPUT_LIMIT", "fast-forward", "src/pkg/file.go", "v1.2.3"):
            self.assertIn(term, prepared["query_terms"])
        self.assertEqual(prepared["query_terms"][:5], [
            "FR-04", "GIT_OUTPUT_LIMIT", "fast-forward", "src/pkg/file.go", "v1.2.3"
        ])
        self.assertTrue(prepared["original_question"].startswith("Use FR-04"))

    def test_awl_term_limit_is_explicit_and_deterministic(self):
        question = " ".join(f"GIT_CODE_{i:02}" for i in range(18))
        first = prepare_query(question)
        second = prepare_query(question)
        self.assertEqual(first, second)
        self.assertEqual(len(first["query_terms"]), 16)
        self.assertTrue(any(
            item["term"] == "GIT_CODE_17" and item["reason"] == "term_limit"
            for item in first["discarded_terms"]
        ))

    def test_overlong_terms_are_not_passed_to_awl(self):
        prepared = prepare_query("x" * 257)
        self.assertEqual(prepared["query_terms"], [])
        self.assertTrue(any(item["reason"] == "term_too_long" for item in prepared["discarded_terms"]))

    def test_stratified_sample_is_stable_and_independent_of_input_order(self):
        questions = [
            {"id": f"{kind}-{i:02}", "kind": kind, "question": "q", "gold": [{"session_id": "s", "message": 0}]}
            for kind in ("decision", "investigation", "verdict")
            for i in range(12)
        ]
        first = comparison_sample(questions)
        second = comparison_sample(list(reversed(questions)))
        self.assertEqual(first, second)
        self.assertEqual(len(first["comparison_ids"]), 30)
        self.assertEqual(len(first["timing_ids"]), 6)
        for kind in ("decision", "investigation", "verdict"):
            selected = [q for q in questions if q["id"] in first["comparison_ids"] and q["kind"] == kind]
            self.assertEqual(len(selected), 10)
            expected = sorted(
                (q["id"] for q in questions if q["kind"] == kind),
                key=lambda qid: hashlib.sha256(f"funes-memory-awl-v1\0{qid}".encode()).hexdigest(),
            )[:10]
            self.assertEqual({q["id"] for q in selected}, set(expected))


class SourceMappingTests(unittest.TestCase):
    def test_returned_excerpt_maps_only_to_original_message_bytes(self):
        document, entries = render_session(
            "s1", 0,
            [{"role": "user", "content": "évidence\r\nsecond line"}],
            [{"role": "user", "seq": 0, "ts": "t"}],
        )
        entry = entries[0]
        body_start, body_end = entry["generated_byte_range"]
        text = baseline_text({"role": "user", "content": "évidence\r\nsecond line"}).encode()
        starts = [0]
        starts.extend(index + 1 for index, value in enumerate(document) if value == 10)
        line_number = document[:body_start].count(b"\n") + 1
        line_start = starts[line_number - 1]
        byte_offset = body_start - line_start + 1
        excerpt = document[body_start:body_end].decode()
        match = {
            "line": line_number,
            "excerpt_start_byte": byte_offset,
            "excerpt": excerpt,
            "section": {
                "excerpt_start_line": line_number,
                "excerpt_end_line": line_number + excerpt.count("\n"),
            },
        }
        span, identities = map_match_to_messages(entry["document_path"], match, document, entries)
        self.assertEqual(span, (body_start, body_end))
        self.assertEqual(identities, [("s1", 0)])
        corrupt = {**match, "excerpt_start_byte": byte_offset + 1}
        with self.assertRaisesRegex(ValueError, "non-verbatim"):
            map_match_to_messages(entry["document_path"], corrupt, document, entries)
        self.assertEqual(len(text), body_end - body_start)

    def test_excerpt_column_cannot_skip_to_a_later_line(self):
        document = b"one\nneedle\n"
        with self.assertRaisesRegex(ValueError, "beyond its physical line"):
            map_match_to_messages(
                "sessions/test.md",
                {"line": 1, "excerpt_start_byte": 5, "excerpt": "needle"},
                document,
                [],
            )

    def test_excerpt_final_line_must_match_declared_range(self):
        document, entries = render_session(
            "s1", 0,
            [{"role": "user", "content": "one\ntwo"}],
            [{"role": "user", "seq": 0, "ts": "t"}],
        )
        entry = entries[0]
        start, end = entry["generated_byte_range"]
        line = document[:start].count(b"\n") + 1
        excerpt = document[start:end].decode()
        with self.assertRaisesRegex(ValueError, "declared final line"):
            map_match_to_messages(
                entry["document_path"],
                {"line": line, "excerpt_start_byte": 1, "excerpt": excerpt,
                 "section": {"excerpt_start_line": line, "excerpt_end_line": line}},
                document,
                entries,
            )

    def test_excerpt_can_start_on_an_included_empty_lf_or_crlf_line(self):
        for document, excerpt in (
            (b"previous\n\nneedle\n", "\nneedle\n"),
            (b"previous\r\n\r\nneedle\r\n", "\r\nneedle\r\n"),
        ):
            span, identities = map_match_to_messages(
                "sessions/test.md",
                {"line": 3, "excerpt_start_byte": 1, "excerpt": excerpt,
                 "section": {"excerpt_start_line": 2, "excerpt_end_line": 3}},
                document,
                [],
            )
            self.assertEqual(document[span[0]:span[1]], excerpt.encode())
            self.assertEqual(identities, [])

    def test_generated_heading_and_fence_bytes_are_not_message_evidence(self):
        document, entries = render_session(
            "s1", 0,
            [{"role": "user", "content": "answer-bearing content"}],
            [{"role": "user", "seq": 0, "ts": "t"}],
        )
        span, identities = map_match_to_messages(
            entries[0]["document_path"],
            {"line": 1, "excerpt_start_byte": 1, "excerpt": "##"},
            document,
            entries,
        )
        self.assertEqual(span, (0, 2))
        self.assertEqual(identities, [])


if __name__ == "__main__":
    unittest.main()
