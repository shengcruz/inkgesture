package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

type importPlan struct {
	Config                        Config
	Added, Changed, Skipped, Kept int
	Warnings, Conflicts           []string
}

// Carry bindings only. Device preferences, exclusions and the activation
// state belong to the receiving computer.
func portableConfig(c Config, source int) []byte {
	if source != 0 && source != 1 {
		return nil
	}
	out := struct {
		Schema   int
		Platform string
		Rules    []Rule
	}{1, [2]string{"windows", "macOS"}[source], c.Rules}
	if out.Rules == nil {
		out.Rules = []Rule{}
	}
	b, _ := json.Marshal(out)
	return b
}

// Match executable names used by the respective native backends.
var portableApps = [][2]string{
	{"chrome.exe", "Google Chrome"},
	{"msedge.exe", "Microsoft Edge"},
	{"firefox.exe", "Firefox"},
	{"brave.exe", "Brave Browser"},
	{"Code.exe", "Visual Studio Code"},
	{"Code - Insiders.exe", "Visual Studio Code - Insiders"},
	{"acad.exe", "AutoCAD"},
	{"Photoshop.exe", "Adobe Photoshop"},
	{"Illustrator.exe", "Adobe Illustrator"},
	{"WINWORD.EXE", "Microsoft Word"},
	{"EXCEL.EXE", "Microsoft Excel"},
	{"POWERPNT.EXE", "Microsoft PowerPoint"},
}

func translateApp(app string, source, dest int) (string, bool) {
	if app == "" || source == dest {
		return app, true
	}
	name := appName(app)
	for _, pair := range portableApps {
		if name == appName(pair[1-dest]) || name == appName(pair[dest]) {
			return pair[dest], true
		}
	}
	// A 1.1.x backup may not specify the source OS. Never infer the
	// source for unrelated rules from a single .exe or .app entry.
	if source < 0 {
		lower := strings.ToLower(strings.TrimSpace(app))
		if !(dest == 1 && strings.HasSuffix(lower, ".exe") || dest == 0 && strings.HasSuffix(lower, ".app")) {
			return app, true
		}
	}
	return "", false
}

// Check legacy preference types but import no preferences. An app value
// must be explicitly present: null must never widen a binding to global.
func parseTransfer(data []byte) ([]Rule, int, error) {
	if len(data) > 128*1024 {
		return nil, 0, errors.New("文件超过 128 KB")
	}
	var doc struct {
		Config
		Platform string
		Rules    []struct {
			Path, Name, Keys string
			App              *string
		}
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if !utf8.Valid(data) || !json.Valid(data) || d.Decode(&doc) != nil || doc.Rules == nil || doc.Schema < 0 || doc.Schema > 1 {
		return nil, 0, errors.New("请选择划迹导出的手势文件或兼容的配置备份")
	}
	source := -1
	switch strings.ToLower(doc.Platform) {
	case "windows":
		source = 0
	case "macos", "darwin", "mac":
		source = 1
	case "":
	default:
		return nil, 0, errors.New("未知的来源系统")
	}
	if len(doc.Rules) > 250 {
		return nil, 0, errors.New("文件中的手势超过 250 条")
	}
	check := defaults()
	check.Rules = make([]Rule, 0, len(doc.Rules))
	for i, r := range doc.Rules {
		if r.App == nil || strings.ContainsAny(*r.App+r.Name, "\x00\r\n") {
			return nil, 0, fmt.Errorf("第 %d 条手势缺少应用范围或包含无效字符", i+1)
		}
		check.Rules = append(check.Rules, Rule{r.Path, r.Name, r.Keys, *r.App})
	}
	if err := check.validate(); err != nil {
		return nil, 0, err
	}
	return check.Rules, source, nil
}

// Build a detached snapshot for preview. This function never saves, installs
// a listener or executes an action, including when overwrite is requested.
func planImport(c Config, data []byte, dest int, overwrite bool) (importPlan, error) {
	if dest != 0 && dest != 1 {
		return importPlan{}, errors.New("未知的目标系统")
	}
	rules, source, err := parseTransfer(data)
	if err != nil {
		return importPlan{}, err
	}
	p := importPlan{Config: c, Warnings: []string{}, Conflicts: []string{}}
	p.Config.Rules = append([]Rule{}, c.Rules...)
	if source < 0 {
		p.Warnings = append(p.Warnings, "旧版配置未标注来源系统，请检查应用名和快捷键。")
	}
	type key struct{ app, path string }
	existing := make(map[key]int, len(c.Rules))
	for i, r := range c.Rules {
		existing[key{appName(r.App), r.Path}] = i
	}
	seen := map[key]bool{}
	for _, r := range rules {
		app, ok := translateApp(r.App, source, dest)
		if !ok {
			p.Skipped++
			p.Warnings = append(p.Warnings, fmt.Sprintf("跳过 %s 的 %s %s，未找到对应应用名。", r.App, arrows(r.Path), r.Name))
			continue
		}
		r.App = app
		id := key{appName(app), r.Path}
		if seen[id] {
			return importPlan{}, fmt.Errorf("映射后 %s 的 %s 重复，请先合并来源规则", app, arrows(r.Path))
		}
		seen[id] = true
		i, found := existing[id]
		if !found {
			p.Config.Rules = append(p.Config.Rules, r)
			p.Added++
			continue
		}
		old := c.Rules[i]
		if old.Name == r.Name && old.Keys == r.Keys {
			p.Kept++
			continue
		}
		scope := old.App
		if scope == "" {
			scope = "全局"
		}
		p.Conflicts = append(p.Conflicts, fmt.Sprintf("%s · %s　本机「%s」%s → 导入「%s」%s", scope, arrows(r.Path), old.Name, old.Keys, r.Name, r.Keys))
		if !overwrite {
			p.Kept++
			continue
		}
		r.App = old.App
		p.Config.Rules[i] = r
		p.Changed++
	}
	if len(p.Config.Rules) > 250 {
		return importPlan{}, errors.New("合并后超过 250 条手势，请先减少规则")
	}
	if err := p.Config.validate(); err != nil {
		return importPlan{}, err
	}
	return p, nil
}
