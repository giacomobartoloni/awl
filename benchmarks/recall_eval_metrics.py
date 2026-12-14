"""Source-mapped evidence and standard retrieval metrics for recall-eval."""
from __future__ import annotations

from collections import defaultdict
import statistics
from typing import Any

from evaluate import document_metrics
from recall_eval import MAX_AWL_RESULTS as SEARCH_LIMIT, map_match_to_messages, safe_document_path


class FatalRunError(RuntimeError):
    """An invariant failure makes remaining observations untrustworthy."""


def _merge_intervals(intervals: list[tuple[int, int]]) -> list[tuple[int, int]]:
    merged: list[tuple[int, int]] = []
    for start, end in sorted(intervals):
        if start >= end:
            continue
        if merged and start <= merged[-1][1]:
            merged[-1] = (merged[-1][0], max(end, merged[-1][1]))
        else:
            merged.append((start, end))
    return merged


def _nonwhite_total(data: bytes) -> int:
    return sum(len(char.encode("utf-8")) for char in data.decode("utf-8") if not char.isspace())


def _nonwhite_covered(data: bytes, intervals: list[tuple[int, int]]) -> int:
    merged = _merge_intervals(intervals)
    range_index = 0
    offset = 0
    total = 0
    for char in data.decode("utf-8"):
        end = offset + len(char.encode("utf-8"))
        while range_index < len(merged) and merged[range_index][1] <= offset:
            range_index += 1
        if (not char.isspace() and range_index < len(merged)
                and merged[range_index][0] <= offset and end <= merged[range_index][1]):
            total += end - offset
        offset = end
    return total


def measure_source_evidence(
    hits: list[dict[str, Any]],
    gold_refs: list[dict[str, Any]],
    documents: dict[str, bytes],
    maps_by_path: dict[str, list[dict[str, Any]]],
    maps_by_identity: dict[tuple[str, int], dict[str, Any]],
    absolute_ranges: list[tuple[int, int]],
    hit_identity_groups: list[list[tuple[str, int]]],
) -> dict[str, Any]:
    """Measure source bytes, message visibility, and OR alternative delivery."""
    excerpt_bytes = sum(len(hit["excerpt"].encode("utf-8")) for hit in hits)
    ranges_by_path: dict[str, list[tuple[int, int]]] = defaultdict(list)
    ranges_by_identity: dict[tuple[str, int], list[tuple[int, int]]] = defaultdict(list)

    for hit, (absolute_start, absolute_end) in zip(hits, absolute_ranges):
        path = hit["path"]
        for entry in maps_by_path[path]:
            body_start, body_end = entry["generated_byte_range"]
            start, end = max(absolute_start, body_start), min(absolute_end, body_end)
            if start < end:
                ranges_by_path[path].append((start, end))
                identity = (entry["session_id"], entry["message_index"])
                ranges_by_identity[identity].append((start - body_start, end - body_start))

    unique_source_bytes = sum(
        end - start
        for path, ranges in ranges_by_path.items()
        for start, end in _merge_intervals(ranges)
    )
    unique_nonwhite_bytes = 0
    for path, entries in maps_by_path.items():
        document = documents[path]
        for entry in entries:
            body_start, body_end = entry["generated_byte_range"]
            coverage = [
                (max(start, body_start) - body_start, min(end, body_end) - body_start)
                for start, end in ranges_by_path[path]
                if max(start, body_start) < min(end, body_end)
            ]
            if coverage:
                unique_nonwhite_bytes += _nonwhite_covered(document[body_start:body_end], coverage)

    gold_coverage: list[float | None] = []
    full_gold_messages: list[bool] = []
    for ref in gold_refs:
        identity = (ref["session_id"], ref["message"])
        entry = maps_by_identity.get(identity)
        if entry is None:
            raise FatalRunError(f"gold identity has no source map: {identity}")
        path = entry["document_path"]
        body_start, body_end = entry["generated_byte_range"]
        body = documents[path][body_start:body_end]
        total = _nonwhite_total(body)
        covered = _nonwhite_covered(body, ranges_by_identity.get(identity, []))
        gold_coverage.append(covered / total if total else None)
        full_gold_messages.append(
            any(start <= 0 and end >= len(body)
                for start, end in _merge_intervals(ranges_by_identity.get(identity, [])))
        )

    visible = {identity for group in hit_identity_groups for identity in group}
    nonnull_coverage = [value for value in gold_coverage if value is not None]
    redundant = excerpt_bytes - unique_source_bytes
    return {
        "gold_alternative_count": len(gold_refs),
        "gold_alternatives_visible": sum(
            (ref["session_id"], ref["message"]) in visible for ref in gold_refs
        ),
        "gold_or_group_visible": any(
            (ref["session_id"], ref["message"]) in visible for ref in gold_refs
        ),
        "best_alternative_nonwhite_byte_coverage": max(nonnull_coverage) if nonnull_coverage else None,
        "full_gold_message_delivered": any(full_gold_messages),
        "returned_message_count": len(visible),
        "returned_session_count": len({session_id for session_id, _ in visible}),
        "excerpt_bytes": excerpt_bytes,
        "unique_original_source_bytes": unique_source_bytes,
        "unique_non_whitespace_source_bytes": unique_nonwhite_bytes,
        "redundant_or_generated_bytes": redundant,
        "density_denominator_bytes": excerpt_bytes,
        "evidence_density": unique_nonwhite_bytes / excerpt_bytes if excerpt_bytes else None,
    }


def _go_bool(value: bool) -> str:
    return "true" if value else "false"


def _context_block(hit: dict[str, Any]) -> tuple[tuple[Any, ...], bytes]:
    if not isinstance(hit, dict):
        raise FatalRunError("context candidate is not an object")
    path = hit.get("path")
    if not isinstance(path, str) or not safe_document_path(path):
        raise FatalRunError(f"unsafe context path: {path!r}")
    section_value = hit.get("section")
    if section_value is not None and not isinstance(section_value, dict):
        raise FatalRunError("context candidate has invalid section metadata")
    section = section_value or {}
    anchor = hit.get("line")
    start = section.get("excerpt_start_line", anchor)
    end = section.get("excerpt_end_line", anchor)
    offset = hit.get("excerpt_start_byte")
    excerpt = hit.get("excerpt")
    truncated = hit.get("excerpt_truncated")
    if (any(not isinstance(value, int) or isinstance(value, bool) or value < 1
            for value in (start, end, anchor, offset))
            or start > anchor or anchor > end
            or not isinstance(excerpt, str) or not excerpt
            or not isinstance(truncated, bool)):
        raise FatalRunError("context candidate has invalid source coordinates")
    kind = "direct"
    fts_anchor = hit.get("fts_anchor", "")
    if not isinstance(fts_anchor, str):
        raise FatalRunError("context candidate has invalid FTS anchor")
    if fts_anchor:
        kind = "fts5-" + fts_anchor
    header = (
        f'--- {kind} path="{path}" lines={start}-{end} start_byte={offset} '
        f'anchor={anchor} excerpt_truncated={_go_bool(truncated)}\n'
    )
    heading_text = ""
    headings = section.get("headings") or []
    if not isinstance(headings, list):
        raise FatalRunError("context candidate has invalid heading list")
    for heading in headings:
        if (not isinstance(heading, dict)
                or not isinstance(heading.get("line"), int) or isinstance(heading.get("line"), bool)
                or not isinstance(heading.get("level"), int) or isinstance(heading.get("level"), bool)
                or not isinstance(heading.get("truncated"), bool)
                or not isinstance(heading.get("title"), str)):
            raise FatalRunError("context candidate has malformed heading metadata")
        title = heading.get("title")
        if title != "":
            raise FatalRunError("generated corpus produced a nonempty Markdown heading")
        heading_text += (
            f'heading line={heading["line"]} level={heading["level"]} '
            f'truncated={_go_bool(bool(heading["truncated"]))} ""\n'
        )
    start_line, end_line = start, end
    span = (path, start_line, end_line, offset, excerpt)
    block = (header + heading_text + excerpt + "\n\n").encode("utf-8")
    return span, block


def reconstruct_context(response: dict[str, Any], budget: int) -> dict[str, Any]:
    """Rebuild AWL's constrained context blocks from verified candidate hits."""
    if not 256 <= budget <= 65536:
        raise ValueError("context budget is outside AWL's byte limits")
    parts: list[bytes] = []
    included: list[int] = []
    seen: set[tuple[Any, ...]] = set()
    omitted = duplicates = 0
    used_bytes = 0
    for index, hit in enumerate(response.get("matches") or []):
        span, block = _context_block(hit)
        if span in seen:
            duplicates += 1
            continue
        seen.add(span)
        if len(block) > budget - used_bytes:
            omitted += 1
            continue
        parts.append(block)
        included.append(index)
        used_bytes += len(block)
    return {
        "context_bytes": b"".join(parts),
        "included_hit_indexes": included,
        "included_items": len(included),
        "omitted_items": omitted,
        "duplicate_items": duplicates,
        "unanchored_items": 0,
    }


def _map_response(
    response: dict[str, Any], prepared: dict[str, Any], gold_refs: list[dict[str, Any]],
) -> dict[str, Any]:
    matches = response.get("matches")
    if not isinstance(matches, list) or len(matches) > SEARCH_LIMIT:
        raise FatalRunError("search response has invalid or over-limit matches")
    hit_groups: list[list[dict[str, Any]]] = []
    hit_records: list[dict[str, Any]] = []
    absolute_ranges: list[tuple[int, int]] = []
    session_ids: list[str] = []
    for hit in matches:
        if (not isinstance(hit, dict) or not isinstance(hit.get("path"), str)
                or hit["path"] not in prepared["documents"]):
            raise FatalRunError("search response names a path outside the prepared corpus")
        path = hit["path"]
        try:
            span, identities = map_match_to_messages(
                path, hit, prepared["documents"][path], prepared["maps_by_path"][path]
            )
        except (KeyError, TypeError, ValueError) as error:
            raise FatalRunError(f"returned excerpt failed source verification: {error}") from error
        unique_identities = list(dict.fromkeys(identities))
        hit_groups.append([
            {"session_id": session_id, "message": message_index}
            for session_id, message_index in unique_identities
        ])
        for session_id, _ in unique_identities:
            if session_id not in session_ids:
                session_ids.append(session_id)
        absolute_ranges.append(span)
        hit_records.append({
            "path": path,
            "source_start_byte": span[0],
            "source_end_byte": span[1],
            "excerpt_bytes": len(hit["excerpt"].encode("utf-8")),
            "message_identities": [list(identity) for identity in unique_identities],
        })
    evidence = measure_source_evidence(
        matches, gold_refs, prepared["documents"], prepared["maps_by_path"],
        prepared["maps_by_identity"], absolute_ranges,
        [
            [(identity["session_id"], identity["message"]) for identity in group]
            for group in hit_groups
        ],
    )
    return {
        "hit_groups": hit_groups,
        "session_ids": session_ids,
        "hit_records": hit_records,
        "source_evidence": evidence,
    }



def _percentile(values: list[float], percentile: float) -> float | None:
    if not values:
        return None
    ordered = sorted(values)
    index = max(0, min(len(ordered) - 1, int((len(ordered) * percentile + 0.999999) - 1)))
    return ordered[index]


def _average(values: list[float]) -> float | None:
    return statistics.mean(values) if values else None


def _official_stats(
    rows: list[dict[str, Any]],
    qids: list[str],
    evidence: dict[str, dict[str, Any]],
    score_module: Any,
) -> dict[str, Any]:
    selected = [row for row in rows if row.get("observation_role") == "quality" and row.get("status") == "ok"
                and row["query_id"] in set(qids)]
    selected_by_id = {row["query_id"]: row for row in selected}
    ranks = {
        query_id: score_module.rank(
            selected_by_id[query_id]["hit_groups"], evidence[query_id]["alternatives"]
        )
        for query_id in selected_by_id
    }

    def aggregate(ids: list[str]) -> dict[str, Any]:
        available = [ranks[qid] for qid in ids if qid in ranks]
        if not available:
            return {"queries": 0, "hit@1": None, "hit@5": None, "found@8": 0, "mrr": None}
        return {
            "queries": len(available),
            "hit@1": sum(rank == 0 for rank in available) / len(available),
            "hit@5": sum(rank is not None and rank < 5 for rank in available) / len(available),
            "found@8": sum(rank is not None for rank in available),
            "mrr": statistics.mean(1 / (rank + 1) if rank is not None else 0 for rank in available),
        }

    kinds = defaultdict(list)
    for qid in ranks:
        kinds[selected_by_id[qid]["kind"]].append(qid)
    failed = [qid for qid in qids if qid not in selected_by_id]
    return {
        "attempted_queries": len(qids),
        "successful_queries": len(selected_by_id),
        "failed_query_ids": failed,
        "overall": aggregate(qids),
        "by_kind": {kind: aggregate(ids) for kind, ids in sorted(kinds.items())},
    }


def _verify_official_visibility(
    rows: list[dict[str, Any]], evidence: dict[str, dict[str, Any]], score_module: Any,
) -> None:
    """Require source-mapped OR visibility to agree with the pinned scorer."""
    for row in rows:
        if row.get("status") != "ok":
            continue
        query_id = row["query_id"]
        official_hit = score_module.rank(row["hit_groups"], evidence[query_id]["alternatives"]) is not None
        mapped_hit = row["source_evidence"]["gold_or_group_visible"]
        if official_hit != mapped_hit:
            raise FatalRunError(
                f"source-mapped gold visibility disagrees with official scorer for {query_id}/{row['arm']}"
            )


def session_level_qrels(evidence: dict[str, dict[str, Any]]) -> dict[str, dict[str, int]]:
    """Keep only OR groups that resolve to exactly one relevant session."""
    qrels: dict[str, dict[str, int]] = {}
    for query_id, group in evidence.items():
        sessions = {ref["session_id"] for ref in group["alternatives"]}
        if len(sessions) == 1:
            qrels[query_id] = {next(iter(sessions)): 1}
    return qrels


def _session_metrics(
    rows: list[dict[str, Any]],
    qids: list[str],
    evidence: dict[str, dict[str, Any]],
    session_qrels: dict[str, dict[str, int]],
) -> dict[str, Any]:
    selected = {
        row["query_id"]: row for row in rows
        if row.get("observation_role") == "quality" and row.get("status") == "ok"
        and row["query_id"] in qids and row["query_id"] in session_qrels
    }
    qrels = {qid: session_qrels[qid] for qid in selected}
    ranking = {qid: selected[qid]["session_ids"] for qid in selected}
    return {
        "eligible_queries": sum(query_id in session_qrels for query_id in qids),
        "successful_queries": len(selected),
        "metrics": document_metrics(qrels, ranking),
    }


def _payload_aggregate(rows: list[dict[str, Any]]) -> dict[str, Any]:
    success = [row for row in rows if row.get("status") == "ok"]
    evidence = [row["source_evidence"] for row in success]
    density = [item["evidence_density"] for item in evidence if item["evidence_density"] is not None]
    coverage = [item["best_alternative_nonwhite_byte_coverage"] for item in evidence
                if item["best_alternative_nonwhite_byte_coverage"] is not None]
    return {
        "mean_best_alternative_nonwhite_byte_coverage": _average(coverage),
        "coverage_denominator": len(coverage),
        "complete_gold_message_cases": sum(item["full_gold_message_delivered"] for item in evidence),
        "mean_evidence_density": _average(density),
        "evidence_density_denominator": len(density),
        "median_excerpt_bytes": statistics.median(item["excerpt_bytes"] for item in evidence) if evidence else None,
        "median_unique_original_source_bytes": statistics.median(
            item["unique_original_source_bytes"] for item in evidence
        ) if evidence else None,
    }


def _arm_summary(
    rows: list[dict[str, Any]],
    arm: str,
    qids: list[str],
    evidence: dict[str, dict[str, Any]],
    score_module: Any,
    session_qrels: dict[str, dict[str, int]],
) -> dict[str, Any]:
    arm_rows = [row for row in rows if row.get("arm") == arm and row.get("observation_role") == "quality"
                and row.get("query_id") in set(qids)]
    failure_counts: dict[str, int] = defaultdict(int)
    for row in arm_rows:
        if row.get("status") != "ok":
            failure_counts[row.get("failure_class", "unknown")] += 1
    timing = [row["elapsed_ms"] for row in rows if row.get("arm") == arm
              and row.get("query_id") in set(qids) and row.get("timing_query")
              and row.get("status") == "ok"]
    return {
        "official_message_metrics": _official_stats(arm_rows, qids, evidence, score_module),
        "session_metrics": _session_metrics(arm_rows, qids, evidence, session_qrels),
        "evidence": _payload_aggregate(arm_rows),
        "failures_by_class": dict(sorted(failure_counts.items())),
        "timing_repeat_observations": len(timing),
        "timing_median_ms": statistics.median(timing) if timing else None,
        "timing_p90_ms": _percentile(timing, 0.9),
    }
