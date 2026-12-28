package main

import (
	"encoding/json"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRulesAndRecognition(t *testing.T) {
	c := defaults()
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	for _, p := range append([]Rule{{Path: "Q"}, {Path: "Z"}, {Path: "E"}, {Path: "C"}, {Path: "CQZE"}}, c.Rules...) {
		a := []Point{{0, 0}}
		x, y := 0, 0
		for _, k := range p.Path {
			theta := float64(strings.IndexRune(alphabet, k)) * math.Pi / 4
			for j := 1; j <= 16; j++ {
				a = append(a, Point{x + int(5*float64(j)*math.Cos(theta)) + j%3, y + int(5*float64(j)*math.Sin(theta)) + j%4})
			}
			x, y = a[len(a)-1].X, a[len(a)-1].Y
		}
		if got := recognize(a, c.Threshold); got != p.Path {
			t.Errorf("%s got %s", p.Path, got)
		}
	}
	if got := recognize([]Point{{0, 0}, {-45, 0}, {-82, 2}, {-82, 8}}, 30); got != "L" {
		t.Errorf("jitter %q", got)
	}
	for _, bad := range []string{"", "Mod", "Ctrl+", "Ctrl+Ctrl+A", "Ctrl+Alt+S+T", "Alt+Bogus"} {
		if _, ok := chord(bad); ok {
			t.Errorf("invalid %q", bad)
		}
	}
	c.Rules = append(c.Rules, Rule{"U", "特殊", "F2", "Editor.exe"})
	if c.match("U", "EDITOR").Keys != "F2" || c.match("U", "other").Keys != "Mod+C" {
		t.Fatal("scope")
	}
	c.Rules = append(c.Rules, Rule{"U", "重复", "F1", "Editor"})
	if c.validate() == nil {
		t.Fatal("duplicate")
	}
}
func TestAPI(t *testing.T) {
	dir = t.TempDir()
	c := defaults()
	cfg.Store(&c)
	paused.Store(true)
	defer paused.Store(false)
	h := api("127.0.0.1:12345", "abc")
	post := func(url, body, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://127.0.0.1:12345/"+url, strings.NewReader(body))
		r.Header.Set("Origin", "http://127.0.0.1:12345")
		r.Header.Set("X-Ink", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if post("save", "{}", "xxx").Code != 403 || post("save", "{}", "abc").Code != 400 {
		t.Error("rejected input")
	}
	if w := post("try", `[{"X":20,"Y":2},{"X":48,"Y":2}]`, "abc"); !strings.Contains(w.Body.String(), `"path":""`) {
		t.Error(w.Body.String())
	}
	if w := post("try", `[{"X":20,"Y":2},{"X":50,"Y":2}]`, "abc"); !strings.Contains(w.Body.String(), `"path":"R"`) {
		t.Error(w.Body.String())
	}
	c.Button = "middle"
	b, _ := json.Marshal(c)
	if post("save", string(b), "abc").Code != 200 || !paused.Load() {
		t.Error("pause was lost")
	}
	if _, err := os.Stat(filepath.Join(dir, "settings.json")); err != nil {
		t.Error(err)
	}
	if post("reset", "", "abc").Code != 200 || cfg.Load().Button != "right" {
		t.Fatal("reset")
	}
}
func TestBypass(t *testing.T) {
	c := defaults()
	c.Ignore = "acad.exe, Preview.app"
	cfg.Store(&c)
	ready.Store(true)
	defer ready.Store(false)
	if begin("right", Point{}, "ACAD", false) || begin("right", Point{}, "Preview", false) || begin("right", Point{}, "", true) || begin("middle", Point{}, "", false) {
		t.Fatal("bypass failed")
	}
	blocked.Store(true)
	defer blocked.Store(false)
	if begin("right", Point{}, "", false) {
		t.Fatal("conflict")
	}
}

func TestWindowDefaultsAndUpgrade(t *testing.T) {
	c := defaults()
	if len(c.Rules) != 18 || c.match("Z", "").Keys != "Minimize" || c.match("E", "").Keys != "Maximize" {
		t.Fatal("defaults")
	}
	c.Schema = 0
	c.Rules = []Rule{{"Z", "保留", "F2", ""}, {"E", "专用", "F3", "abc.exe"}}
	c.upgrade()
	c.upgrade()
	if c.validate() != nil || len(c.Rules) != 3 || c.match("Z", "").Keys != "F2" || c.match("E", "abc").Keys != "F3" || c.match("E", "").Keys != "Maximize" {
		t.Fatal(c)
	}
	c.Rules = c.Rules[:2]
	c.upgrade()
	if c.match("E", "").Keys != "" {
		t.Fatal("deleted rule returned")
	}
}
