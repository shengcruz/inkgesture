package main

import (
	"errors"
	"math"
	"strings"
	"sync/atomic"
	"time"
)

type Point struct{ X, Y int }
type Rule struct{ Path, Name, Keys, App string }
type Config struct {
	Button         string
	Threshold      int
	Trail, Enabled bool
	Ignore         string
	Rules          []Rule
	Schema         int
	MacFallback    string `json:",omitempty"`
}

const alphabet = "RCDZLQUE" // clockwise, starting at right
var names = map[rune]string{'R': "→", 'C': "↘", 'D': "↓", 'Z': "↙", 'L': "←", 'Q': "↖", 'U': "↑", 'E': "↗"}

func arrows(p string) string {
	var s string
	for _, k := range p {
		s += names[k]
	}
	return s
}

var windowRules = []Rule{{"Z", "最小化窗口", "Minimize", ""}, {"E", "最大化窗口", "Maximize", ""}}

func windowAction(key string) bool { return key == "Minimize" || key == "Maximize" }

// Version 1.0 files have no schema. Never replace custom bindings or re-add deleted rules.
func (c *Config) upgrade() {
	if c.Schema != 0 {
		return
	}
	for _, r := range windowRules {
		if len(c.Rules) < 250 && c.match(r.Path, "").Keys == "" {
			c.Rules = append(c.Rules, r)
		}
	}
	c.Schema = 1
}

func defaults() Config {
	return Config{"right", 30, true, true, "", []Rule{
		{"U", "复制", "Mod+C", ""}, {"D", "粘贴", "Mod+V", ""}, {"L", "后退", "Back", ""}, {"R", "前进", "Forward", ""},
		windowRules[0], windowRules[1],
		{"RD", "新建标签页", "Mod+T", ""}, {"DR", "关闭标签页", "Mod+W", ""}, {"UR", "下一标签页", "Ctrl+Tab", ""}, {"UL", "上一标签页", "Ctrl+Shift+Tab", ""},
		{"LUR", "刷新", "Mod+R", ""}, {"LU", "回到页首", "Top", ""}, {"LD", "前往页尾", "Bottom", ""}, {"UD", "撤销", "Mod+Z", ""},
		{"DU", "恢复关闭的标签页", "Mod+Shift+T", ""}, {"RU", "查找", "Mod+F", ""}, {"RUL", "取消", "Esc", ""}, {"URDL", "区域截图", "Capture", ""},
	}, 1, ""}
}
func appName(s string) string {
	return strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".exe"), ".app")
}
func (c *Config) ignore(app string) bool {
	for _, v := range strings.Split(c.Ignore, ",") {
		if appName(v) != "" && appName(v) == appName(app) {
			return true
		}
	}
	return false
}
func (c *Config) match(p, app string) Rule {
	var fallback Rule
	for _, r := range c.Rules {
		if r.Path != p {
			continue
		}
		if r.App == "" {
			fallback = r
		} else if appName(r.App) == appName(app) {
			return r
		}
	}
	return fallback
}
func (c *Config) validate() error {
	switch c.MacFallback {
	case "", "single", "all", "off":
	default:
		return errors.New("无法识别 Mac 最小化选项")
	}
	if c.Threshold < 12 || c.Threshold > 100 || (c.Button != "right" && c.Button != "middle") || len(c.Rules) > 250 || len(c.Ignore) > 2048 {
		return errors.New("触发参数或规则数量超出范围")
	}
	seen := map[string]bool{}
	for _, r := range c.Rules {
		if len(r.Path) < 1 || len(r.Path) > 10 || strings.Trim(r.Path, alphabet) != "" || strings.TrimSpace(r.Name) == "" || len(r.Name) > 100 || len(r.App) > 120 || strings.ContainsAny(r.App, ",\r\n") || (r.App != "" && appName(r.App) == "") {
			return errors.New("请检查手势、名称和应用名")
		}
		for i := 1; i < len(r.Path); i++ {
			if r.Path[i-1] == r.Path[i] {
				return errors.New("请合并相邻的相同方向")
			}
		}
		id := appName(r.App) + "|" + r.Path
		if seen[id] {
			return errors.New("同一应用内手势重复 " + arrows(r.Path))
		}
		seen[id] = true
		if _, ok := chord(r.Keys); !ok && !windowAction(r.Keys) {
			return errors.New("无法识别快捷键 " + r.Keys)
		}
	}
	return nil
}

var presets = map[string][2]string{"Back": {"Alt+Left", "Meta+["}, "Forward": {"Alt+Right", "Meta+]"}, "Top": {"Ctrl+Home", "Meta+Up"}, "Bottom": {"Ctrl+End", "Meta+Down"}, "Capture": {"Meta+Shift+S", "Meta+Shift+4"}}

func chord(keys string) ([]string, bool) {
	if v, ok := presets[keys]; ok {
		keys = v[platform]
	}
	ks := strings.Split(keys, "+")
	seen := map[string]bool{}
	for i, k := range ks {
		if k == "Mod" {
			k = []string{"Ctrl", "Meta"}[platform]
			ks[i] = k
		}
		_, ok := keyCodes[k]
		mod := k == "Shift" || k == "Ctrl" || k == "Meta" || k == "Alt"
		if !ok || seen[k] || mod == (i == len(ks)-1) {
			return nil, false
		}
		seen[k] = true
	}
	return ks, true
}

// Simplify the sampled stroke, then merge adjacent directions. Ignore short terminal hooks.
func recognize(pts []Point, t int) string {
	if len(pts) < 2 {
		return ""
	}
	var b strings.Builder
	var prev byte
	var visit func([]Point, int)
	visit = func(a []Point, depth int) {
		if b.Len() > 10 {
			return
		}
		start, end := a[0], a[len(a)-1]
		dx, dy := float64(end.X-start.X), float64(end.Y-start.Y)
		d2 := dx*dx + dy*dy
		best, at := float64(t)*0.43, 0
		for i := 1; i < len(a)-1; i++ {
			x, y := float64(a[i].X-start.X), float64(a[i].Y-start.Y)
			f := 0.0
			if d2 > 0 {
				f = math.Max(0, math.Min(1, (x*dx+y*dy)/d2))
			}
			if d := math.Hypot(x-f*dx, y-f*dy); d > best {
				best = d
				at = i
			}
		}
		if at != 0 && depth < 24 {
			visit(a[:at+1], depth+1)
			visit(a[at:], depth+1)
			return
		}
		if math.Sqrt(d2) < float64(t)*0.66 {
			return
		}
		dir := alphabet[(int(math.Round(math.Atan2(dy, dx)*4/math.Pi))+8)%8]
		if dir != prev {
			b.WriteByte(dir)
			prev = dir
		}
	}
	visit(pts, 0)
	return b.String()
}

var cfg atomic.Pointer[Config]
var blocked, paused, ready atomic.Bool
var notice, latest atomic.Value

type stroke struct {
	points             []Point
	c                  *Config
	app                string
	moved              bool
	started, lastPaint time.Time
	lastDrawn          int
}

var pen stroke

func active() bool {
	if !ready.Load() || paused.Load() || blocked.Load() {
		return false
	}
	if platform == 0 {
		if beat := pulse.Load(); beat > 0 && time.Now().UnixMilli()-beat > 3000 {
			return false
		}
	}
	return true
}
func begin(button string, p Point, app string, bypass bool) bool {
	c := cfg.Load()
	if !active() || bypass || button != c.Button || c.ignore(app) {
		return false
	}
	pen = stroke{points: []Point{p}, c: c, app: app, started: time.Now()}
	return true
}
func (s *stroke) add(p Point) {
	a := s.points[0]
	last := s.points[len(s.points)-1]
	if math.Hypot(float64(p.X-a.X), float64(p.Y-a.Y)) >= float64(s.c.Threshold) {
		s.moved = true
	}
	if p != last && len(s.points) < 2048 {
		s.points = append(s.points, p)
	}
}
func drag(p Point) {
	if pen.c == nil {
		return
	}
	pen.add(p)
	if !pen.c.Trail || pen.lastDrawn == len(pen.points) {
		return
	}
	if platform == 0 {
		if len(pen.points) < 2 || time.Since(pen.lastPaint) < 8*time.Millisecond {
			return
		}
	} else if !pen.moved || time.Since(pen.lastPaint) < time.Second/60 {
		return
	}
	pen.lastPaint = time.Now()
	pen.lastDrawn = len(pen.points)
	path := ""
	if pen.moved {
		path = recognize(pen.points, pen.c.Threshold)
	}
	paint(pen.points, arrows(path)+"  "+pen.c.match(path, pen.app).Name)
}
func cancel() {
	if pen.c != nil && (pen.moved || pen.lastDrawn > 0) && pen.c.Trail {
		paint(nil, "")
	}
	pen = stroke{}
}
func finish(p Point, app string) {
	if pen.c == nil {
		return
	}
	pen.add(p)
	s := pen
	cancel()
	if !s.moved {
		click(s.c.Button, p)
		return
	}
	if !active() || cfg.Load() != s.c || s.app != app || len(s.points) >= 2048 || time.Since(s.started) > 15*time.Second {
		latest.Store("已取消")
		return
	}
	path := recognize(s.points, s.c.Threshold)
	r := s.c.match(path, app)
	if r.Keys == "" {
		latest.Store(arrows(path) + " 未绑定")
		return
	}
	if windowAction(r.Keys) {
		latest.Store(arrows(path) + " " + r.Name)
		changeWindow(r.Keys)
		return
	}
	ks, ok := chord(r.Keys)
	if ok {
		latest.Store(arrows(path) + " " + r.Name)
		sendKeys(ks)
	}
}
