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
- Start it with `ctx_execute` allowed for this instance only, so timings do
  not include waiting for permission prompts (the config itself stays
  unchanged):

  ```zsh
  OPENCODE_CONFIG_CONTENT='{"permission":{"ctx_execute":"allow","ctx_batch":"allow"}}' opencode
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

Note: all runs except the last one used one opencode instance started
2026-12-10, so the context-mode MCP entry and the relaxed permissions were not
active there.
