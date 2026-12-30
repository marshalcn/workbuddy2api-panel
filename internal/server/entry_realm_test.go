package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
)

func entryRealmTestHandler(t *testing.T, f *routeFake, snap livecfg.Snapshot) *Handler {
	t.Helper()
	return NewHandler(Config{
		Pool: testPoolWith(
			&auth.Auth{UID: "c1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"},
			&auth.Auth{UID: "g1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"},
		),
		Upstream:      f.client(),
		GlobalEnabled: true,
		Live:          livecfg.New(snap),
	})
}

func entryTestFake() *routeFake {
	return &routeFake{cnCatalog: routeCatalog("deepseek-v4.1-flash", "glm-5.2"), globalEnabled: true}
}

func openAIErrorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON: %v body=%s", err, rec.Body)
	}
	return out.Error.Code
}

func anthropicErrorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct {
		Type  string `json:"type"`
		Error struct {
			Type string `json:"type"`
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON: %v body=%s", err, rec.Body)
	}
	if out.Type != "error" || out.Error.Type != "invalid_request_error" {
		t.Fatalf("Anthropic 错误形状不对: %s", rec.Body)
	}
	return out.Error.Code
}

func postEntryChat(h *Handler, path, model, key, headerRealm string) *httptest.ResponseRecorder {
	body := `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if headerRealm != "" {
		req.Header.Set("X-Realm", headerRealm)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestEntryRealmFromKeyAndPath 入口密钥绑定域与显式路径入口把裸模型打到对应域。
func TestEntryRealmFromKeyAndPath(t *testing.T) {
	f := entryTestFake()
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{
		APIKey:  "sk-admin-123456",
		APIKeys: []entry.APIKey{{ID: "g", Key: "sk-global-111111", Realm: entry.RealmGlobal, Enabled: true}},
	})
	// 密钥绑定 global：裸名请求应打到 global 域。
	rec := postEntryChat(h, "/v1/chat/completions", "deepseek-v4.1-flash", "sk-global-111111", "")
	if rec.Code != 200 {
		t.Fatalf("global key status=%d body=%s", rec.Code, rec.Body)
	}
	if host, sent := f.last(); host != "gl.example" || sentModel(t, sent) != "deepseek-v4.1-flash" {
		t.Fatalf("global key 应打到 global 且出站裸名，host=%s sent=%s", host, sent)
	}

	// 管理密钥 + 暴露路径前缀 /intl/...：同样进 global 域，且原路径保留用于日志。
	rec = postEntryChat(h, "/intl/v1/chat/completions", "deepseek-v4.1-flash", "sk-admin-123456", "")
	if rec.Code != 200 {
		t.Fatalf("intl path status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "gl.example" {
		t.Fatalf("/intl 路径应打到 global，host=%s", host)
	}

	// /cn/... 路径进 cn 域。
	rec = postEntryChat(h, "/cn/v1/chat/completions", "deepseek-v4.1-flash", "sk-admin-123456", "")
	if rec.Code != 200 {
		t.Fatalf("cn path status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "cn.example" {
		t.Fatalf("/cn 路径应打到 cn，host=%s", host)
	}
}

// TestEntryExplicitRealmAndInvalidRealm 显式头/查询参数生效，非法值报 invalid_realm。
func TestEntryExplicitRealmAndInvalidRealm(t *testing.T) {
	f := entryTestFake()
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{APIKey: "sk-admin-123456"})
	rec := postEntryChat(h, "/v1/chat/completions", "deepseek-v4.1-flash", "sk-admin-123456", "intl")
	if rec.Code != 200 {
		t.Fatalf("X-Realm intl status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "gl.example" {
		t.Fatalf("X-Realm intl 应归一化为 global，host=%s", host)
	}
	// ?realm=global 同样生效。
	rec = postEntryChat(h, "/v1/chat/completions?realm=global", "deepseek-v4.1-flash", "sk-admin-123456", "")
	if rec.Code != 200 {
		t.Fatalf("?realm=global status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "gl.example" {
		t.Fatalf("?realm=global 应打到 global，host=%s", host)
	}
	// 非法域 400 invalid_realm，不打上游。
	f.reset()
	rec = postEntryChat(h, "/v1/chat/completions", "deepseek-v4.1-flash", "sk-admin-123456", "moon")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "invalid_realm" {
		t.Fatalf("非法 X-Realm 应 400 invalid_realm，status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "" {
		t.Fatalf("非法域不应打上游，host=%s", host)
	}
	// 头与查询参数冲突 400 entry_conflict。
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions?realm=cn",
		strings.NewReader(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer sk-admin-123456")
	req.Header.Set("X-Realm", "global")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_conflict" {
		t.Fatalf("X-Realm 与 ?realm 冲突应 400 entry_conflict，status=%d body=%s", rec.Code, rec.Body)
	}
}

// TestEntryConflictsWithKeyAndPath 路径/密钥/显式声明互相矛盾时返回 400 entry_conflict。
func TestEntryConflictsWithKeyAndPath(t *testing.T) {
	f := entryTestFake()
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{
		APIKey:  "sk-admin-123456",
		APIKeys: []entry.APIKey{{ID: "g", Key: "sk-global-111111", Realm: entry.RealmGlobal, Enabled: true}},
	})
	rec := postEntryChat(h, "/v1/chat/completions", "deepseek-v4.1-flash", "sk-global-111111", "cn")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_conflict" {
		t.Fatalf("global 密钥 + X-Realm cn 应 400 entry_conflict，status=%d body=%s", rec.Code, rec.Body)
	}
	rec = postEntryChat(h, "/cn/v1/chat/completions", "deepseek-v4.1-flash", "sk-global-111111", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_conflict" {
		t.Fatalf("global 密钥 + /cn 路径应 400 entry_conflict，status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "" {
		t.Fatalf("冲突请求不应打上游，host=%s", host)
	}
}

// TestEntryDefaultRealmAndExplicitOverride 默认域决定裸名去向，显式声明可覆盖默认域。
func TestEntryDefaultRealmAndExplicitOverride(t *testing.T) {
	f := entryTestFake()
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{APIKey: "sk-admin-123456", DefaultRealm: "global"})
	rec := postEntryChat(h, "/v1/chat/completions", "deepseek-v4.1-flash", "sk-admin-123456", "")
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "gl.example" {
		t.Fatalf("默认域 global 应打到 global，host=%s", host)
	}
	rec = postEntryChat(h, "/v1/chat/completions", "deepseek-v4.1-flash", "sk-admin-123456", "cn")
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "cn.example" {
		t.Fatalf("X-Realm cn 应覆盖默认域，host=%s", host)
	}
}

// TestEntryLegacyModelPrefixCompat 旧前缀兼容开关：新配置拒绝跨域前缀，老配置允许并改道；
// 显式入口（含密钥绑定）下即使老配置也拒绝跨域前缀。
func TestEntryLegacyModelPrefixCompat(t *testing.T) {
	f := entryTestFake()
	// 新配置（legacy=false）：cn 入口请求 global: 前缀 → 400 realm_mismatch。
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{APIKey: "sk-admin-123456"})
	rec := postEntryChat(h, "/v1/chat/completions", "global:deepseek-v4.1-flash", "sk-admin-123456", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "realm_mismatch" {
		t.Fatalf("新配置跨域前缀应 400 realm_mismatch，status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "" {
		t.Fatalf("被拒的跨域前缀不应打上游，host=%s", host)
	}
	// 同域旧前缀在新配置下仍兼容，且出站剥离前缀。
	rec = postEntryChat(h, "/v1/chat/completions", "cn:deepseek-v4.1-flash", "sk-admin-123456", "")
	if rec.Code != 200 {
		t.Fatalf("同域旧前缀应兼容，status=%d body=%s", rec.Code, rec.Body)
	}
	if host, sent := f.last(); host != "cn.example" || sentModel(t, sent) != "deepseek-v4.1-flash" {
		t.Fatalf("同域旧前缀应剥离并留 cn，host=%s sent=%s", host, sent)
	}

	// 老配置（legacy=true）：裸入口（默认域）下 global: 前缀按前缀改道到 global 并记 WARN。
	hLegacy := entryRealmTestHandler(t, f, livecfg.Snapshot{APIKey: "sk-admin-123456", LegacyModelPrefix: true})
	f.reset()
	rec = postEntryChat(hLegacy, "/v1/chat/completions", "global:deepseek-v4.1-flash", "sk-admin-123456", "")
	if rec.Code != 200 {
		t.Fatalf("老配置跨域前缀应兼容改道，status=%d body=%s", rec.Code, rec.Body)
	}
	if host, sent := f.last(); host != "gl.example" || sentModel(t, sent) != "deepseek-v4.1-flash" {
		t.Fatalf("老配置跨域前缀应改道 global 并剥前缀，host=%s sent=%s", host, sent)
	}
	// 同一老配置，显式 X-Realm cn 请求 global: 前缀 → 拒绝（显式入口不允许跨域）。
	rec = postEntryChat(hLegacy, "/v1/chat/completions", "global:deepseek-v4.1-flash", "sk-admin-123456", "cn")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "realm_mismatch" {
		t.Fatalf("显式入口下老配置也应拒绝跨域前缀，status=%d body=%s", rec.Code, rec.Body)
	}

	// 入口密钥绑定全局 + 老配置：旧前缀 cn: 仍拒绝（密钥绑定属显式入口）。
	hKey := entryRealmTestHandler(t, f, livecfg.Snapshot{
		APIKey:            "sk-admin-123456",
		LegacyModelPrefix: true,
		APIKeys:           []entry.APIKey{{ID: "g", Key: "sk-global-111111", Realm: entry.RealmGlobal, Enabled: true}},
	})
	rec = postEntryChat(hKey, "/v1/chat/completions", "cn:deepseek-v4.1-flash", "sk-global-111111", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "realm_mismatch" {
		t.Fatalf("密钥绑定域的跨域旧前缀应拒绝，status=%d body=%s", rec.Code, rec.Body)
	}
}

// TestEntryRealmOnMessagesAndResponses 对话协议共用入口解析与错误形状。
func TestEntryRealmOnMessagesAndResponses(t *testing.T) {
	f := entryTestFake()
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{APIKey: "sk-admin-123456"})

	msgBody := `{"model":"deepseek-v4.1-flash","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/intl/v1/messages", strings.NewReader(msgBody))
	req.Header.Set("x-api-key", "sk-admin-123456")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("/intl/v1/messages status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "gl.example" {
		t.Fatalf("/intl/v1/messages 应打到 global，host=%s", host)
	}

	// Anthropic 口冲突错误形状。
	req = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(msgBody))
	req.Header.Set("x-api-key", "sk-admin-123456")
	req.Header.Set("X-Realm", "global")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.URL.RawQuery = "realm=cn"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 || anthropicErrorCode(t, rec) != "entry_conflict" {
		t.Fatalf("/v1/messages 冲突应 Anthropic 400 entry_conflict，status=%d body=%s", rec.Code, rec.Body)
	}

	// /v1/responses 也认可路径入口。
	respBody := `{"model":"deepseek-v4.1-flash","input":"hi"}`
	req = httptest.NewRequest(http.MethodPost, "/cn/v1/responses", strings.NewReader(respBody))
	req.Header.Set("Authorization", "Bearer sk-admin-123456")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("/cn/v1/responses status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "cn.example" {
		t.Fatalf("/cn/v1/responses 应打到 cn，host=%s", host)
	}
}

// TestEntryModelNotInRealmRejected 目录已知时，模型只在另一域存在应 400
// model_not_in_entry，不跨域重试、不打对话上游。
func TestEntryModelNotInRealmRejected(t *testing.T) {
	resetDynamicModelsCache()
	f := &routeFake{
		cnCatalog:     routeCatalog("cn-only"),
		globalCatalog: routeCatalog("gl-only"),
		globalEnabled: true,
	}
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{APIKey: "sk-admin-123456"})
	// 先让两域目录缓存就绪（配置的账号池含 cn 与 global 账号）。
	if got := h.fetchDynamicModels(); len(got) == 0 {
		t.Fatal("CN 目录预热失败")
	}
	if names, _ := h.fetchGlobalModels(); len(names) == 0 {
		t.Fatal("global 目录预热失败")
	}
	f.reset()

	rec := postEntryChat(h, "/v1/chat/completions", "gl-only", "sk-admin-123456", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "model_not_in_entry" {
		t.Fatalf("cn 入口请求仅 global 有的模型应 400 model_not_in_entry，status=%d body=%s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "intl") && !strings.Contains(rec.Body.String(), "global") {
		t.Fatalf("错误提示应给出可操作的入口切换建议: %s", rec.Body)
	}
	if host, _ := f.last(); host != "" {
		t.Fatalf("model_not_in_entry 不应打对话上游，host=%s", host)
	}

	// 反向：global 入口请求仅 cn 有的模型。
	rec = postEntryChat(h, "/intl/v1/chat/completions", "cn-only", "sk-admin-123456", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "model_not_in_entry" {
		t.Fatalf("global 入口请求仅 cn 有的模型应 400 model_not_in_entry，status=%d body=%s", rec.Code, rec.Body)
	}
	// 本域有的模型正常放行。
	rec = postEntryChat(h, "/v1/chat/completions", "cn-only", "sk-admin-123456", "")
	if rec.Code != 200 {
		t.Fatalf("cn 入口请求 cn 目录模型应 200，status=%d body=%s", rec.Code, rec.Body)
	}
}
