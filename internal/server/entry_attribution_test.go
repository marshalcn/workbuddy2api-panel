package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/reqlog"
	"github.com/misakano7545/workbuddy2api-panel/internal/usage"
)

// TestEntryAttributionInLogsArchiveUsage 请求日志/归档/用量写入域与密钥 id/名称，
// 不包含密钥原文；被拒请求也带入口归属；用量跨重启仍带密钥身份。
func TestEntryAttributionInLogsArchiveUsage(t *testing.T) {
	dir := t.TempDir()
	reqLog := reqlog.New(reqlog.Config{Dir: filepath.Join(dir, "requests"), Enabled: true, RetentionDays: 7})
	usagePath := filepath.Join(dir, "usage.json")
	usageRec := usage.New(usagePath)
	const adminKey = "sk-admin-attribution-123"
	const entryKey = "sk-entry-secret-value-should-never-leak"
	const deniedKey = "sk-denied-secret-value-should-never-leak"
	live := livecfg.New(livecfg.Snapshot{
		APIKey: adminKey,
		APIKeys: []entry.APIKey{
			{ID: "key-alice", Name: "Alice", Key: entryKey, Realm: entry.RealmCN, Enabled: true},
			{ID: "key-deny", Name: "Deny", Key: deniedKey, Realm: entry.RealmCN, Enabled: true, Models: []string{"allowed-only"}},
		},
	})
	h := NewHandler(Config{
		Pool:       testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at-u1", ExpiresAt: 9999999999}),
		Upstream:   limitTestUpstream(t, &limitTokenRecorder{}, sseOK, true),
		RequestLog: reqLog,
		Usage:      usageRec,
		Live:       live,
	})

	// 1) 入口密钥成功请求：日志/归档/用量都应带 key id/name 与域。
	rec := limitChatReq(h, entryKey, "glm-5.2")
	if rec.Code != 200 {
		t.Fatalf("请求失败：%d %s", rec.Code, rec.Body)
	}
	recent := reqLog.Snapshot().Recent
	if len(recent) != 1 {
		t.Fatalf("recent = %+v", recent)
	}
	ev := recent[0]
	if ev.Realm != "cn" || ev.KeyID != "key-alice" || ev.KeyName != "Alice" || ev.EntrySource != "key" {
		t.Fatalf("事件入口归属不对：%+v", ev)
	}
	age := usageRec.Snapshot(0, nil)
	if len(age.ByKey) != 1 || age.ByKey[0].KeyID != "key-alice" || age.ByKey[0].KeyName != "Alice" ||
		age.ByKey[0].Requests != 1 {
		t.Fatalf("用量 by_key = %+v", age.ByKey)
	}

	// 2) 模型白名单拒绝：仍记录入口域/密钥归属，且不触达上游。
	rec = limitChatReq(h, deniedKey, "glm-5.2")
	if rec.Code != 403 {
		t.Fatalf("受限请求应 403：%d %s", rec.Code, rec.Body)
	}
	recent = reqLog.Snapshot().Recent
	if len(recent) != 2 {
		t.Fatalf("被拒请求也应记录事件：%+v", recent)
	}
	denied := recent[0]
	if denied.Realm != "cn" || denied.KeyID != "key-deny" || denied.KeyName != "Deny" ||
		denied.EntrySource != "key" || denied.Status != 403 {
		t.Fatalf("被拒事件归属不对：%+v", denied)
	}

	// 3) 落盘：归档 JSONL 与 usage.json 都不含密钥原文；归档事件含归属字段。
	usageRec.Save()
	reqLog.Close()
	archived, err := reqLog.ReadArchive(10, reqlog.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(archived) != 2 {
		t.Fatalf("archive rows = %d, want 2", len(archived))
	}
	foundAlice := false
	for _, e := range archived {
		if e.KeyID == "key-alice" && e.KeyName == "Alice" && e.Realm == "cn" {
			foundAlice = true
		}
	}
	if !foundAlice {
		t.Fatalf("归档缺 Alice 归属：%+v", archived)
	}
	for _, path := range []string{
		filepath.Join(dir, "usage.json"),
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), entryKey) || strings.Contains(string(raw), deniedKey) {
			t.Fatalf("%s 泄露密钥原文", path)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "requests"))
	for _, ent := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, "requests", ent.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), entryKey) || strings.Contains(string(raw), deniedKey) {
			t.Fatalf("归档 %s 泄露密钥原文", ent.Name())
		}
		if !strings.Contains(string(raw), `"key_id":"key-alice"`) || !strings.Contains(string(raw), `"key_name":"Alice"`) {
			t.Fatalf("归档 %s 缺 key_id/key_name：%s", ent.Name(), raw)
		}
	}
	// 面板 read-only 事件投影序列化也不得出现密钥原文。
	rawEv, _ := json.Marshal(ev)
	if strings.Contains(string(rawEv), entryKey) {
		t.Fatalf("事件 JSON 泄露密钥原文：%s", rawEv)
	}

	// 4) 重启恢复：新 recorder 读同一 usage.json 仍按 key id/name 聚合。
	usageRec2 := usage.New(usagePath)
	restored := usageRec2.Snapshot(0, nil)
	if len(restored.ByKey) != 1 || restored.ByKey[0].KeyID != "key-alice" ||
		restored.ByKey[0].KeyName != "Alice" || restored.ByKey[0].Requests != 1 {
		t.Fatalf("重启后用量归属丢失：%+v", restored.ByKey)
	}
}

// TestEntryAttributionOnImages 媒体端点的请求归档与用量同样带入口密钥/域归属。
func TestEntryAttributionOnImages(t *testing.T) {
	const entryKey = "sk-image-entry-secret-should-not-leak"
	reqLog := reqlog.New(reqlog.Config{})
	usageRec := usage.New("")
	live := livecfg.New(livecfg.Snapshot{
		APIKey: testAdminKey,
		APIKeys: []entry.APIKey{
			{ID: "key-img", Name: "图像密钥", Key: entryKey, Realm: entry.RealmGlobal, Enabled: true},
		},
	})
	h := NewHandler(Config{
		Pool: imagePool(), Upstream: (&imageFake{status: 200, body: imageOK}).client(),
		GlobalEnabled: true, RequestLog: reqLog, Usage: usageRec, Live: live,
	})
	rec := postMediaEntry(t, h, "/v1/images/generations", `{"model":"hy-image-3.5","prompt":"cat"}`, entryKey, "")
	if rec.Code != 200 {
		t.Fatalf("images status=%d body=%s", rec.Code, rec.Body)
	}
	recent := reqLog.Snapshot().Recent
	if len(recent) != 1 || recent[0].Realm != "global" || recent[0].KeyID != "key-img" ||
		recent[0].KeyName != "图像密钥" {
		t.Fatalf("images 归档归属不对：%+v", recent)
	}
	s := usageRec.Snapshot(0, nil)
	if len(s.ByKey) != 1 || s.ByKey[0].KeyID != "key-img" || s.ByKey[0].KeyName != "图像密钥" {
		t.Fatalf("images 用量归属不对：%+v", s.ByKey)
	}
	raw, _ := json.Marshal(recent)
	if strings.Contains(string(raw), entryKey) {
		t.Fatalf("images 事件泄露密钥原文: %s", raw)
	}
}
