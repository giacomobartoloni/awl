#!/usr/bin/env python3
"""Compare Hugot + GoMLX output with the pinned CPU ONNX reference."""

import argparse
import json
from pathlib import Path

import numpy as np

ABSOLUTE_TOLERANCE = 1e-4
RELATIVE_TOLERANCE = 1e-4
MINIMUM_COSINE = 0.99999
RANK_TIE_EPSILON = 1e-4


def load(path: Path) -> dict:
    return json.loads(path.read_text(encoding="utf-8"))


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--reference", required=True, type=Path)
    parser.add_argument("--candidate", required=True, type=Path)
    args = parser.parse_args()

    reference = load(args.reference)
    candidate = load(args.candidate)
    if reference["model"].get("reference") != "ONNX Runtime CPUExecutionProvider":
        raise ValueError("reference file is not the pinned ONNX Runtime CPU output")
    if candidate["model"].get("backend") != "Hugot NewGoSession / GoMLX Go backend":
        raise ValueError("candidate file is not Hugot + GoMLX Go backend output")
    if reference["model"]["revision"] != candidate["model"]["revision"]:
        raise ValueError("reference and candidate model revisions differ")
    if reference["model"].get("artifact_manifest_sha256") != candidate["model"].get("artifact_manifest_sha256"):
        raise ValueError("reference and candidate artifact manifest hashes differ")
    reference_cases = unique_cases(reference["cases"], "reference")
    candidate_cases = unique_cases(candidate["cases"], "candidate")
    if reference_cases.keys() != candidate_cases.keys():
        raise ValueError("reference and candidate case IDs differ")

    failures = []
    token_ids_equal = True
    attention_masks_equal = True
    numerical_parity = True
    case_metrics = []
    reference_vectors = []
    candidate_vectors = []
    for case_id in reference_cases:
        expected = reference_cases[case_id]
        actual = candidate_cases[case_id]
        tokens_equal = expected["input_ids"] == actual["input_ids"]
        masks_equal = expected["attention_mask"] == actual["attention_mask"]
        if not tokens_equal:
            failures.append(f"{case_id}: token IDs differ")
            token_ids_equal = False
        if not masks_equal:
            failures.append(f"{case_id}: attention masks differ")
            attention_masks_equal = False

        expected_vector = np.asarray(expected["embedding"], dtype=np.float64)
        actual_vector = np.asarray(actual["embedding"], dtype=np.float64)
        if expected_vector.shape != (384,) or actual_vector.shape != (384,):
            failures.append(f"{case_id}: expected a 384-dimensional embedding")
            numerical_parity = False
            continue
        if not np.isfinite(expected_vector).all() or not np.isfinite(actual_vector).all():
            failures.append(f"{case_id}: embedding contains a non-finite value")
            numerical_parity = False
            continue

        difference = actual_vector - expected_vector
        max_absolute = float(np.max(np.abs(difference)))
        l2_difference = float(np.linalg.norm(difference))
        cosine = float(
            np.dot(expected_vector, actual_vector)
            / (np.linalg.norm(expected_vector) * np.linalg.norm(actual_vector))
        )
        expected_norm = float(np.linalg.norm(expected_vector))
        actual_norm = float(np.linalg.norm(actual_vector))
        all_close = bool(
            np.allclose(
                actual_vector,
                expected_vector,
                atol=ABSOLUTE_TOLERANCE,
                rtol=RELATIVE_TOLERANCE,
            )
        )
        if not all_close:
            failures.append(f"{case_id}: values exceed atol/rtol tolerance")
            numerical_parity = False
        if cosine < MINIMUM_COSINE:
            failures.append(f"{case_id}: cosine {cosine:.8f} is below {MINIMUM_COSINE}")
            numerical_parity = False
        if abs(expected_norm - 1) > 1e-5 or abs(actual_norm - 1) > 1e-5:
            failures.append(f"{case_id}: embedding norm is not one")
            numerical_parity = False

        reference_vectors.append(expected_vector)
        candidate_vectors.append(actual_vector)
        case_metrics.append(
            {
                "id": case_id,
                "token_ids_equal": tokens_equal,
                "attention_masks_equal": masks_equal,
                "dimensions": int(actual_vector.size),
                "reference_norm": expected_norm,
                "candidate_norm": actual_norm,
                "maximum_absolute_difference": max_absolute,
                "l2_difference": l2_difference,
                "cosine_similarity": cosine,
                "allclose": all_close,
            }
        )

    expected_boundary = reference["tokenizer_boundary"]
    actual_boundary = candidate["tokenizer_boundary"]
    boundary_ids_equal = expected_boundary["input_ids"] == actual_boundary["input_ids"]
    boundary_masks_equal = expected_boundary["attention_mask"] == actual_boundary["attention_mask"]
    if not boundary_ids_equal:
        failures.append("boundary tokenizer probe: token IDs differ")
    if not boundary_masks_equal:
        failures.append("boundary tokenizer probe: attention masks differ")
    if expected_boundary["token_count"] != 32768 or actual_boundary["token_count"] != 32768:
        failures.append("boundary tokenizer probe: expected exactly 32768 tokens")

    overlong = compare_tokenizer_probe(
        "overlong",
        reference["tokenizer_overlong"],
        candidate["tokenizer_overlong"],
        failures,
        require_rejected=True,
    )
    near_limit = compare_tokenizer_probe(
        "near-limit",
        reference["tokenizer_near_limit"],
        candidate["tokenizer_near_limit"],
        failures,
    )

    parity = candidate.get("batch_singleton_parity", [])
    for sample in parity:
        if sample["cosine_similarity"] < MINIMUM_COSINE:
            failures.append(f"{sample['case_id']}: batch/singleton cosine is below tolerance")
        if sample["maximum_absolute_diff"] > ABSOLUTE_TOLERANCE:
            failures.append(f"{sample['case_id']}: batch/singleton values exceed tolerance")

    ranking = ranking_consistency(reference_vectors, candidate_vectors)
    if ranking["flipped_comparisons"]:
        failures.append("similarity ordering differs for non-tied synthetic pairs")

    report = {
        "tolerance": {
            "absolute": ABSOLUTE_TOLERANCE,
            "relative": RELATIVE_TOLERANCE,
            "minimum_cosine": MINIMUM_COSINE,
            "rank_tie_epsilon": RANK_TIE_EPSILON,
        },
        "checks": {
            "case_token_ids_equal": token_ids_equal,
            "case_attention_masks_equal": attention_masks_equal,
            "boundary_token_ids_equal": boundary_ids_equal,
            "boundary_attention_masks_equal": boundary_masks_equal,
            "overlong_raw_tokens_equal": overlong["tokens_equal"],
            "overlong_input_explicitly_rejected": overlong["both_rejected"],
            "near_limit_raw_tokens_equal": near_limit["tokens_equal"],
            "near_limit_rejection_decisions_equal": near_limit["decisions_equal"],
            "numerical_parity": numerical_parity,
            "rank_order_consistent": ranking["flipped_comparisons"] == 0,
            "passed": not failures,
        },
        "ranking": ranking,
        "cases": case_metrics,
        "first_batch_output_shapes": {
            "reference": reference["timings"]["first_batch_output_shape"],
            "candidate": candidate["timings"]["first_batch_output_shape"],
        },
        "tokenizer_overlong": overlong,
        "tokenizer_near_limit": near_limit,
        "batch_singleton": parity,
        "failures": failures,
    }
    print(json.dumps(report, indent=2, ensure_ascii=False))
    if failures:
        raise SystemExit(1)


def unique_cases(cases: list[dict], source: str) -> dict[str, dict]:
    result = {}
    for case in cases:
        case_id = case["id"]
        if case_id in result:
            raise ValueError(f"{source} contains duplicate case ID {case_id!r}")
        result[case_id] = case
    return result


def compare_tokenizer_probe(
    name: str,
    expected: dict,
    actual: dict,
    failures: list[str],
    require_rejected: bool = False,
) -> dict[str, bool]:
    count_equal = expected["raw_token_count"] == actual["raw_token_count"]
    hash_equal = expected["raw_token_ids_sha256"] == actual["raw_token_ids_sha256"]
    tokens_equal = count_equal and hash_equal
    decisions_equal = expected["would_reject"] == actual["would_reject"]
    both_rejected = expected["would_reject"] and actual["would_reject"]
    if not tokens_equal:
        failures.append(f"{name} tokenizer probe: untruncated tokenization differs")
    if not decisions_equal:
        failures.append(f"{name} tokenizer probe: model-limit admission decisions differ")
    if require_rejected and not both_rejected:
        failures.append(f"{name} tokenizer probe: expected explicit rejection above model limit")
    return {
        "token_counts_equal": count_equal,
        "token_hashes_equal": hash_equal,
        "tokens_equal": tokens_equal,
        "decisions_equal": decisions_equal,
        "both_rejected": both_rejected,
    }


def ranking_consistency(reference_vectors: list[np.ndarray], candidate_vectors: list[np.ndarray]) -> dict[str, int]:
    reference_matrix = np.stack(reference_vectors)
    candidate_matrix = np.stack(candidate_vectors)
    reference_scores = reference_matrix @ reference_matrix.T
    candidate_scores = candidate_matrix @ candidate_matrix.T
    compared = 0
    flipped = 0
    skipped_ties = 0
    for query in range(len(reference_vectors)):
        for left in range(len(reference_vectors)):
            if left == query:
                continue
            for right in range(left + 1, len(reference_vectors)):
                if right == query:
                    continue
                expected_delta = reference_scores[query, left] - reference_scores[query, right]
                actual_delta = candidate_scores[query, left] - candidate_scores[query, right]
                if abs(expected_delta) <= RANK_TIE_EPSILON:
                    skipped_ties += 1
                    continue
                compared += 1
                if np.sign(expected_delta) != np.sign(actual_delta):
                    flipped += 1
    return {
        "compared_orderings": compared,
        "flipped_comparisons": flipped,
        "skipped_near_ties": skipped_ties,
    }


if __name__ == "__main__":
    main()
