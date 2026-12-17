"""Prepare the pinned recall-eval funes-memory corpus for an isolated AWL run."""
import argparse
import json
from pathlib import Path
import time

from recall_eval import prepare_dataset


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dataset-root", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    args = parser.parse_args()

    start = time.perf_counter_ns()
    manifest = prepare_dataset(args.dataset_root, args.out)
    elapsed_ms = (time.perf_counter_ns() - start) / 1e6
    print(json.dumps({
        "protocol_id": manifest["protocol_id"],
        "dataset_revision": manifest["dataset_revision"],
        "counts": manifest["counts"],
        "representation": {
            key: value for key, value in manifest["representation"].items()
            if key != "documents"
        },
        "selection": manifest["selection"],
        "prepared_files": manifest["files"],
        "preparation_elapsed_ms": elapsed_ms,
    }, indent=2))


if __name__ == "__main__":
    main()
