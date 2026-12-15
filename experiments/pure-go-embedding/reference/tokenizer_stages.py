#!/usr/bin/env python3
"""Export exact official Granite pre-token boundaries and token IDs for diagnosis."""

import argparse
import json
import os
from pathlib import Path

os.environ["HF_HUB_OFFLINE"] = "1"
os.environ["TRANSFORMERS_OFFLINE"] = "1"
os.environ["HF_DATASETS_OFFLINE"] = "1"

from tokenizers import Tokenizer


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--tokenizer-json", required=True, type=Path)
    parser.add_argument("--cases", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()

    tokenizer = Tokenizer.from_file(str(args.tokenizer_json))
    cases = json.loads(args.cases.read_text(encoding="utf-8"))
    result = []
    for case in cases:
        text = case["text"]
        normalized = tokenizer.normalizer.normalize_str(text) if tokenizer.normalizer else text
        pieces = tokenizer.pre_tokenizer.pre_tokenize_str(normalized)
        encoding = tokenizer.encode(text, add_special_tokens=True)
        result.append(
            {
                "id": case["id"],
                "text": text,
                "normalized": normalized,
                "pre_token_boundaries": [
                    {"text": piece, "start": offsets[0], "end": offsets[1]}
                    for piece, offsets in pieces
                ],
                "decoded_pre_token_boundaries": [tokenizer.decoder.decode([piece]) for piece, _ in pieces],
                "tokens": encoding.tokens,
                "input_ids": encoding.ids,
                "attention_mask": encoding.attention_mask,
                "offsets": encoding.offsets,
            }
        )

    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
