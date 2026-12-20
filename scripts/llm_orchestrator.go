package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

type serveConfig struct {
	Host            string   `yaml:"host"`
	Port            int      `yaml:"port"`
	NGPULayers      int      `yaml:"n_gpu_layers"`
	CtxSize         int      `yaml:"ctx_size"`
	Threads         int      `yaml:"threads"`
	Temp            float64  `yaml:"temp"`
	TopP            float64  `yaml:"top_p"`
	TopK            *int     `yaml:"top_k"`
	RepeatPenalty   float64  `yaml:"repeat_penalty"`
	CacheTypeK      string   `yaml:"cache_type_k"`
	CacheTypeV      string   `yaml:"cache_type_v"`
	FlashAttn       bool     `yaml:"flash_attn"`
	Jinja           bool     `yaml:"jinja"`
	BatchSize       *int     `yaml:"batch_size"`
	UBatchSize      *int     `yaml:"ubatch_size"`
	ContBatching    bool     `yaml:"cont_batching"`
	Mmap            *bool    `yaml:"mmap"`
	NCPUMoe         *int     `yaml:"n_cpu_moe"`
	ReasoningEffort string   `yaml:"reasoning_effort"`
	MinP            *float64 `yaml:"min_p"`
	PresencePenalty *float64 `yaml:"presence_penalty"`
	OverrideTensor  []string `yaml:"override_tensor"`
	LazyMode        string   `yaml:"lazy_mode"`
	SpecType        string   `yaml:"spec_type"`
	SpecDraftNMax   *int     `yaml:"spec_draft_n_max"`
	Reasoning       string   `yaml:"reasoning"`
}

type modelConfig struct {
	Name     string      `yaml:"name"`
	Repo     string      `yaml:"repo"`
	Include  string      `yaml:"include"`
	LocalDir string      `yaml:"local_dir"`
	Default  bool        `yaml:"default"`
	Serve    serveConfig `yaml:"serve"`
}

type rootConfig struct {
	Models []modelConfig `yaml:"models"`
}

type Orchestrator struct {
	mu       sync.Mutex
	launcher serverLauncher
	handle   serverHandle

	currentModel string

	// true if the server is ready to accept requests; false if it is stopped or loading.
	checkReady func() (bool, error)

	// Read by /status without taking serverMu, which is held during model loads.
	status atomic.Pointer[statusResponse]
	// Last time the model was actively used (unix nanoseconds).
	lastActivity atomic.Int64
	// Number of in-flight proxied requests; idle stop is skipped while > 0.
	inFlight atomic.Int64

	models       map[string]modelConfig
	defaultModel string

	now            func() time.Time
	idleTimeout    time.Duration
	tickerInterval time.Duration

	upstreamAddress string
}

const sharedPort = 18888

// loadConfig reads models.yaml and an optional OS-specific overlay into o.models.
func (o *Orchestrator) loadConfig() {
	// Resolve the binary's absolute location so config paths work no matter
	// how the process was invoked (relative path, systemd, other CWD).
	exe, err := os.Executable()
	if err != nil {
		log.Fatalf("Cannot resolve executable path: %v", err)
	}
	scriptDir := filepath.Dir(exe)
	projectDir := filepath.Dir(scriptDir)

	baseFile := filepath.Join(projectDir, "models.yaml")
	osFile := filepath.Join(projectDir, "config", fmt.Sprintf("%s.yaml", runtime.GOOS))

	o.models = make(map[string]modelConfig)

	data, err := os.ReadFile(baseFile)
	if err != nil {
		log.Fatalf("Cannot read %s: %v", baseFile, err)
	}

	var cfg rootConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		log.Fatalf("Cannot parse %s: %v", baseFile, err)
	}

	for _, m := range cfg.Models {
		o.models[m.Name] = m
		if m.Default {
			o.defaultModel = m.Name
		}
	}

	if overlayData, err := os.ReadFile(osFile); err == nil {
		var overlay rootConfig
		if err := yaml.Unmarshal(overlayData, &overlay); err == nil {
			for _, om := range overlay.Models {
				if bm, ok := o.models[om.Name]; ok {
					bm.Serve = mergeServe(bm.Serve, om.Serve)
					o.models[om.Name] = bm
				}
			}
		}
	}
}

// mergeServe overlays non-zero fields from overlay onto base.
func mergeServe(base, overlay serveConfig) serveConfig {
	if overlay.Host != "" {
		base.Host = overlay.Host
	}
	if overlay.NGPULayers > 0 {
		base.NGPULayers = overlay.NGPULayers
	}
	if overlay.CtxSize > 0 {
		base.CtxSize = overlay.CtxSize
	}
	if overlay.Threads > 0 {
		base.Threads = overlay.Threads
	}
	if overlay.Temp > 0 {
		base.Temp = overlay.Temp
	}
	if overlay.TopP > 0 {
		base.TopP = overlay.TopP
	}
	if overlay.TopK != nil {
		base.TopK = overlay.TopK
	}
	if overlay.RepeatPenalty > 0 {
		base.RepeatPenalty = overlay.RepeatPenalty
	}
	if overlay.CacheTypeK != "" {
		base.CacheTypeK = overlay.CacheTypeK
	}
	if overlay.CacheTypeV != "" {
		base.CacheTypeV = overlay.CacheTypeV
	}
	if overlay.FlashAttn {
		base.FlashAttn = true
	}
	if overlay.Jinja {
		base.Jinja = true
	}
	if overlay.BatchSize != nil {
		base.BatchSize = overlay.BatchSize
	}
	if overlay.UBatchSize != nil {
		base.UBatchSize = overlay.UBatchSize
	}
	if overlay.ContBatching {
		base.ContBatching = true
	}
	if overlay.Mmap != nil {
		base.Mmap = overlay.Mmap
	}
	if overlay.NCPUMoe != nil {
		base.NCPUMoe = overlay.NCPUMoe
	}
	if overlay.ReasoningEffort != "" {
		base.ReasoningEffort = overlay.ReasoningEffort
	}
	if overlay.MinP != nil {
		base.MinP = overlay.MinP
	}
	if overlay.PresencePenalty != nil {
		base.PresencePenalty = overlay.PresencePenalty
	}
	if len(overlay.OverrideTensor) > 0 {
		base.OverrideTensor = overlay.OverrideTensor
	}
	if overlay.LazyMode != "" {
		base.LazyMode = overlay.LazyMode
	}
	if overlay.SpecType != "" {
		base.SpecType = overlay.SpecType
	}
	if overlay.SpecDraftNMax != nil {
		base.SpecDraftNMax = overlay.SpecDraftNMax
	}
	if overlay.Reasoning != "" {
		base.Reasoning = overlay.Reasoning
	}
	return base
}

// findModelFile returns the first .gguf file found in localDir, expanding a leading ~.
func findModelFile(localDir string) (string, error) {
	dir := filepath.Clean(localDir)
	if strings.HasPrefix(dir, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, dir[1:])
	}

	files, err := filepath.Glob(filepath.Join(dir, "*.gguf"))
	if err != nil || len(files) == 0 {
		return "", fmt.Errorf("no .gguf file found in %s", dir)
	}
	return files[0], nil
}

// Newer llama.cpp builds replaced --mmap/--no-mmap with --load-mode.
var hasLoadMode = sync.OnceValue(func() bool {
	out, _ := exec.Command("llama-server", "--help").CombinedOutput()
	return strings.Contains(string(out), "--load-mode")
})

// buildArgs assembles the llama-server command-line arguments for cfg.
func buildArgs(cfg modelConfig) []string {
	modelFile, err := findModelFile(cfg.LocalDir)
	if err != nil {
		log.Fatalf("Cannot find model file: %v", err)
	}

	s := cfg.Serve
	args := []string{
		"--model", modelFile,
		"--host", s.Host,
		"--port", fmt.Sprintf("%d", sharedPort),
		"-ngl", fmt.Sprintf("%d", s.NGPULayers),
		"--ctx-size", fmt.Sprintf("%d", s.CtxSize),
		"-t", fmt.Sprintf("%d", s.Threads),
		"--temp", fmt.Sprintf("%.2f", s.Temp),
		"--top-p", fmt.Sprintf("%.2f", s.TopP),
		"--repeat-penalty", fmt.Sprintf("%.2f", s.RepeatPenalty),
		"--parallel", "1",
	}

	if s.TopK != nil {
		args = append(args, "--top-k", fmt.Sprintf("%d", *s.TopK))
	}
	if s.CacheTypeK != "" {
		args = append(args, "--cache-type-k", s.CacheTypeK)
	}
	if s.CacheTypeV != "" {
		args = append(args, "--cache-type-v", s.CacheTypeV)
	}
	if s.FlashAttn {
		args = append(args, "--flash-attn", "on")
	}
	if s.Jinja {
		args = append(args, "--jinja")
	}
	if s.BatchSize != nil {
		args = append(args, "--batch-size", fmt.Sprintf("%d", *s.BatchSize))
	}
	if s.UBatchSize != nil {
		args = append(args, "--ubatch-size", fmt.Sprintf("%d", *s.UBatchSize))
	}
	if s.ContBatching {
		args = append(args, "--cont-batching")
	}
	if s.Mmap != nil {
		switch {
		case hasLoadMode() && !*s.Mmap:
			args = append(args, "--load-mode", "none")
		case hasLoadMode():
			args = append(args, "--load-mode", "mmap")
		case !*s.Mmap:
			args = append(args, "--no-mmap")
		default:
			args = append(args, "--mmap")
		}
	}
	if s.NCPUMoe != nil {
		args = append(args, "--n-cpu-moe", fmt.Sprintf("%d", *s.NCPUMoe))
	}
	if s.ReasoningEffort != "" {
		args = append(args, "--chat-template-kwargs", fmt.Sprintf(`{"reasoning_effort":"%s"}`, s.ReasoningEffort))
	}
	if s.MinP != nil {
		args = append(args, "--min-p", fmt.Sprintf("%.2f", *s.MinP))
	}
	if s.PresencePenalty != nil {
		args = append(args, "--presence-penalty", fmt.Sprintf("%.2f", *s.PresencePenalty))
	}
	for _, ot := range s.OverrideTensor {
		args = append(args, "-ot", ot)
	}
	if s.LazyMode != "" {
		args = append(args, "--lazy-mode", s.LazyMode)
	}
	if s.SpecType != "" {
		args = append(args, "--spec-type", s.SpecType)
	}
	if s.SpecDraftNMax != nil {
		args = append(args, "--spec-draft-n-max", fmt.Sprintf("%d", *s.SpecDraftNMax))
	}
	if s.Reasoning != "" {
		args = append(args, "--reasoning", s.Reasoning)
	}

	return args
}

// stopServer stops the current llama-server process, if any, escalating to
// SIGKILL if it doesn't exit within 10s, then resets the orchestrator's state
// to "stopped". Caller must hold o.mu.
func (o *Orchestrator) stopServer() {
	if o.handle != nil {
		log.Printf("Stopping server for '%s'...", o.currentModel)
		o.handle.Stop()
		select {
		case <-o.handle.Exited():
		case <-time.After(10 * time.Second):
			o.handle.Kill()
			<-o.handle.Exited()
		}
		log.Println("Server stopped, VRAM freed.")
	}
	o.handle = nil
	o.currentModel = ""
	o.setStatus("", "stopped")
}

// setStatus atomically publishes the current model and state for /status.
func (o *Orchestrator) setStatus(model, state string) {
	o.status.Store(&statusResponse{
		CurrentModel:  model,
		ServerRunning: state == "ready",
		State:         state,
	})
}

// serverHasExited reports whether the current handle's process has exited.
func (o *Orchestrator) serverHasExited() bool {
	select {
	case <-o.handle.Exited():
		return true
	default:
		return false
	}
}

// waitReady polls /health until the server is up, fails fast if the process dies.
func (o *Orchestrator) waitReady(exited <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()

	for {
		ready, _ := o.checkReady()
		if ready {
			return nil
		}

		select {
		case <-exited:
			return fmt.Errorf("llama-server exited during startup, check the orchestrator journal")
		case <-ctx.Done():
			return fmt.Errorf("server did not become ready in time")
		case <-time.After(1 * time.Second):
		}
	}
}

type serverHandle interface {
	Exited() <-chan struct{}
	Stop()
	Kill()
}

type realHandle struct {
	cmd    *exec.Cmd
	exited <-chan struct{}
}

// Exited returns a channel that is closed once the process has exited.
func (h *realHandle) Exited() <-chan struct{} {
	return h.exited
}

// Stop asks the process to terminate via SIGTERM.
func (h *realHandle) Stop() {
	if h.cmd.Process != nil {
		h.cmd.Process.Signal(syscall.SIGTERM)
	}
}

// Kill forcibly terminates the process via SIGKILL.
func (h *realHandle) Kill() {
	if h.cmd.Process != nil {
		h.cmd.Process.Kill()
	}
}

type serverLauncher interface {
	Launch(cfg modelConfig) (serverHandle, error)
}

type realLauncher struct{}

// Launch starts llama-server for cfg and returns a handle to the running process.
func (realLauncher) Launch(cfg modelConfig) (serverHandle, error) {
	args := buildArgs(cfg)
	cmd := exec.Command("llama-server", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to start llama-server: %w", err)
	}
	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		close(exited)
	}()
	return &realHandle{cmd: cmd, exited: exited}, nil
}

// startServer ensures modelName is the running server, (re)launching it via
// o.launcher if it isn't already active, and waits until it is ready.
func (o *Orchestrator) startServer(modelName string) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	if o.currentModel == modelName && o.handle != nil && !o.serverHasExited() {
		return nil
	}

	o.stopServer()

	cfg, ok := o.models[modelName]
	if !ok {
		return fmt.Errorf("model '%s' not found", modelName)
	}

	log.Printf("Starting server for '%s'...", modelName)
	handle, err := o.launcher.Launch(cfg)
	if err != nil {
		return err
	}
	o.handle = handle
	o.currentModel = modelName
	o.setStatus(modelName, "loading")

	if err := o.waitReady(handle.Exited()); err != nil {
		o.stopServer()
		return err
	}

	o.setStatus(modelName, "ready")
	log.Printf("Server for '%s' ready.", modelName)
	return nil
}

// resolveModel finds a configured model name within path, falling back to the default model.
func (o *Orchestrator) resolveModel(path string) string {
	for part := range strings.SplitSeq(strings.TrimPrefix(path, "/"), "/") {
		if _, match := o.models[part]; match {
			return part
		}
	}
	return o.defaultModel
}

// stripPrefix removes a leading /model/ segment from path, if present.
func stripPrefix(path, model string) string {
	idx := strings.Index(path, "/"+model+"/")
	if idx >= 0 {
		return path[idx+len(model)+2:]
	}
	idx = strings.Index(path, model+"/")
	if idx == 0 {
		return path[len(model)+1:]
	}
	return path
}

type statusResponse struct {
	CurrentModel  string `json:"current_model"`
	ServerRunning bool   `json:"server_running"`
	// One of: stopped, loading, ready, exited.
	State string `json:"state"`
}

type switchResponse struct {
	CurrentModel string `json:"current_model"`
	Message      string `json:"message"`
}

// handler serves /status and /switch/, and otherwise proxies requests to the
// active llama-server after making sure it is running.
func (o *Orchestrator) handler(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	if path == "/status" && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(o.status.Load())
		return
	}

	if strings.HasPrefix(path, "/switch/") && r.Method == http.MethodPost {
		modelName := strings.TrimPrefix(path, "/switch/")
		if err := o.startServer(modelName); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		o.lastActivity.Store(o.now().UnixNano())
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(switchResponse{
			CurrentModel: o.currentModel,
			Message:      fmt.Sprintf("Switched to '%s'", modelName),
		})
		return
	}

	// Count before startServer so the idle checker cannot stop the model
	// between startServer returning and the request being proxied.
	o.inFlight.Add(1)
	defer func() {
		o.inFlight.Add(-1)
		o.lastActivity.Store(o.now().UnixNano())
	}()

	modelName := o.resolveModel(path)
	realPath := stripPrefix(path, modelName)

	if err := o.startServer(modelName); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	o.lastActivity.Store(o.now().UnixNano())

	// realPath keeps its leading slash when no model prefix was stripped.
	upstream := fmt.Sprintf("%s/%s", o.upstreamAddress, strings.TrimPrefix(realPath, "/"))

	req, err := http.NewRequestWithContext(r.Context(), r.Method, upstream, r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	for k, vv := range r.Header {
		if k != "Host" {
			req.Header[k] = vv
		}
	}

	client := &http.Client{
		Transport: &http.Transport{
			DisableKeepAlives: false,
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	for k, vv := range resp.Header {
		if strings.ToLower(k) != "transfer-encoding" {
			for _, v := range vv {
				w.Header().Add(k, v)
			}
		}
	}

	w.WriteHeader(resp.StatusCode)

	var copyBuf []byte
	bufSize := 32 * 1024
	if r.Method == http.MethodGet {
		bufSize = 64 * 1024
	}

	buf := make([]byte, bufSize)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			flusher, ok := w.(http.Flusher)
			if !ok {
				copy(copyBuf, buf[:n])
				_, _ = w.Write(buf[:n])
			} else {
				_, _ = w.Write(buf[:n])
				flusher.Flush()
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			log.Printf("Stream error: %v", err)
			break
		}
	}
}

// runIdleChecker periodically checks if the server has been idle for too long and stops it if necessary.
func (o *Orchestrator) runIdleChecker(ctx context.Context) {
	ticker := time.NewTicker(o.tickerInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			o.mu.Lock()
			idle := o.currentModel != "" &&
				o.inFlight.Load() == 0 &&
				o.now().Sub(time.Unix(0, o.lastActivity.Load())) > o.idleTimeout
			if idle {
				log.Printf("Idle timeout reached for '%s', stopping server...", o.currentModel)
				o.stopServer()
			}
			o.mu.Unlock()
		}
	}
}

func main() {
	upstreamAddress := fmt.Sprintf("http://127.0.0.1:%d", sharedPort)

	orchestrator := &Orchestrator{
		launcher: realLauncher{},
		checkReady: func() (bool, error) {
			resp, err := http.Get(upstreamAddress + "/health")
			if err != nil {
				return false, err
			}
			defer resp.Body.Close()
			return resp.StatusCode == http.StatusOK, nil
		},
		now:             time.Now,
		idleTimeout:     15 * time.Minute,
		tickerInterval:  60 * time.Second,
		upstreamAddress: upstreamAddress,
	}

	orchestrator.loadConfig()
	orchestrator.setStatus("", "stopped")

	log.SetFlags(log.Ltime)

	// Handle SIGINT and SIGTERM to gracefully stop the server.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Println("\nShutting down orchestrator...")
		orchestrator.mu.Lock()
		orchestrator.stopServer()
		os.Exit(0)
	}()

	// Idle timeout: stop the model server after 15 minutes of inactivity.
	go orchestrator.runIdleChecker(context.Background())

	addr := fmt.Sprintf(":%d", 8082)
	log.Printf("Orchestrator listening on %s", addr)
	log.Printf("Available models: %v", func() []string {
		names := make([]string, 0, len(orchestrator.models))
		for n := range orchestrator.models {
			names = append(names, n)
		}
		return names
	}())

	if err := http.ListenAndServe(addr, http.HandlerFunc(orchestrator.handler)); err != nil {
		log.Fatalf("Server error: %v", err)
	}
}
