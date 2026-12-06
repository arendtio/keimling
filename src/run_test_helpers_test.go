package main

import (
	"context"
	"time"
)

// testSetRunLocked marks the shell chat as running. Callers hold s.mu.
func (s *appServer) testSetRunLocked(cancel context.CancelFunc) {
	if cancel == nil {
		_, cancel = context.WithCancel(context.Background())
	}
	chat := s.shellThreadID()
	if s.runs == nil {
		s.runs = map[string]*Run{}
	}
	s.runs[chat] = &Run{Chat: chat, Shell: true, Cancel: cancel, Started: time.Now()}
}

// testClearRunLocked ends the shell chat's run. Callers hold s.mu.
func (s *appServer) testClearRunLocked() {
	delete(s.runs, s.shellThreadID())
}

// testStoppingLocked reports whether the shell chat's run is stopping.
// Callers hold s.mu.
func (s *appServer) testStoppingLocked() bool {
	chat := s.shellThreadID()
	return s.runs[chat] != nil && s.runs[chat].Stopping
}
