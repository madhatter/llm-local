package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestStopServerTwice(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("stopServer panicked: %v", r)
		}
	}()

	h := &fakeHandle{exited: make(chan struct{}), model: "old-model"}
	o := &Orchestrator{handle: h, currentModel: "test-model"}

	o.stopServer()

	if o.handle != nil {
		t.Fatalf("handle = %v; want nil after StopServer", o.handle)
	}
	o.stopServer() // should not panic
}

func TestSwitchStopsOldServerBeforeLaunchingNew(t *testing.T) {
	var events []event
	launcher := &fakeLauncher{events: &events}
	oldHandle := &fakeHandle{exited: make(chan struct{}), events: &events, model: "old-model"}

	o := &Orchestrator{
		launcher:     launcher,
		handle:       oldHandle,
		currentModel: "old-model",
		models: map[string]modelConfig{
			"old-model": {Name: "old-model"},
			"new-model": {Name: "new-model"},
		},
		checkReady: func() (bool, error) { return true, nil },
	}

	if err := o.startServer("new-model"); err != nil {
		t.Fatalf("startServer returned error: %v", err)
	}

	want := []event{
		{kind: "stop", model: "old-model"},
		{kind: "launch", model: "new-model"},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v; want %v", events, want)
	}
}

func TestIdleCheckerDoesNotStopWhileInFlight(t *testing.T) {
	var events []event
	handle := newFakeHandle("test-model", &events)

	o := &Orchestrator{
		handle:         handle,
		currentModel:   "test-model",
		now:            time.Now,
		idleTimeout:    1 * time.Millisecond,
		tickerInterval: 1 * time.Millisecond,
	}

	o.inFlight.Add(1)                                           // Simulate a running request
	o.lastActivity.Store(time.Now().Add(-time.Hour).UnixNano()) // Long time ago to potentially trigger idle timeout

	// Start the idle checker in a separate goroutine
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go o.runIdleChecker(ctx)
	time.Sleep(20 * time.Millisecond) // Wait for a few ticks

	o.mu.Lock()
	defer o.mu.Unlock()
	handleAfter := o.handle

	if handleAfter == nil {
		t.Fatalf("idle checker stopped the server while inFlight was non-zero; handle is nil")
	}
}

func TestIdleCheckerDoesStopWhenNothingInFlight(t *testing.T) {
	var events []event
	handle := newFakeHandle("test-model", &events)

	o := &Orchestrator{
		handle:         handle,
		currentModel:   "test-model",
		now:            time.Now,
		idleTimeout:    5 * time.Millisecond,
		tickerInterval: 1 * time.Millisecond,
	}

	o.lastActivity.Store(time.Now().Add(-2 * time.Millisecond).UnixNano()) // Some time ago to potentially trigger idle timeout

	// Start the idle checker in a separate goroutine
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go o.runIdleChecker(ctx)
	time.Sleep(20 * time.Millisecond) // Wait for a few ticks

	o.mu.Lock()
	defer o.mu.Unlock()
	handleAfter := o.handle

	if handleAfter != nil {
		t.Fatalf("idle checker didn't stop the server while inFlight was zero; still handle there: %v", handleAfter)
	}
}

func TestLateRequestIsNotProxiedToDeadServer(t *testing.T) {
	// Set up a fake backend server that will respond with 200 OK
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	var events []event
	handle := newFakeHandle("test-model", &events)

	o := &Orchestrator{
		handle:          handle,
		currentModel:    "test-model",
		launcher:        &fakeLauncher{events: &events},
		models:          map[string]modelConfig{"test-model": {Name: "test-model"}},
		checkReady:      func() (bool, error) { return true, nil },
		upstreamAddress: backend.URL,
		now:             time.Now,
		idleTimeout:     2 * time.Millisecond,
		tickerInterval:  1 * time.Millisecond,
	}

	o.lastActivity.Store(time.Now().Add(-2 * time.Millisecond).UnixNano()) // Some time ago to potentially trigger idle timeout

	// Start the idle checker in a separate goroutine
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go o.runIdleChecker(ctx)
	time.Sleep(10 * time.Millisecond) // Wait for a few ticks until the server is stopped

	// Simulate a late request after the server has been stopped
	req := httptest.NewRequest(http.MethodGet, "/test-model/v1/models", nil)
	w := httptest.NewRecorder()
	o.handler(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status code %d, but got %d", http.StatusOK, w.Code)
	}
}
