package main

type fakeHandle struct {
	exited chan struct{}
	events *[]event
	model  string
}

func newFakeHandle(model string, events *[]event) *fakeHandle {
	return &fakeHandle{exited: make(chan struct{}), events: events, model: model}
}

type event struct {
	kind  string // 'stop' or 'launch'
	model string
}

type fakeLauncher struct {
	events *[]event
}

func (h *fakeHandle) Exited() <-chan struct{} {
	return h.exited
}

func (h *fakeHandle) Stop() {
	if h.events != nil {
		*h.events = append(*h.events, event{kind: "stop", model: h.model})
	}
	close(h.exited)
}

func (h *fakeHandle) Kill() {}

func (l *fakeLauncher) Launch(cfg modelConfig) (serverHandle, error) {
	if l.events != nil {
		*l.events = append(*l.events, event{"launch", cfg.Name})
	}
	return &fakeHandle{exited: make(chan struct{}), events: l.events, model: cfg.Name}, nil
}
