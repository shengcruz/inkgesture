package main

import (
	"errors"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
	"structs"
	"sync"
)

const platform = 1

var keyCodes = func() map[string]uint16 {
	k := map[string]uint16{"Ctrl": 59, "Alt": 58, "Shift": 56, "Meta": 55, "Tab": 48, "Enter": 36, "Space": 49, "Esc": 53, "Backspace": 51, "Delete": 117, "Home": 115, "End": 119, "PageUp": 116, "PageDown": 121, "Left": 123, "Up": 126, "Right": 124, "Down": 125, "[": 33, "]": 30, "-": 27, "=": 24, ",": 43, ".": 47, "/": 44}
	for i, c := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789" {
		k[string(c)] = []uint16{0, 11, 8, 2, 14, 3, 5, 4, 34, 38, 40, 37, 46, 45, 31, 35, 12, 15, 1, 17, 32, 9, 13, 7, 16, 6, 29, 18, 19, 20, 21, 23, 22, 26, 28, 25}[i]
	}
	for i, f := range strings.Fields("F1 F2 F3 F4 F5 F6 F7 F8 F9 F10 F11 F12") {
		k[f] = []uint16{122, 120, 99, 118, 96, 97, 98, 100, 101, 109, 103, 111}[i]
	}
	return k
}()
var lockFile *os.File

func unique() bool {
	var err error
	lockFile, err = os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	return err == nil && unix.Flock(int(lockFile.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil
}
func otherRunning() bool {
	// Check process names without querying other apps' windows or document titles.
	pids, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return false
	}
	for i := range pids {
		n := strings.ToLower(unix.ByteSliceToString(pids[i].Proc.P_comm[:]))
		if n == "wgestures" || n == "wgestures2" || n == "wgestures 2" {
			return true
		}
	}
	return false
}

type location struct {
	_    structs.HostLayout
	X, Y float64
}
type rectangle struct {
	_          structs.HostLayout
	X, Y, W, H float64
}
type id = objc.ID

func sel(n string) objc.SEL           { return objc.RegisterName(n) }
func cls(n string) id                 { return id(objc.GetClass(n)) }
func msg(o id, n string, a ...any) id { return o.Send(sel(n), a...) }
func ns(s string) id                  { return msg(cls("NSString"), "stringWithUTF8String:", s) }
func alloc(n string) id               { return msg(cls(n), "alloc") }

var (
	tap                  uintptr
	makeTap              func(uint32, uint32, uint32, uint64, uintptr, uintptr) uintptr
	enable               func(uintptr, bool)
	where                func(uintptr) location
	flags                func(uintptr) uint64
	field                func(uintptr, uint32) int64
	setField             func(uintptr, uint32, int64)
	mouse                func(uintptr, uint32, location, uint32) uintptr
	keyboard             func(uintptr, uint16, bool) uintptr
	setFlags             func(uintptr, uint64)
	post                 func(uint32, uintptr)
	release              func(uintptr)
	makeSource           func(uintptr, uintptr, int64) uintptr
	addSource            func(uintptr, uintptr, uintptr)
	mainLoop             func() uintptr
	pathCreate           func() uintptr
	moveTo, lineTo       func(uintptr, uintptr, float64, float64)
	window, layer, label id
	displayHeight        float64
	frontPID             id
)

const marker = 0x494e4b47

func loadFramework(n string) uintptr {
	h, e := purego.Dlopen("/System/Library/Frameworks/"+n+".framework/"+n, purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	if e != nil {
		panic(e)
	}
	return h
}
func emit(e uintptr) {
	if e == 0 {
		return
	}
	setField(e, 42, marker)
	post(1, e)
	release(e)
}
func click(btn string, p Point) {
	pt := location{X: float64(p.X), Y: float64(p.Y)}
	down, b := uint32(3), uint32(1)
	if btn == "middle" {
		down = 25
		b = 2
	}
	for _, kind := range []uint32{down, down + 1} {
		e := mouse(0, kind, pt, b)
		if e != 0 {
			setField(e, 1, 1)
			emit(e)
		}
	}
}
func sendKeys(ks []string) {
	mods := map[string]uint64{"Shift": 1 << 17, "Ctrl": 1 << 18, "Alt": 1 << 19, "Meta": 1 << 20}
	var bits uint64
	for i := 0; i < 2*len(ks); i++ {
		down := i < len(ks)
		k := ks[min(i, 2*len(ks)-1-i)]
		if down {
			bits |= mods[k]
		} else {
			bits &^= mods[k]
		}
		e := keyboard(0, keyCodes[k], down)
		if e != 0 {
			setFlags(e, bits)
			emit(e)
		}
	}
}
func current() (string, id) {
	app := msg(msg(cls("NSWorkspace"), "sharedWorkspace"), "frontmostApplication")
	name := msg(msg(app, "executableURL"), "lastPathComponent")
	if name == 0 {
		return "", 0
	}
	exe := objc.Send[string](name, sel("UTF8String"))
	if exe == "Electron" {
		bundle := msg(msg(app, "bundleURL"), "lastPathComponent")
		if bundle != 0 {
			exe = strings.TrimSuffix(objc.Send[string](bundle, sel("UTF8String")), ".app")
		}
	}
	return exe, msg(app, "processIdentifier")
}
func onMouse(_ uintptr, kind uint32, event, _ uintptr) uintptr {
	if kind >= 0xfffffffe {
		cancel()
		enable(tap, !paused.Load())
		return event
	}
	if field(event, 42) == marker {
		return event
	}
	btn := "right"
	if kind >= 25 {
		if field(event, 3) != 2 {
			return event
		}
		btn = "middle"
	}
	pos := where(event)
	p := Point{int(pos.X), int(pos.Y)}
	switch kind {
	case 3, 25:
		if pen.c == nil && active() && cfg.Load().Button == btn {
			name, pid := current()
			frontPID = pid
			if begin(btn, p, name, flags(event)&0x1e0000 != 0) {
				return 0
			}
		}
	case 7, 27:
		if pen.c != nil && pen.c.Button == btn {
			drag(p)
			return 0
		}
	case 4, 26:
		if pen.c != nil && pen.c.Button == btn {
			name, pid := current()
			if pid != frontPID || (pen.moved && flags(event)&0x1e0000 != 0) {
				cancel()
			} else {
				finish(p, name)
			}
			return 0
		}
	}
	return event
}
func paint(pts []Point, text string) {
	if window == 0 && len(pts) == 0 {
		return
	}
	if len(pts) == 0 {
		msg(window, "orderOut:", id(0))
		return
	}
	if window == 0 {
		screen := msg(msg(cls("NSScreen"), "screens"), "firstObject")
		displayHeight = objc.Send[rectangle](screen, sel("frame")).H
		window = msg(alloc("NSWindow"), "initWithContentRect:styleMask:backing:defer:", rectangle{W: 10, H: 10}, 0, 2, false)
		msg(window, "setOpaque:", false)
		msg(window, "setHasShadow:", false)
		msg(window, "setIgnoresMouseEvents:", true)
		clear := msg(cls("NSColor"), "clearColor")
		msg(window, "setBackgroundColor:", clear)
		msg(window, "setLevel:", 101)
		msg(window, "setCollectionBehavior:", 1|16|256)
		content := msg(window, "contentView")
		msg(content, "setWantsLayer:", true)
		layer = msg(cls("CAShapeLayer"), "layer")
		msg(msg(content, "layer"), "addSublayer:", layer)
		msg(layer, "setStrokeColor:", msg(msg(cls("NSColor"), "systemTealColor"), "CGColor"))
		msg(layer, "setFillColor:", msg(clear, "CGColor"))
		msg(layer, "setLineWidth:", 5.0)
		msg(layer, "setLineCap:", ns("round"))
		msg(layer, "setLineJoin:", ns("round"))
		label = msg(alloc("NSTextField"), "initWithFrame:", rectangle{W: 200, H: 26})
		msg(label, "setBordered:", false)
		msg(label, "setEditable:", false)
		msg(label, "setSelectable:", false)
		msg(label, "setBackgroundColor:", msg(cls("NSColor"), "blackColor"))
		msg(label, "setTextColor:", msg(cls("NSColor"), "whiteColor"))
		msg(label, "setFont:", msg(cls("NSFont"), "boldSystemFontOfSize:", 16.0))
		msg(content, "addSubview:", label)
	}
	lo, hi := pts[0], pts[0]
	for _, p := range pts {
		lo.X = min(lo.X, p.X)
		lo.Y = min(lo.Y, p.Y)
		hi.X = max(hi.X, p.X)
		hi.Y = max(hi.Y, p.Y)
	}
	lo.X -= 8
	hi.Y += 50
	r := rectangle{X: float64(lo.X), Y: displayHeight - float64(hi.Y), W: float64(hi.X - lo.X + 260), H: float64(hi.Y - lo.Y + 10)}
	transaction := cls("CATransaction")
	msg(transaction, "begin")
	msg(transaction, "setDisableActions:", true)
	msg(window, "setFrame:display:", r, false)
	msg(layer, "setFrame:", rectangle{W: r.W, H: r.H})
	path := pathCreate()
	for i, p := range pts {
		fn := lineTo
		if i == 0 {
			fn = moveTo
		}
		fn(path, 0, float64(p.X-lo.X), float64(hi.Y-p.Y))
	}
	msg(layer, "setPath:", path)
	release(path)
	last := pts[len(pts)-1]
	msg(label, "setStringValue:", ns(" "+text+" "))
	msg(label, "sizeToFit")
	msg(label, "setFrameOrigin:", location{X: float64(last.X - lo.X + 14), Y: float64(hi.Y - last.Y - 34)})
	msg(transaction, "commit")
	msg(window, "orderFrontRegardless")
}

var tapMu sync.Mutex
var tapHandler id

func setGestures(on bool) error {
	tapMu.Lock()
	defer tapMu.Unlock()
	if on && (blocked.Load() || !ready.Load()) {
		return errors.New("请检查辅助功能权限和其他手势软件")
	}
	paused.Store(!on)
	if ready.Load() {
		msg(tapHandler, "performSelectorOnMainThread:withObject:waitUntilDone:", sel("updateInk:"), id(0), false)
	}
	return nil
}
func statusBar() {
	c, err := objc.RegisterClass("InkGestureMenuHandler", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: sel("showInk:"), Fn: func(_ id, _ objc.SEL, sender id) { go view() }},
		{Cmd: sel("startInk:"), Fn: func(_ id, _ objc.SEL, _ id) {
			if setGestures(true) != nil {
				go view()
			}
		}},
		{Cmd: sel("stopInk:"), Fn: func(_ id, _ objc.SEL, _ id) { _ = setGestures(false) }},
		{Cmd: sel("updateInk:"), Fn: func(_ id, _ objc.SEL, _ id) { cancel(); enable(tap, !paused.Load() && !blocked.Load()) }},
		{Cmd: sel("quitInk:"), Fn: func(_ id, _ objc.SEL, _ id) { os.Exit(0) }},
	})
	if err != nil {
		panic(err)
	}
	handler := msg(id(c), "new")
	tapHandler = handler
	item := msg(msg(cls("NSStatusBar"), "systemStatusBar"), "statusItemWithLength:", -1.0)
	msg(item, "retain")
	msg(msg(item, "button"), "setTitle:", ns("划迹"))
	menu := msg(cls("NSMenu"), "new")
	for _, pair := range [][2]string{{"打开设置", "showInk:"}, {"开启手势", "startInk:"}, {"关闭手势", "stopInk:"}, {"退出划迹", "quitInk:"}} {
		x := msg(menu, "addItemWithTitle:action:keyEquivalent:", ns(pair[0]), sel(pair[1]), ns(""))
		msg(x, "setTarget:", handler)
	}
	msg(item, "setMenu:", menu)
}
func shutdown() { os.Exit(0) }
func native() {
	loadFramework("Cocoa")
	loadFramework("QuartzCore")
	cg := loadFramework("CoreGraphics")
	cf := loadFramework("CoreFoundation")
	for n, f := range map[string]any{"CGEventTapCreate": &makeTap, "CGEventTapEnable": &enable, "CGEventGetLocation": &where, "CGEventGetFlags": &flags, "CGEventGetIntegerValueField": &field, "CGEventSetIntegerValueField": &setField, "CGEventCreateMouseEvent": &mouse, "CGEventCreateKeyboardEvent": &keyboard, "CGEventSetFlags": &setFlags, "CGEventPost": &post, "CGPathCreateMutable": &pathCreate, "CGPathMoveToPoint": &moveTo, "CGPathAddLineToPoint": &lineTo} {
		purego.RegisterLibFunc(f, cg, n)
	}
	for n, f := range map[string]any{"CFRelease": &release, "CFMachPortCreateRunLoopSource": &makeSource, "CFRunLoopAddSource": &addSource, "CFRunLoopGetMain": &mainLoop} {
		purego.RegisterLibFunc(f, cf, n)
	}
	pool := msg(cls("NSAutoreleasePool"), "new")
	initWindowActions(cf)
	defer msg(pool, "drain")
	app := msg(cls("NSApplication"), "sharedApplication")
	msg(app, "setActivationPolicy:", 1)
	statusBar()
	tap = makeTap(1, 0, 0, 1<<3|1<<4|1<<7|1<<25|1<<26|1<<27, purego.NewCallback(onMouse), 0)
	if tap == 0 {
		notice.Store("请在系统设置的「隐私与安全性 → 辅助功能」中允许划迹，然后退出并重新打开应用。")
	} else {
		// kCFRunLoopCommonModes is an exported CFStringRef variable, not a function.
		var lookup func(uintptr, string) *uintptr
		purego.RegisterLibFunc(&lookup, purego.RTLD_DEFAULT, "dlsym")
		modes := lookup(cf, "kCFRunLoopCommonModes")
		if modes == nil || *modes == 0 {
			panic("missing CoreFoundation run loop modes")
		}
		source := makeSource(0, tap, 0)
		addSource(mainLoop(), source, *modes)
		enable(tap, false)
		ready.Store(true)
	}
	msg(app, "run")
}
