package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
	"github.com/misakano7545/workbuddy2api-panel/internal/scheduler"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

// TestGatewayOldConfigDefaults 老配置（无 gateway 节）零手工迁移：默认域 cn、
// 回退关闭、入口密钥为空；旧 legacy_model_prefix 字段已移除（残留键被忽略）。
func TestGatewayOldConfigDefaults(t *testing.T) {
	c, err := ParseConfig([]byte(`{"api_key":"sk-strong-123456"}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Gateway.DefaultRealm != "cn" || c.Gateway.RealmFallbackEnabled || len(c.Gateway.APIKeys) != 0 {
		t.Errorf("老配置 gateway 默认值不对: %+v", c.Gateway)
	}
	c, err = ParseConfig([]byte(`{"api_key":"sk-strong-123456","gateway":{"legacy_model_prefix":true}}`))
	if err != nil {
		t.Fatalf("残留 legacy_model_prefix 不应阻止加载: %v", err)
	}
	if c.Gateway.DefaultRealm != "cn" || c.Gateway.RealmFallbackEnabled {
		t.Errorf("旧字段应被忽略: %+v", c.Gateway)
	}
}

func TestGatewayConfigNormalization(t *testing.T) {
	c, err := ParseConfig([]byte(`{
		"api_key":"sk-admin-123456",
		"gateway":{
			"default_realm":" INTL ",
			"realm_fallback_enabled":true,
			"api_keys":[
				{"id":" k1 ","name":" 国际 ","key":" sk-entry-111111 ","realm":"intl","models":[" glm-5.3 ",""],"accounts":[" uid1 "],"max_concurrent":2,"daily_credit_limit":12.5},
				{"id":"k2","key":"sk-entry-222222","enabled":false,"realm":"cn"}
			]
		}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Gateway.DefaultRealm != "global" {
		t.Errorf("default_realm intl 应归一化为 global，得 %q", c.Gateway.DefaultRealm)
	}
	if !c.Gateway.RealmFallbackEnabled {
		t.Error("realm_fallback_enabled 应保留 true")
	}
	if len(c.Gateway.APIKeys) != 2 {
		t.Fatalf("api_keys len = %d", len(c.Gateway.APIKeys))
	}
	k1 := c.Gateway.APIKeys[0]
	if k1.ID != "k1" || k1.Name != "国际" || k1.Key != "sk-entry-111111" || k1.Realm != "global" || !k1.Enabled {
		t.Errorf("k1 归一化不对: %+v", k1)
	}
	if len(k1.Models) != 1 || k1.Models[0] != "glm-5.3" || len(k1.Accounts) != 1 || k1.Accounts[0] != "uid1" {
		t.Errorf("k1 列表清洗不对: %+v", k1)
	}
	if k1.MaxConcurrent != 2 || k1.DailyCreditLimit != 12.5 {
		t.Errorf("k1 限额不对: %+v", k1)
	}
	k2 := c.Gateway.APIKeys[1]
	if k2.Enabled {
		t.Error("显式 enabled=false 应保持停用")
	}
	// 省略 enabled 默认启用
	if _, err := ParseConfig([]byte(`{"gateway":{"api_keys":[{"id":"x","key":"sk-entry-333333"}]}}`)); err != nil {
		t.Fatalf("省略 enabled 应默认启用且合法: %v", err)
	}
	c2, _ := ParseConfig([]byte(`{"gateway":{"api_keys":[{"id":"x","key":"sk-entry-333333"}]}}`))
	if !c2.Gateway.APIKeys[0].Enabled {
		t.Error("省略 enabled 应默认启用")
	}
}

func TestGatewayAdminRealmConfig(t *testing.T) {
	// 旧配置无 admin_realm：缺省空 = 跟随默认域。
	c, err := ParseConfig([]byte(`{"api_key":"sk-admin-123456"}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Gateway.AdminRealm != "" {
		t.Errorf("缺省 admin_realm 应为空（跟随默认域），得 %q", c.Gateway.AdminRealm)
	}
	// 支持空白清理与 intl -> global 归一化。
	c, err = ParseConfig([]byte(`{"api_key":"sk-admin-123456","gateway":{"admin_realm":" INTL "}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Gateway.AdminRealm != "global" {
		t.Errorf("admin_realm intl 应归一化为 global，得 %q", c.Gateway.AdminRealm)
	}
	// 非法值拒绝并指出字段。
	if _, err := ParseConfig([]byte(`{"api_key":"sk-admin-123456","gateway":{"admin_realm":"moon"}}`)); err == nil || !strings.Contains(err.Error(), "gateway.admin_realm") {
		t.Errorf("非法 admin_realm 应报 gateway.admin_realm，得 %v", err)
	}
}

func TestGatewayConfigValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"bad-default-realm", `{"gateway":{"default_realm":"us"}}`, "gateway.default_realm"},
		{"empty-id", `{"gateway":{"api_keys":[{"id":"","key":"sk-entry-111111"}]}}`, "id 不能为空"},
		{"empty-key", `{"gateway":{"api_keys":[{"id":"k1","key":""}]}}`, "key 不能为空"},
		{"short-key", `{"gateway":{"api_keys":[{"id":"k1","key":"short"}]}}`, "长度不足"},
		{"bad-realm", `{"gateway":{"api_keys":[{"id":"k1","key":"sk-entry-111111","realm":"us"}]}}`, "不是合法域"},
		{"dup-id", `{"gateway":{"api_keys":[{"id":"k1","key":"sk-entry-111111"},{"id":"k1","key":"sk-entry-222222"}]}}`, "重复"},
		{"dup-key", `{"gateway":{"api_keys":[{"id":"k1","key":"sk-entry-111111"},{"id":"k2","key":"sk-entry-111111"}]}}`, "重复"},
		{"dup-admin-key", `{"api_key":"sk-admin-123456","gateway":{"api_keys":[{"id":"k1","key":"sk-admin-123456"}]}}`, "与 api_key 重复"},
		{"neg-concurrency", `{"gateway":{"api_keys":[{"id":"k1","key":"sk-entry-111111","max_concurrent":-1}]}}`, "max_concurrent"},
		{"neg-daily", `{"gateway":{"api_keys":[{"id":"k1","key":"sk-entry-111111","daily_credit_limit":-1}]}}`, "daily_credit_limit"},
	}
	for _, tc := range cases {
		if _, err := ParseConfig([]byte(tc.body)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want contains %q", tc.name, err, tc.want)
		}
	}
	if _, err := ParseConfig([]byte(`{"gateway":{"api_keys":null}}`)); err != nil {
		t.Errorf("api_keys null 应等价空: %v", err)
	}
	if _, err := ParseConfig([]byte(`{"gateway":{"api_keys":[]}}`)); err != nil {
		t.Errorf("api_keys [] 应合法: %v", err)
	}
}

func TestGatewayAuthRequiresAdminKeyWhenEntryKeysConfigured(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		t.Helper()
		p := filepath.Join(dir, "config.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	entryKeys := `"gateway":{"api_keys":[{"id":"k1","key":"sk-entry-111111","realm":"global"}]}`

	// 回环也一样：有入口密钥但无管理密钥 → 拒绝（入口密钥不能管理面板）。
	if _, err := Load(write(`{"listen":"127.0.0.1:7863",` + entryKeys + `}`)); err == nil {
		t.Fatal("有入口密钥但无管理密钥应拒绝加载")
	}
	// test_key 占位符不算有效管理密钥。
	if _, err := Load(write(`{"listen":"127.0.0.1:7863","api_key":"test_key",` + entryKeys + `}`)); err == nil {
		t.Fatal("管理密钥为样例占位符时应拒绝")
	}
	// 有效管理密钥 + 入口密钥：回环与非回环都通过。
	if _, err := Load(write(`{"listen":"0.0.0.0:7863","api_key":"sk-admin-123456",` + entryKeys + `}`)); err != nil {
		t.Fatalf("有效管理密钥 + 入口密钥应通过: %v", err)
	}
	// 环境变量管理密钥同样生效。
	t.Setenv("WB2A_API_KEY", "sk-env-admin-123456")
	if _, err := Load(write(`{"listen":"0.0.0.0:7863",` + entryKeys + `}`)); err != nil {
		t.Fatalf("WB2A_API_KEY 应算有效管理密钥: %v", err)
	}
	// 非回环 + 只有入口密钥 + 无管理密钥仍拒绝（即使 env 不在）。
	t.Setenv("WB2A_API_KEY", "")
	if _, err := Load(write(`{"listen":"0.0.0.0:7863",` + entryKeys + `}`)); err == nil {
		t.Fatal("非回环只有入口密钥应拒绝")
	}
	// 完全无密钥 + 回环保持老行为放行。
	if _, err := Load(write(`{"listen":"127.0.0.1:7863"}`)); err != nil {
		t.Fatalf("回环无密钥老行为应保留: %v", err)
	}
}

func TestGatewayHotReloadInSaveConfig(t *testing.T) {
	cfg := Default()
	cfg.APIKey = "sk-admin-123456"
	cfg.Gateway.APIKeys = nil
	if err := cfg.normalize(); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(cfg)
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	live := livecfg.New(livecfg.Snapshot{
		APIKey:       cfg.APIKey,
		DefaultRealm: cfg.Gateway.DefaultRealm,
	})
	p := pool.New("")
	defer p.Close()
	up := upstream.New()
	sch := scheduler.New(scheduler.Config{Pool: p, Upstream: up})

	body := `{
		"gateway":{
			"default_realm":"global",
			"admin_realm":"global",
			"realm_fallback_enabled":true,
			"api_keys":[{"id":"k1","key":"sk-entry-111111","realm":"global","max_concurrent":2}]
		}
	}`
	fields, err := saveConfig([]byte(body), path, live, p, up, sch, nil, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != 0 {
		t.Errorf("gateway 字段应热生效，不应报告需重启: %v", fields)
	}
	snap := live.Load()
	if snap.DefaultRealm != "global" || snap.AdminRealm != "global" {
		t.Errorf("DefaultRealm/AdminRealm 热更 = %q/%q, want global/global", snap.DefaultRealm, snap.AdminRealm)
	}
	if !snap.RealmFallbackEnabled {
		t.Errorf("回退开关未热更: %+v", snap)
	}
	if len(snap.APIKeys) != 1 || snap.APIKeys[0].ID != "k1" || snap.APIKeys[0].Realm != "global" || snap.APIKeys[0].MaxConcurrent != 2 {
		t.Errorf("APIKeys 快照不对: %+v", snap.APIKeys)
	}
	// 持久化：重新读盘解析，gateway 字段应已落盘。
	diskRaw, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	saved, perr := ParseConfig(diskRaw)
	if perr != nil {
		t.Fatal(perr)
	}
	if saved.Gateway.DefaultRealm != "global" || saved.Gateway.AdminRealm != "global" || len(saved.Gateway.APIKeys) != 1 || saved.Gateway.APIKeys[0].ID != "k1" {
		t.Errorf("gateway 未正确落盘: %+v", saved.Gateway)
	}

	// 保存路径同样拦截“有入口密钥却清空管理密钥”。
	if _, err := saveConfig([]byte(`{"api_key":"","gateway":{"api_keys":[{"id":"k1","key":"sk-entry-111111"}]}}`), path, live, p, up, sch, nil, nil, cfg); err == nil {
		t.Fatal("保存时清空管理密钥但同时有入口密钥应被拒绝")
	}
}

func TestFillMissingGatewayKeysAddsDefaultsForOldConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	old := `{"listen":"127.0.0.1:9999","api_key":"sk-keep-me"}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	added, err := FillMissingConfigKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(added, "gateway") {
		t.Fatalf("应补齐 gateway 节: %v", added)
	}
	raw, _ := os.ReadFile(path)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	gw := m["gateway"].(map[string]any)
	if _, has := gw["legacy_model_prefix"]; has {
		t.Errorf("补齐老配置不应再写入已移除的 legacy_model_prefix: %v", gw)
	}
	if gw["default_realm"] != "cn" || gw["realm_fallback_enabled"] != false {
		t.Errorf("补齐的 gateway 默认值不对: %v", gw)
	}
	c, err := ParseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	if c.Gateway.DefaultRealm != "cn" || c.Gateway.RealmFallbackEnabled {
		t.Errorf("补齐后重新加载 gateway 默认值不对: %+v", c.Gateway)
	}
}

func TestConfigExampleGatewayKeys(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"gateway"`, `"default_realm"`, `"api_keys"`, `"realm_fallback_enabled"`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("config.example.json 缺少 %s", key)
		}
	}
	if strings.Contains(string(raw), `"legacy_model_prefix"`) {
		t.Error("config.example.json 不应再包含已移除的 legacy_model_prefix")
	}
	c, err := ParseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	if c.Gateway.DefaultRealm != "cn" || c.Gateway.RealmFallbackEnabled {
		t.Errorf("示例 gateway 默认值不对: %+v", c.Gateway)
	}
}
