package entry

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestCanonicalRealm(t *testing.T) {
	okCases := map[string]string{
		"cn": "cn", " CN ": "cn", "global": "global", "Global": "global",
		"intl": "global", " INTL ": "global",
	}
	for in, want := range okCases {
		got, err := CanonicalRealm(in)
		if err != nil || got != want {
			t.Errorf("CanonicalRealm(%q) = %q, %v; want %q, nil", in, got, err, want)
		}
	}
	for _, in := range []string{"", "us", "global:cn", "cn "} {
		if in == "cn " {
			continue // 空白应被裁掉
		}
		if _, err := CanonicalRealm(in); !errors.Is(err, ErrInvalidRealm) {
			t.Errorf("CanonicalRealm(%q) err = %v, want ErrInvalidRealm", in, err)
		}
	}
	if _, ok := NormalizeRealm("intl"); !ok {
		t.Error("NormalizeRealm(intl) 应通过")
	}
	if _, ok := NormalizeRealm("bad"); ok {
		t.Error("NormalizeRealm(bad) 应失败")
	}
}

func TestAPIKeyUnmarshalEnabledDefaultsTrue(t *testing.T) {
	var omitted APIKey
	if err := json.Unmarshal([]byte(`{"id":"k1","key":"sk-12345678"}`), &omitted); err != nil {
		t.Fatal(err)
	}
	if !omitted.Enabled {
		t.Error("省略 enabled 应缺省启用")
	}
	var disabled APIKey
	if err := json.Unmarshal([]byte(`{"id":"k2","key":"sk-12345678","enabled":false}`), &disabled); err != nil {
		t.Fatal(err)
	}
	if disabled.Enabled {
		t.Error("显式 enabled=false 应停用")
	}
}

func TestNormalizeKeys(t *testing.T) {
	in := []APIKey{{
		ID: "  k1 ", Name: " 主 Key ", Key: " sk-12345678 ", Realm: "intl",
		Enabled: true, Models: []string{" glm-5.3 ", ""}, Accounts: []string{" uid1 "},
	}}
	out, err := NormalizeKeys(in)
	if err != nil {
		t.Fatal(err)
	}
	k := out[0]
	if k.ID != "k1" || k.Name != "主 Key" || k.Key != "sk-12345678" || k.Realm != "global" {
		t.Errorf("归一化结果不对: %+v", k)
	}
	if len(k.Models) != 1 || k.Models[0] != "glm-5.3" || len(k.Accounts) != 1 || k.Accounts[0] != "uid1" {
		t.Errorf("列表未清洗: %+v", k)
	}

	badCases := []struct {
		name string
		keys []APIKey
		want string
	}{
		{"empty-id", []APIKey{{Key: "sk-12345678", Enabled: true}}, "id 不能为空"},
		{"empty-key", []APIKey{{ID: "k1", Enabled: true}}, "key 不能为空"},
		{"short-key", []APIKey{{ID: "k1", Key: "short", Enabled: true}}, "长度不足"},
		{"space-key", []APIKey{{ID: "k1", Key: "sk-123 456", Enabled: true}}, "空白"},
		{"bad-realm", []APIKey{{ID: "k1", Key: "sk-12345678", Realm: "us", Enabled: true}}, "不是合法域"},
		{"dup-id", []APIKey{{ID: "k1", Key: "sk-12345678", Enabled: true}, {ID: "k1", Key: "sk-87654321", Enabled: true}}, "id \"k1\""},
		{"dup-key", []APIKey{{ID: "k1", Key: "sk-12345678", Enabled: true}, {ID: "k2", Key: "sk-12345678", Enabled: true}}, "重复"},
		{"neg-concurrency", []APIKey{{ID: "k1", Key: "sk-12345678", Enabled: true, MaxConcurrent: -1}}, "max_concurrent"},
		{"neg-limit", []APIKey{{ID: "k1", Key: "sk-12345678", Enabled: true, DailyCreditLimit: -1}}, "daily_credit_limit"},
	}
	for _, tc := range badCases {
		if _, err := NormalizeKeys(tc.keys); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want contains %q", tc.name, err, tc.want)
		}
	}
	if got, err := NormalizeKeys(nil); err != nil || got != nil {
		t.Errorf("nil 输入应返回 nil,nil: %v,%v", got, err)
	}
}

func TestRegistryLookupAndConstantTimeShape(t *testing.T) {
	reg := NewRegistry([]APIKey{
		{ID: "a", Key: "sk-aaaaaaaa", Enabled: true, Realm: "cn"},
		{ID: "b", Key: "sk-bbbbbbbb", Enabled: false, Realm: "global"},
		{ID: "c", Key: "sk-cccccccc", Enabled: true, Realm: "global", Models: []string{"m"}},
	})
	if reg.Len() != 2 {
		t.Fatalf("Len = %d, want 2（停用不进入查找表）", reg.Len())
	}
	if got, ok := reg.Lookup("sk-aaaaaaaa"); !ok || got.ID != "a" || got.Realm != "cn" {
		t.Errorf("Lookup a = %+v,%v", got, ok)
	}
	if _, ok := reg.Lookup("sk-bbbbbbbb"); ok {
		t.Error("停用密钥不应通过")
	}
	got, ok := reg.Lookup("sk-cccccccc")
	if !ok || got.ID != "c" {
		t.Fatalf("Lookup c = %+v,%v", got, ok)
	}
	// 返回副本：改返回值不能污染注册表。
	got.Models[0] = "mutated"
	again, _ := reg.Lookup("sk-cccccccc")
	if again.Models[0] != "m" {
		t.Error("Lookup 返回的切片应与注册表隔离")
	}
	for _, bad := range []string{"", "sk-wrong", "sk-bbbbbbbb"} {
		if _, ok := reg.Lookup(bad); ok {
			t.Errorf("Lookup(%q) 不应命中", bad)
		}
	}
	// 摘要口径与 Lookup 一致（防止未来换实现漏改）。
	if sha256.Sum256([]byte("sk-aaaaaaaa")) != reg.digests[0] {
		t.Error("注册表摘要与 sha256 不一致")
	}
	var nilReg *Registry
	if _, ok := nilReg.Lookup("sk-aaaaaaaa"); ok {
		t.Error("nil Registry 不应命中")
	}
	if nilReg.Len() != 0 {
		t.Error("nil Registry Len 应为 0")
	}
}

func TestParseEntryPath(t *testing.T) {
	cases := []struct {
		path, realm, rest string
		ok                bool
	}{
		{"/cn/v1/chat/completions", "cn", "/v1/chat/completions", true},
		{"/intl/v1/models", "global", "/v1/models", true},
		{"/intl/messages", "global", "/messages", true},
		{"/cn/messages/count_tokens", "cn", "/messages/count_tokens", true},
		{"/intl/mcp", "global", "/mcp", true},
		{"/cn/codex/models", "cn", "/codex/models", true},
		{"/intl/v2/chat/busy", "global", "/v2/chat/busy", true},
		{"/cn/v1", "cn", "/v1", true},
		{"/global/v1/models", "", "", false},
		{"/cn", "", "", false},
		{"/cn/panel/api/overview", "", "", false},
		{"/panel/cn/v1/models", "", "", false},
		{"/v1/models", "", "", false},
		{"", "", "", false},
	}
	for _, c := range cases {
		realm, rest, ok := ParseEntryPath(c.path)
		if ok != c.ok || realm != c.realm || rest != c.rest {
			t.Errorf("ParseEntryPath(%q) = %q,%q,%v; want %q,%q,%v",
				c.path, realm, rest, ok, c.realm, c.rest, c.ok)
		}
	}
}

func TestParseExplicitRealm(t *testing.T) {
	if got, err := ParseExplicitRealm("", ""); err != nil || got != "" {
		t.Errorf("empty = %q,%v", got, err)
	}
	if got, err := ParseExplicitRealm(" INTL ", ""); err != nil || got != "global" {
		t.Errorf("header intl = %q,%v", got, err)
	}
	if got, err := ParseExplicitRealm("", "cn"); err != nil || got != "cn" {
		t.Errorf("query cn = %q,%v", got, err)
	}
	if _, err := ParseExplicitRealm("intl", "global"); err != nil {
		t.Errorf("intl 与 global 同域不应冲突: %v", err)
	}
	if _, err := ParseExplicitRealm("cn", "global"); !errors.Is(err, ErrEntryConflict) {
		t.Errorf("header/query 冲突 err = %v, want ErrEntryConflict", err)
	}
	if _, err := ParseExplicitRealm("bad", ""); !errors.Is(err, ErrInvalidRealm) {
		t.Errorf("非法 header err = %v, want ErrInvalidRealm", err)
	}
	if _, err := ParseExplicitRealm("", "bad"); !errors.Is(err, ErrInvalidRealm) {
		t.Errorf("非法 query err = %v, want ErrInvalidRealm", err)
	}
}

func TestResolveEntryPrecedence(t *testing.T) {
	res, err := ResolveEntry(EntryInput{PathRealm: "cn", DefaultRealm: "global"})
	if err != nil || res.Realm != "cn" || res.Source != SourcePath || !res.Explicit() || res.PathRealm != "cn" {
		t.Errorf("path 优先: %+v, %v", res, err)
	}
	res, err = ResolveEntry(EntryInput{PathRealm: "global", KeyRealm: "global", ExplicitRealm: "global", DefaultRealm: "cn"})
	if err != nil || res.Realm != "global" || res.Source != SourcePath || !res.KeyBound {
		t.Errorf("路径+密钥+显式同域: %+v, %v", res, err)
	}
	res, err = ResolveEntry(EntryInput{KeyRealm: "global", ExplicitRealm: "global", DefaultRealm: "cn"})
	if err != nil || res.Realm != "global" || res.Source != SourceKeyBinding || !res.KeyBound {
		t.Errorf("密钥绑定优先: %+v, %v", res, err)
	}
	res, err = ResolveEntry(EntryInput{KeyRealm: "global"})
	if res.Realm != "global" || res.Source != SourceKeyBinding {
		t.Errorf("密钥绑定单独: %+v, %v", res, err)
	}
	res, err = ResolveEntry(EntryInput{ExplicitRealm: "intl", DefaultRealm: "cn"})
	if err != nil || res.Realm != "global" || res.Source != SourceExplicit || res.KeyBound {
		t.Errorf("显式声明次之: %+v, %v", res, err)
	}
	res, err = ResolveEntry(EntryInput{DefaultRealm: "global"})
	if err != nil || res.Realm != "global" || res.Source != SourceDefault || res.Explicit() {
		t.Errorf("默认域: %+v, %v", res, err)
	}
	res, err = ResolveEntry(EntryInput{})
	if err != nil || res.Realm != "cn" || res.Source != SourceFallback || res.Explicit() {
		t.Errorf("最终兜底 cn: %+v, %v", res, err)
	}
}

func TestResolveEntryConflicts(t *testing.T) {
	cases := []struct {
		name string
		in   EntryInput
	}{
		{"path-vs-key", EntryInput{PathRealm: "cn", KeyRealm: "global"}},
		{"path-vs-explicit", EntryInput{PathRealm: "cn", ExplicitRealm: "global"}},
		{"key-vs-explicit", EntryInput{KeyRealm: "cn", ExplicitRealm: "global"}},
		{"key-vs-explicit-intl", EntryInput{KeyRealm: "global", ExplicitRealm: "cn"}},
	}
	for _, tc := range cases {
		if _, err := ResolveEntry(tc.in); !errors.Is(err, ErrEntryConflict) {
			t.Errorf("%s: err = %v, want ErrEntryConflict", tc.name, err)
		}
	}
	if _, err := ResolveEntry(EntryInput{KeyRealm: "us"}); !errors.Is(err, ErrInvalidRealm) {
		t.Errorf("非法密钥域 err = %v, want ErrInvalidRealm", err)
	}
	if _, err := ResolveEntry(EntryInput{DefaultRealm: "us"}); !errors.Is(err, ErrInvalidRealm) {
		t.Errorf("非法默认域 err = %v, want ErrInvalidRealm", err)
	}
	// intl 与 global 不冲突
	if _, err := ResolveEntry(EntryInput{PathRealm: "intl", KeyRealm: "global", ExplicitRealm: "intl"}); err != nil {
		t.Errorf("intl/global 同域不应冲突: %v", err)
	}
}

func TestResolveModelName(t *testing.T) {
	// 裸名直接沿用入口域
	res, err := ResolveModelName("global", "glm-5.3", false)
	if err != nil || res.Realm != "global" || res.Bare != "glm-5.3" || res.Legacy {
		t.Errorf("bare = %+v, %v", res, err)
	}
	// 冒号不是合法前缀：整串当作模型名
	res, err = ResolveModelName("global", "vendor:model", false)
	if err != nil || res.Realm != "global" || res.Bare != "vendor:model" || res.Legacy {
		t.Errorf("vendor colon = %+v, %v", res, err)
	}
	// 同域旧前缀：剥离并标记 legacy
	res, err = ResolveModelName("cn", "cn:glm-5.3", false)
	if err != nil || res.Realm != "cn" || res.Bare != "glm-5.3" || !res.Legacy || res.LegacyReroute {
		t.Errorf("same prefix = %+v, %v", res, err)
	}
	// intl 前缀归一化为 global
	res, err = ResolveModelName("global", "intl:gpt-5.4", false)
	if err != nil || res.Realm != "global" || res.Bare != "gpt-5.4" || !res.Legacy {
		t.Errorf("intl prefix = %+v, %v", res, err)
	}
	// 跨域且禁止改道：报错
	if _, err := ResolveModelName("global", "cn:glm-5.3", false); !errors.Is(err, ErrRealmMismatch) {
		t.Errorf("cross disallowed err = %v, want ErrRealmMismatch", err)
	}
	// 跨域兼容改道：按前缀域走
	res, err = ResolveModelName("global", "cn:glm-5.3", true)
	if err != nil || res.Realm != "cn" || res.Bare != "glm-5.3" || !res.Legacy || !res.LegacyReroute {
		t.Errorf("cross allowed = %+v, %v", res, err)
	}
	// 非法入口域
	if _, err := ResolveModelName("us", "x", false); !errors.Is(err, ErrInvalidRealm) {
		t.Errorf("bad entry err = %v, want ErrInvalidRealm", err)
	}
}
