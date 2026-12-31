package main

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Live state is per run. A saved preference, imported config, or monitor
// recovery must never install a hook by itself.
const (
	emergencyID       = 0x317
	emergencyMods     = 0x4003 // MOD_NOREPEAT | MOD_CONTROL | MOD_ALT
	emergencyKey      = 0x79   // VK_F10
	wmHotkey          = 0x0312
	stopMouseMessage  = 0x8014
	clearTrailMessage = 0x8015
	listenerTimeout   = 900 * time.Millisecond
)

var errShortcut = errors.New("Ctrl+Alt+F10 被占用或不可用，手势已关闭。请释放该快捷键后重新打开划迹。")
var errStop = errors.New("鼠标监听未能及时退出，划迹将自动关闭。")
var exiting atomic.Bool
var sessionGeneration atomic.Uint64

type mouseSession struct {
	thread    atomic.Uint32
	cancelled atomic.Bool
	started   chan error
	done      chan struct{}
}

// Serialize the tray and local API. No wait on either the listener's
// callback thread or the tray is required to trigger the emergency exit.
type listenerGate struct {
	mu      sync.Mutex
	session *mouseSession
	run     func(*mouseSession)
	wake    func(uint32)
	timeout time.Duration
}

var winGestures = listenerGate{
	run:     mouseThread,
	wake:    func(id uint32) { u("PostThreadMessageW", uintptr(id), stopMouseMessage, 0, 0) },
	timeout: listenerTimeout,
}

func setGestures(on bool) error {
	err := winGestures.set(on)
	if errors.Is(err, errStop) {
		shutdown()
	}
	return err
}

func canStart() error {
	switch {
	case exiting.Load():
		return errors.New("划迹正在退出")
	case preview:
		return errors.New("练习模式不接管鼠标")
	case !emergencyReady.Load():
		return errShortcut
	case blocked.Load():
		return errors.New("请先退出 WGestures 再开启手势")
	}
	return nil
}

// Must hold g.mu. Disable interception before waiting for the Windows
// thread to exit and finish unhooking. Don't allow overlapping sessions.
func (g *listenerGate) stop() error {
	paused.Store(true)
	ready.Store(false)
	s := g.session
	if s == nil {
		return nil
	}
	sessionGeneration.Add(1)
	s.cancelled.Store(true)
	select {
	case <-s.done:
	default:
		if tid := s.thread.Load(); tid != 0 {
			g.wake(tid)
		}
		select {
		case <-s.done:
		case <-time.After(g.timeout):
			return errStop
		}
	}
	g.session = nil
	return nil
}

func (g *listenerGate) set(on bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !on {
		return g.stop()
	}
	if err := canStart(); err != nil {
		if stopErr := g.stop(); stopErr != nil {
			return stopErr
		}
		return err
	}
	if g.session != nil && !paused.Load() && ready.Load() {
		return nil
	}
	if err := g.stop(); err != nil {
		return err
	}
	s := &mouseSession{started: make(chan error, 1), done: make(chan struct{})}
	g.session = s
	go func() {
		defer close(s.done)
		defer ready.Store(false)
		defer pulse.Store(0)
		g.run(s)
	}()
	var err error
	select {
	case err = <-s.started:
		if err == nil {
			err = canStart()
		}
	case <-time.After(g.timeout):
		err = errors.New("开启监听超时，手势已关闭")
	}
	if err != nil {
		if stopErr := g.stop(); stopErr != nil {
			return stopErr
		}
		return err
	}
	paused.Store(false)
	if !ready.Load() || exiting.Load() {
		if stopErr := g.stop(); stopErr != nil {
			return stopErr
		}
		return errors.New("鼠标监听未就绪，手势已关闭")
	}
	return nil
}

// A dedicated, blocking Windows message queue keeps Ctrl+Alt+F10 independent
// from both the low-level mouse hook and the tray popup's modal loop.
func startEmergencyKey() func() {
	started := make(chan uintptr, 1)
	go func() {
		runtime.LockOSThread()
		var msg struct {
			hwnd uintptr
			id   uint32
			w, l uintptr
			rest [32]byte
		}
		u("PeekMessageW", uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 0)
		if u("RegisterHotKey", 0, emergencyID, emergencyMods, emergencyKey) == 0 {
			notice.Store(errShortcut.Error())
			started <- 0
			return
		}
		defer u("UnregisterHotKey", 0, emergencyID)
		emergencyReady.Store(true)
		defer emergencyReady.Store(false)
		started <- uintptr(windows.GetCurrentThreadId())
		for int32(u("GetMessageW", uintptr(unsafe.Pointer(&msg)), 0, 0, 0)) > 0 {
			if msg.id == wmHotkey && msg.w == emergencyID {
				break
			}
		}
		// Also fail closed if Windows ends this queue unexpectedly.
		shutdown()
	}()
	thread := <-started
	return func() {
		if thread != 0 && emergencyReady.Load() {
			u("PostThreadMessageW", thread, 0x12, 0, 0)
		}
	}
}

func shutdown() {
	if !exiting.CompareAndSwap(false, true) {
		return
	}
	paused.Store(true)
	ready.Store(false)
	// Bound exit even if a driver or the tray thread has stopped responding.
	time.AfterFunc(1200*time.Millisecond, func() { os.Exit(0) })
	go func() { _ = winGestures.set(false) }()
	if overlay != 0 {
		u("PostMessageW", overlay, 0x10, 0, 0)
	}
}
