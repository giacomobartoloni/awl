import unittest

from evaluate import document_metrics, evaluate_response, gold_spans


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


if __name__ == "__main__":
    unittest.main()
