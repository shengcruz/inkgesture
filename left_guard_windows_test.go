package main

import (
	"testing"
	"time"
)

// This test never opens a window, installs a hook, or synthesizes OS events.
func TestLeftButtonAlwaysPasses(t *testing.T) {
	old := cfg.Load()
	oldPen, oldReceiver := pen, receiver
	oldInterrupt, oldClear, oldFallback, oldHeld := interruptedButton, clearInterruptedTrail, fallback, wasHeld
	oldTransmit := transmit
	defer func() {
		cfg.Store(old)
		pen, receiver = oldPen, oldReceiver
		interruptedButton, clearInterruptedTrail, fallback, wasHeld = oldInterrupt, oldClear, oldFallback, oldHeld
		transmit = oldTransmit
	}()
	transmit = func([]input) { t.Fatal("unexpected keyboard input") }
	c := defaults()
	cfg.Store(&c)
	before, fail := shortClicks.Load(), clickFailures.Load()
	for i := 0; i < 1000; i++ {
		for _, btn := range []string{"right", "middle"} {
			c.Button = btn
			for _, sampled := range []bool{true, false} {
				fallback = sampled
				pen = stroke{c: &c, started: time.Now(), moved: i%2 == 0, points: []Point{{10, 10}, {40, 40}}}
				for _, msg := range []uintptr{0x201, 0x202, 0x203, 0x202} {
					if handleMouse(msg, Point{5, 5}) {
						t.Fatalf("blocked left button %x", msg)
					}
				}
				if pen.c != nil || fallback {
					t.Fatal("stale gesture")
				}
				up := uintptr(0x205)
				if btn == "middle" {
					up = 0x208
				}
				if handleMouse(up, Point{40, 40}) == sampled {
					t.Fatal("unpaired release")
				}
				if handleMouse(up, Point{40, 40}) {
					t.Fatal("next native release swallowed")
				}
			}
		}
	}
	if shortClicks.Load() != before || clickFailures.Load() != fail {
		t.Fatal("unexpected click dispatch")
	}
}
