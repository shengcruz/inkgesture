package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestPortableRoundTrip(t *testing.T) {
	from := defaults()
	from.MacFallback = "all"
	from.Ignore = "not-exported"
	from.Rules = []Rule{
		{"L", "后退", "Back", ""},
		{"L", "关闭标签", "Mod+W", "Chrome.EXE"},
		{"U", "查找", "Mod+F", "Code.exe"},
		{"U", "存档", "Mod+S", "other.exe"},
	}
	data := portableConfig(from, 0)
	for _, bad := range []string{"Threshold", "Ignore", "Enabled", "Trail", "Button", "MacFallback", "not-exported"} {
		if bytes.Contains(data, []byte(bad)) {
			t.Fatalf("unexpected preference %q", bad)
		}
	}
	to := defaults()
	to.Button = "middle"
	to.Threshold = 76
	to.Trail = false
	to.Enabled = false
	to.Ignore = "AutoCAD"
	to.MacFallback = "off"
	to.Rules = []Rule{{"L", "后退", "Back", ""}}
	plan, err := planImport(to, data, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Added != 2 || plan.Skipped != 1 || plan.Kept != 1 || plan.Changed != 0 || len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "other.exe") {
		t.Fatalf("bad counts %+v", plan)
	}
	want := to
	want.Rules = []Rule{{"L", "后退", "Back", ""}, {"L", "关闭标签", "Mod+W", "Google Chrome"}, {"U", "查找", "Mod+F", "Visual Studio Code"}}
	if !reflect.DeepEqual(plan.Config, want) {
		t.Fatalf("wrong merged config %+v", plan.Config)
	}
	if plan.Config.match("L", "Google Chrome").Keys != "Mod+W" || plan.Config.match("L", "other").Keys != "Back" || plan.Config.match("U", "").Keys != "" {
		t.Fatal("scope widened")
	}
	back, err := planImport(from, portableConfig(plan.Config, 1), 0, false)
	if err != nil || back.Kept != 3 || back.Added != 0 || !reflect.DeepEqual(back.Config, from) {
		t.Fatal(err, back)
	}
}

func TestPortableConflictModes(t *testing.T) {
	local := defaults()
	local.Rules = []Rule{{"U", "复制", "Mod+C", ""}, {"U", "粘贴", "Mod+V", "CHROME.exe"}, {"D", "保留", "F2", ""}}
	other := defaults()
	other.Rules = []Rule{{"U", "关闭", "Mod+W", "chrome"}, {"U", "复制", "Mod+C", ""}, {"U", "保存", "Mod+S", "unknown"}}
	data := portableConfig(other, 0)
	for _, overwrite := range []bool{false, true} {
		plan, err := planImport(local, data, 0, overwrite)
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Conflicts) != 1 || len(plan.Warnings) != 0 || plan.Added != 1 || plan.Skipped != 0 || plan.Changed+plan.Kept != 2 || (plan.Changed == 1) != overwrite {
			t.Fatal(plan)
		}
		for _, s := range []string{"CHROME.exe", "↑", "粘贴", "关闭", "Mod+V", "Mod+W"} {
			if !strings.Contains(plan.Conflicts[0], s) {
				t.Fatal(plan.Conflicts)
			}
		}
		want := "Mod+V"
		if overwrite {
			want = "Mod+W"
		}
		if plan.Config.match("U", "chrome").Keys != want || local.match("U", "chrome").Keys != "Mod+V" || plan.Config.match("D", "").Keys != "F2" {
			t.Fatal("lost local data")
		}
		again, err := planImport(plan.Config, data, 0, overwrite)
		if err != nil || again.Changed != 0 || again.Added != 0 {
			t.Fatal(err, again)
		}
	}
}
func TestPortableLegacyImport(t *testing.T) {
	old := defaults()
	old.Ignore = "nope"
	old.MacFallback = "all"
	old.Rules = []Rule{{"D", "保存", "Mod+S", "Microsoft Edge.app"}, {"L", "后退", "Back", ""}, {"R", "跳过", "F2", "Custom.app"}}
	local := defaults()
	data, _ := json.Marshal(old)
	plan, err := planImport(local, data, 0, false)
	if err != nil || plan.Added != 1 || plan.Skipped != 1 || len(plan.Warnings) != 2 || plan.Config.Ignore != "" || plan.Config.MacFallback != "" || plan.Config.match("D", "msedge.exe").Keys != "Mod+S" {
		t.Fatal(plan, err)
	}
}
func TestPortableRejectMalformed(t *testing.T) {
	c := defaults()
	cases := []string{
		"null", "{}", "{", "{\"Rules\":null}", "{\"Rules\":[]}{}", "{\"Schema\":2,\"Rules\":[]}", "{\"Platform\":\"invalid\",\"Rules\":[]}", "{\"Rules\":[],\"unknown\":true}",
		"{\"Rules\":[{\"Path\":\"D\",\"Name\":\"n\",\"Keys\":\"F1\"}]}",
		"{\"Rules\":[{\"Path\":\"D\",\"Name\":\"n\",\"Keys\":\"F1\",\"App\":null}]}",
		strings.Repeat(" ", 128*1024) + "{\"Rules\":[]}",
	}
	for _, data := range cases {
		if _, err := planImport(c, []byte(data), 0, false); err == nil {
			t.Fatal("accepted invalid document")
		}
	}
	for _, rules := range [][]Rule{
		{{"D", "name", "bogus", ""}},
		{{"D", "name", "F1", ".exe"}},
		{{"D", "name", "F1", "a,b"}},
		{{"DD", "name", "F1", ""}},
		{{"D", "name", "F1", "chrome"}, {"D", "name", "F2", "CHROME.exe"}},
		{{"D", "name", "F1", "chrome"}, {"D", "name", "F2", "Google Chrome"}},
	} {
		if _, err := planImport(c, portableConfig(Config{Rules: rules}, 0), 1, true); err == nil {
			t.Fatal("accepted invalid or colliding rules", rules)
		}
	}
	var many Config
	for i := 0; i < 250; i++ {
		many.Rules = append(many.Rules, Rule{"D", "保存", "Mod+S", fmt.Sprintf("app%d", i)})
	}
	if _, err := planImport(c, portableConfig(many, 0), 0, false); err == nil {
		t.Fatal("accepted merged library above rule limit")
	}
}
