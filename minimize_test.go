package main

import "testing"

type windowStub struct {
	first, second                    minimizeResult
	single, hideOK                   bool
	switchAt, checks, presses, hides int
}

func (w *windowStub) sameTarget() bool                { w.checks++; return w.checks != w.switchAt }
func (w *windowStub) requestMinimize() minimizeResult { return w.first }
func (w *windowStub) pressMinimize() minimizeResult   { w.presses++; return w.second }
func (w *windowStub) onlyVisibleWindow() bool         { return w.single }
func (w *windowStub) hideApp() bool                   { w.hides++; return w.hideOK }

func TestMinimizeFallback(t *testing.T) {
	for _, tc := range []struct {
		name, mode               string
		a, b                     minimizeResult
		single, hide             bool
		switchAt, presses, hides int
		want                     minimizeResult
	}{
		{"normal", "all", minimized, unsupported, true, true, 0, 0, 0, minimized},
		{"button", "all", unsupported, minimized, true, true, 0, 1, 0, minimized},
		{"single", "single", unsupported, unsupported, true, true, 0, 1, 1, hidApp},
		{"multiple", "single", unsupported, unsupported, false, true, 0, 1, 0, keptWindows},
		{"unknown mode", "?", unsupported, unsupported, false, true, 0, 1, 0, keptWindows},
		{"explicit all", "all", unsupported, unsupported, false, true, 0, 1, 1, hidApp},
		{"off", "off", unsupported, unsupported, true, true, 0, 1, 0, unsupported},
		{"timeout", "all", interrupted, unsupported, true, true, 0, 0, 0, interrupted},
		{"focus moved before button", "all", unsupported, unsupported, true, true, 2, 0, 0, interrupted},
		{"focus moved before hide", "all", unsupported, unsupported, true, true, 3, 1, 0, interrupted},
		{"hide rejected", "single", unsupported, unsupported, true, false, 0, 1, 1, hideRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &windowStub{first: tc.a, second: tc.b, single: tc.single, hideOK: tc.hide, switchAt: tc.switchAt}
			if got := smartMinimize(w, tc.mode); got != tc.want || w.presses != tc.presses || w.hides != tc.hides {
				t.Fatalf("result %v, calls %+v", got, w)
			}
		})
	}
}
