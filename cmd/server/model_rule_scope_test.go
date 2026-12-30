package main

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/modelrules"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
	"github.com/misakano7545/workbuddy2api-panel/internal/scheduler"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

func TestLegacyCrossModelRulesLoadWarnButSaveRejects(t *testing.T) {
	// 加载：老配置跨域别名/路由与 bare_realm 原值保留、不报错，warning 明确指出源与目标。
	raw := []byte(`{"models":{
		"aliases":["cn:opus=global:gpt-5.4"],
		"routes":[{"match":"legacy","target":"global:gpt-5.4"}],
		"bare_realm":"auto"
	}}`)
	c, err := ParseConfig(raw)
	if err != nil {
		t.Fatalf("老配置应可加载: %v", err)
	}
	if len(c.Models.Aliases) != 1 || c.Models.Aliases[0] != "cn:opus=global:gpt-5.4" {
		t.Fatalf("跨域别名原值应保留: %v", c.Models.Aliases)
	}
	if len(c.Models.Routes) != 1 || c.Models.Routes[0].Target != "global:gpt-5.4" {
		t.Fatalf("跨域路由原值应保留: %+v", c.Models.Routes)
	}
	if c.Models.BareRealm != "auto" {
		t.Fatalf("bare_realm 原值应保留: %q", c.Models.BareRealm)
	}
	warns := c.ModelRuleWarnings()
	joined := strings.Join(warns, "\n")
	for _, want := range []string{"bare_realm", "cn:opus", "global:gpt-5.4", "models.routes", "legacy"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("warnings 缺 %q: %v", want, warns)
		}
	}
	if err := modelrules.ValidateScopes(c.Models.Aliases, c.Models.Routes); err == nil ||
		!strings.Contains(err.Error(), "cn:opus") || !strings.Contains(err.Error(), "global:gpt-5.4") {
		t.Fatalf("保存前校验应点名跨域源/目标: %v", err)
	}

	// Load 时实际发出 WARN 日志（面板 reload 也会走 Load）。
	var logBuf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(oldOut)
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("Load legacy config: %v", err)
	}
	if got := logBuf.String(); !strings.Contains(got, "WARN: [config]") ||
		!strings.Contains(got, "cn:opus") || !strings.Contains(got, "bare_realm") {
		t.Fatalf("加载应记录迁移 WARN: %s", got)
	}

	// saveConfig：存在老跨域规则时拒绝保存（不落盘），修正后保存成功且 bare_realm 不丢。
	cfg := Default()
	if err := cfg.normalize(); err != nil {
		t.Fatal(err)
	}
	cfg.Models.Aliases = []string{"cn:opus=global:gpt-5.4"}
	cfg.Models.Routes = []livecfg.ModelRoute{{Match: "legacy", Target: "global:gpt-5.4"}}
	cfg.Models.BareRealm = "auto"
	cfgRaw, _ := json.Marshal(cfg)
	savePath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(savePath, cfgRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	live := livecfg.New(livecfg.Snapshot{})
	p := pool.New("")
	defer p.Close()
	up := upstream.New()
	sch := scheduler.New(scheduler.Config{Pool: p, Upstream: up})

	if _, err := saveConfig([]byte(`{"pool":{"max_in_flight":7}}`), savePath, live, p, up, sch, nil, nil, cfg); err == nil {
		t.Fatal("老配置存在跨域规则时保存必须拒绝")
	} else if !strings.Contains(err.Error(), "cn:opus") || !strings.Contains(err.Error(), "global:gpt-5.4") {
		t.Fatalf("保存拒绝错误应指出冲突源/目标: %v", err)
	}
	after, _ := os.ReadFile(savePath)
	if string(after) != string(cfgRaw) {
		t.Fatal("保存被拒时不得改写配置文件")
	}

	corrected := `{"models":{"aliases":["cn:opus=cn:gpt-5.4"],"routes":[{"realm":"cn","match":"legacy","target":"gpt-5.4"}]}}`
	if _, err := saveConfig([]byte(corrected), savePath, live, p, up, sch, nil, nil, cfg); err != nil {
		t.Fatalf("修正跨域规则后应保存成功: %v", err)
	}
	saved, err := ParseConfig(mustReadFile(t, savePath))
	if err != nil {
		t.Fatalf("reload saved config: %v", err)
	}
	if saved.Models.BareRealm != "auto" {
		t.Fatalf("保存不得丢失 bare_realm: %q", saved.Models.BareRealm)
	}
	if len(saved.Models.Routes) != 1 || saved.Models.Routes[0].Realm != "cn" || saved.Models.Routes[0].Target != "gpt-5.4" {
		t.Fatalf("saved routes=%+v", saved.Models.Routes)
	}
	if len(saved.Models.Aliases) != 1 || saved.Models.Aliases[0] != "cn:opus=cn:gpt-5.4" {
		t.Fatalf("saved aliases=%v", saved.Models.Aliases)
	}
	if got := live.Load(); got.BareRealm != "auto" || len(got.ModelRoutes) != 1 || got.ModelRoutes[0].Realm != "cn" {
		t.Fatalf("热更新快照不对: bare=%q routes=%+v", got.BareRealm, got.ModelRoutes)
	}
}

func TestSaveConfigReplacesThinkingModelDefaults(t *testing.T) {
	cfg := Default()
	if err := cfg.normalize(); err != nil {
		t.Fatal(err)
	}
	cfg.Thinking.ModelDefaults = map[string]string{"cn:a": "low", "global:b": "high"}
	raw, _ := json.Marshal(cfg)
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	live := livecfg.New(livecfg.Snapshot{})
	p := pool.New("")
	defer p.Close()
	up := upstream.New()
	sch := scheduler.New(scheduler.Config{Pool: p, Upstream: up})

	// 面板按当前域提交完整 map（仅剩 global:b）：旧 cn:a 必须真正删除，不能被深合并留下。
	body := `{"thinking":{"model_defaults":{"global:b":"xhigh"}}}`
	if _, err := saveConfig([]byte(body), path, live, p, up, sch, nil, nil, cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	saved, err := ParseConfig(mustReadFile(t, path))
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Thinking.ModelDefaults) != 1 || saved.Thinking.ModelDefaults["global:b"] != "xhigh" {
		t.Fatalf("model_defaults 应整体替换: %v", saved.Thinking.ModelDefaults)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
