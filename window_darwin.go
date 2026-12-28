package main

import (
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"sync/atomic"
)

var ax struct {
	app                                       func(int32) uintptr
	get                                       func(uintptr, uintptr, *uintptr) int32
	set                                       func(uintptr, uintptr, uintptr) int32
	value                                     func(uint32, *location) uintptr
	read                                      func(uintptr, uint32, *location) bool
	timeout                                   func(uintptr, float32) int32
	focused, position, size, minimized, truth uintptr
	busy                                      atomic.Bool
}

func initWindowActions(cf uintptr) {
	svc := loadFramework("ApplicationServices")
	for name, fn := range map[string]any{"AXUIElementCreateApplication": &ax.app, "AXUIElementCopyAttributeValue": &ax.get, "AXUIElementSetAttributeValue": &ax.set, "AXValueCreate": &ax.value, "AXValueGetValue": &ax.read, "AXUIElementSetMessagingTimeout": &ax.timeout} {
		purego.RegisterLibFunc(fn, svc, name)
	}
	var lookup func(uintptr, string) *uintptr
	purego.RegisterLibFunc(&lookup, purego.RTLD_DEFAULT, "dlsym")
	if v := lookup(cf, "kCFBooleanTrue"); v != nil {
		ax.truth = *v
	}
	attr := func(s string) uintptr { return uintptr(msg(ns(s), "retain")) }
	ax.focused = attr("AXFocusedWindow")
	ax.position = attr("AXPosition")
	ax.size = attr("AXSize")
	ax.minimized = attr("AXMinimized")
	initFallback(svc, cf, attr)
}

// Convert AppKit's bottom-left origin to Accessibility's top-left coordinates.
func visibleAreas() []rectangle {
	screens := msg(cls("NSScreen"), "screens")
	top := objc.Send[rectangle](msg(screens, "firstObject"), sel("frame")).H
	var a []rectangle
	for i, n := id(0), msg(screens, "count"); i < n; i++ {
		r := objc.Send[rectangle](msg(screens, "objectAtIndex:", uintptr(i)), sel("visibleFrame"))
		r.Y = top - r.Y - r.H
		a = append(a, r)
	}
	return a
}

func changeWindow(action string) {
	pid := int32(frontPID)
	if pid <= 0 || !ax.busy.CompareAndSwap(false, true) {
		latest.Store("当前窗口不可用或操作尚未结束")
		return
	}
	var screens []rectangle
	if action == "Maximize" {
		screens = visibleAreas()
	}
	// Accessibility messaging can wait on another app. Keep it off the event tap thread.
	go func() {
		defer ax.busy.Store(false)
		if !applyWindowState(pid, action, screens) {
			latest.Store("窗口未接受操作，请检查辅助功能权限及窗口状态")
		}
	}()
}
func applyWindowState(pid int32, action string, screens []rectangle) bool {
	app := ax.app(pid)
	if app == 0 {
		return false
	}
	defer release(app)
	ax.timeout(app, 0.5)
	var win uintptr
	if ax.get(app, ax.focused, &win) != 0 || win == 0 {
		return false
	}
	defer release(win)
	ax.timeout(win, 0.5)
	if action == "Minimize" {
		if ax.truth == 0 {
			return false
		}
		minimizeWindow(app, win)
		return true
	}
	if action != "Maximize" || len(screens) == 0 {
		return false
	}
	read := func(key uintptr, kind uint32, dest *location) bool {
		var v uintptr
		if ax.get(win, key, &v) != 0 || v == 0 {
			return false
		}
		defer release(v)
		return ax.read(v, kind, dest)
	}
	var pos, size location
	if !read(ax.position, 1, &pos) || !read(ax.size, 2, &size) {
		return false
	}
	var r rectangle
	best := -1.0
	for _, s := range screens {
		w := max(0, min(pos.X+size.X, s.X+s.W)-max(pos.X, s.X))
		h := max(0, min(pos.Y+size.Y, s.Y+s.H)-max(pos.Y, s.Y))
		if w*h > best {
			best = w * h
			r = s
		}
	}
	if r.W <= 0 || r.H <= 0 {
		return false
	}
	origin := ax.value(1, &location{X: r.X, Y: r.Y})
	if origin == 0 {
		return false
	}
	defer release(origin)
	bounds := ax.value(2, &location{X: r.W, Y: r.H})
	if bounds == 0 {
		return false
	}
	defer release(bounds)
	// Some apps clamp a move before the old frame fits, so position again after resize.
	ax.set(win, ax.position, origin)
	return ax.set(win, ax.size, bounds) == 0 && ax.set(win, ax.position, origin) == 0
}
