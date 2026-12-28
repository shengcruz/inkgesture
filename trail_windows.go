package main

import (
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	frameMessage    = 0x8012
	eraseTimer      = 0x7301
	badgeBackground = 0xE8F3FF // warm white
	badgeText       = 0x083796 // burnt orange
	trailColor      = 0x005BFF // COLORREF, orange
)

type frame struct {
	points []Point
	label  string
	final  bool
}

var nextFrame atomic.Pointer[frame]
var hideAt time.Time
var canvas struct {
	dc, bmp, old, font, brush uintptr
	width, height             int
}

// Enqueue an immutable snapshot, replacing outdated frames when the display is busy.
func paint(points []Point, label string) {
	if overlay == 0 {
		return
	}
	f := &frame{final: len(points) == 0}
	if f.final && pen.moved {
		points = pen.points
		p := recognize(points, pen.c.Threshold)
		label = arrows(p) + "  " + pen.c.match(p, pen.app).Name
	}
	f.label = strings.TrimSpace(label)
	f.points = append([]Point(nil), points...)
	if nextFrame.Swap(f) == nil {
		if u("PostMessageW", overlay, frameMessage, 0, 0) == 0 {
			nextFrame.CompareAndSwap(f, nil)
		}
	}
}

func releaseCanvas() {
	if canvas.dc != 0 {
		g("SelectObject", canvas.dc, canvas.old)
		g("DeleteObject", canvas.bmp)
		g("DeleteDC", canvas.dc)
		canvas.dc = 0
	}
	if canvas.font != 0 {
		g("DeleteObject", canvas.font)
		canvas.font = 0
	}
	if canvas.brush != 0 {
		g("DeleteObject", canvas.brush)
		canvas.brush = 0
	}
}
func allocateCanvas(screen uintptr, w, h int) bool {
	if canvas.dc != 0 && w <= canvas.width && h <= canvas.height {
		return true
	}
	w = (w + 127) &^ 127
	h = (h + 127) &^ 127
	if w <= 0 || h <= 0 || w*h > 48*1024*1024 {
		return false
	}
	releaseCanvas()
	dc := g("CreateCompatibleDC", screen)
	if dc == 0 {
		return false
	}
	bmp := g("CreateCompatibleBitmap", screen, uintptr(w), uintptr(h))
	if bmp == 0 {
		g("DeleteDC", dc)
		return false
	}
	canvas.dc = dc
	canvas.bmp = bmp
	canvas.width = w
	canvas.height = h
	canvas.old = g("SelectObject", dc, bmp)
	canvas.brush = g("CreateSolidBrush", trailColor)
	canvas.font = g("CreateFontW", 32, 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 3, 0, uintptr(unsafe.Pointer(wide("Microsoft YaHei UI"))))
	return true
}
func hideTrail() {
	u("KillTimer", overlay, eraseTimer)
	hideAt = time.Time{}
	if strokeWindow != 0 {
		u("DestroyWindow", strokeWindow)
		strokeWindow = 0
	}
	if canvas.width*canvas.height > 1024*1024 {
		releaseCanvas()
	}
}
func hideExpired() {
	if !hideAt.IsZero() && time.Now().After(hideAt) {
		hideTrail()
	}
}
func showPendingFrame() {
	f := nextFrame.Swap(nil)
	if f == nil {
		return
	}
	if len(f.points) < 2 {
		hideTrail()
		return
	}
	u("KillTimer", overlay, eraseTimer)
	hideAt = time.Time{}
	if !presentTrail(f) {
		hideTrail()
		latest.Store("Windows 未能绘制轨迹")
		return
	}
	draws.Add(1)
	if f.final {
		hideAt = time.Now().Add(380 * time.Millisecond)
		if u("SetTimer", overlay, eraseTimer, 400, 0) == 0 {
			hideTrail()
		}
	}
}
func presentTrail(f *frame) bool {
	lo, hi := f.points[0], f.points[0]
	for _, p := range f.points {
		lo.X = min(lo.X, p.X)
		lo.Y = min(lo.Y, p.Y)
		hi.X = max(hi.X, p.X)
		hi.Y = max(hi.Y, p.Y)
	}
	lo.X -= 18
	lo.Y -= 18
	w, h := hi.X-lo.X+19, hi.Y-lo.Y+19
	if f.label != "" {
		w += 480
		h += 80
	}
	screen := u("GetDC", 0)
	if screen == 0 {
		return false
	}
	defer u("ReleaseDC", 0, screen)
	if !allocateCanvas(screen, w, h) {
		return false
	}
	dc := canvas.dc
	area := [4]int32{0, 0, int32(w), int32(h)}
	u("FillRect", dc, uintptr(unsafe.Pointer(&area)), canvas.brush)
	points := make([]xy, len(f.points))
	for i, p := range f.points {
		points[i] = xy{int32(p.X - lo.X), int32(p.Y - lo.Y)}
	}
	// Widen an open polyline to obtain a solid native window region. No layered
	// window, color key, or capture-dependent blending is involved.
	if strokeWindow == 0 {
		strokeWindow = u("CreateWindowExW", 0x08000088, uintptr(unsafe.Pointer(wide("InkStroke112"))), uintptr(unsafe.Pointer(wide("InkGesture Trail"))), 0x80000000, 0, 0, 1, 1, 0, 0, canvasInstance, 0)
		if strokeWindow == 0 {
			return false
		}
	}
	dpi := u("GetDpiForWindow", strokeWindow)
	thickness := max(8, min(16, int(dpi)*8/96))
	// The clipping region is the stroke. Filling it directly keeps the caps and turns borderless.
	region := strokeRegion(dc, points, thickness)
	if region == 0 {
		return false
	}
	if f.label != "" {
		last := points[len(points)-1]
		x, y := last.X+26, last.Y+25
		old := g("SelectObject", dc, canvas.font)
		g("SetTextColor", dc, badgeText)
		g("SetBkColor", dc, badgeBackground)
		txt, err := windows.UTF16FromString("  " + f.label + "  ")
		if err == nil {
			var extent xy
			g("GetTextExtentPoint32W", dc, uintptr(unsafe.Pointer(&txt[0])), uintptr(len(txt)-1), uintptr(unsafe.Pointer(&extent)))
			badge := g("CreateRoundRectRgn", uintptr(x), uintptr(y), uintptr(x+extent.X), uintptr(y+extent.Y+14), 14, 14)
			g("SetDCBrushColor", dc, badgeBackground)
			g("FillRgn", dc, badge, g("GetStockObject", 18)) // DC_BRUSH
			g("CombineRgn", region, region, badge, 2)
			g("DeleteObject", badge)
			g("TextOutW", dc, uintptr(x), uintptr(y+6), uintptr(unsafe.Pointer(&txt[0])), uintptr(len(txt)-1))
		}
		g("SelectObject", dc, old)
	}
	if u("SetWindowRgn", strokeWindow, region, 0) == 0 {
		g("DeleteObject", region)
		return false
	}
	if u("SetWindowPos", strokeWindow, ^uintptr(0), uintptr(lo.X), uintptr(lo.Y), uintptr(w), uintptr(h), 0x150) == 0 {
		return false
	}
	return u("RedrawWindow", strokeWindow, 0, 0, 0x101) != 0
}

const demoMessage = 0x8013

var strokeWindow, canvasInstance uintptr

func initStrokeWindow(instance uintptr) {
	canvasInstance = instance
	c := cls{Proc: syscall.NewCallback(strokeProc), Instance: instance, Name: wide("InkStroke112")}
	c.Size = uint32(unsafe.Sizeof(c))
	u("RegisterClassExW", uintptr(unsafe.Pointer(&c)))
}
func strokeProc(hwnd, msg, w, l uintptr) uintptr {
	switch msg {
	case 0x84:
		return ^uintptr(0) // HTTRANSPARENT
	case 0x21:
		return 3 // MA_NOACTIVATE
	case 0x14:
		return 1
	case 15:
		var ps [96]byte
		dc := u("BeginPaint", hwnd, uintptr(unsafe.Pointer(&ps[0])))
		if dc != 0 && canvas.dc != 0 {
			g("BitBlt", dc, 0, 0, uintptr(canvas.width), uintptr(canvas.height), canvas.dc, 0, 0, 0x00CC0020)
		}
		u("EndPaint", hwnd, uintptr(unsafe.Pointer(&ps[0])))
		return 0
	}
	return u("DefWindowProcW", hwnd, msg, w, l)
}

func strokeRegion(dc uintptr, pts []xy, width int) uintptr {
	brush := struct {
		style, color uint32
		hatch        uintptr
	}{}
	pn := g("ExtCreatePen", 0x10000, uintptr(width), uintptr(unsafe.Pointer(&brush)), 0, 0)
	if pn == 0 {
		return 0
	}
	old := g("SelectObject", dc, pn)
	g("SetPolyFillMode", dc, 2)
	g("BeginPath", dc)
	g("Polyline", dc, uintptr(unsafe.Pointer(&pts[0])), uintptr(len(pts)))
	g("EndPath", dc)
	g("WidenPath", dc)
	reg := g("PathToRegion", dc)
	g("SelectObject", dc, old)
	g("DeleteObject", pn)
	return reg
}

func demoTrail() {
	x, y := int(u("GetSystemMetrics", 0))/2, int(u("GetSystemMetrics", 1))/2
	f := frame{points: []Point{{x - 240, y + 100}, {x - 90, y - 50}, {x + 20, y + 60}, {x + 230, y - 150}}, label: "划迹 · 轨迹测试"}
	if presentTrail(&f) {
		hideAt = time.Now().Add(2600 * time.Millisecond)
		u("SetTimer", overlay, eraseTimer, 2650, 0)
	} else {
		latest.Store("轨迹测试失败")
	}
}
