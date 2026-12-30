package usage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestUsageKeyAttributionAndFilters 用量桶携带入口密钥身份；by_key 按 KeyID 聚合（改名不拆账）、
// 旧数据归入未归属/历史；realm/key/key_id 筛选同时对 totals 与各维度生效。
func TestUsageKeyAttributionAndFilters(t *testing.T) {
	r := New("")
	now := time.Now().Truncate(time.Hour)
	r.Add(now, "cn", "u1", "glm-5.2", Delta{
		KeyID: "k1", KeyName: "Alice", PromptTokens: 10, HasPromptTokens: true,
		TotalTokens: 10, HasTotal: true, Credit: 1, HasCredit: true,
	}, true)
	r.Add(now, "global", "g1", "glm-5.2", Delta{
		KeyID: "k1", KeyName: "Alice", PromptTokens: 20, HasPromptTokens: true,
		TotalTokens: 20, HasTotal: true, Credit: 2, HasCredit: true,
	}, true)
	r.Add(now, "cn", "u2", "glm-5.2", Delta{
		KeyID: "k2", KeyName: "Bob", PromptTokens: 5, HasPromptTokens: true,
		TotalTokens: 5, HasTotal: true,
	}, true)
	// 旧口径：没有 KeyID（历史未归属）。
	r.Add(now, "cn", "u3", "glm-5.2", Delta{
		PromptTokens: 7, HasPromptTokens: true, TotalTokens: 7, HasTotal: true,
	}, true)

	s := r.Snapshot(0, nil)
	if len(s.ByKey) != 3 {
		t.Fatalf("by_key rows = %d, want 3: %+v", len(s.ByKey), s.ByKey)
	}
	byID := map[string]KeyAgg{}
	for _, row := range s.ByKey {
		byID[row.KeyID] = row
	}
	k1 := byID["k1"]
	if k1.KeyName != "Alice" || k1.Requests != 2 || k1.TotalTokens != 30 || k1.Credits != 3 {
		t.Fatalf("k1 by_key = %+v, want Alice requests=2 tokens=30 credits=3（跨域按同一密钥合并）", k1)
	}
	if byID["k2"].KeyName != "Bob" || byID["k2"].TotalTokens != 5 {
		t.Fatalf("k2 by_key = %+v", byID["k2"])
	}
	old := byID[""]
	if old.KeyName != UnattributedKeyLabel || !old.Unattributed || old.TotalTokens != 7 {
		t.Fatalf("旧数据应归入未归属/历史：%+v", old)
	}

	// 按域筛选：intl 归一 global；unattributed 匹配缺域旧桶（这里没有）。
	filtered := r.SnapshotWindow(Window{Realm: "intl"}, nil, nil)
	if filtered.Totals.Requests != 1 || filtered.Totals.TotalTokens != 20 {
		t.Fatalf("realm=intl totals = %+v, want 1 请求/20 token", filtered.Totals)
	}
	// 按 key_id 筛选（同时 realm=cn 取交集）。
	byKey := r.SnapshotWindow(Window{Realm: "cn", KeyID: "k1"}, nil, nil)
	if byKey.Totals.Requests != 1 || byKey.Totals.TotalTokens != 10 || len(byKey.ByKey) != 1 ||
		byKey.ByKey[0].KeyID != "k1" || byKey.ByKey[0].KeyName != "Alice" {
		t.Fatalf("realm=cn key_id=k1 = %+v by_key=%+v", byKey.Totals, byKey.ByKey)
	}
	// 按 key（匹配 id 或名称）与 key_name 筛选。
	if got := r.SnapshotWindow(Window{Key: "Bob"}, nil, nil); got.Totals.Requests != 1 || got.Totals.TotalTokens != 5 {
		t.Fatalf("key=Bob totals = %+v", got.Totals)
	}
	if got := r.SnapshotWindow(Window{KeyName: "Alice"}, nil, nil); got.Totals.Requests != 2 || got.Totals.TotalTokens != 30 {
		t.Fatalf("key_name=Alice totals = %+v", got.Totals)
	}
	if got := r.SnapshotWindow(Window{KeyID: "unattributed"}, nil, nil); got.Totals.Requests != 1 || got.Totals.TotalTokens != 7 {
		t.Fatalf("key_id=unattributed totals = %+v, want 旧数据 7 token", got.Totals)
	}

	// 改名：同一 key_id 在下一小时用新名称写入，by_key 仍合并为一行并显示最新名称。
	r.Add(now.Add(time.Hour), "cn", "u1", "glm-5.2", Delta{
		KeyID: "k1", KeyName: "Alice-renamed", PromptTokens: 3, HasPromptTokens: true,
		TotalTokens: 3, HasTotal: true,
	}, true)
	s2 := r.Snapshot(0, nil)
	if len(s2.ByKey) != 3 {
		t.Fatalf("改名后 by_key 不应拆行：%+v", s2.ByKey)
	}
	for _, row := range s2.ByKey {
		if row.KeyID == "k1" && (row.KeyName != "Alice-renamed" || row.Requests != 3 || row.TotalTokens != 33) {
			t.Fatalf("改名后 k1 = %+v, want 合并且名称刷新", row)
		}
	}
}

// TestUsageKeyAttributionPersistsAndLegacy 用例归属字段跨重启持久化；旧版本文件缺少
// key/realm 字段仍可读取并归入未归属/历史。
func TestUsageKeyAttributionPersistsAndLegacy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	r1 := New(path)
	r1.Add(time.Now(), "global", "g1", "glm-5.2", Delta{
		KeyID: "k1", KeyName: "Alice", PromptTokens: 9, HasPromptTokens: true,
		TotalTokens: 9, HasTotal: true,
	}, true)
	r1.Save()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-secret") {
		t.Fatalf("usage 文件不应包含密钥原文")
	}
	var f file
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Version != fileVersion || len(f.Buckets) != 1 ||
		f.Buckets[0].KeyID != "k1" || f.Buckets[0].KeyName != "Alice" {
		t.Fatalf("落盘桶缺归属字段：%+v version=%d", f.Buckets, f.Version)
	}

	r2 := New(path)
	s := r2.Snapshot(0, nil)
	if len(s.ByKey) != 1 || s.ByKey[0].KeyID != "k1" || s.ByKey[0].KeyName != "Alice" ||
		s.ByKey[0].TotalTokens != 9 {
		t.Fatalf("重启后 by_key = %+v", s.ByKey)
	}
	if got := r2.SnapshotWindow(Window{Realm: "intl", KeyID: "k1"}, nil, nil); got.Totals.TotalTokens != 9 {
		t.Fatalf("重启后筛选 totals = %+v", got.Totals)
	}

	// 旧文件：缺 key 字段、缺 realm 字段。
	legacyPath := filepath.Join(t.TempDir(), "legacy.json")
	legacy := `{"version":1,"saved":"2026-09-28T00:00:00+08:00","buckets":[{"s":"h:2026-09-28T10","u":"u1","m":"glm-5.2","q":1,"p":42,"t":42}]}`
	if err := os.WriteFile(legacyPath, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	lr := New(legacyPath)
	ls := lr.Snapshot(0, nil)
	if len(ls.ByKey) != 1 || !ls.ByKey[0].Unattributed || ls.ByKey[0].KeyName != UnattributedKeyLabel ||
		ls.ByKey[0].TotalTokens != 42 {
		t.Fatalf("旧数据 by_key = %+v, want 未归属/历史", ls.ByKey)
	}
	if len(ls.ByRealm) != 1 || ls.ByRealm[0].Key != UnattributedKeyLabel {
		t.Fatalf("旧数据缺域 by_realm = %+v, want 未归属/历史", ls.ByRealm)
	}
	if got := lr.SnapshotWindow(Window{Realm: "unattributed"}, nil, nil); got.Totals.TotalTokens != 42 {
		t.Fatalf("realm=unattributed 应命中缺域旧数据：%+v", got.Totals)
	}
}
