package main

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed index.html
var page []byte
var address, dir string
var writing sync.Mutex
var preview bool
var emergencyReady atomic.Bool
var sessionRE = regexp.MustCompile(`^http://127[.]0[.]0[.]1:[0-9]{1,5}/#[a-f0-9]{64}$`)

// --quit is idempotent. It never starts a new listener or opens a browser.
func quitSession(path string) error {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !sessionRE.Match(b) {
		return fmt.Errorf("invalid session")
	}
	base := string(b[:len(b)-66])
	req, err := http.NewRequest("POST", base+"/quit", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Ink", string(b[len(b)-64:]))
	req.Header.Set("Origin", base)
	client := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("quit failed: %d", res.StatusCode)
	}
	return nil
}

func init() { runtime.LockOSThread() }
func view() {
	if preview {
		return
	}
	open(address)
}
func open(url string) {
	var cmd *exec.Cmd
	if platform == 0 {
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	} else {
		cmd = exec.Command("/usr/bin/open", url)
	}
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}
func save(c Config) error {
	if err := c.validate(); err != nil {
		return err
	}
	writing.Lock()
	defer writing.Unlock()
	return writeSettings("settings.json", c)
}
func writeSettings(name string, c Config) error {
	if err := c.validate(); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp, err := os.CreateTemp(dir, "config-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	cerr := tmp.Close()
	if err != nil {
		return err
	}
	if cerr != nil {
		return cerr
	}
	if err = os.Rename(tmp.Name(), filepath.Join(dir, name)); err == nil && name == "settings.json" {
		cfg.Store(&c)
	}
	return err
}

// Counts since launch only. No cursor coordinates or application history are stored.
var mouseEvents, buttonEvents, acceptedDrags, draws, recovered, fallbackCount atomic.Uint64
var pulse atomic.Int64
var shortClicks, nativeClicks, clickFailures atomic.Uint64

func state() map[string]any {
	warning := notice.Load()
	live := ready.Load()
	if platform == 0 && live && pulse.Load() > 0 && time.Now().UnixMilli()-pulse.Load() > 3000 {
		warning = "鼠标监听没有响应，请退出并重启划迹"
		live = false
	}
	version := "1.2.0"
	return map[string]any{"version": version, "emergencyReady": emergencyReady.Load(), "shortClicks": shortClicks.Load(), "nativeClicks": nativeClicks.Load(), "clickFailures": clickFailures.Load(), "active": active() && live, "inputEvents": mouseEvents.Load(), "presses": buttonEvents.Load(), "accepted": acceptedDrags.Load(), "frames": draws.Load(), "polledDrags": fallbackCount.Load(), "recoveries": recovered.Load(), "heartbeat": pulse.Load(), "blocked": blocked.Load(), "notice": warning, "last": latest.Load(), "paused": paused.Load(), "ready": live, "platform": platform, "preview": preview}
}
func api(host, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Host != host {
			http.Error(w, "host", 403)
			return
		}
		if r.URL.Path == "/" && r.Method == "GET" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(page)
			return
		}
		if r.Method != "POST" || r.Header.Get("X-Ink") != token || r.Header.Get("Origin") != "http://"+host {
			http.Error(w, "请从托盘重新打开设置", 403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512*1024))
		if err != nil {
			http.Error(w, "文件太大", 400)
			return
		}
		switch r.URL.Path {
		case "/config":
			enc.Encode(cfg.Load())
		case "/state":
			enc.Encode(state())
		case "/save", "/reset":
			c := defaults()
			if r.URL.Path == "/save" {
				c = Config{}
				d := json.NewDecoder(bytes.NewReader(body))
				d.DisallowUnknownFields()
				if !json.Valid(body) || d.Decode(&c) != nil || c.Rules == nil {
					http.Error(w, "配置格式错误", 400)
					return
				}
			}
			c.upgrade()
			if err := save(c); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			enc.Encode(c)
		case "/try":
			var pts []Point
			if json.Unmarshal(body, &pts) != nil || len(pts) < 2 || len(pts) > 2048 {
				http.Error(w, "请再画一次", 400)
				return
			}
			s := stroke{c: cfg.Load(), points: pts[:1:1]}
			for _, pt := range pts[1:] {
				s.add(pt)
			}
			path := ""
			if s.moved {
				path = recognize(s.points, s.c.Threshold)
			}
			enc.Encode(map[string]string{"path": path, "arrows": arrows(path), "name": s.c.match(path, "").Name})
		case "/enabled":
			var on *bool
			if json.Unmarshal(body, &on) != nil || on == nil {
				http.Error(w, "请指定开启或关闭", 400)
				return
			}
			if preview {
				http.Error(w, "练习模式不接管鼠标", 409)
				return
			}
			if *on && blocked.Load() {
				http.Error(w, "请先退出其他手势软件", 409)
				return
			}
			if err := setGestures(*on); err != nil {
				http.Error(w, err.Error(), 409)
				return
			}
			enc.Encode(state())
		case "/portable":
			w.Write(portableConfig(*cfg.Load(), platform))
		case "/plan", "/plan-overwrite":
			plan, err := planImport(*cfg.Load(), body, platform, r.URL.Path == "/plan-overwrite")
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			enc.Encode(plan)
		case "/import":
			var request struct {
				Data      json.RawMessage
				Base      *Config
				Overwrite bool
			}
			if json.Unmarshal(body, &request) != nil {
				http.Error(w, "导入格式错误", 400)
				return
			}
			writing.Lock()
			defer writing.Unlock()
			cur := cfg.Load()
			if request.Base == nil || !reflect.DeepEqual(request.Base, cur) {
				http.Error(w, "配置已变更，请重新预览文件", 409)
				return
			}
			plan, err := planImport(*cur, request.Data, platform, request.Overwrite)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			if err = writeSettings("before-import.json", *cur); err == nil {
				err = writeSettings("settings.json", plan.Config)
			}
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			enc.Encode(plan.Config)
		case "/undo-import":
			writing.Lock()
			defer writing.Unlock()
			b, err := os.ReadFile(filepath.Join(dir, "before-import.json"))
			var restore Config
			if err != nil || json.Unmarshal(b, &restore) != nil || restore.Rules == nil || restore.validate() != nil {
				http.Error(w, "没有可用的导入前备份", 400)
				return
			}
			if err = writeSettings("settings.json", restore); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			enc.Encode(restore)
		case "/permission":
			if platform == 1 && !preview {
				open("x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility")
			}
			enc.Encode(true)
		case "/quit":
			enc.Encode(true)
			go func() {
				time.Sleep(180 * time.Millisecond)
				if !preview {
					shutdown()
					time.Sleep(time.Second)
				}
				os.Exit(0)
			}()
		default:
			http.NotFound(w, r)
		}
	})
}
func main() {
	paused.Store(true)
	preview = len(os.Args) == 3 && os.Args[1] == "--preview"
	if preview {
		dir = os.Args[2]
	} else {
		base, err := os.UserConfigDir()
		if err != nil {
			panic(err)
		}
		dir = filepath.Join(base, "InkGesture")
	}
	if len(os.Args) == 2 && os.Args[1] == "--quit" {
		if err := quitSession(filepath.Join(dir, "session")); err != nil {
			os.Exit(1)
		}
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		panic(err)
	}
	info := filepath.Join(dir, "session")
	if !preview && !unique() {
		if b, e := os.ReadFile(info); e == nil && sessionRE.Match(b) {
			open(string(b))
		}
		return
	}
	c := defaults()
	if b, e := os.ReadFile(filepath.Join(dir, "settings.json")); e == nil {
		var saved Config
		if json.Unmarshal(b, &saved) == nil && saved.Rules != nil && saved.validate() == nil {
			saved.upgrade()
			c = saved
		} else {
			c.Enabled = false
			notice.Store("配置有误，已暂停。请检查配置后重新保存。")
		}
	}
	cfg.Store(&c)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	var key [32]byte
	if _, err = rand.Read(key[:]); err != nil {
		panic(err)
	}
	token := hex.EncodeToString(key[:])
	host := l.Addr().String()
	address = "http://" + host + "/#" + token
	if err := os.WriteFile(info, []byte(address), 0600); err != nil {
		l.Close()
		panic(err)
	}
	srv := &http.Server{Handler: api(host, token), ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 6 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 12 * time.Second}
	if preview {
		fmt.Println(address)
		srv.Serve(l)
		return
	}
	go srv.Serve(l)
	blocked.Store(otherRunning())
	go func() {
		for range time.Tick(2 * time.Second) {
			if now := otherRunning(); blocked.Swap(now) != now && now && !paused.Load() {
				_ = setGestures(false)
			}
		}
	}()
	if len(os.Args) != 2 || os.Args[1] != "--background" {
		go func() { time.Sleep(400 * time.Millisecond); view() }()
	}
	native()
}
