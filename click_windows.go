package main

import (
	"golang.org/x/sys/windows"
	"unsafe"
)

// Bind the short click to the exact client window at button-down. Never use
// SendInput for mouse buttons: an input driver can block that call indefinitely.
type clickReceiver struct {
	hwnd        uintptr
	thread, pid uint32
	client      uintptr
}

var receiver clickReceiver // owned by the mouse thread

func windowPoint(p Point) uintptr {
	return uintptr(uint32(p.X)) | uintptr(uint32(p.Y))<<32
}

func clientPoint(h uintptr, p Point) (uintptr, bool) {
	var r struct{ left, top, right, bottom int32 }
	a := xy{int32(p.X), int32(p.Y)}
	if u("ScreenToClient", h, uintptr(unsafe.Pointer(&a))) == 0 || u("GetClientRect", h, uintptr(unsafe.Pointer(&r))) == 0 ||
		a.X < 0 || a.Y < 0 || a.X >= r.right || a.Y >= r.bottom || a.X > 32767 || a.Y > 32767 {
		return 0, false
	}
	return uintptr(uint16(a.X)) | uintptr(uint16(a.Y))<<16, true
}

// Menus, move/size loops and controls with capture own the mouse.
// Leave their clicks and drags entirely to Windows.
func nativeInteraction() bool {
	var g struct {
		size, flags                               uint32
		active, focus, capture, menu, move, caret uintptr
		rect                                      [4]int32
	}
	g.size = uint32(unsafe.Sizeof(g))
	return u("GetGUIThreadInfo", 0, uintptr(unsafe.Pointer(&g))) == 0 || g.capture != 0 || g.menu != 0 || g.move != 0 || g.flags&0x1e != 0
}

func clickTarget(p Point, foreground uintptr) (clickReceiver, bool) {
	var c clickReceiver
	if nativeInteraction() {
		return c, false
	}
	h := u("WindowFromPoint", windowPoint(p))
	if h == 0 || foreground == 0 || h == overlay || u("GetAncestor", h, 2) != u("GetAncestor", foreground, 2) {
		return c, false
	}
	// Leave native handling to menus, captions, protected windows and disabled controls.
	var class [64]uint16
	if u("GetClassNameW", h, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class))) == 0 {
		return c, false
	}
	switch windows.UTF16ToString(class[:]) {
	case "#32768", "Shell_TrayWnd", "Shell_SecondaryTrayWnd", "NotifyIconOverflowWindow":
		return c, false
	}
	pos, ok := clientPoint(h, p)
	if !ok || u("IsWindowEnabled", h) == 0 || u("PostMessageW", h, 0, 0, 0) == 0 {
		return c, false
	}
	c.hwnd = h
	c.thread, _ = windows.GetWindowThreadProcessId(windows.HWND(h), &c.pid)
	c.client = pos
	return c, c.thread != 0 && c.pid != 0
}

// Post to one queue in order; avoid recursion, movement to another HWND and
// any dependency on the keyboard sender. Return false to allow native up.
func (c clickReceiver) deliver(btn string, p Point) bool {
	if c.hwnd == 0 || nativeInteraction() {
		return false
	}
	var pid uint32
	tid, _ := windows.GetWindowThreadProcessId(windows.HWND(c.hwnd), &pid)
	if c.hwnd == 0 || tid != c.thread || pid != c.pid {
		return false
	}
	end, ok := clientPoint(c.hwnd, p)
	if !ok {
		end = c.client
	}
	msg, mask := uintptr(0x204), uintptr(2)
	if btn == "middle" {
		msg, mask = 0x207, 16
	}
	return u("PostMessageW", c.hwnd, msg, mask, c.client) != 0 && u("PostMessageW", c.hwnd, msg+1, 0, end) != 0
}

func click(btn string, p Point) {
	if receiver.deliver(btn, p) {
		shortClicks.Add(1)
	} else {
		clickFailures.Add(1)
	}
}
