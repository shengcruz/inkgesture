package main

import (
	"time"

	"github.com/ebitengine/purego"
)

var fallback struct {
	perform                                                   func(uintptr, uintptr) int32
	equal                                                     func(uintptr, uintptr) bool
	count                                                     func(uintptr) int64
	at                                                        func(uintptr, int64) uintptr
	frontmost, windows, button, press, enabled, hidden, modal uintptr
}

func initFallback(svc, cf uintptr, attr func(string) uintptr) {
	purego.RegisterLibFunc(&fallback.perform, svc, "AXUIElementPerformAction")
	purego.RegisterLibFunc(&fallback.equal, cf, "CFEqual")
	purego.RegisterLibFunc(&fallback.count, cf, "CFArrayGetCount")
	purego.RegisterLibFunc(&fallback.at, cf, "CFArrayGetValueAtIndex")
	fallback.frontmost = attr("AXFrontmost")
	fallback.windows = attr("AXWindows")
	fallback.button = attr("AXMinimizeButton")
	fallback.press = attr("AXPress")
	fallback.enabled = attr("AXEnabled")
	fallback.hidden = attr("AXHidden")
	fallback.modal = attr("AXModal")
}

type macWindow struct{ app, win uintptr }

func missingAX(err int32) bool {
	// AttributeUnsupported, ActionUnsupported, NotImplemented, NoValue.
	// CannotComplete (timeout), invalid elements and permission errors must stop.
	return err == -25205 || err == -25206 || err == -25208 || err == -25212
}

func axBool(element, key uintptr) (bool, int32) {
	var val uintptr
	if err := ax.get(element, key, &val); err != 0 {
		return false, err
	}
	if val == 0 {
		return false, -25212
	}
	defer release(val)
	return fallback.equal(val, ax.truth), 0
}

func (w macWindow) sameTarget() bool {
	if front, _ := axBool(w.app, fallback.frontmost); !front {
		return false
	}
	var focused uintptr
	if ax.get(w.app, ax.focused, &focused) != 0 || focused == 0 {
		return false
	}
	defer release(focused)
	return fallback.equal(focused, w.win)
}

func (w macWindow) checkMinimize(err int32) minimizeResult {
	// A non-settable attribute can also return kAXErrorFailure or IllegalArgument.
	if err != 0 && !missingAX(err) && err != -25200 && err != -25201 {
		return interrupted
	}
	for _, delay := range []time.Duration{0, 50, 100, 180} {
		time.Sleep(delay * time.Millisecond)
		done, readErr := axBool(w.win, ax.minimized)
		if done {
			return minimized
		}
		if readErr != 0 && !missingAX(readErr) {
			return interrupted
		}
		if err != 0 {
			break
		}
	}
	return unsupported
}

func (w macWindow) requestMinimize() minimizeResult {
	return w.checkMinimize(ax.set(w.win, ax.minimized, ax.truth))
}

func (w macWindow) pressMinimize() minimizeResult {
	var button uintptr
	err := ax.get(w.win, fallback.button, &button)
	if missingAX(err) {
		return unsupported
	}
	if err != 0 || button == 0 {
		return interrupted
	}
	defer release(button)
	ax.timeout(button, 0.5)
	on, err := axBool(button, fallback.enabled)
	if err != 0 && !missingAX(err) {
		return interrupted
	}
	if err == 0 && !on {
		return unsupported
	}
	if !w.sameTarget() {
		return interrupted
	}
	return w.checkMinimize(fallback.perform(button, fallback.press))
}

func (w macWindow) onlyVisibleWindow() bool {
	var wins uintptr
	if ax.get(w.app, fallback.windows, &wins) != 0 || wins == 0 {
		return false
	}
	defer release(wins)
	found := false
	for i, n := int64(0), fallback.count(wins); i < n; i++ {
		other := fallback.at(wins, i)
		if other == 0 {
			return false
		}
		if fallback.equal(other, w.win) {
			found = true
			continue
		}
		ax.timeout(other, 0.5)
		if down, _ := axBool(other, ax.minimized); !down {
			return false
		}
	}
	return found
}

func (w macWindow) hideApp() bool {
	// Never send Cmd+H to whichever app happens to be frontmost at delivery.
	if modal, err := axBool(w.win, fallback.modal); modal || (err != 0 && !missingAX(err)) {
		return false
	}
	if done, err := axBool(w.win, ax.minimized); done || (err != 0 && !missingAX(err)) {
		return false
	}
	if !w.sameTarget() || ax.set(w.app, fallback.hidden, ax.truth) != 0 {
		return false
	}
	for _, delay := range []time.Duration{0, 60, 150} {
		time.Sleep(delay * time.Millisecond)
		if hidden, _ := axBool(w.app, fallback.hidden); hidden {
			return true
		}
	}
	return false
}

func minimizeWindow(app, win uintptr) {
	switch smartMinimize(macWindow{app, win}, cfg.Load().MacFallback) {
	case hidApp:
		latest.Store("已隐藏应用，可用 ⌘Tab 切回")
	case keptWindows:
		latest.Store("无法确认是唯一可见窗口，已保留应用")
	case hideRejected:
		latest.Store("未能安全隐藏应用")
	case interrupted:
		latest.Store("窗口状态已变化或未响应，已停止操作")
	case unsupported:
		latest.Store("当前窗口不支持最小化")
	}
}
