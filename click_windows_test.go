package main

import (
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Exercise the production recognizer and the real Win32 message queue on a
// private window. No physical mouse inputs or input to other processes.
func TestClientClicksDuringBlockedKeyboard(t *testing.T) {
	if os.Getenv("INK_NATIVE_TEST") != "1" {
		t.Skip("opt-in Windows self test")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	u("SetThreadDpiAwarenessContext", ^uintptr(3))
	var module windows.Handle
	windows.GetModuleHandleEx(2, nil, &module)
	var downs, ups, menus, mids int
	callback := syscall.NewCallback(func(h, msg, w, l uintptr) uintptr {
		switch msg {
		case 0x204:
			downs++
		case 0x205:
			ups++
		case 0x208:
			mids++
		case 0x7b:
			menus++
			return 0
		}
		return u("DefWindowProcW", h, msg, w, l)
	})
	wc := cls{Proc: callback, Instance: uintptr(module), Brush: 6, Name: wide("Ink115ClientTest")}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if u("RegisterClassExW", uintptr(unsafe.Pointer(&wc))) == 0 {
		t.Fatal("register")
	}
	defer u("UnregisterClassW", uintptr(unsafe.Pointer(wc.Name)), wc.Instance)
	win := u("CreateWindowExW", 0x88, uintptr(unsafe.Pointer(wc.Name)), uintptr(unsafe.Pointer(wide("InkGesture self test"))), 0x90000000, 100, 130, 300, 210, 0, 0, wc.Instance, 0)
	if win == 0 {
		t.Fatal("no test window")
	}
	defer u("DestroyWindow", win)
	u("SetForegroundWindow", win)
	pump := func() {
		var m [64]byte
		for u("PeekMessageW", uintptr(unsafe.Pointer(&m[0])), 0, 0, 0, 1) != 0 {
			u("TranslateMessage", uintptr(unsafe.Pointer(&m[0])))
			u("DispatchMessageW", uintptr(unsafe.Pointer(&m[0])))
		}
	}
	time.Sleep(50 * time.Millisecond)
	pump()
	pt := Point{180, 180}
	if u("WindowFromPoint", windowPoint(pt)) != win || u("GetForegroundWindow") != win {
		t.Fatal("test window not foreground")
	}
	c := defaults()
	c.Trail = false
	cfg.Store(&c)
	ready.Store(true)
	defer ready.Store(false)
	sending <- struct{}{}
	defer func() { <-sending }()
	defer stopSampling()
	defer cancel()
	for i := 0; i < 120; i++ {
		if !handleMouse(0x204, pt) {
			t.Fatal("right down", i)
		}
		end := Point{181, 182}
		if i%6 == 0 {
			end = Point{270, 270}
		}
		handleMouse(0x200, end)
		if !handleMouse(0x205, end) {
			t.Fatal("right up", i)
		}
		pump()
	}
	if downs != 100 || ups != 100 || menus != 100 {
		t.Fatal(downs, ups, menus)
	}
	t.Logf("100 right clicks, 20 drags: down=%d up=%d menus=%d", downs, ups, menus)
	if !handleMouse(0x204, pt) || !handleMouse(0x204, pt) || !handleMouse(0x205, pt) {
		t.Fatal("lost up recovery")
	}
	pump()
	if menus != 101 {
		t.Fatal("lost up recovery", menus)
	}
	paused.Store(true)
	if handleMouse(0x204, pt) || handleMouse(0x205, pt) {
		t.Fatal("paused did not pass through")
	}
	paused.Store(false)
	c.Button = "middle"
	if !handleMouse(0x207, pt) || !handleMouse(0x208, pt) {
		t.Fatal("middle")
	}
	pump()
	if mids != 1 {
		t.Fatal("middle up", mids)
	}
}
