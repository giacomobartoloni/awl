"""Small, offline, black-box evaluation of a supplied AWL executable."""
import argparse
import hashlib
import importlib.metadata
import json
import os
from pathlib import Path
import platform
import statistics
import subprocess
import tempfile
import time

from evaluate import document_metrics, evaluate_response, gold_spans

HERE = Path(__file__).resolve().parent
ARMS = {
    "literal": [],
    "sections": ["--sections"],
    "ranked": ["--ranked"],
    "full-text": ["--full-text"],
    "fts5": ["--fts5"],
    "fts5-related": ["--fts5", "--related"],
}


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def read_fixture(directory):
    raw = {name: (directory / name).read_bytes()
           for name in ("corpus.json", "queries.json", "evidence.json")}
    corpus = {path: body.encode("utf-8")
              for path, body in json.loads(raw["corpus.json"]).items()}
    queries = json.loads(raw["queries.json"])
    labels = json.loads(raw["evidence.json"])
    ids = [q["id"] for q in queries]
    if not corpus or not ids or len(ids) != len(set(ids)) or set(ids) != set(labels):
        raise ValueError("invalid corpus/query/gold identities")
    for path in corpus:
        parts = path.split("/")
        if (any(part in ("", ".", "..", ".git", ".awl") for part in parts)
                or not path.endswith(".md") or "\\" in path or ":" in path
                or path.startswith("-") or any(c.isspace() for c in path)):
            raise ValueError(f"unsafe fixture path {path!r}")
    for query in queries:
        terms = query["terms"]
        if not 1 <= len(terms) <= 16 or any(
            not t.strip() or len(t.encode("utf-8")) > 256 or any(c in t for c in "\r\n\0")
            for t in terms
        ):
            raise ValueError(f"invalid terms for {query['id']}")
    gold = {qid: gold_spans(corpus, labels[qid]) for qid in ids}
    return corpus, queries, gold, {name: sha256(value) for name, value in raw.items()}


def isolated_env(root):
    env = {k: v for k, v in os.environ.items()
           if not k.upper().startswith(("GIT_", "AWL_", "XDG_"))}
    for name in ("home", "data", "config", "cache"):
        (root / name).mkdir()
    env.update(HOME=str(root / "home"), USERPROFILE=str(root / "home"),
               XDG_DATA_HOME=str(root / "data"), XDG_CONFIG_HOME=str(root / "config"),
               XDG_CACHE_HOME=str(root / "cache"), GIT_CONFIG_NOSYSTEM="1",
               GIT_CONFIG_GLOBAL=os.devnull, GIT_TERMINAL_PROMPT="0")
    return env


def invoke(argv, cwd, env, data=None, timeout=60):
    start = time.perf_counter_ns()
    proc = subprocess.run(argv, cwd=cwd, env=env, input=data or b"",
                          capture_output=True, timeout=timeout, check=False)
    elapsed = (time.perf_counter_ns() - start) / 1e6
    if proc.returncode:
        raise RuntimeError(f"{argv!r}: exit {proc.returncode}; "
                           f"stdout={proc.stdout[:4096]!r}; stderr={proc.stderr[:4096]!r}")
    return proc.stdout, elapsed


def run(binary, fixture, output, context_budget):
    corpus, queries, gold, hashes = read_fixture(fixture)
    output.mkdir(parents=True, exist_ok=False)
    # All managed storage is disposable and explicitly located outside user data.
    with tempfile.TemporaryDirectory(prefix="awl-evaluation-") as tmp:
        root = Path(tmp).resolve()
        env = isolated_env(root)
        source = root / "source"
        source.mkdir()
        for args in (["init", "-q", "-b", "main"],
                     ["config", "user.name", "Benchmark Fixture"],
                     ["config", "user.email", "fixture@example.invalid"]):
            invoke(["git", *args], source, env)

        def awl(args, data=None, timeout=60):
            raw, elapsed = invoke([str(binary), *args], source, env, data, timeout)
            return json.loads(raw), elapsed, len(raw)

        version, _ = invoke([str(binary), "--version"], source, env)
        git_version, _ = invoke(["git", "--version"], source, env)
        awl(["init", "--slug", "benchmark", "--repo-dir", str(root / "managed.git"),
             "--no-update-gitignore", "--json"])
        for path, body in sorted(corpus.items()):
            awl(["create", path, "--json"], body)
            actual, _ = invoke([str(binary), "read", path], source, env)
            if actual != body:
                raise ValueError(f"import changed source bytes: {path}")
        before, _, _ = awl(["ls", "--json"])
        if set(before["paths"]) != set(corpus):
            raise ValueError("managed corpus differs from manifest")
        revision = before["revision"]
        index, refresh_ms, _ = awl(["index", "--refresh", "--json"], timeout=660)
        if index["status"] != "current" or index["revision"] != revision or not index["rebuilt"]:
            raise ValueError("index not built for imported snapshot")

        metadata = {
            "fixture_sha256": hashes, "binary_sha256": sha256(binary.read_bytes()),
            "awl_version": version.decode().strip(), "git_version": git_version.decode().strip(),
            "python": platform.python_version(), "platform": platform.platform(),
            "ir_measures": importlib.metadata.version("ir-measures"),
            "revision": revision, "document_count": len(corpus),
            "source_bytes": sum(map(len, corpus.values())),
            "sections": index["sections"], "refresh_ms": refresh_ms,
            "limit": 20, "context_budget_bytes": context_budget,
            "arms": ARMS, "queries": len(queries),
            "protocol": "synthetic-smoke-v1; fixed terms; single observation; no SLA",
        }
        (output / "manifest.json").write_text(json.dumps(metadata, indent=2) + "\n", encoding="utf-8")
        qrels = {qid: {path: 1 for path, _, _ in spans}
                 for qid, spans in gold.items() if spans}
        (output / "qrels.tsv").write_text(
            "".join(f"{qid}\t0\t{path}\t{rel}\n"
                    for qid, docs in qrels.items() for path, rel in docs.items()), encoding="utf-8")
        rows = {name: [] for name in ARMS}
        with (output / "runs.jsonl").open("w", encoding="utf-8") as log:
            # Alternate arm order per query deterministically; no claim of cold
            # or warm distribution from a single observation.
            for number, query in enumerate(queries):
                qid = query["id"]
                args = ["search", "--json", "--limit", "20",
                        *[f"--query={term}" for term in query["terms"]]]
                arms = list(ARMS)
                order = arms[number % len(arms):] + arms[:number % len(arms)]
                for name in order:
                    response, elapsed, size = awl(args + ARMS[name])
                    if response["status"] != "ok" or response["revision"] != revision:
                        raise ValueError("search returned unexpected snapshot/status")
                    row = {"query_id": qid, "arm": name, "elapsed_ms": elapsed,
                           "response_bytes": size, **evaluate_response(corpus, gold[qid], response)}
                    log.write(json.dumps({**row, "response": response}, ensure_ascii=False) + "\n")
                    log.flush()
                    rows[name].append(row)
                for name in ("fts5", "fts5-related"):
                    response, elapsed, size = awl(args + ARMS[name] +
                                                  ["--context-bytes", str(context_budget)])
                    actual = len(response["context"].encode("utf-8"))
                    if (response["status"] != "ok" or response["revision"] != revision
                            or actual != response["context_bytes"] or actual > context_budget
                            or response["context_budget_bytes"] != context_budget):
                        raise ValueError("invalid assembled context budget/snapshot")
                    log.write(json.dumps({"query_id": qid, "arm": name + "-context",
                                          "elapsed_ms": elapsed, "response_bytes": size,
                                          "context_bytes": actual, "response": response},
                                         ensure_ascii=False) + "\n")
                log.flush()
        after, _, _ = awl(["ls", "--json"])
        if after != before:
            raise ValueError("retrieval changed managed snapshot")
        summary = {}
        for name, observations in rows.items():
            positive = [row for row in observations if row["gold_spans"]]
            negative = [row for row in observations if not row["gold_spans"]]
            ranking = {row["query_id"]: row["paths"] for row in observations}
            direct = {row["query_id"]: row["direct_paths"] for row in observations}
            summary[name] = {
                "documents": document_metrics(qrels, ranking),
                "direct_documents": document_metrics(qrels, direct),
                "mean_evidence_recall": statistics.mean(row["evidence_recall"] for row in positive),
                "complete_evidence_cases": sum(row["all_required_evidence"] for row in positive),
                "positive_cases": len(positive), "no_gold_cases": len(negative),
                "no_gold_with_hits": sum(bool(row["paths"]) for row in negative),
                "median_elapsed_ms": statistics.median(row["elapsed_ms"] for row in observations),
                "mean_excerpt_bytes": statistics.mean(row["excerpt_bytes"] for row in observations),
            }
        result = {"manifest": metadata, "summary": summary}
        (output / "summary.json").write_text(json.dumps(result, indent=2) + "\n", encoding="utf-8")
        return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--awl", required=True, type=Path)
    parser.add_argument("--fixture", type=Path, default=HERE / "fixtures" / "smoke")
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--context-bytes", type=int, default=2048, choices=range(256, 65537),
                        metavar="256..65536")
    args = parser.parse_args()
    result = run(args.awl.resolve(strict=True), args.fixture.resolve(),
                 args.out.resolve(), args.context_bytes)
    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
