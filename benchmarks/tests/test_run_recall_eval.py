import json
import hashlib
from pathlib import Path
import sys
import unittest
import os
import tempfile
from unittest.mock import patch

from recall_eval import (
    DATASET_REVISION,
    PROTOCOL_ID,
    _safe_output_path,
    map_match_to_messages,
    render_session,
    sha256_file,
    stable_session_path,
)
from run_recall_eval import (
    ARMS,
    APPLY_MAX_REQUEST_BYTES,
    _json_response,
    _official_stats,
    _arm_summary,
    _context_observation,
    _map_response,
    _source_repo_clean,
    _verify_official_visibility,
    _build_summary,
    _observation_plan,
    invoke,
    load_prepared,
    load_official_scorer,
    measure_source_evidence,
    plan_apply_batches,
    reconstruct_context,
    run_evaluation,
    session_level_qrels,
)


class FakeOfficialScorer:
    @staticmethod
    def rank(hits, gold):
        expected = {(row["session_id"], row["message"]) for row in gold}
        for rank, group in enumerate(hits[:8]):
            if any((row["session_id"], row["message"]) in expected for row in group):
                return rank
        return None


class ImportPlanningTests(unittest.TestCase):
    def test_apply_batches_obey_operation_limit_and_preserve_document_bytes(self):
        documents = {
            stable_session_path(f"session-{index}"): f"message {index}\n".encode()
            for index in range(101)
        }
        batches = plan_apply_batches(documents)
        self.assertEqual([len(batch["operations"]) for batch in batches], [100, 1])
        self.assertTrue(all(len(batch["payload"]) <= APPLY_MAX_REQUEST_BYTES for batch in batches))
        recovered = {}
        for batch in batches:
            request = json.loads(batch["payload"])
            self.assertEqual(request["request_id"], batch["request_id"])
            for operation in request["operations"]:
                recovered[operation["path"]] = operation["content"].encode()
        self.assertEqual(recovered, documents)

    def test_apply_batches_split_by_serialized_request_bytes(self):
        documents = {
            stable_session_path(f"large-{index}"): b"x" * (2 << 20)
            for index in range(4)
        }
        batches = plan_apply_batches(documents)
        self.assertEqual(len(batches), 2)
        self.assertTrue(all(len(batch["payload"]) <= APPLY_MAX_REQUEST_BYTES for batch in batches))


class ContextTests(unittest.TestCase):
    def setUp(self):
        path = stable_session_path("context")
        self.hit = {
            "path": path,
            "line": 3,
            "excerpt_start_byte": 1,
            "excerpt": "evidence",
            "excerpt_truncated": False,
            "fts_anchor": "body",
            "section": {
                "start_line": 1,
                "end_line": 4,
                "excerpt_start_line": 3,
                "excerpt_end_line": 3,
                "headings": [{"line": 1, "level": 2, "title": "", "truncated": False}],
            },
        }

    def test_context_blocks_are_rebuilt_in_order_and_deduplicated(self):
        result = reconstruct_context({"matches": [self.hit, self.hit]}, 2048)
        expected = (
            f'--- fts5-body path="{self.hit["path"]}" lines=3-3 start_byte=1 anchor=3 '
            'excerpt_truncated=false\n'
            'heading line=1 level=2 truncated=false ""\n'
            'evidence\n\n'
        ).encode()
        self.assertEqual(result["context_bytes"], expected)
        self.assertEqual(result["included_hit_indexes"], [0])
        self.assertEqual(result["included_items"], 1)
        self.assertEqual(result["duplicate_items"], 1)
        self.assertEqual(result["omitted_items"], 0)

    def test_context_budget_omits_whole_block_without_clipping(self):
        hit = {**self.hit, "excerpt": "x" * 200}
        result = reconstruct_context({"matches": [hit]}, 256)
        self.assertEqual(result["context_bytes"], b"")
        self.assertEqual(result["included_items"], 0)
        self.assertEqual(result["omitted_items"], 1)

    def test_context_budget_rejects_out_of_range(self):
        with self.assertRaises(ValueError):
            reconstruct_context({"matches": []}, 65537)

    def test_context_reconstruction_rejects_malformed_candidate_shapes(self):
        with self.assertRaisesRegex(RuntimeError, "context path"):
            reconstruct_context({"matches": [{"path": []}]}, 2048)


class EvidenceTests(unittest.TestCase):
    def map_hit(self, content):
        document, entries = render_session(
            "evidence", 0,
            [{"role": "assistant", "content": content}],
            [{"role": "assistant", "seq": 0, "ts": "t"}],
        )
        entry = entries[0]
        start, end = entry["generated_byte_range"]
        line = document[:start].count(b"\n") + 1
        line_start = document.rfind(b"\n", 0, start) + 1
        hit = {
            "path": entry["document_path"],
            "line": line,
            "excerpt_start_byte": start - line_start + 1,
            "excerpt": document[start:end].decode(),
            "excerpt_truncated": False,
            "fts_anchor": "body",
            "section": {"excerpt_start_line": line, "excerpt_end_line": line, "headings": []},
        }
        span, identities = map_match_to_messages(entry["document_path"], hit, document, entries)
        return document, entry, hit, span, identities

    def test_nonwhite_bytes_and_gold_alternative_coverage(self):
        document, entry, hit, span, identities = self.map_hit("aé B")
        identity = (entry["session_id"], entry["message_index"])
        result = measure_source_evidence(
            [hit], [{"session_id": identity[0], "message": identity[1]}],
            {entry["document_path"]: document}, {entry["document_path"]: [entry]},
            {identity: entry}, [span], [identities],
        )
        self.assertEqual(result["excerpt_bytes"], 5)
        self.assertEqual(result["unique_original_source_bytes"], 5)
        self.assertEqual(result["unique_non_whitespace_source_bytes"], 4)
        self.assertAlmostEqual(result["evidence_density"], 0.8)
        self.assertEqual(result["best_alternative_nonwhite_byte_coverage"], 1)
        self.assertTrue(result["full_gold_message_delivered"])
        self.assertTrue(result["gold_or_group_visible"])

    def test_whitespace_only_gold_has_undefined_ratio(self):
        document, entry, hit, span, identities = self.map_hit(" \t")
        identity = (entry["session_id"], entry["message_index"])
        result = measure_source_evidence(
            [hit], [{"session_id": identity[0], "message": identity[1]}],
            {entry["document_path"]: document}, {entry["document_path"]: [entry]},
            {identity: entry}, [span], [identities],
        )
        self.assertIsNone(result["best_alternative_nonwhite_byte_coverage"])
        self.assertFalse(result["gold_or_group_visible"])
        self.assertTrue(result["full_gold_message_delivered"])


class ScoringAndFailureTests(unittest.TestCase):
    def test_session_qrels_exclude_cross_session_or_alternatives(self):
        evidence = {
            "single-session-or": {"alternatives": [
                {"session_id": "s1", "message": 2},
                {"session_id": "s1", "message": 4},
            ]},
            "cross-session-or": {"alternatives": [
                {"session_id": "s1", "message": 1},
                {"session_id": "s2", "message": 3},
            ]},
        }
        self.assertEqual(session_level_qrels(evidence), {"single-session-or": {"s1": 1}})


class SummaryTests(unittest.TestCase):
    def test_preparation_rejects_broken_output_symlink(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            dataset = root / "dataset"
            dataset.mkdir()
            output = root / "output"
            output.symlink_to(root / "missing", target_is_directory=True)

            with self.assertRaisesRegex(ValueError, "must not be a symlink"):
                _safe_output_path(dataset, output)

    def test_runner_rejects_output_symlink_before_other_inputs(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / "output"
            output.symlink_to(root / "missing", target_is_directory=True)

            with self.assertRaisesRegex(ValueError, "must not be a symlink"):
                run_evaluation(Path("unused"), Path("unused"), Path("unused"), output)

    def test_observation_plan_is_deterministic(self):
        args = (["q1", "q2"], ["q1"], {"q1"})
        plan = _observation_plan(*args)
        self.assertEqual(plan, _observation_plan(*args))
        self.assertEqual(len(plan), 18)
        self.assertEqual(sum(row.role == "quality" for row in plan), 6)
        self.assertEqual(sum(row.role == "timing_repeat" for row in plan), 10)
        self.assertEqual(sum(row.role == "context" for row in plan), 2)

    def test_summary_includes_context_evidence_aggregation(self):
        evidence = {"q1": {"alternatives": [{"session_id": "s1", "message": 0}]}}
        source_evidence = {
            "best_alternative_nonwhite_byte_coverage": 0.75,
            "full_gold_message_delivered": False,
            "evidence_density": 0.5,
            "excerpt_bytes": 100,
            "unique_original_source_bytes": 80,
            "gold_or_group_visible": True,
        }
        rows = []
        for arm in ("literal", "sections", "ranked", "full-text", "fts5"):
            rows.append({
                "query_id": "q1", "kind": "decision", "arm": arm,
                "observation_role": "quality", "status": "ok", "timing_query": True,
                "elapsed_ms": 10.0, "session_ids": ["s1"],
                "hit_groups": [[{"session_id": "s1", "message": 0}]],
                "source_evidence": source_evidence,
            })
        for budget in (2048, 8192):
            rows.append({
                "query_id": "q1", "kind": "decision", "arm": "fts5-context",
                "observation_role": "context", "context_budget_bytes": budget,
                "status": "ok", "elapsed_ms": 12.0, "context_bytes": 180,
                "session_ids": ["s1"],
                "hit_groups": [[{"session_id": "s1", "message": 0}]],
                "source_evidence": source_evidence,
            })

        summary = _build_summary(
            rows, ["q1"], ["q1"], evidence, FakeOfficialScorer(),
        )

        self.assertEqual(summary["run_status"], "completed")
        context = summary["context"]["2048"]
        self.assertEqual(context["attempted_queries"], 1)
        self.assertEqual(context["successful_queries"], 1)
        self.assertAlmostEqual(context["evidence"]["mean_best_alternative_nonwhite_byte_coverage"], 0.75)
        self.assertEqual(context["evidence"]["coverage_denominator"], 1)
        self.assertEqual(context["median_actual_context_bytes"], 180)

    def test_official_or_metrics_exclude_failed_observations(self):
        evidence = {
            "q1": {"alternatives": [{"session_id": "s", "message": 1}]},
            "q2": {"alternatives": [{"session_id": "s", "message": 2}]},
        }
        rows = [
            {"query_id": "q1", "kind": "decision", "observation_role": "quality", "status": "ok",
             "hit_groups": [[], [{"session_id": "s", "message": 1}]]},
            {"query_id": "q2", "kind": "verdict", "observation_role": "quality", "status": "failed"},
        ]
        result = _official_stats(rows, ["q1", "q2"], evidence, FakeOfficialScorer)
        self.assertEqual(result["attempted_queries"], 2)
        self.assertEqual(result["successful_queries"], 1)
        self.assertEqual(result["failed_query_ids"], ["q2"])
        self.assertEqual(result["overall"]["hit@1"], 0)
        self.assertEqual(result["overall"]["hit@5"], 1)
        self.assertEqual(result["overall"]["mrr"], 0.5)

    def test_oracle_visibility_must_match_source_mapped_visibility(self):
        evidence = {"q": {"alternatives": [{"session_id": "s", "message": 2}]}}
        consistent = [{"status": "ok", "query_id": "q", "arm": "fts5",
                       "hit_groups": [[{"session_id": "s", "message": 2}]],
                       "source_evidence": {"gold_or_group_visible": True}}]
        _verify_official_visibility(consistent, evidence, FakeOfficialScorer)
        inconsistent = [{**consistent[0], "source_evidence": {"gold_or_group_visible": False}}]
        with self.assertRaisesRegex(RuntimeError, "disagrees with official scorer"):
            _verify_official_visibility(inconsistent, evidence, FakeOfficialScorer)

    def test_timing_summary_excludes_failed_observations(self):
        evidence = {"q": {"alternatives": [{"session_id": "s", "message": 2}]}}
        rows = [
            {"query_id": "q", "kind": "decision", "arm": "fts5", "status": "ok",
             "observation_role": "quality", "timing_query": True, "elapsed_ms": 4,
             "hit_groups": [[{"session_id": "s", "message": 2}]], "session_ids": ["s"],
             "source_evidence": {"gold_or_group_visible": True, "full_gold_message_delivered": True,
                                 "evidence_density": 0.5, "best_alternative_nonwhite_byte_coverage": 1,
                                 "excerpt_bytes": 20, "unique_original_source_bytes": 15}},
            {"query_id": "q", "kind": "decision", "arm": "fts5", "status": "failed",
             "observation_role": "timing_repeat", "timing_query": True, "elapsed_ms": 1000,
             "failure_class": "timeout"},
        ]
        result = _arm_summary(rows, "fts5", ["q"], evidence, FakeOfficialScorer, {"q": {"s": 1}})
        self.assertEqual(result["timing_repeat_observations"], 1)
        self.assertEqual(result["timing_median_ms"], 4)

    def test_disposable_repository_only_allows_awl_project_binding(self):
        self.assertTrue(_source_repo_clean(b""))
        self.assertTrue(_source_repo_clean(b"?? .awl/project.yaml\n"))
        self.assertFalse(_source_repo_clean(b"?? .awl/project.yaml\n?? notes.md\n"))

    def test_official_scorer_executes_from_verified_buffer_without_bytecode(self):
        source = b"K = 8\ndef rank(hits, gold):\n    return None\n"
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "score.py").write_bytes(source)
            digest = hashlib.sha256(source).hexdigest()
            with patch("run_recall_eval.verify_dataset", return_value={"score.py": digest}):
                scorer = load_official_scorer(root)
            self.assertEqual(scorer.K, 8)
            self.assertFalse((root / "__pycache__").exists())

    def test_prepared_input_symlinks_are_rejected(self):
        names = ["source-map.jsonl", "session-metadata.jsonl", "prepared-queries.jsonl", "evidence-groups.jsonl"]
        with tempfile.TemporaryDirectory() as temporary:
            parent = Path(temporary)
            root = parent / "prepared"
            root.mkdir()
            outside = parent / "outside.jsonl"
            outside.write_text('{"private":"not benchmark input"}\n')
            for name in names[1:]:
                (root / name).write_text("")
            (root / names[0]).symlink_to(outside)
            (root / "manifest.json").write_text(json.dumps({
                "protocol_id": PROTOCOL_ID,
                "dataset_revision": DATASET_REVISION,
                "files": {name: "0" * 64 for name in names},
            }))
            with self.assertRaisesRegex(ValueError, "hash mismatch"):
                load_prepared(root)

    def test_mapped_or_visibility_uses_identity_values_not_mapping_keys(self):
        path = stable_session_path("mapped")
        document, entries = render_session(
            "mapped", 0, [{"role": "assistant", "content": "gold evidence"}],
            [{"role": "assistant", "seq": 0, "ts": "t"}],
        )
        entry = entries[0]
        start, end = entry["generated_byte_range"]
        line = document[:start].count(b"\n") + 1
        line_start = document.rfind(b"\n", 0, start) + 1
        hit = {"path": path, "line": line, "excerpt_start_byte": start - line_start + 1,
               "excerpt": document[start:end].decode(), "excerpt_truncated": False,
               "section": {"excerpt_start_line": line, "excerpt_end_line": line, "headings": []}}
        prepared = {"documents": {path: document}, "maps_by_path": {path: entries},
                    "maps_by_identity": {("mapped", 0): entry}}
        result = _map_response({"matches": [hit]}, prepared,
                               [{"session_id": "mapped", "message": 0}])
        self.assertEqual(result["hit_groups"], [[{"session_id": "mapped", "message": 0}]])
        self.assertEqual(result["session_ids"], ["mapped"])
        self.assertTrue(result["source_evidence"]["gold_or_group_visible"])

    def test_context_density_uses_actual_context_bytes_including_header(self):
        path = stable_session_path("context-evidence")
        document, entries = render_session(
            "context-evidence", 0, [{"role": "assistant", "content": "gold evidence"}],
            [{"role": "assistant", "seq": 0, "ts": "t"}],
        )
        entry = entries[0]
        start, end = entry["generated_byte_range"]
        line = document[:start].count(b"\n") + 1
        line_start = document.rfind(b"\n", 0, start) + 1
        hit = {"path": path, "line": line, "excerpt_start_byte": start - line_start + 1,
               "excerpt": document[start:end].decode(), "excerpt_truncated": False,
               "fts_anchor": "body",
               "section": {"excerpt_start_line": line, "excerpt_end_line": line, "headings": []}}
        direct = {"matches": [hit]}
        budget = 2048
        reconstructed = reconstruct_context(direct, budget)
        context = reconstructed["context_bytes"].decode()
        response = {"status": "ok", "revision": "r", "context": context,
                    "context_bytes": len(context.encode()), "context_budget_bytes": budget,
                    **{key: reconstructed[key] for key in (
                        "included_items", "omitted_items", "duplicate_items", "unanchored_items")}}
        prepared = {"documents": {path: document}, "maps_by_path": {path: entries},
                    "maps_by_identity": {("context-evidence", 0): entry}}
        row = _context_observation(
            {"timed_out": False, "returncode": 0, "stdout": json.dumps(response).encode(),
             "stderr": b"", "elapsed_ms": 1},
            query_id="q", kind="decision", terms=["gold"], budget=budget, order_index=1,
            revision="r", direct_response=direct, prepared=prepared,
            gold_refs=[{"session_id": "context-evidence", "message": 0}],
        )
        source_evidence = row["source_evidence"]
        self.assertEqual(source_evidence["density_denominator_bytes"], len(context.encode()))
        self.assertLess(source_evidence["evidence_density"], 1)
        self.assertEqual(source_evidence["redundant_or_generated_bytes"],
                         len(context.encode()) - source_evidence["unique_original_source_bytes"])

    def test_malformed_json_and_process_timeout_are_observable(self):
        response, failure = _json_response({"timed_out": False, "returncode": 0, "stdout": b"not json"})
        self.assertIsNone(response)
        self.assertEqual(failure, "malformed_json")
        response, failure = _json_response({"timed_out": True, "returncode": None, "stdout": b""})
        self.assertIsNone(response)
        self.assertEqual(failure, "timeout")

    def test_subprocess_timeout_is_captured(self):
        result = invoke([sys.executable, "-c", "import time; time.sleep(1)"],
                        Path.cwd(), dict(os.environ), timeout=0.01)
        self.assertTrue(result["timed_out"])
        self.assertIsNone(result["returncode"])


if __name__ == "__main__":
    unittest.main()
