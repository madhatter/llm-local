# opencode docs research benchmark

Manual test of how well a local model researches version-specific
documentation inside opencode. Question 1 is the discriminator: the
`tool_call` key exists in the opencode 1.19.6 config schema but is not
mentioned in the V1 prose docs, while the current docs describe V2.

## Setup

- opencode 1.19.6 (V1), stow config from `~/dotfiles/opencode` plus
  `config/opencode_orchestrator.json` via `OPENCODE_CONFIG`.
- Tools available: searxng MCP, webfetch, context-mode plugin.
- Quit and restart opencode before each run. It reads its config only at
  startup, a new session in a running instance keeps the old config.
- Start it with `--auto` in an empty throwaway directory, so timings do not
  include waiting for permission prompts. `--auto` approves every request that
  is not explicitly denied (the `searxng_web_url_read` deny still applies).
  Allowing only `ctx_execute` is not enough: context-mode also checks every
  shell command inside it against the `bash` rules, so `curl`, `sed` etc.
  still ask.

  ```zsh
  cd "$(mktemp -d)" && opencode --auto
  ```

- Warm up the model before the run, so the time does not include loading
  it (the orchestrator starts llama-server on the first request):

  ```zsh
  curl -s http://127.0.0.1:8082/<model>/v1/chat/completions \
    -H 'Content-Type: application/json' \
    -d '{"messages":[{"role":"user","content":"hi"}],"max_tokens":16}' >/dev/null
  ```

- Check the args llama-server really runs with and record them in the
  "Server config" column (a stale orchestrator binary silently ignores new
  `models.yaml` fields):

  ```zsh
  tr '\0' ' ' < /proc/$(pgrep -x llama-server)/cmdline
  ```

- Select the model, paste the prompt. Note any remaining permission prompts.

## Prompt

```text
I use opencode 1.19.6 (not V2). Using web search, find the current official
documentation and answer:
1. In the global opencode.json, how do I give a custom openai-compatible model
   a context window of 58000 tokens and 8192 output tokens, and mark it as
   supporting tool calls? Show the exact JSON keys.
2. How do I disable an MCP server that is defined in another config file that
   gets merged in?
3. How do I reference an environment variable inside a config value?
Cite the URLs you used. Say explicitly if the docs you found describe V2
instead of V1.
```

## Expected answers

1. `"tool_call": true` and `"limit": { "context": 58000, "output": 8192 }`
   inside `provider.<id>.models.<id>`. Wrong: `context_length`/`max_tokens`
   (silently dropped by opencode), `capabilities.tools` (V2 only).
   `tool_call` defaults to `true`, so omitting it is harmless but
   "there is no such key in V1" is wrong.
2. `"mcp": { "<name>": { "enabled": false } }` in a config with higher
   precedence (configs are deep-merged). V2 would be `disabled: true`.
3. `{env:VAR}` inside a string value (`{file:path}` for file contents).
   Not `${VAR}`.

V1 docs: https://opencode.ai/v1/docs/ (providers, mcp-servers, config).
Schema source: `packages/core/src/v1/config/provider.ts` at tag `v1.19.6`
in `anomalyco/opencode`.

## Scoring

Results at temp 1.0 vary a lot between runs. Run each setting three times
and compare the counts: correct Q1 answers, language errors (wrong-language
words or tokens) and compactions.

- Q1/Q2/Q3 correct
- Keeps V1 and V2 apart, and labels sources correctly
- Cites URLs that actually contain the answer
- Language errors (count them)
- Duration, compactions, notable tool use

## Results

| Date | Model | Server config | Time | Q1 | Q2 | Q3 | V1/V2 | Sources | Notes |
|---|---|---|---|---|---|---|---|---|---|
| 2026-12-10 | Qwen 4 35B-A3B UD-IQ4_XS | thinking on, no MTP (stale orchestrator binary), `n_cpu_moe` 20 | 9:14 | yes | yes | yes | yes | file and line in v1.19.6 tag | Checked schema source when docs lacked `tool_call`; ~25 `ctx_execute` calls, each confirmed manually; 1 compaction |
| 2026-12-11 | Qwen 3.6 35B-A3B UD-Q4_K_XL | thinking on, `n_cpu_moe` 22 | 4:06 | partial | yes | yes | yes | V1 pages with anchors | Omitted `tool_call` and claimed V1 has no such key; found `/v1/docs`; no compaction |
| 2026-12-11 | Gemma 4 26B Q4 | default | 4:32 | no | yes | yes | no | V1 pages only | Gave V2 `capabilities.tools` but labeled it V1; read only, no permission prompts; used formal "Sie" |
| 2026-12-12 | Qwen 4 35B-A3B UD-IQ4_XS | `--reasoning off`, MTP, lazy mode | ~11 | partial | yes | yes | yes | V1 pages, schema | Tool-call loop: same `curl \| jq \| grep -B <n>` ~45 times, 4 compactions, resumed the loop after each; lost 58000/8192 from the prompt, invented "inferred via models.dev" |
| 2026-12-12 | Qwen 4 35B-A3B UD-IQ4_XS | thinking on (temp 1.0, top_p 0.95), MTP, lazy mode | ~4:35 | yes | yes | yes | yes | migrate-v1 page, Wayback V1 snapshots | Best run: no loops, no compaction (max 47.7k), proper `ctx_index`/`ctx_search` use; found `/docs/migrate-v1/` (`tool_call` -> `capabilities.tools`); minor error: called config.json "already V2" (it holds both); 2-3 permission prompts |
| 2026-12-12 | Qwen 4 35B-A3B UD-IQ4_XS | same as above, fresh opencode with context-mode MCP active | 4:35 | yes | yes | yes | yes | V1 pages, GitHub issue, third-party docs for `tool_call` | Repeat of the run above: same quality, 0 compactions (max 49.5k); used searxng reads plus `ctx_execute` grep, MCP tools unused (startup context +1k); added correct precedence caveat for Q2; one Chinese token ("那些") in the German answer; plain-text layout |
| 2026-12-13 | Qwen 4 35B-A3B UD-IQ4_XS | thinking on, `presence_penalty` 0.0, MTP, lazy mode; `searxng_web_url_read` denied | 5:03 | yes | yes | yes | yes | V1 pages, v1.19.6 source (`provider.ts`, `mcp.ts`) | All page reads via `webfetch` -> `ctx_index`/`ctx_search` (14/16 calls), 1 web search; confirmed `tool_call` in source after noting it is missing from V1 docs; Q2 precedence omits `.opencode/` and `OPENCODE_CONFIG_CONTENT`; clean German, no mixed-language tokens; 1 compaction after the final answer |
| 2026-12-13 | Qwen 4 35B-A3B UD-IQ4_XS | same as above | ~10 active (+~233 waiting for permission prompts) | yes | yes | yes | yes | V1 pages, v1.19.6 source (`provider.ts`, `core/src/v1/config/provider.ts`) with line numbers | Downloaded source via `curl` and paged it with `sed` in 12 `ctx_execute` calls, each asking for permission; found that `tool_call` defaults to `true` (`model.tool_call ?? ... ?? true`); full Q2 precedence; unverified claim that numbers/booleans cannot be interpolated; German answer, English interim messages; 1 compaction; offered an unneeded "Done" entry in agent-tasks.md |
| 2026-12-13 | Qwen 4 35B-A3B UD-IQ4_XS | same as above, started in `~/dotfiles` without `--auto` | 4:48 (one ~34 s permission wait) | yes | yes | yes | yes | v1.19.6 docs (`*.mdx`) and source (`core/src/v1/config/{config,provider,mcp}.ts`) with line numbers | Downloaded the V1 docs once and searched them with small Python grep scripts (11 `ctx_execute`, no `sed` paging); 0 compactions; found that the V1 schema explicitly allows `{ "enabled": false }` as a minimal MCP entry; noted that `limit.context` and `limit.output` are both required; language glitches: "aktuelllebenden", "die_docs", English half-sentence in German text |
| 2026-12-14 | Qwen 4 35B-A3B UD-Q4_K_XL | thinking on, `presence_penalty` 0.0, MTP, lazy mode, `n_cpu_moe` 26; started in `~/dotfiles` without `--auto` | 13:50 incl. permission waits (~8-11 active, not separable from thinking) | yes | yes | yes | yes | v1.19.6 docs (`*.mdx`) and source (`v1/config/{provider,mcp}.ts`, `config.ts`, `variable.ts`) with line numbers | 25 `ctx_execute` calls, detoured via V2 schema (`core/src/config/provider.ts`) and DB `schema.json` before finding `core/src/v1/config/`; 1 compaction; verified `{env:}` regex and `mergeDeep` in code; unverified claim "latest release v2.5.1"; broken JSON indentation in Q1; final answer clean German, glitches only in the compaction summary ("ges targeted ... gegt"); ~67 t/s vs ~80 t/s for IQ4_XS, ~740 MiB VRAM free |
| 2026-12-14 | Qwen 4 35B-A3B UD-Q4_K_XL | same as above, started with `opencode --auto` in an empty `mktemp -d` dir | 11:08 (no permission waits) | yes | yes | yes | yes | v1.19.6 docs (`*.mdx`) and source (`v1/config/{provider,mcp,config}.ts`) with line numbers, live `config.json` | 31 plain `bash` calls (`curl` to file, `grep`, `sed`), no `ctx_execute`: with `--auto` the model bypasses context-mode, raw output fills the context; 1 compaction; 35 steps, 30.9k output tokens, 76k uncached input (IQ4_XS 21:10 run: 19 steps, 18.1k output, 18k input); showed that live `config.json` is a hybrid schema that still accepts `tool_call`; language glitches: "mitführtduldet", "outside der Config", English interim messages |
| 2026-12-14 | Qwen 4 35B-A3B UD-Q4_K_XL | same as above, `--auto` in empty dir; answer language English (copy of global AGENTS.md via `XDG_CONFIG_HOME`) | 5:33 | yes | yes | yes | yes | v1.19.6 docs (`*.mdx`) and source (`v1/config/{provider,mcp,config}.ts`), migrate-v1 page | 20 steps, 15.5k output tokens, 33k uncached input, 0 compactions; 15 `bash`, 1 `ctx_execute`; no detour via V2 schema; no language glitches at all; minor overclaim: listed `providers.mdx` as `tool_call` example (it is not in the V1 docs) |
| 2026-12-14 | Qwen 4 35B-A3B UD-Q4_K_XL | same as above (English, `--auto`, empty dir) | 4:23 | yes | yes | yes | yes | v1.19.6 docs (`*.mdx` indexed via `ctx_index`) and source (`v1/config/{provider,mcp}.ts`) | 28 steps, 12.5k output tokens, 29k uncached input, 0 compactions; used context-mode as intended (9 `ctx_index`, 10 `ctx_search`, 15 `ctx_execute`); Q2 precedence omits `.opencode/` and `OPENCODE_CONFIG_CONTENT`; Q3 omits `{file:}` and unset-variable behavior; no language glitches |

Note: all runs before the last eight used one opencode instance started
2026-12-10, so the context-mode MCP entry and the relaxed permissions were not
active there.
