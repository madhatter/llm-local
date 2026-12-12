#!/usr/bin/env python3
"""Measure prompt processing, generation speed and draft acceptance of a
running llama-server at several context depths.

The prompt is Go source code (pinned orchestrator revision plus net/http
from the local Go toolchain), cut to exact token counts via /tokenize.
Works against a plain llama-server or an orchestrator model prefix, e.g.
http://127.0.0.1:8082/qwen4-35b.
"""
import argparse
import json
import os
import pathlib
import statistics
import subprocess
import urllib.request

PINNED_REV = "c66a4f9"
# Repo root; overridable for running a copy outside the repo.
REPO = pathlib.Path(os.environ.get("LLM_LOCAL_REPO", pathlib.Path(__file__).resolve().parents[2]))
TASK = "Write a table-driven Go unit test for the function stripPrefix from llm_orchestrator.go. Code only."


def get(base_url: str, path: str) -> dict:
    with urllib.request.urlopen(base_url.rstrip("/") + path, timeout=60) as resp:
        return json.load(resp)


def post(base_url: str, path: str, body: dict) -> dict:
    req = urllib.request.Request(
        base_url.rstrip("/") + path,
        data=json.dumps(body).encode(),
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(req, timeout=3600) as resp:
        return json.load(resp)


def source_text() -> str:
    orchestrator = subprocess.run(
        ["git", "-C", str(REPO), "show", f"{PINNED_REV}:scripts/llm_orchestrator.go"],
        check=True, capture_output=True, text=True,
    ).stdout
    goroot = subprocess.run(["go", "env", "GOROOT"], check=True, capture_output=True, text=True).stdout.strip()
    parts = [f"// file: llm_orchestrator.go\n{orchestrator}"]
    for f in sorted(pathlib.Path(goroot, "src/net/http").glob("*.go")):
        if not f.name.endswith("_test.go"):
            parts.append(f"// file: {f.name}\n{f.read_text(encoding='utf-8')}")
    return "\n".join(parts)


def parse_depth(value: str) -> int:
    value = value.strip().lower()
    return int(value[:-1]) * 1024 if value.endswith("k") else int(value)


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("url", help="server base URL, e.g. http://127.0.0.1:8082/qwen4-35b")
    ap.add_argument("--depths", default="8k,32k,64k", help="comma-separated prompt sizes in tokens (default: 8k,32k,64k)")
    ap.add_argument("--reps", type=int, default=2)
    ap.add_argument("--n-predict", type=int, default=384)
    ap.add_argument("--thinking", action="store_true", help="keep the server's thinking setting (default: disable per request)")
    args = ap.parse_args()

    tokens = post(args.url, "/tokenize", {"content": source_text()})["tokens"]
    n_ctx = get(args.url, "/props")["default_generation_settings"]["n_ctx"]
    # leave room for the chat template and the generated tokens
    max_depth = n_ctx - args.n_predict - 256
    print(f"{'depth':>7} {'prompt_n':>8} {'pp t/s':>8} {'tg t/s':>8} {'accepted':>12}")
    for depth in (parse_depth(d) for d in args.depths.split(",")):
        if depth > max_depth:
            print(f"{depth:>7} capped to {max_depth} to fit the context ({n_ctx})")
            depth = max_depth
        if depth > len(tokens):
            print(f"{depth:>7} skipped: source has only {len(tokens)} tokens")
            continue
        code = post(args.url, "/detokenize", {"tokens": tokens[:depth]})["content"]
        prompt = f"Here is Go source code:\n\n{code}\n\n{TASK}"
        runs = []
        for rep in range(args.reps):
            body = {
                "messages": [{"role": "user", "content": prompt}],
                "max_tokens": args.n_predict,
                "seed": 42 + rep,
                "cache_prompt": False,
            }
            if not args.thinking:
                body["chat_template_kwargs"] = {"enable_thinking": False}
            runs.append(post(args.url, "/v1/chat/completions", body)["timings"])

        drafted = sum(t.get("draft_n", 0) for t in runs)
        accepted = sum(t.get("draft_n_accepted", 0) for t in runs)
        rate = f"{accepted}/{drafted} {accepted / drafted:.0%}" if drafted else "-"
        print(
            f"{depth:>7} {runs[0]['prompt_n']:>8} "
            f"{statistics.mean(t['prompt_per_second'] for t in runs):>8.1f} "
            f"{statistics.mean(t['predicted_per_second'] for t in runs):>8.2f} {rate:>12}",
            flush=True,
        )


if __name__ == "__main__":
    main()
