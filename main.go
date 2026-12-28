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
	if err = os.Rename(tmp.Name(), filepath.Join(dir, "settings.json")); err == nil {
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
	version := "1.1.4"
	if platform == 0 {
		version = "1.1.6"
	}
	return map[string]any{"version": version, "shortClicks": shortClicks.Load(), "nativeClicks": nativeClicks.Load(), "clickFailures": clickFailures.Load(), "active": active() && live, "inputEvents": mouseEvents.Load(), "presses": buttonEvents.Load(), "accepted": acceptedDrags.Load(), "frames": draws.Load(), "polledDrags": fallbackCount.Load(), "recoveries": recovered.Load(), "heartbeat": pulse.Load(), "blocked": blocked.Load(), "notice": warning, "last": latest.Load(), "paused": paused.Load(), "ready": live, "platform": platform, "preview": preview}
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
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128*1024))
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
		case "/pause":
			paused.Store(!paused.Load())
			enc.Encode(state())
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
	if err := os.MkdirAll(dir, 0700); err != nil {
		panic(err)
	}
	info := filepath.Join(dir, "session")
	if !preview && !unique() {
		if b, e := os.ReadFile(info); e == nil && regexp.MustCompile(`^http://127[.]0[.]0[.]1:[0-9]{1,5}/#[a-f0-9]{64}$`).Match(b) {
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
	os.WriteFile(info, []byte(address), 0600)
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
			blocked.Store(otherRunning())
		}
	}()
	if len(os.Args) != 2 || os.Args[1] != "--background" {
		go func() { time.Sleep(400 * time.Millisecond); view() }()
	}
	native()
}
