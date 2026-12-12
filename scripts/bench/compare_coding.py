#!/usr/bin/env python3
"""Run fixed Go coding tasks against models behind the orchestrator and check
the generated code with go vet and go test -race.

Tasks work on scripts/llm_orchestrator.go at a pinned revision, so results
stay comparable after the orchestrator changes. The orchestrator loads and
switches models; sampling comes from each model's models.yaml entry.
"""
import argparse
import dataclasses
import json
import os
import pathlib
import re
import subprocess
import time
import urllib.error
import urllib.request

PINNED_REV = "c66a4f9"
# Repo root; overridable for running a copy outside the repo.
REPO = pathlib.Path(os.environ.get("LLM_LOCAL_REPO", pathlib.Path(__file__).resolve().parents[2]))
PINNED_FILES = ["go.mod", "go.sum", "llm_orchestrator.go"]

FORMAT = (
    "Output format: for every file you create or change, write a line "
    "'=== FILE: <filename>' followed by one ```go code block with the COMPLETE "
    "file content. All files are in package main in the same directory. "
    "Use only the standard library and gopkg.in/yaml.v3. No explanations."
)


@dataclasses.dataclass(frozen=True)
class Task:
    name: str
    prompt: str
    expected_files: tuple[str, ...]


TASKS = [
    Task(
        "a_launcher",
        "Implement the first item of 'Phase 2' from the TODO below: introduce a "
        "serverLauncher interface so tests do not start llama-server. Provide a real "
        "implementation wrapping exec.Command and a fake implementation for tests that "
        "records launch/stop calls and can simulate failures. Update llm_orchestrator.go "
        "accordingly without changing runtime behavior, and add launcher_test.go with "
        "tests using the fake (e.g. switching models stops the old server first).",
        ("llm_orchestrator.go", "launcher_test.go"),
    ),
    Task(
        "b_buildargs",
        "Write buildargs_test.go with table-driven tests for buildArgs(). Cover the "
        "pointer fields (TopK, BatchSize, UBatchSize, Mmap, NCPUMoe) being nil vs set, "
        "and ReasoningEffort. buildArgs calls findModelFile, so create a temporary "
        "directory with a dummy .gguf file using t.TempDir(). Do not change "
        "llm_orchestrator.go.",
        ("buildargs_test.go",),
    ),
    Task(
        "c_modelfile",
        "Change findModelFile so that for split GGUF models (files named "
        "'*-00001-of-0000N.gguf') it always returns the first shard, and never a later "
        "shard. Also change buildArgs so a missing model file returns an error instead "
        "of calling log.Fatalf, and propagate that error so the HTTP request fails with "
        "500 instead of the whole process exiting. Output the updated "
        "llm_orchestrator.go and a modelfile_test.go covering single files, split files "
        "and an empty directory.",
        ("llm_orchestrator.go", "modelfile_test.go"),
    ),
]

FILE_HEADER = re.compile(r"^=== FILE:\s*[`*]*([\w./-]+?)[`*]*\s*$")
FENCE_OPEN = re.compile(r"^```go\s*$")
FENCE_CLOSE = re.compile(r"^```\s*$")


def extract_files(response: str) -> dict[str, str]:
    """Return {filename: content} for each '=== FILE:' header followed by a ```go block.

    Only the first code block after a header counts; blocks without a header are ignored.
    """
    files: dict[str, str] = {}
    name: str | None = None
    lines: list[str] | None = None
    for line in response.splitlines():
        if lines is not None:
            if FENCE_CLOSE.match(line):
                files[name] = "\n".join(lines) + "\n"
                name, lines = None, None
            else:
                lines.append(line)
            continue
        if m := FILE_HEADER.match(line):
            name = pathlib.PurePath(m.group(1)).name
        elif name is not None and FENCE_OPEN.match(line):
            lines = []
    return files


def count_results(test_output: str) -> tuple[int, int]:
    """Count '--- PASS' and '--- FAIL' lines (subtests included) in go test -v output."""
    passed = len(re.findall(r"^\s*--- PASS", test_output, re.MULTILINE))
    failed = len(re.findall(r"^\s*--- FAIL", test_output, re.MULTILINE))
    return passed, failed


def git_show(path: str) -> str:
    return subprocess.run(
        ["git", "-C", str(REPO), "show", f"{PINNED_REV}:scripts/{path}"],
        check=True, capture_output=True, text=True,
    ).stdout


def ask(url: str, prompt: str, thinking: bool) -> dict:
    body = {"messages": [{"role": "user", "content": prompt}], "max_tokens": 12000, "seed": 42}
    if not thinking:
        body["chat_template_kwargs"] = {"enable_thinking": False}
    req = urllib.request.Request(
        url + "/v1/chat/completions",
        data=json.dumps(body).encode(),
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(req, timeout=3600) as resp:
        return json.load(resp)


def go(workdir: pathlib.Path, *args: str) -> subprocess.CompletedProcess:
    env = os.environ | {"GOFLAGS": "-mod=mod", "GOPROXY": "off"}
    return subprocess.run(["go", *args], cwd=workdir, env=env, capture_output=True, text=True, timeout=600)


def evaluate(workdir: pathlib.Path, response: str, task: Task) -> dict:
    """Overlay the generated files on the pinned sources and run vet and tests."""
    for f in PINNED_FILES:
        (workdir / f).write_text(git_show(f))
    generated = extract_files(response)
    for name, content in generated.items():
        (workdir / name).write_text(content)

    vet = go(workdir, "vet", ".")
    test = go(workdir, "test", "-race", "-count=1", "-v", ".")
    passed, failed = count_results(test.stdout)
    (workdir / "result.txt").write_text(vet.stderr + vet.stdout + test.stderr + test.stdout)
    return {
        "files": sorted(generated),
        "missing": [f for f in task.expected_files if f not in generated],
        "vet_ok": vet.returncode == 0,
        "test_ok": test.returncode == 0,
        "pass": passed,
        "fail": failed,
    }


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("models", nargs="+", help="model names from models.yaml, e.g. qwen4-35b qwen38-27b")
    ap.add_argument("--orchestrator", default="http://127.0.0.1:8082")
    ap.add_argument("--out", type=pathlib.Path,
                    default=pathlib.Path.home() / ".cache/llm-local/compare" / time.strftime("%Y%m%d-%H%M%S"))
    ap.add_argument("--thinking", action="store_true", help="keep the model's thinking setting (default: disable per request)")
    args = ap.parse_args()

    source = git_show("llm_orchestrator.go")
    todo = subprocess.run(["git", "-C", str(REPO), "show", f"{PINNED_REV}:TODO.md"],
                          check=True, capture_output=True, text=True).stdout

    print(f"results: {args.out}")
    print(f"{'model':<14} {'task':<12} {'tok':>6} {'tg t/s':>7} {'pp t/s':>7} {'drafts':>9} "
          f"{'vet':>4} {'test':>5} {'pass':>4} {'fail':>4}  missing")
    for model in args.models:
        url = f"{args.orchestrator.rstrip('/')}/{model}"
        for task in TASKS:
            workdir = args.out / model / task.name
            workdir.mkdir(parents=True, exist_ok=True)
            prompt = (f"{task.prompt}\n\n{FORMAT}\n\n=== llm_orchestrator.go\n```go\n{source}\n```\n\n"
                      f"=== TODO.md\n{todo}\n")
            try:
                r = ask(url, prompt, args.thinking)
            except urllib.error.URLError as e:
                # A failed model load (e.g. CUDA OOM) fails every task, so skip the model.
                print(f"{model:<14} {task.name:<12} request failed: {e}; skipping {model}, "
                      "see the orchestrator journal", flush=True)
                break
            content = r["choices"][0]["message"].get("content") or ""
            (workdir / "response.md").write_text(content)
            t = r["timings"]
            result = evaluate(workdir, content, task)
            drafted, accepted = t.get("draft_n", 0), t.get("draft_n_accepted", 0)
            meta = {"model": model, "task": task.name, "finish_reason": r["choices"][0].get("finish_reason"),
                    "gen_n": t["predicted_n"], "tg_tps": round(t["predicted_per_second"], 1),
                    "pp_tps": round(t["prompt_per_second"], 1), "draft_n": drafted, "accepted": accepted, **result}
            (workdir / "meta.json").write_text(json.dumps(meta, indent=2))
            drafts = f"{accepted / drafted:.0%}" if drafted else "-"
            print(f"{model:<14} {task.name:<12} {meta['gen_n']:>6} {meta['tg_tps']:>7} {meta['pp_tps']:>7} "
                  f"{drafts:>9} {'ok' if result['vet_ok'] else 'FAIL':>4} {'ok' if result['test_ok'] else 'FAIL':>5} "
                  f"{result['pass']:>4} {result['fail']:>4}  {' '.join(result['missing']) or '-'}", flush=True)


if __name__ == "__main__":
    main()
