# TODO: Orchestrator restructuring

Goal: turn `scripts/llm_orchestrator.go` into a testable Go project without
changing its runtime behavior. Work through the phases in order; every step
should leave the service buildable and running.

## Phase 0: Finish and ship the current fix

- [x] Review the current diff (idle timeout, `inFlight`, locking)
  - `stopOnce` removed, `stopServer()` is called with `serverMu` held everywhere
  - `inFlight` is incremented before `startServer()` and decremented via `defer`
  - Shutdown handler takes `serverMu` before `stopServer()`
- [x] `go vet ./...` and `go build -race` without findings
- [x] Commit
- [x] Build, `systemctl --user restart llm-orchestrator`, verify (done on nostromo, 2026-12-06):
  - Model unloads after 15 min idle (`journalctl --user -u llm-orchestrator`, `nvidia-smi`)
  - Switching models stops the previous `llama-server`
  - A generation longer than 15 min is not killed
    (verified with a temporarily shortened `idleTimeout`: the idle checker
    skipped a tick while a request was in flight, then stopped the server
    once `inFlight` dropped back to 0; reverted afterwards)

## Phase 1: Move global state into a struct

- [x] Introduce `type Orchestrator struct` holding `mu`, `currentModel`,
      `serverProcess`, `serverExited`, `status`, `models`, `defaultModel`,
      `lastActivity`, `inFlight`
- [x] Turn functions into methods: `startServer`, `stopServer`, `waitReady`,
      `serverHasExited`, `setStatus`, `resolveModel`, `handler`
- [x] Move the idle checker loop into a method, e.g. `(o *Orchestrator) runIdleChecker(ctx)`
- [x] `main()` only builds the orchestrator, registers signals and starts HTTP
- [x] `go build -race` and `go vet ./...` clean
- [x] No behavior change: build, restart, smoke test, commit (verified on nostromo, 2026-12-06)

## Phase 2: Make external dependencies injectable

- [x] Process launcher interface so tests do not start `llama-server`:
  ```go
  type serverLauncher interface {
      Launch(cfg modelConfig) (serverHandle, error)
  }
  ```
  - Real implementation wraps `exec.Command("llama-server", ...)`
  - Fake implementation records launch/stop calls and can simulate failures
- [x] Readiness check injectable (currently polls `/health` on port 18888)
- [x] Clock injectable (`now func() time.Time`) and `idleTimeout` / ticker
      interval as fields, so tests do not wait 15 minutes
- [x] Upstream address as a field instead of the `sharedPort` constant,
      so tests can point it at an `httptest.Server`

## Phase 3: Tests

Regression tests for the bugs found on 2026-12-04 first:

- [ ] `stopServer()` twice in a row works (former `stopOnce` bug)
- [ ] Switching models stops the old server before launching the new one
- [ ] Idle checker does not stop while `inFlight > 0`
- [ ] Idle checker stops after the timeout when `inFlight == 0`
- [ ] Request arriving right after the timeout is not proxied to a stopped server

Then the rest:

- [ ] `resolveModel` / `stripPrefix` table tests
- [ ] `buildArgs` table tests (pointer fields like `TopK`, `Mmap`, `NCPUMoe`)
- [ ] `loadConfig` / `mergeServe` with OS overlay, using `t.TempDir()`
- [ ] Launch failure (e.g. CUDA OOM) returns HTTP 500 and resets status
- [ ] Run everything with `go test -race ./...`

## Phase 4: Project layout

Target:

```
llm-local/
├── cmd/llm-orchestrator/main.go   # flags, signals, wiring
├── internal/orchestrator/
│   ├── orchestrator.go            # lifecycle, idle checker
│   ├── handler.go                 # HTTP routing, proxy
│   ├── config.go                  # YAML loading, mergeServe, buildArgs
│   └── *_test.go
├── go.mod
└── Makefile
```

- [ ] Move `go.mod` / `go.sum` from `scripts/` to the repo root, rename module
      (currently `llm_orchestrator`)
- [ ] Replace `gopkg.in/yaml.v3` (archived 2025-04-01, unmaintained) with the
      maintained drop-in `go.yaml.in/yaml/v3` (only the import path changes)
- [ ] Decode `models.yaml` with `KnownFields(true)` so unknown fields fail
      loudly (a stale binary silently ignored the new qwen4 fields). Add
      `download_dir` (only used by `download.sh`) to the struct first.
- [ ] Config path: `loadConfig()` currently derives `models.yaml` from the
      binary location (`<binary dir>/../models.yaml`). Moving the binary breaks
      this. Replace with a `-config` flag (default: repo `models.yaml`) or an
      environment variable set in the systemd unit
- [ ] Update `systemd/llm-orchestrator.service` and the installed copy in
      `~/.config/systemd/user/`, then `systemctl --user daemon-reload`
- [ ] Update `.gitignore` (currently ignores `scripts/llm_orchestrator`)
- [ ] Update README build instructions

## Phase 5: Reproducible builds

Background: on 2026-12-04 the running binary (built 2026-11-23 14:38) did not
match the source (modified 21:09), which made debugging misleading.

- [ ] `Makefile` with `test`, `build`, `install` targets; `install` runs
      tests, builds and restarts the user service
- [ ] Embed version info and log it on startup (`go version -m` already shows
      `vcs.revision` / `vcs.modified`; log them via `runtime/debug.ReadBuildInfo`)

## Phase 6: Deferred features (after restructuring)

- [ ] Request logging in the handler: `METHOD path -> model, realPath`
- [ ] Metadata allowlist: only inference endpoints
      (`/v1/chat/completions`, `/v1/completions`, `/v1/embeddings`,
      `/v1/responses`, `/completion`, ...) trigger a model load. While no model
      is loaded, answer `/v1/models` statically and `/health`, `/props` etc.
      with 503. Background: Hermes gateway startup loaded the 27B model
      without sending any inference request.
  - Check loaded state via the atomic `status`, not `serverMu` (held during loads)
  - `/v1/models` id must match what clients expect (Hermes uses the `.gguf` path)
- [ ] Backoff on repeated launch failures (on 2026-12-03 a CUDA OOM caused
      36 restart attempts within ~6 minutes)
- [ ] VRAM headroom for the desktop: lower `ctx_size` for `qwen38-27b`
      (currently 102400) or select model by free VRAM (see `vram_probe.sh`)
