package main

import (
	"errors"
	"golang.org/x/sys/windows"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const platform = 0

var keyCodes = func() map[string]uint16 {
	k := map[string]uint16{"Ctrl": 17, "Alt": 18, "Shift": 16, "Meta": 91, "Tab": 9, "Enter": 13, "Space": 32, "Esc": 27, "Backspace": 8, "Delete": 46, "Home": 36, "End": 35, "PageUp": 33, "PageDown": 34, "Left": 37, "Up": 38, "Right": 39, "Down": 40, "[": 219, "]": 221, "-": 189, "=": 187, ",": 188, ".": 190, "/": 191}
	for _, c := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789" {
		k[string(c)] = uint16(c)
	}
	for i, f := range strings.Fields("F1 F2 F3 F4 F5 F6 F7 F8 F9 F10 F11 F12") {
		k[f] = uint16(112 + i)
	}
	return k
}()
var user = windows.NewLazySystemDLL("user32.dll")
var gdi = windows.NewLazySystemDLL("gdi32.dll")
var shell = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
var next = user.NewProc("CallNextHookEx")
var downkey = user.NewProc("GetAsyncKeyState")
var inject = user.NewProc("SendInput")
var front = user.NewProc("GetForegroundWindow")
var overlay, target uintptr
var data iconData
var trayMsg uintptr = 0x8011
var taskbar uintptr

func wide(s string) *uint16 { return windows.StringToUTF16Ptr(s) }

//go:uintptrescapes
func u(name string, a ...uintptr) uintptr { r, _, _ := user.NewProc(name).Call(a...); return r }

//go:uintptrescapes
func g(name string, a ...uintptr) uintptr { r, _, _ := gdi.NewProc(name).Call(a...); return r }

// The main goroutine is pinned to its OS thread for the lifetime of the app.
// A stale handle alone does not imply that another instance still owns the lock.
func unique() bool {
	h, err := windows.CreateMutex(nil, false, wide("Local\\InkGesture_App_v112"))
	if err != nil && err != windows.ERROR_ALREADY_EXISTS {
		return false
	}
	result, err := windows.WaitForSingleObject(h, 0)
	if err == nil && (result == windows.WAIT_OBJECT_0 || result == windows.WAIT_ABANDONED) {
		return true
	}
	windows.CloseHandle(h)
	return false
}
func otherRunning() bool {
	h, e := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if e != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for e = windows.Process32First(h, &p); e == nil; e = windows.Process32Next(h, &p) {
		n := strings.ToLower(windows.UTF16ToString(p.ExeFile[:]))
		if n == "wgestures.exe" || n == "wgestures2.exe" || n == "wgesture.exe" {
			return true
		}
	}
	return false
}
func focused(w uintptr) string {
	var pid uint32
	windows.GetWindowThreadProcessId(windows.HWND(w), &pid)
	h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if e != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var buf [1024]uint16
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:n]))
}

type input struct {
	Kind, Pad  uint32
	A, B, C, D uint32
	E, F       uintptr
}

// SendInput can wait for low-level hook callbacks. Keep the hook thread
// available to process them, and never queue stale keystrokes.
var sending = make(chan struct{}, 1)
var transmit = func(in []input) {
	select {
	case sending <- struct{}{}:
	default:
		latest.Store("上次快捷键尚未完成，普通右键仍可使用")
		return
	}
	generation := sessionGeneration.Load()
	go func() {
		defer func() { <-sending }()
		if !active() || exiting.Load() || generation != sessionGeneration.Load() {
			return
		}
		n, _, _ := inject.Call(uintptr(len(in)), uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
		if int(n) != len(in) {
			latest.Store("系统未接受输入，请检查窗口权限")
		}
	}()
}

func sendKeys(keys []string) {
	in := make([]input, len(keys)*2)
	for i, k := range keys {
		x := input{Kind: 1, A: uint32(keyCodes[k])}
		if (x.A >= 33 && x.A <= 40) || x.A == 46 || x.A == 91 {
			x.B = 1
		}
		in[i] = x
		x.B |= 2
		in[len(in)-i-1] = x
	}
	transmit(in)
}

// The hook checks that the foreground HWND still matches the one at mouse-down.
func changeWindow(action string) {
	if !showWindowState(target, action) {
		latest.Store("当前窗口不支持此操作")
	}
}
func showWindowState(hwnd uintptr, action string) bool {
	if hwnd == 0 || hwnd == overlay || hwnd == u("GetShellWindow") || hwnd == u("GetDesktopWindow") {
		return false
	}
	style := u("GetWindowLongW", hwnd, ^uintptr(15)) // GWL_STYLE
	var cmd, required uintptr
	switch action {
	case "Minimize":
		cmd, required = 6, 0x20000 // SW_MINIMIZE, WS_MINIMIZEBOX
	case "Maximize":
		cmd, required = 3, 0x10000 // SW_MAXIMIZE, WS_MAXIMIZEBOX
	default:
		return false
	}
	if style&required == 0 {
		return false
	}
	return u("ShowWindowAsync", hwnd, cmd) != 0
}

type xy struct{ X, Y int32 }
type mouseInfo struct {
	Pt                xy
	Data, Flags, Time uint32
	Info              uintptr
}

func pressed(k uintptr) bool { v, _, _ := downkey.Call(k); return v&0x8000 != 0 }
func hook(code int32, msg uintptr, info *mouseInfo) uintptr {
	if code == 0 && active() && !exiting.Load() && info.Flags&2 == 0 && handleMouse(msg, Point{int(info.Pt.X), int(info.Pt.Y)}) {
		return 1
	}
	v, _, _ := next.Call(0, uintptr(code), msg, uintptr(unsafe.Pointer(info)))
	return v
}

func bypassButtons() bool {
	return pressed(16) || pressed(17) || pressed(18) || pressed(91) || pressed(92) || pressed(1)
}

// Only the mouse thread touches this state. A left-button transition
// invalidates the entire overlapping gesture, even if left is released
// before right. Never query another window or deliver input on that path.
var interruptedButton string

func interruptGesture() {
	if pen.c == nil {
		return
	}
	if !fallback {
		interruptedButton = pen.c.Button
	}
	fallback = false
	clearInterruptedTrail = true
	// Drop the recognizer immediately. Its timer clears any trace outside
	// the left-button callback.
	pen = stroke{}
	receiver = clickReceiver{}
}

func handleMouse(msg uintptr, p Point) bool {
	mouseEvents.Add(1)
	switch msg {
	case 0x201, 0x202, 0x203: // WM_LBUTTONDOWN, UP, DBLCLK
		interruptGesture()
		return false
	case 0x204, 0x207:
		physicalStart = time.Now()
		buttonEvents.Add(1)
		btn := "right"
		if msg == 0x207 {
			btn = "middle"
		}
		if interruptedButton == btn {
			interruptedButton = ""
		}
		if cfg.Load().Button == btn {
			wasHeld = true
		}
		// A new down for the same button also ends an orphaned drag (lost up).
		if pen.c != nil && pen.c.Button == btn {
			stopSampling()
			fallback = false
			cancel()
		}
		if pen.c != nil || !active() || cfg.Load().Button != btn || bypassButtons() {
			return false
		}
		target, _, _ = front.Call()
		dest, ok := clickTarget(p, target)
		if !ok {
			nativeClicks.Add(1)
			return false
		}
		if begin(btn, p, focused(target), false) {
			receiver = dest
			acceptedDrags.Add(1)
			startSampling()
			return true
		}
	case 0x200:
		if pen.c != nil {
			lastMotion = time.Now()
			drag(p)
		}
	case 0x205, 0x208:
		if interruptedButton != "" && (msg == 0x205) == (interruptedButton == "right") {
			interruptedButton = ""
			wasHeld = false
			// The paired down was already consumed. Do not generate a menu.
			return true
		}
		if (msg == 0x205) == (cfg.Load().Button == "right") {
			wasHeld = false
		}
		if pen.c == nil || fallback || ((msg == 0x205) != (pen.c.Button == "right")) {
			return false
		}
		stopSampling()
		w, _, _ := front.Call()
		pen.add(p)
		if w != target || pressed(1) || !active() || cfg.Load() != pen.c || nativeInteraction() {
			cancel()
			return true
		}
		if !pen.moved {
			btn := pen.c.Button
			cancel()
			if receiver.deliver(btn, p) {
				shortClicks.Add(1)
				return true
			}
			clickFailures.Add(1)
			return false
		}
		if bypassButtons() {
			cancel()
		} else {
			finish(p, focused(w))
		}
		return true
	}
	return false
}

type cls struct {
	Size, Style                   uint32
	Proc                          uintptr
	Extra, Window                 int32
	Instance, Icon, Cursor, Brush uintptr
	Menu, Name                    *uint16
	Small                         uintptr
}
type iconData struct {
	Size                uint32
	Wnd                 uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, Mask         uint32
	Info                [256]uint16
	Timeout             uint32
	Title               [64]uint16
	InfoFlags           uint32
	Guid                [16]byte
	Balloon             uintptr
}

// Only the low-level hook thread owns the recognizer. Keep all GDI and window
// painting on the other thread. Poll only during a drag for coalesced movement.
var sampleTimer uintptr
var lastMotion time.Time

func startSampling() {
	stopSampling()
	lastMotion = time.Now()
	sampleTimer = u("SetTimer", 0, 0, 15, 0)
}
func stopSampling() {
	if sampleTimer != 0 {
		u("KillTimer", 0, sampleTimer)
		sampleTimer = 0
	}
}
func sampleMotion() {
	if pen.c == nil {
		stopSampling()
		return
	}
	if time.Since(pen.started) > 30*time.Second {
		stopSampling()
		cancel()
		return
	}
	if time.Since(lastMotion) < 20*time.Millisecond {
		return
	}
	var pt xy
	if u("GetCursorPos", uintptr(unsafe.Pointer(&pt))) != 0 {
		p := Point{int(pt.X), int(pt.Y)}
		if p != pen.points[len(pen.points)-1] || pen.lastDrawn != len(pen.points) {
			drag(p)
		}
	}
}

var physicalStart time.Time
var clearInterruptedTrail bool
var fallback, wasHeld bool

// Some devices update the async state without sending the corresponding hook.
// Only sample the configured trigger button. Never replay a click the OS already received.
func sampleTrigger() {
	if clearInterruptedTrail {
		clearInterruptedTrail = false
		if pen.c == nil {
			stopSampling()
			paint(nil, "")
		}
	}
	c := cfg.Load()
	if pen.c != nil {
		c = pen.c
	}
	button := uintptr(2)
	if c.Button == "middle" {
		button = 4
	}
	held := pressed(button)
	rising := held && !wasHeld
	wasHeld = held
	if pen.c != nil && pressed(1) {
		interruptGesture()
		return
	}
	if !fallback && (!rising || pen.c != nil || !active() || time.Since(physicalStart) < 120*time.Millisecond) {
		return
	}
	var raw xy
	if u("GetCursorPos", uintptr(unsafe.Pointer(&raw))) == 0 {
		if fallback {
			cancel()
			fallback = false
		}
		return
	}
	pt := Point{int(raw.X), int(raw.Y)}
	if fallback {
		if pen.c == nil || !active() || cfg.Load() != pen.c || time.Since(pen.started) > 15*time.Second {
			fallback = false
			cancel()
			return
		}
		if held {
			drag(pt)
			return
		}
		fallback = false
		pen.add(pt)
		if !pen.moved || target != u("GetForegroundWindow") || bypassButtons() || nativeInteraction() {
			cancel()
			return
		}
		finish(pt, focused(target))
		return
	}
	target = u("GetForegroundWindow")
	if target != 0 && !nativeInteraction() && begin(c.Button, pt, focused(target), pressed(16) || pressed(17) || pressed(18) || pressed(91) || pressed(92) || pressed(1)) {
		acceptedDrags.Add(1)
		fallbackCount.Add(1)
		fallback = true
	}
}
func clearMouseSession() {
	stopSampling()
	pen = stroke{}
	target = 0
	receiver = clickReceiver{}
	fallback, wasHeld, clearInterruptedTrail = false, false, false
	interruptedButton = ""
	physicalStart = time.Time{}
	lastMotion = time.Time{}
	nextFrame.Store(nil)
	if overlay != 0 {
		u("PostMessageW", overlay, clearTrailMessage, 0, 0)
	}
}
func mouseThread(s *mouseSession) {
	runtime.LockOSThread()
	u("SetThreadDpiAwarenessContext", ^uintptr(3))
	var m struct {
		hwnd uintptr
		msg  uint32
		w, l uintptr
		rest [32]byte
	}
	u("PeekMessageW", uintptr(unsafe.Pointer(&m)), 0, 0, 0, 0)
	s.thread.Store(windows.GetCurrentThreadId())
	if s.cancelled.Load() || exiting.Load() {
		s.started <- errors.New("开启已取消")
		return
	}
	defer clearMouseSession()
	cb := syscall.NewCallback(hook)
	h := u("SetWindowsHookExW", 14, cb, canvasInstance, 0)
	if h == 0 {
		s.started <- errors.New("系统未允许鼠标监听，请退出后重试")
		return
	}
	defer func() { u("UnhookWindowsHookEx", h) }()
	poll := u("SetTimer", 0, 0, 15, 0)
	if poll == 0 {
		s.started <- errors.New("未能创建鼠标定时器")
		return
	}
	defer u("KillTimer", 0, poll)
	watch := u("SetTimer", 0, 0, 400, 0)
	if watch == 0 {
		s.started <- errors.New("未能创建状态定时器")
		return
	}
	defer u("KillTimer", 0, watch)
	// Do not adopt a button that was already held when enabling.
	wasHeld = pressed(2) || pressed(4)
	var last xy
	var lastEvents uint64
	var misses int
	var lastRetry time.Time
	pulse.Store(time.Now().UnixMilli())
	ready.Store(true)
	s.started <- nil
	defer ready.Store(false)
	for !s.cancelled.Load() && !exiting.Load() && int32(u("GetMessageW", uintptr(unsafe.Pointer(&m)), 0, 0, 0)) > 0 {
		if s.cancelled.Load() || exiting.Load() {
			break
		}
		if !active() {
			if paused.Load() {
				// During the startup handshake the hook is installed but inactive.
				continue
			}
			// A stale heartbeat or a conflicting application cannot restart
			// an old drag. The next session needs an explicit enable action.
			paused.Store(true)
			latest.Store("鼠标监听已停止，请重新开启手势")
			return
		}
		if m.msg == 0x113 && m.hwnd == 0 && m.w == poll && poll != 0 {
			sampleTrigger()
			continue
		}
		if m.msg == 0x113 && m.hwnd == 0 && m.w == watch && watch != 0 {
			pulse.Store(time.Now().UnixMilli())
			var pos xy
			now := mouseEvents.Load()
			if u("GetCursorPos", uintptr(unsafe.Pointer(&pos))) != 0 {
				if now == lastEvents && last != pos {
					misses++
				} else if now != lastEvents {
					misses = 0
				}
				last = pos
				lastEvents = now
			}
			if active() && !s.cancelled.Load() && pen.c == nil && misses >= 2 && time.Since(lastRetry) > 5*time.Second {
				lastRetry = time.Now()
				if renewed := u("SetWindowsHookExW", 14, cb, canvasInstance, 0); renewed != 0 {
					u("UnhookWindowsHookEx", h)
					h = renewed
					stopSampling()
					cancel()
					recovered.Add(1)
					misses = 0
				}
			}
			continue
		}
		if m.msg == 0x113 && m.hwnd == 0 && m.w == sampleTimer && sampleTimer != 0 {
			sampleMotion()
			continue
		}
		u("TranslateMessage", uintptr(unsafe.Pointer(&m)))
		u("DispatchMessageW", uintptr(unsafe.Pointer(&m)))
	}
	stopSampling()
}

func popup(hwnd uintptr) {
	m := u("CreatePopupMenu")
	defer u("DestroyMenu", m)
	turnOn := paused.Load() || !ready.Load()
	label := "关闭手势"
	if turnOn {
		label = "开启手势"
	}
	exitLabel := "退出划迹"
	if emergencyReady.Load() {
		exitLabel += "\tCtrl+Alt+F10"
	}
	for i, s := range []string{"打开划迹设置", label, "测试轨迹", exitLabel} {
		u("AppendMenuW", m, 0, uintptr(i+1), uintptr(unsafe.Pointer(wide(s))))
	}
	var pt xy
	u("GetCursorPos", uintptr(unsafe.Pointer(&pt)))
	u("SetForegroundWindow", hwnd)
	switch u("TrackPopupMenu", m, 0x102, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0) {
	case 1:
		go view()
	case 2:
		if err := setGestures(turnOn); err != nil {
			latest.Store(err.Error())
			go view()
		}
	case 3:
		demoTrail()
	case 4:
		shutdown()
	}
	u("PostMessageW", hwnd, 0, 0, 0)
}
func proc(hwnd, msg, w, l uintptr) uintptr {
	switch msg {
	case clearTrailMessage:
		hideTrail()
		return 0
	case demoMessage:
		demoTrail()
		return 0
	case frameMessage:
		showPendingFrame()
		return 0
	case 0x113:
		if w == eraseTimer {
			hideExpired()
			return 0
		}
	case trayMsg:
		if l == 0x202 {
			go view()
		} else if l == 0x205 {
			popup(hwnd)
		}
		return 0
	case taskbar:
		if taskbar != 0 {
			shell.Call(0, uintptr(unsafe.Pointer(&data)))
		}
		return 0
	case 0x10:
		paused.Store(true)
		ready.Store(false)
		exiting.Store(true)
		u("PostQuitMessage", 0)
		return 0
	}
	return u("DefWindowProcW", hwnd, msg, w, l)
}
func native() {
	paused.Store(true)
	ready.Store(false)
	emergencyReady.Store(false)
	exiting.Store(false)
	u("SetProcessDpiAwarenessContext", ^uintptr(3))
	u("SetThreadDpiAwarenessContext", ^uintptr(3))
	var module windows.Handle
	windows.GetModuleHandleEx(2, nil, &module)

	c := cls{Proc: syscall.NewCallback(proc), Instance: uintptr(module), Name: wide("InkGestureCanvas")}
	c.Size = uint32(unsafe.Sizeof(c))
	u("RegisterClassExW", uintptr(unsafe.Pointer(&c)))
	overlay = u("CreateWindowExW", 0x080800a0, uintptr(unsafe.Pointer(c.Name)), uintptr(unsafe.Pointer(wide("InkGesture"))), 0x80000000, 0, 0, 1, 1, 0, 0, c.Instance, 0)
	if overlay == 0 {
		notice.Store("无法创建托盘窗口")
		select {}
	}
	defer releaseCanvas()
	initStrokeWindow(c.Instance)
	taskbar = u("RegisterWindowMessageW", uintptr(unsafe.Pointer(wide("TaskbarCreated"))))
	var pixels [1024]uint32
	var mask [128]byte
	for i := range pixels {
		x, y := i%32, i/32
		pixels[i] = 0xff095383
		if x >= 6 && x < 11 && y >= 9 && y < 25 || y >= 20 && y < 25 && x >= 7 && x <= 23 || x >= 19 && x < 24 && y >= 7 && y <= 16 {
			pixels[i] = 0xffffffff
		}
	}
	icon := u("CreateIcon", c.Instance, 32, 32, 1, 32, uintptr(unsafe.Pointer(&mask[0])), uintptr(unsafe.Pointer(&pixels[0])))
	data = iconData{Wnd: overlay, ID: 1, Flags: 7, Callback: uint32(trayMsg), Icon: icon}
	data.Size = uint32(unsafe.Sizeof(data))
	copy(data.Tip[:], windows.StringToUTF16("划迹 · InkGesture  |  单击打开设置"))
	shell.Call(0, uintptr(unsafe.Pointer(&data)))
	defer shell.Call(2, uintptr(unsafe.Pointer(&data)))
	stopKey := startEmergencyKey()
	defer stopKey()
	defer func() {
		exiting.Store(true)
		_ = winGestures.set(false)
		hideTrail()
	}()
	var m [64]byte
	for int32(u("GetMessageW", uintptr(unsafe.Pointer(&m[0])), 0, 0, 0)) > 0 {
		u("TranslateMessage", uintptr(unsafe.Pointer(&m[0])))
		u("DispatchMessageW", uintptr(unsafe.Pointer(&m[0])))
	}
}
