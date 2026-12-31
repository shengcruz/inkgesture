package main

import (
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"
)

func TestWindowsEvents(t *testing.T) {
	if unsafe.Sizeof(input{}) != 40 || unsafe.Sizeof(iconData{}) != 976 || unsafe.Sizeof(cls{}) != 80 {
		t.Fatalf("ABI %d %d %d", unsafe.Sizeof(input{}), unsafe.Sizeof(iconData{}), unsafe.Sizeof(cls{}))
	}
	c := defaults()
	c.Trail = false
	cfg.Store(&c)
	ready.Store(true)
	defer ready.Store(false)
	old := transmit
	defer func() { transmit = old }()
	var got []input
	transmit = func(in []input) { got = append(got, in...) }
	run := func(p Point) {
		got = nil
		if !begin(c.Button, Point{}, "mock", false) {
			t.Fatal("begin")
		}
		drag(p)
		finish(p, "mock")
	}
	run(Point{5, 3})
	if len(got) != 0 {
		t.Fatal("short click used keyboard sender")
	}
	run(Point{0, -52})
	if len(got) != 4 || got[0].A != 17 || got[1].A != 67 || got[2].B != 2 || got[3].B != 2 {
		t.Fatal("copy", got)
	}
	run(Point{85, -80})
	if len(got) > 0 {
		t.Error("unbound")
	}
	c.Button = "middle"
	run(Point{})
	if len(got) != 0 {
		t.Fatal("middle", got)
	}
	got = nil
	begin("middle", Point{}, "mock", false)
	finish(Point{0, -70}, "other")
	if len(got) > 0 {
		t.Fatal("app switch")
	}
}
func TestNativeSmoke(t *testing.T) {
	if os.Getenv("INK_NATIVE_TEST") != "1" {
		t.Skip("opt-in interactive Windows test")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	c := defaults()
	c.Enabled = false
	oldPaused, oldExit := paused.Load(), exiting.Load()
	defer paused.Store(oldPaused)
	defer exiting.Store(oldExit)
	cfg.Store(&c)
	blocked.Store(true)
	defer blocked.Store(false)
	defer ready.Store(false)
	t.Log("WGestures detected", otherRunning())
	go func() {
		for i := 0; i < 60; i++ {
			if emergencyReady.Load() || notice.Load() != nil || i == 59 {
				u("PostMessageW", overlay, 0x10, 0, 0)
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	native()
	if ready.Load() || overlay == 0 || data.Icon == 0 || notice.Load() != nil {
		t.Fatal("tray or emergency key failed", notice.Load())
	}
}

// Operate only on the test-owned HWND, never the user's foreground window.
func TestWindowGestures(t *testing.T) {
	if os.Getenv("INK_NATIVE_TEST") != "1" {
		t.Skip("opt-in Windows native test")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	w := u("CreateWindowExW", 0x08000080, uintptr(unsafe.Pointer(wide("STATIC"))), uintptr(unsafe.Pointer(wide("InkGesture self-test"))), 0x00cf0000, 100, 100, 320, 220, 0, 0, 0, 0)
	if w == 0 {
		t.Fatal("cannot create test window")
	}
	defer u("DestroyWindow", w)
	previous := target
	target = w
	defer func() { target = previous }()
	c := defaults()
	c.Trail = false
	cfg.Store(&c)
	ready.Store(true)
	defer ready.Store(false)
	old := transmit
	defer func() { transmit = old }()
	transmit = func(in []input) { t.Fatal("unexpected input", in) }
	for _, tc := range []struct {
		from, to Point
		query    string
	}{
		{Point{30, 160}, Point{160, 30}, "IsZoomed"},
		{Point{30, 160}, Point{160, 30}, "IsZoomed"},
		{Point{160, 30}, Point{30, 160}, "IsIconic"},
		{Point{30, 160}, Point{160, 30}, "IsZoomed"},
	} {
		if !begin("right", tc.from, "self", false) {
			t.Fatal("gesture rejected")
		}
		drag(Point{97, 95})
		finish(tc.to, "self")
		var m [64]byte
		for i := 0; i < 40; i++ {
			for u("PeekMessageW", uintptr(unsafe.Pointer(&m[0])), 0, 0, 0, 1) != 0 {
				u("TranslateMessage", uintptr(unsafe.Pointer(&m[0])))
				u("DispatchMessageW", uintptr(unsafe.Pointer(&m[0])))
			}
			if u(tc.query, w) != 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if u(tc.query, w) == 0 {
			t.Fatal(tc.query, latest.Load())
		}
		t.Log(tc.query, latest.Load())
	}
}
