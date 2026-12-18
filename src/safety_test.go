package main

import (
	"context"
	"testing"
	"time"
)

func TestRiskyActionLabels(t *testing.T) {
	if label, ok := riskyActionLabel(Item{Name: "message_agent", Arguments: `{}`}); !ok || label == "" {
		t.Fatal("message_agent not risky")
	}
	if _, ok := riskyActionLabel(Item{Name: "exec", Arguments: `{"command":"rm -rf /tmp/x"}`}); !ok {
		t.Fatal("rm not risky")
	}
	if _, ok := riskyActionLabel(Item{Name: "exec", Arguments: `{"command":"echo hi"}`}); ok {
		t.Fatal("echo flagged risky")
	}
	a := &Agent{}
	if err := a.safetyCountdown(context.Background(), Item{Name: "message_agent", Arguments: `{}`}); err != nil {
		t.Fatalf("zero pause should be off: %v", err)
	}
}

func TestTaskControlWaitsWhilePaused(t *testing.T) {
	ctrl := newTaskControl(func() {})
	ctrl.setPaused(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ctrl.waitIfPaused(ctx) }()
	select {
	case err := <-done:
		t.Fatalf("returned while paused: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	ctrl.setPaused(false)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("did not resume")
	}
}
