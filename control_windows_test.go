package main

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Fake the worker and its wakeup so these tests never create Windows
// objects, register a hotkey, install a hook, or inject any input.
func mockListener(t *testing.T) (*listenerGate, *atomic.Int32) {
	t.Helper()
	oldPreview := preview
	oldPause, oldReady, oldKey, oldBlocked, oldExit, oldPulse := paused.Load(), ready.Load(), emergencyReady.Load(), blocked.Load(), exiting.Load(), pulse.Load()
	preview = false
	paused.Store(true)
	ready.Store(false)
	emergencyReady.Store(true)
	blocked.Store(false)
	exiting.Store(false)
	pulse.Store(0)
	var starts atomic.Int32
	wake := make(chan struct{}, 1)
	g := &listenerGate{timeout: time.Second, run: func(s *mouseSession) {
		starts.Add(1)
		s.thread.Store(1)
		ready.Store(true)
		s.started <- nil
		<-wake
		if !s.cancelled.Load() || !paused.Load() || ready.Load() {
			t.Error("wake before disabling")
		}
	}, wake: func(tid uint32) {
		if tid != 1 {
			t.Error("unexpected thread")
		}
		wake <- struct{}{}
	}}
	t.Cleanup(func() {
		if err := g.set(false); err != nil {
			t.Error(err)
		}
		preview = oldPreview
		paused.Store(oldPause)
		ready.Store(oldReady)
		blocked.Store(oldBlocked)
		emergencyReady.Store(oldKey)
		exiting.Store(oldExit)
		pulse.Store(oldPulse)
	})
	return g, &starts
}

func TestListenerGate(t *testing.T) {
	g, starts := mockListener(t)
	if err := g.set(false); err != nil || starts.Load() != 0 || active() {
		t.Fatal("inactive startup", err)
	}
	for i := 0; i < 3; i++ {
		var wg sync.WaitGroup
		for j := 0; j < 8; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := g.set(true); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if !active() || starts.Load() != int32(i+1) {
			t.Fatal("start was not idempotent")
		}
		if err := g.set(false); err != nil || active() || ready.Load() || !paused.Load() || g.session != nil {
			t.Fatal("stop incomplete", err)
		}
	}
}
func TestListenerInterlocks(t *testing.T) {
	g, starts := mockListener(t)
	emergencyReady.Store(false)
	if err := g.set(true); !errors.Is(err, errShortcut) {
		t.Fatal(err)
	}
	emergencyReady.Store(true)
	preview = true
	if g.set(true) == nil {
		t.Fatal("preview started a listener")
	}
	preview = false
	blocked.Store(true)
	if g.set(true) == nil {
		t.Fatal("blocked startup")
	}
	blocked.Store(false)
	exiting.Store(true)
	if g.set(true) == nil || starts.Load() != 0 {
		t.Fatal("exit was reversible")
	}
	exiting.Store(false)
	if err := g.set(true); err != nil {
		t.Fatal(err)
	}
	emergencyReady.Store(false)
	if err := g.set(true); !errors.Is(err, errShortcut) || active() || g.session != nil {
		t.Fatal("loss of shortcut did not close", err)
	}
}
func TestListenerStartFailure(t *testing.T) {
	g, _ := mockListener(t)
	expected := errors.New("registration failed")
	g.run = func(s *mouseSession) { s.started <- expected }
	if err := g.set(true); !errors.Is(err, expected) || active() || ready.Load() || g.session != nil {
		t.Fatal("failed open", err)
	}
}
func TestListenerTimeout(t *testing.T) {
	g, _ := mockListener(t)
	g.timeout = 20 * time.Millisecond
	release := make(chan struct{})
	g.run = func(s *mouseSession) { <-release }
	err := g.set(true)
	close(release)
	if !errors.Is(err, errStop) || active() || !paused.Load() {
		t.Fatal("timeout did not fail closed", err)
	}
	g.timeout = time.Second
}
