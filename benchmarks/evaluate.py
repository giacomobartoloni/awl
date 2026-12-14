"""Evaluate only original bytes actually returned by AWL."""
from collections import defaultdict
from statistics import mean

import ir_measures


def source_offset(body: bytes, line: int, column: int = 1) -> int:
    if type(line) is not int or type(column) is not int or line < 1 or column < 1:
        raise ValueError("invalid source coordinate")
    lines = body.split(b"\n")
    if line > len(lines) or (line == len(lines) and not lines[-1]):
        raise ValueError("source line out of range")
    if column > len(lines[line - 1]) + 1:
        raise ValueError("source byte out of range")
    return sum(len(part) + 1 for part in lines[:line - 1]) + column - 1


def gold_spans(corpus, labels):
    spans = []
    for label in labels:
        path, line = label["path"], label["line"]
        body = corpus[path]
        start = source_offset(body, line)
        content = body[start:].split(b"\n", 1)[0].removesuffix(b"\r")
        if not content:
            raise ValueError("empty gold line")
        spans.append((path, start, start + len(content)))
    if len(set(spans)) != len(spans):
        raise ValueError("duplicate gold span")
    return spans


def excerpt_span(corpus, hit, related=False):
    path = hit["path"]
    body = corpus[path]
    excerpt = hit["excerpt"].encode("utf-8")
    if not excerpt:
        # Empty related documents carry no evidence.
        if body or not related:
            raise ValueError("unexpected empty excerpt")
        return path, 0, 0
    if related:
        line = hit["start_line"]
    elif "section" in hit:
        line = hit["section"]["excerpt_start_line"]
    else:
        line = hit["line"]
    start = source_offset(body, line, hit["excerpt_start_byte"])
    end = start + len(excerpt)
    if body[start:end] != excerpt:
        raise ValueError(f"non-verbatim excerpt at {path}:{line}")
    return path, start, end


def merge_spans(spans):
    by_path = defaultdict(list)
    for path, start, end in sorted(spans):
        ranges = by_path[path]
        if ranges and start <= ranges[-1][1]:
            ranges[-1] = (ranges[-1][0], max(end, ranges[-1][1]))
        else:
            ranges.append((start, end))
    return by_path


def evaluate_response(corpus, gold, response):
    direct = response["matches"]
    related = (response.get("related") or {}).get("items") or []
    spans = [excerpt_span(corpus, hit) for hit in direct]
    spans.extend(excerpt_span(corpus, hit, related=True) for hit in related)
    merged = merge_spans(spans)
    covered = sum(
        any(left <= start and end <= right for left, right in merged[path])
        for path, start, end in gold
    )
    paths = list(dict.fromkeys(hit["path"] for hit in direct + related))
    size = sum(end - start for _, start, end in spans)
    unique = sum(end - start for ranges in merged.values() for start, end in ranges)
    return {
        "direct_paths": list(dict.fromkeys(hit["path"] for hit in direct)),
        "paths": paths,
        "gold_spans": len(gold),
        "covered_spans": covered,
        "evidence_recall": covered / len(gold) if gold else None,
        "all_required_evidence": covered == len(gold) if gold else None,
        "excerpt_bytes": size,
        "redundant_excerpt_bytes": size - unique,
    }


def document_metrics(qrels, ranking):
    # Score the emitted order, not native scores with incompatible semantics.
    # No-gold cases are excluded; they are reported separately by the runner.
    measures = [ir_measures.R @ 5, ir_measures.P @ 5,
                ir_measures.RR @ 5, ir_measures.nDCG @ 5]
    scores = {
        qid: {path: -rank for rank, path in enumerate(ranking[qid], 1)}
        for qid in qrels
    }
    # Explicit zero for empty positive runs avoids provider-dependent handling.
    by_query = {qid: {str(m): 0.0 for m in measures} for qid in qrels}
    nonempty = {qid: docs for qid, docs in scores.items() if docs}
    if nonempty:
        judgments = {qid: qrels[qid] for qid in nonempty}
        for metric in ir_measures.iter_calc(measures, judgments, nonempty):
            by_query[metric.query_id][str(metric.measure)] = metric.value
    aggregate = {
        str(m): mean(row[str(m)] for row in by_query.values())
        for m in measures
    } if by_query else {}
    return {"aggregate": aggregate, "by_query": by_query}
