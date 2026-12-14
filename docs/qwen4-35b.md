# Qwen4-35B-A3B

Notes from setting up and evaluating Qwen4-35B-A3B (released 2026-12-04,
Apache 2.0) on nostromo, 2026-12-07/08. Goal: a faster coding model than
`qwen38-27b` that fits next to the desktop.

Hardware: Ryzen 7 5800X, 32 GB DDR4-3200, RTX 5070 Ti 16 GB. X and the
desktop use about 1.5 GB VRAM.

## Model

- MoE: 35B total, ~3B active per token, 256 experts, hybrid linear and
  sparse attention, 1M context, vision input (not used here).
- Engram: per-layer n-gram embedding table (`per_layer_token_embd`,
  20.5B values). In every Unsloth quant it is the second GGUF shard
  (`-00002-of-00002.gguf`, IQ4_NL, 11.5 GB). llama.cpp loads it
  automatically from the split; `--ple <file>` swaps in a table of another
  precision (see `engram/README.md` in the HF repo).
- MTP: built-in multi-token-prediction head (`blk.*.nextn.*` tensors),
  used for speculative decoding without a separate draft model.
- Reasoning levels: `xhigh`, `high` (default), `low`, `off`.

## Requirements

- llama.cpp with ggml-org/llama.cpp#33626 (merged 2026-12-03). Tested with
  build 13079 (`b8d5e84`) from the AUR package `llama.cpp-cuda-git`. The
  previous `llama.cpp-cuda` (b10733) cannot load the model.
- Quant: `UD-IQ4_XS` from `unsloth/Qwen4-35B-A3B-GGUF`, 32 GB on disk
  (20.5 GB weights + 11.5 GB engram).
- Orchestrator / `serve.sh` options added for this model: `min_p`,
  `presence_penalty`, `override_tensor`, `lazy_mode`, `spec_type`,
  `spec_draft_n_max`, `reasoning`.
- `serve.sh` sorts the `.gguf` files so split models start from shard 1.

## Pitfalls

- `reasoning_effort: off` (via `--chat-template-kwargs` or
  `--reasoning-effort`) makes every request fail with a Jinja exception
  (`Conflicting thinking settings: enable_thinking=true with
  reasoning_effort=off`). Use `reasoning: off` (`--reasoning off`) or
  per request `chat_template_kwargs: {"enable_thinking": false}`.
  `reasoning_effort: low/high` works.
- `--lazy-mode on` needs mmap (`mmap: true`), otherwise the engram is
  loaded into RAM. llama.cpp warns that CPU overrides with mmap may be
  slower; `--load-mode none` was not tested for that reason.
- `min_p` must be set explicitly to 0.0 (llama.cpp default is 0.05), and
  `repeat_penalty` to 1.0, since `buildArgs` always passes it.
- German answers contain invented words and mixed-language fragments
  (e.g. "aktuelllebenden", "repeatet", single Chinese tokens), with both
  IQ4_XS and Q4_K_XL and also with `presence_penalty` 0.0. Thinking and
  interim messages are English anyway, so opencode is set to answer in
  English (`~/.config/opencode/AGENTS.md`).

## Final configuration

    llama-server --model ~/models/qwen4/UD-IQ4_XS/Qwen4-35B-A3B-UD-IQ4_XS-00001-of-00002.gguf \
      -ngl 999 --ctx-size 65536 -t 8 --parallel 1 \
      --temp 1.0 --top-p 0.95 --top-k 20 --min-p 0.0 --presence-penalty 0.0 --repeat-penalty 1.0 \
      --cache-type-k q8_0 --cache-type-v q8_0 --flash-attn on --jinja \
      --load-mode mmap --lazy-mode on -ot per_layer_token_embd=CPU --n-cpu-moe 20 \
      --spec-type draft-mtp --spec-draft-n-max 2

Thinking is on (template default, effort `high`). Sampling is the thinking
preset from the Qwen4 model card. `presence_penalty` 1.5 (first tried, from
the Qwen3.5/3.6 general preset) caused mixed-language words in German
answers, as the card warns for high values. With 0.0, three docs-research
runs were all correct without loops; language glitches became rarer but
did not disappear.

### Why thinking is on

The first setup used `reasoning: off` with the non-thinking preset
(temp 0.7, top_p 0.8). In an opencode docs-research run
(`scripts/bench/opencode_docs_research.md`) the model then got stuck in
tool-call loops: ~45 near-identical `curl | jq | grep -B <n>` calls, four
compactions, ~11 min and a partly wrong answer. opencode's doom_loop guard
did not fire because the calls differed in one number. With thinking on
and nothing else changed (MTP, lazy mode), the loops were gone, all
answers were correct, and the run took about half the time of an earlier
thinking run without MTP (9:14 min).

For short coding tasks, thinking can still be turned off per request with
`chat_template_kwargs: {"enable_thinking": false}`.

## Measurements

All with the desktop running. Everything except the last MTP table was
measured with reasoning off and the non-thinking preset.

### `--n-cpu-moe` at 64k context (llama-bench, no MTP, single run)

| n_cpu_moe | peak VRAM | free | pp512 | tg64 |
|---|---|---|---|---|
| 22 | 12,865 MiB | 3.4 GB | 797 t/s | 64.5 t/s |
| 18 | 14,601 MiB | 1.7 GB | 1,080 t/s | 70.4 t/s |
| 17 | 15,017 MiB | 1.3 GB | 1,069 t/s | 72.6 t/s |
| 16 | 15,431 MiB | 0.9 GB | 1,194 t/s | 75.1 t/s |
| 15 | 15,862 MiB | 0.4 GB | 1,164 t/s | 74.7 t/s |
| 12 | OOM (KV cache) | | | |

The MTP head needs about 1 GB extra, so with MTP 20 is the value that
keeps 1-2 GB free.

### Without MTP (llama-bench, n_cpu_moe 18, 3 runs)

| depth | pp512 | tg128 |
|---|---|---|
| 8k | 1,179 ± 29 t/s | 76.3 ± 0.7 t/s |
| 32k | 1,128 ± 17 t/s | 74.8 ± 0.3 t/s |
| 64k | 1,085 ± 8 t/s | 72.5 ± 0.1 t/s |

### MTP (llama-server, Go code prompt, 384 tokens, mean of 2 runs)

| setup | 8k | 32k | 64k | accepted drafts | peak VRAM |
|---|---|---|---|---|---|
| no MTP, ncmoe 18 | 71.3 t/s | 70.4 t/s | 68.0 t/s | - | 14,439 MiB |
| n-max 1, ncmoe 18 | 86.9 t/s | 86.9 t/s | 83.8 t/s | 92-96 % | 15,453 MiB |
| n-max 2, ncmoe 18 | 100.8 t/s | 99.2 t/s | 95.1 t/s | 84-92 % | 15,483 MiB |
| n-max 2, ncmoe 20 | 93.6 t/s | 94.3 t/s | 91.5 t/s | 85-90 % | 14,623 MiB |
| n-max 3, ncmoe 20 | 100.0 t/s | 97.9 t/s | 96.0 t/s | 82-85 % | 14,703 MiB |

Prompt processing in the server (whole prompt from 0): ~840 t/s with
ncmoe 18, ~765 t/s with ncmoe 20, i.e. ~85 s until the first token at 64k.
The acceptance rates are optimistic: the task (a unit test for code in the
prompt) is very predictable. n-max 2 was kept over 3 since 3 wastes more
drafts and will likely lose on less predictable code.

### MTP with thinking (final configuration, ncmoe 20, n-max 2)

| 8k | 32k | 63k | accepted drafts | idle VRAM |
|---|---|---|---|---|
| 82.0 t/s | 76.0 t/s | 74.3 t/s | 63-69 % | 14,969 MiB |

Sampling at temp 1.0 is less predictable, so fewer drafts are accepted;
MTP still gains ~10-15 % over no MTP. 64k is 63k here: a full
65,536-token prompt plus template and output does not fit the context.

### UD-Q4_K_XL (entry `qwen4-35b-q4kxl`)

Kept next to IQ4_XS to compare quality. Only shard 1 (24.7 GB) was
downloaded; shard 2 (engram) is byte-identical to the IQ4_XS one (same
Hugging Face hash) and is a hardlink, so deleting `UD-IQ4_XS/` is safe.

llama-bench at 64k, no MTP, desktop at ~2.2 GB VRAM (IQ4_XS for comparison):

| n_cpu_moe | Q4_K_XL peak VRAM | pp512 | tg64 | IQ4_XS peak VRAM | pp512 | tg64 |
|---|---|---|---|---|---|---|
| 20 | OOM | | | 14,472 MiB | 1,024 t/s | 65.1 t/s |
| 22 | OOM | | | | | |
| 24 | 15,466 MiB | 862 t/s | 56.5 t/s | | | |
| 26 | 14,358 MiB | 829 t/s | 53.0 t/s | 11,948 MiB | 957 t/s | 58.2 t/s |
| 28 | 13,204 MiB | 785 t/s | 50.5 t/s | | | |

llama-server with MTP n-max 2, thinking and the final sampling:

| setup | 8k | 32k | 64k | pp | accepted drafts | peak VRAM |
|---|---|---|---|---|---|---|
| IQ4_XS, ncmoe 20 | 80.2 t/s | 84.8 t/s | 78.7 t/s | ~750 t/s | 66-72 % | 15,354 MiB |
| Q4_K_XL, ncmoe 26 | 69.2 t/s | 67.0 t/s | 66.6 t/s | ~530 t/s | 70-74 % | 15,318 MiB |
| Q4_K_XL, ncmoe 28 | 64.9 t/s | 61.9 t/s | 61.7 t/s | ~500 t/s | 65-72 % | 14,190 MiB |

n-max 1 vs 2 with thinking (2026-12-14, 8k/32k/64k; the Q4_K_XL n-max 2
row is the run above):

| setup | n-max 1 | n-max 2 |
|---|---|---|
| IQ4_XS, ncmoe 20 | 75.6 / 80.1 / 78.2 t/s, 78-81 % | 83.2 / 87.5 / 80.8 t/s, 66-72 % |
| Q4_K_XL, ncmoe 26 | 64.9 / 64.0 / 61.2 t/s, 78-82 % | 69.2 / 67.0 / 66.6 t/s, 70-74 % |

n-max 1 accepts more drafts but gains less per step; n-max 2 stays.
Peak VRAM reached 15.75-15.85 GB (desktop ~2.4 GB idle), leaving only
~0.5 GB; raise `n_cpu_moe` by one if loading runs out of memory.

At the same VRAM headroom, Q4_K_XL is ~15-20 % slower in generation and
~30 % slower in prompt processing. In the docs-research benchmark it seemed
slightly more careful, but both are close; the research path the model
takes matters more than the quant. Both entries are kept for now.

`hf download` keeps the repo's quant subfolders, so both entries set
`download_dir: ~/models/qwen4` for `scripts/download.sh`. A dry run
(`hf download ... --dry-run`) finds all files present for both entries,
including the hardlinked shard 2, so nothing is downloaded again.

RAM: "used" stayed unchanged; expert weights and the engram live in the
page cache via mmap.

### Coding comparison with qwen38-27b

Three tasks on `scripts/llm_orchestrator.go`, both models without thinking,
one run each, generated code checked with `go vet` and `go test -race`:
`qwen38-27b` ran with `-c 32768` instead of its `models.yaml` value of
102400, which does not fit next to the desktop (CUDA OOM on the KV cache).

| task | Qwen4-35B-A3B | Qwen3.8-27B |
|---|---|---|
| serverLauncher interface + fake + tests | complete, 7 tests pass after a one-line type fix | no fake, no tests; same type error |
| buildArgs table tests | 16/16 pass | 4 failures (assumed no `--load-mode`) |
| findModelFile picks shard 1, HTTP 500 instead of exit | 10/10 after adding two missing imports | 3/3 pass, fewer tests |
| generation speed | ~96 t/s | ~49 t/s |
| prompt processing | ~750 t/s | ~2,020 t/s |

Both models fell back to a later shard when shard 1 is missing in the
third task, which the task ruled out.

Tool calling through the orchestrator works (3/3 well-formed `tool_calls`).

## Reproducing

The numbers above were measured with early versions of the scripts in
`scripts/bench/`; rerunning them gave the same results within a few percent.

    # pick n_cpu_moe (stop the orchestrator first)
    scripts/bench/sweep_vram.sh ~/models/qwen4/UD-IQ4_XS/Qwen4-35B-A3B-UD-IQ4_XS-00001-of-00002.gguf \
        22 20 18 16 -- -ctk q8_0 -ctv q8_0 -lm mmap -lzm on -ot per_layer_token_embd=CPU
    # speed and MTP acceptance at 8k/32k/64k through the orchestrator
    scripts/bench/bench_server.py http://127.0.0.1:8082/qwen4-35b
    # coding comparison (models must fit with their models.yaml settings)
    scripts/bench/compare_coding.py qwen4-35b qwen38-27b

## Open questions

- Coding comparison with qwen38-27b with thinking enabled on both.
- MTP acceptance in real opencode sessions.
- VRAM headroom dropped to ~0.5 GB; re-run `sweep_vram.sh` if OOMs appear.
- Not tested: `--moe-cache-mib`, larger `--ubatch-size` for faster prompt
  processing, `--load-mode none`.
