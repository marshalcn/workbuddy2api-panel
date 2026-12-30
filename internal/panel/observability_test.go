package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
	"github.com/misakano7545/workbuddy2api-panel/internal/ratelimit"
	"github.com/misakano7545/workbuddy2api-panel/internal/reqlog"
	"github.com/misakano7545/workbuddy2api-panel/internal/usage"
)

func panelObsRequest(t *testing.T, p *Panel, admin, path string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// TestPanelObservabilityAttributionFiltersAndHistory 面板只读接口支持按域/密钥筛选与
// by_key 汇总；改名显示当前名、移出配置保留快照、无名按 id、旧数据归入未归属/历史；
// 输出不含密钥原文。
func TestPanelObservabilityAttributionFiltersAndHistory(t *testing.T) {
	const admin = "sk-admin-observability-123"
	const secretAlice = "sk-secret-alice-never-print"
	const secretNew = "sk-secret-carol-never-print"
	now := time.Now()
	usageRec := usage.New("")
	usageRec.Add(now, "cn", "u1", "glm-5.2", usage.Delta{
		KeyID: "k1", KeyName: "Alice-old", PromptTokens: 10, HasPromptTokens: true,
		TotalTokens: 10, HasTotal: true,
	}, true)
	usageRec.Add(now, "global", "g1", "claude-4.6", usage.Delta{
		KeyID: "k2", KeyName: "Bob-removed", PromptTokens: 5, HasPromptTokens: true,
		TotalTokens: 5, HasTotal: true,
	}, true)
	usageRec.Add(now, "cn", "u2", "glm-5.2", usage.Delta{
		PromptTokens: 3, HasPromptTokens: true, TotalTokens: 3, HasTotal: true,
	}, true)

	live := livecfg.New(livecfg.Snapshot{
		APIKey: admin,
		APIKeys: []entry.APIKey{
			{ID: "k1", Name: "Alice-new", Key: secretAlice, Enabled: true},
			{ID: "k3", Name: "Carol", Key: secretNew, Enabled: true},
		},
	})

	arch := reqlog.New(reqlog.Config{Dir: filepath.Join(t.TempDir(), "archive"), Enabled: true, RetentionDays: 7})
	base := now.Add(-time.Minute)
	events := []reqlog.Event{
		{Time: base.Add(1 * time.Second), RequestID: "e1", Path: "/v1/chat/completions", Status: 200, OK: true,
			Outcome: reqlog.OutcomeSuccess, Realm: "cn", KeyID: "k1", KeyName: "Alice-old", EntrySource: "key",
			PromptTokens: 10, TotalTokens: 10, Credit: 1, HasCredit: true},
		{Time: base.Add(2 * time.Second), RequestID: "e2", Path: "/v1/chat/completions", Status: 200, OK: true,
			Outcome: reqlog.OutcomeSuccess, Realm: "global", KeyID: "k2", KeyName: "Bob-removed", EntrySource: "key",
			PromptTokens: 5, TotalTokens: 5},
		// 旧记录：缺 realm 与 key 字段。
		{Time: base.Add(3 * time.Second), RequestID: "e3", Path: "/v1/chat/completions", Status: 200, OK: true,
			Outcome: reqlog.OutcomeSuccess, PromptTokens: 3, TotalTokens: 3},
		{Time: base.Add(4 * time.Second), RequestID: "e4", Path: "/v1/chat/completions", Status: 403, OK: false,
			Outcome: reqlog.OutcomeHTTPError, Realm: "cn", KeyID: "k3", EntrySource: "key"},
		// key_id 已从配置消失且没有名称快照：显示 id。
		{Time: base.Add(5 * time.Second), RequestID: "e5", Path: "/v1/chat/completions", Status: 200, OK: true,
			Outcome: reqlog.OutcomeSuccess, Realm: "cn", KeyID: "k4", EntrySource: "key"},
	}
	for _, e := range events {
		arch.Record(e)
	}
	arch.Close()

	p := New(Config{Version: "test", APIKey: admin, Live: live, Usage: usageRec, RequestLog: arch, Pool: pool.New("")})

	getJSON := func(path string) (int, map[string]any, []byte) {
		t.Helper()
		code, raw := panelObsRequest(t, p, admin, path)
		if strings.Contains(string(raw), secretAlice) || strings.Contains(string(raw), secretNew) {
			t.Fatalf("%s 响应泄露密钥原文: %s", path, raw)
		}
		var out map[string]any
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatalf("%s 响应不是 JSON: %v (%s)", path, err, raw)
			}
		}
		return code, out, raw
	}

	usageByKey := func(m map[string]any) map[string]map[string]any {
		t.Helper()
		rows, ok := m["by_key"].([]any)
		if !ok {
			t.Fatalf("by_key 缺失或类型不对: %+v", m)
		}
		out := map[string]map[string]any{}
		for _, r := range rows {
			row := r.(map[string]any)
			id, _ := row["key_id"].(string)
			out[id] = row
		}
		return out
	}

	code, out, _ := getJSON("/panel/api/usage?hours=0")
	if code != 200 {
		t.Fatalf("usage status=%d", code)
	}
	byKey := usageByKey(out)
	if len(byKey) != 3 {
		t.Fatalf("usage by_key = %+v, want 3 rows", byKey)
	}
	if byKey["k1"]["key_name"] != "Alice-new" {
		t.Fatalf("改名密钥应显示当前名: %+v", byKey["k1"])
	}
	if byKey["k2"]["key_name"] != "Bob-removed" {
		t.Fatalf("移出配置的密钥应保留快照名: %+v", byKey["k2"])
	}
	if byKey[""]["key_name"] != usage.UnattributedKeyLabel || byKey[""]["unattributed"] != true {
		t.Fatalf("旧用量应归入未归属/历史: %+v", byKey[""])
	}

	// 用量按域 + 密钥筛选（交集）与 intl 归一。
	code, out, _ = getJSON("/panel/api/usage?hours=0&realm=cn&key_id=k1")
	if code != 200 {
		t.Fatalf("usage filter status=%d", code)
	}
	totals := out["totals"].(map[string]any)
	if totals["requests"].(float64) != 1 || totals["total_tokens"].(float64) != 10 {
		t.Fatalf("usage cn+k1 totals = %+v", totals)
	}
	byKey = usageByKey(out)
	if len(byKey) != 1 || byKey["k1"] == nil {
		t.Fatalf("usage cn+k1 by_key = %+v", byKey)
	}
	code, out, _ = getJSON("/panel/api/usage?hours=0&realm=intl")
	if code != 200 || out["totals"].(map[string]any)["requests"].(float64) != 1 {
		t.Fatalf("usage realm=intl 应命中 global: %+v", out["totals"])
	}
	code, out, _ = getJSON("/panel/api/usage?hours=0&key_id=unattributed")
	if code != 200 || out["totals"].(map[string]any)["requests"].(float64) != 1 {
		t.Fatalf("usage key_id=unattributed 应命中旧数据: %+v", out["totals"])
	}

	// 请求归档：默认读取全部，by_key 汇总含当前名/快照名/id/未归属；旧记录可读。
	code, out, _ = getJSON("/panel/api/request_logs")
	if code != 200 {
		t.Fatalf("request_logs status=%d", code)
	}
	entries := out["entries"].([]any)
	if len(entries) != 5 {
		t.Fatalf("request_logs entries = %d, want 5", len(entries))
	}
	byKey = usageByKey(out)
	if byKey["k1"]["key_name"] != "Alice-new" {
		t.Fatalf("归档改名密钥应显示当前名: %+v", byKey["k1"])
	}
	if byKey["k2"]["key_name"] != "Bob-removed" {
		t.Fatalf("归档移出配置密钥应保留快照名: %+v", byKey["k2"])
	}
	if byKey["k4"]["key_name"] != "k4" {
		t.Fatalf("无名称快照时应回落 id: %+v", byKey["k4"])
	}
	if byKey[""]["key_name"] != usage.UnattributedKeyLabel {
		t.Fatalf("旧归档应归入未归属/历史: %+v", byKey[""])
	}
	// 旧记录本身仍可读取（字段为空，不被过滤掉）。
	foundOld := false
	for _, e := range entries {
		row := e.(map[string]any)
		if row["request_id"] == "e3" {
			foundOld = true
		}
	}
	if !foundOld {
		t.Fatalf("旧归档记录 e3 丢失")
	}

	// 归档筛选：realm/key_id/key/未归属均按写入归属口径。
	code, out, _ = getJSON("/panel/api/request_logs?realm=global&key_id=k2")
	if code != 200 || len(out["entries"].([]any)) != 1 {
		t.Fatalf("request_logs realm=global key_id=k2 = %+v", out)
	}
	if got := out["entries"].([]any)[0].(map[string]any)["request_id"]; got != "e2" {
		t.Fatalf("filtered entry = %v, want e2", got)
	}
	code, out, _ = getJSON("/panel/api/request_logs?realm=intl")
	if code != 200 || len(out["entries"].([]any)) != 1 {
		t.Fatalf("request_logs realm=intl 应命中 global: %+v", out)
	}
	code, out, _ = getJSON("/panel/api/request_logs?key=Bob-removed")
	if code != 200 || len(out["entries"].([]any)) != 1 {
		t.Fatalf("request_logs key=名称 应命中: %+v", out)
	}
	code, out, _ = getJSON("/panel/api/request_logs?key_id=unattributed")
	if code != 200 || len(out["entries"].([]any)) != 1 ||
		out["entries"].([]any)[0].(map[string]any)["request_id"] != "e3" {
		t.Fatalf("request_logs key_id=unattributed 应命中旧记录: %+v", out)
	}
	code, out, _ = getJSON("/panel/api/request_logs?realm=unattributed")
	if code != 200 || len(out["entries"].([]any)) != 1 {
		t.Fatalf("request_logs realm=unattributed 应命中旧记录: %+v", out)
	}

	// request_metrics recent 同样支持筛选与当前名刷新。
	code, out, _ = getJSON("/panel/api/request_metrics?realm=cn&key_id=k1")
	if code != 200 {
		t.Fatalf("request_metrics status=%d", code)
	}
	recent := out["recent"].([]any)
	if len(recent) != 1 || recent[0].(map[string]any)["key_name"] != "Alice-new" {
		t.Fatalf("request_metrics filter recent = %+v", recent)
	}

	// 限流事件只读投影也支持 realm/key 过滤并刷新当前名称。
	pe := &Panel{cfg: Config{Live: live}}
	evs := []ratelimit.LimitEvent{
		{Realm: "cn", KeyID: "k1", KeyName: "Alice-old", Model: "m"},
		{Realm: "global", KeyID: "k2", KeyName: "Bob-removed", Model: "m"},
		{Realm: "cn", Model: "m"}, // 旧事件未归属
	}
	got := pe.filterLimitEvents(evs, url.Values{"realm": {"cn"}})
	if len(got) != 2 || got[0].KeyName != "Alice-new" {
		t.Fatalf("filterLimitEvents realm=cn = %+v", got)
	}
	got = pe.filterLimitEvents(evs, url.Values{"key_id": {"unattributed"}})
	if len(got) != 1 || got[0].KeyID != "" {
		t.Fatalf("filterLimitEvents unattributed = %+v", got)
	}
}
