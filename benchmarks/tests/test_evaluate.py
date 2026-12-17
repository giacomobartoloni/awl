import unittest

from evaluate import document_metrics, evaluate_response, evidence_group_metrics, gold_spans


class EvidenceTests(unittest.TestCase):
    def test_exact_utf8_coordinates_and_crlf(self):
        corpus = {"a.md": "é café\r\nnext\n".encode()}
        gold = gold_spans(corpus, [{"path": "a.md", "line": 1}])
        hit = {"path": "a.md", "line": 1, "excerpt_start_byte": 1, "excerpt": "é café"}
        row = evaluate_response(corpus, gold, {"matches": [hit, hit]})
        self.assertEqual(row["evidence_recall"], 1)
        self.assertEqual(row["paths"], ["a.md"])
        self.assertEqual(row["redundant_excerpt_bytes"], len(hit["excerpt"].encode()))
        with self.assertRaises(ValueError):
            evaluate_response(corpus, gold, {"matches": [{**hit, "excerpt_start_byte": 2}]})

    def test_same_document_is_not_complete_evidence(self):
        corpus = {"a.md": b"first\nsecond\n"}
        gold = gold_spans(corpus, [{"path": "a.md", "line": 1}, {"path": "a.md", "line": 2}])
        hit = {"path": "a.md", "line": 1, "excerpt_start_byte": 1, "excerpt": "first"}
        row = evaluate_response(corpus, gold, {"matches": [hit]})
        self.assertEqual(row["evidence_recall"], 0.5)
        self.assertFalse(row["all_required_evidence"])
        self.assertEqual(row["paths"], ["a.md"])

    def test_related_and_empty_gold(self):
        corpus = {"a.md": b"evidence\n"}
        related = {"path": "a.md", "start_line": 1, "excerpt_start_byte": 1, "excerpt": "evidence"}
        row = evaluate_response(corpus, [], {"matches": [], "related": {"items": [related]}})
        self.assertIsNone(row["evidence_recall"])
        self.assertEqual(row["direct_paths"], [])
        self.assertEqual(row["paths"], ["a.md"])

    def test_standard_metrics_include_missed_positive_queries(self):
        result = document_metrics({"q": {"a": 1}, "miss": {"b": 1}},
                                  {"q": ["wrong", "a"], "miss": []})
        self.assertAlmostEqual(result["aggregate"]["R@5"], 0.5)
        self.assertAlmostEqual(result["aggregate"]["RR@5"], 0.25)
        self.assertAlmostEqual(result["aggregate"]["P@5"], 0.1)


class EvidenceGroupTests(unittest.TestCase):
    def test_groups_require_all_facts_but_accept_any_complete_alternative(self):
        groups = [
            [
                [("activity.md", 0, 5), ("activity.md", 10, 15)],
                [("spec.md", 0, 6)],
            ],
            [[("plan.md", 0, 4)]],
        ]
        result = evidence_group_metrics(
            groups,
            [("activity.md", 0, 8), ("activity.md", 10, 15), ("plan.md", 0, 4)],
        )
        self.assertEqual(result["required_groups"], 2)
        self.assertEqual(result["covered_groups"], 2)
        self.assertEqual(result["group_coverage"], 1)
        self.assertTrue(result["all_required_groups_covered"])
        self.assertEqual(result["group_results"], [True, True])

    def test_partial_multi_span_alternative_does_not_count(self):
        groups = [[
            [("activity.md", 0, 5), ("activity.md", 10, 15)],
            [("spec.md", 0, 6)],
        ]]
        result = evidence_group_metrics(groups, [("activity.md", 0, 5), ("spec.md", 0, 4)])
        self.assertEqual(result["covered_groups"], 0)
        self.assertEqual(result["group_coverage"], 0)
        self.assertFalse(result["all_required_groups_covered"])

    def test_fractional_required_group_coverage_is_separate_from_complete_success(self):
        groups = [[[("activity.md", 0, 5)]], [[("plan.md", 0, 4)]]]
        result = evidence_group_metrics(groups, [("activity.md", 0, 5)])
        self.assertEqual(result["covered_groups"], 1)
        self.assertEqual(result["group_coverage"], 0.5)
        self.assertFalse(result["all_required_groups_covered"])

    def test_duplicate_returned_spans_do_not_inflate_group_coverage(self):
        gold = [[[("spec.md", 2, 8)]]]
        result = evidence_group_metrics(gold, [("spec.md", 2, 8), ("spec.md", 2, 8)])
        self.assertEqual(result["covered_groups"], 1)
        self.assertEqual(result["group_coverage"], 1)
        self.assertEqual(result["group_results"], [True])

    def test_no_gold_and_malformed_evidence_are_explicit(self):
        self.assertIsNone(evidence_group_metrics([], [])["group_coverage"])
        with self.assertRaisesRegex(ValueError, "at least one alternative"):
            evidence_group_metrics([[]], [])
        with self.assertRaisesRegex(ValueError, "at least one span"):
            evidence_group_metrics([[[]]], [])
        with self.assertRaisesRegex(ValueError, "invalid source span"):
            evidence_group_metrics([[[("spec.md", True, 8)]]], [])
        with self.assertRaisesRegex(ValueError, "invalid source span"):
            evidence_group_metrics([], [("spec.md", 8, 8)])


if __name__ == "__main__":
    unittest.main()
