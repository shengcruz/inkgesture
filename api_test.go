package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

// Exercise the local API in process, with no native listener or user settings.
func isolatedAPI(t *testing.T, local Config) func(path, body string, status int) []byte {
	t.Helper()
	oldDir, oldPreview, oldConfig := dir, preview, cfg.Load()
	oldPaused, oldReady, oldBlocked := paused.Load(), ready.Load(), blocked.Load()
	dir = t.TempDir()
	t.Cleanup(func() {
		dir, preview = oldDir, oldPreview
		cfg.Store(oldConfig)
		paused.Store(oldPaused)
		ready.Store(oldReady)
		blocked.Store(oldBlocked)
	})
	preview = true
	paused.Store(true)
	ready.Store(false)
	blocked.Store(false)
	if err := save(local); err != nil {
		t.Fatal(err)
	}

	const host = "127.0.0.1:15366"
	token := strings.Repeat("a", 64)
	handler := api(host, token)
	return func(path, body string, status int) []byte {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "http://"+host+path, strings.NewReader(body))
		r.Header.Set("Origin", "http://"+host)
		r.Header.Set("X-Ink", token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: got %d, want %d: %s", path, w.Code, status, w.Body)
		}
		if !paused.Load() || ready.Load() || blocked.Load() || cfg.Load().Enabled != local.Enabled {
			t.Fatalf("%s unexpectedly changed listener state or activation preference", path)
		}
		return w.Body.Bytes()
	}
}

func TestLocalAPIEnabled(t *testing.T) {
	post := isolatedAPI(t, defaults())
	post("/enabled", "null", http.StatusBadRequest)
	post("/enabled", "true", http.StatusConflict)
	post("/enabled", "false", http.StatusConflict)
}

func TestLocalAPIImport(t *testing.T) {
	local := defaults()
	local.Enabled = false
	local.Ignore = "keep-local"
	local.Rules = []Rule{{"D", "A & B", "F1", ""}}
	post := isolatedAPI(t, local)
	assertSettings := func(want Config) {
		t.Helper()
		var saved Config
		b, err := os.ReadFile(filepath.Join(dir, "settings.json"))
		if err != nil || json.Unmarshal(b, &saved) != nil || !reflect.DeepEqual(saved, want) || !reflect.DeepEqual(*cfg.Load(), want) {
			t.Fatalf("settings mismatch: disk=%s memory=%+v want=%+v err=%v", b, cfg.Load(), want, err)
		}
	}
	exported := post("/portable", "", http.StatusOK)
	if !bytes.Equal(exported, portableConfig(local, platform)) {
		t.Fatalf("unexpected export: %s", exported)
	}
	incoming := defaults()
	incoming.Rules = []Rule{{"D", "C & D", "F2", ""}, {"U", "新增", "F3", ""}}
	data := string(portableConfig(incoming, platform))
	var keep, replace importPlan
	if err := json.Unmarshal(post("/plan", data, http.StatusOK), &keep); err != nil || keep.Added != 1 || keep.Kept != 1 || keep.Changed != 0 || !reflect.DeepEqual(keep.Config.Rules, []Rule{local.Rules[0], incoming.Rules[1]}) {
		t.Fatalf("unexpected merge preview: %+v, %v", keep, err)
	}
	want := local
	want.Rules = incoming.Rules
	if err := json.Unmarshal(post("/plan-overwrite", data, http.StatusOK), &replace); err != nil || replace.Changed != 1 || !reflect.DeepEqual(replace.Config, want) {
		t.Fatalf("unexpected overwrite preview: %+v, %v", replace, err)
	}
	// A browser serializes & literally while json.Marshal escapes it.
	req := func(base Config) string {
		var body bytes.Buffer
		enc := json.NewEncoder(&body)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(map[string]any{"Base": base, "Data": json.RawMessage(data), "Overwrite": true}); err != nil {
			t.Fatal(err)
		}
		return body.String()
	}
	stale := local
	stale.Threshold++
	post("/import", req(stale), http.StatusConflict)
	post("/undo-import", "", http.StatusBadRequest)
	assertSettings(local)

	var applied, restored Config
	if err := json.Unmarshal(post("/import", req(local), http.StatusOK), &applied); err != nil || !reflect.DeepEqual(applied, want) {
		t.Fatalf("unexpected import: %+v, %v", applied, err)
	}
	post("/import", req(local), http.StatusConflict)
	assertSettings(want)
	if err := json.Unmarshal(post("/undo-import", "", http.StatusOK), &restored); err != nil || !reflect.DeepEqual(restored, local) {
		t.Fatalf("unexpected undo: %+v, %v", restored, err)
	}
	assertSettings(local)
}

func TestLocalAPIQuitSession(t *testing.T) {
	// Never use the app's /quit handler here. It would terminate the test process.
	token := strings.Repeat("b", 64)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.RequestURI != "/quit" || r.Header.Get("Origin") != "http://"+r.Host || r.Header.Get("X-Ink") != token {
			t.Error("invalid quit request")
		}
		if calls.Add(1) > 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "session")
	if err := quitSession(path); err != nil {
		t.Fatal("missing session should be a no-op", err)
	}
	if err := os.WriteFile(path, []byte(srv.URL+"/#bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if quitSession(path) == nil || calls.Load() != 0 {
		t.Fatal("invalid session was accepted")
	}
	if err := os.WriteFile(path, []byte(srv.URL+"/#"+token), 0600); err != nil {
		t.Fatal(err)
	}
	if err := quitSession(path); err != nil || calls.Load() != 1 {
		t.Fatal("expected one quit request", err)
	}
	if quitSession(path) == nil || calls.Load() != 2 {
		t.Fatal("expected a rejected quit request to return an error")
	}
}
