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

// TestEntryRealmFromKeyAndExplicit 入口密钥绑定域与显式声明把裸模型打到对应域。
func TestEntryRealmFromKeyAndExplicit(t *testing.T) {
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

	// 管理密钥 + X-Realm intl：进 global 域。
	rec = postEntryChat(h, "/v1/chat/completions", "deepseek-v4.1-flash", "sk-admin-123456", "intl")
	if rec.Code != 200 {
		t.Fatalf("X-Realm intl status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "gl.example" {
		t.Fatalf("X-Realm intl 应打到 global，host=%s", host)
	}

	// 管理密钥 + ?realm=cn：进 cn 域。
	rec = postEntryChat(h, "/v1/chat/completions?realm=cn", "deepseek-v4.1-flash", "sk-admin-123456", "")
	if rec.Code != 200 {
		t.Fatalf("?realm=cn status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "cn.example" {
		t.Fatalf("?realm=cn 应打到 cn，host=%s", host)
	}
}

// TestEntryAdminKeyRealmBinding 管理密钥绑定域后，推理请求按绑定域落域并忽略显式声明；
// 未绑定时仍可被 X-Realm / ?realm= 覆盖。
func TestEntryAdminKeyRealmBinding(t *testing.T) {
	f := entryTestFake()
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{
		APIKey:       "sk-admin-123456",
		AdminRealm:   entry.RealmGlobal,
		DefaultRealm: entry.RealmCN,
		APIKeys:      []entry.APIKey{{ID: "cn", Key: "sk-cn-111111", Realm: entry.RealmCN, Enabled: true}},
	})
	// 绑定 global：即使带 ?realm=cn 与非法 X-Realm=moon，也忽略显式声明并落到 global。
	rec := postEntryChat(h, "/v1/chat/completions?realm=cn", "deepseek-v4.1-flash", "sk-admin-123456", "moon")
	if rec.Code != 200 {
		t.Fatalf("绑定域管理密钥应忽略显式声明：status=%d body=%s", rec.Code, rec.Body)
	}
	if host, sent := f.last(); host != "gl.example" || sentModel(t, sent) != "deepseek-v4.1-flash" {
		t.Fatalf("管理密钥绑定 global 应打到 global，host=%s sent=%s", host, sent)
	}
	// 绑定域只影响推理：有效管理密钥仍可访问管理面（由面板测试覆盖），不因绑定域被拒绝。
	rec = postEntryChat(h, "/v1/chat/completions", "deepseek-v4.1-flash", "sk-admin-123456", "")
	if rec.Code != 200 {
		t.Fatalf("绑定域管理密钥裸请求应成功：status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "gl.example" {
		t.Fatalf("管理密钥绑定 global 裸请求应落到 global，host=%s", host)
	}

	// 热切换绑定域：改 live 快照后下一请求立即落 cn。
	snap := h.loadLive()
	snap.AdminRealm = entry.RealmCN
	h.cfg.Live.Store(snap)
	rec = postEntryChat(h, "/v1/chat/completions", "deepseek-v4.1-flash", "sk-admin-123456", "global")
	if rec.Code != 200 {
		t.Fatalf("绑定 cn 管理密钥应忽略 X-Realm=global：status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "cn.example" {
		t.Fatalf("管理密钥热绑定 cn 应落到 cn，host=%s", host)
	}

	// 清空绑定域：恢复显式声明生效。
	snap = h.loadLive()
	snap.AdminRealm = ""
	h.cfg.Live.Store(snap)
	rec = postEntryChat(h, "/v1/chat/completions", "deepseek-v4.1-flash", "sk-admin-123456", "global")
	if rec.Code != 200 {
		t.Fatalf("未绑定管理密钥 + X-Realm=global 应成功：status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "gl.example" {
		t.Fatalf("未绑定管理密钥 X-Realm=global 应落到 global，host=%s", host)
	}
}

// TestEntryRemovedPathPrefix 路径前缀入口已移除：有效凭据返回 400 entry_path_removed，
// 无/错凭据仍 401；不再剥离前缀路由。
func TestEntryRemovedPathPrefix(t *testing.T) {
	f := entryTestFake()
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{
		APIKey:  "sk-admin-123456",
		APIKeys: []entry.APIKey{{ID: "g", Key: "sk-global-111111", Realm: entry.RealmGlobal, Enabled: true}},
	})
	for _, path := range []string{"/intl/v1/chat/completions", "/cn/v1/chat/completions", "/intl/v1/models", "/cn/mcp"} {
		rec := postEntryChat(h, path, "deepseek-v4.1-flash", "sk-admin-123456", "")
		if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_path_removed" {
			t.Fatalf("%s 应 400 entry_path_removed，status=%d body=%s", path, rec.Code, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), "/v1") || !strings.Contains(rec.Body.String(), "入口密钥") {
			t.Fatalf("旧路径错误应提示改用绑定域入口密钥访问 /v1: %s", rec.Body)
		}
	}
	// 绑定密钥请求旧路径同样 400 entry_path_removed（不再与路径冲突/改道）。
	rec := postEntryChat(h, "/cn/v1/chat/completions", "deepseek-v4.1-flash", "sk-global-111111", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_path_removed" {
		t.Fatalf("绑定密钥访问旧路径应 400 entry_path_removed，status=%d body=%s", rec.Code, rec.Body)
	}
	// 无/错凭据仍 401。
	for _, key := range []string{"", "sk-bad-key-000000"} {
		req := httptest.NewRequest(http.MethodPost, "/cn/v1/chat/completions",
			strings.NewReader(`{"model":"deepseek-v4.1-flash","messages":[]}`))
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("旧路径无/错凭据 key=%q 应 401，got %d body=%s", key, rec.Code, rec.Body)
		}
	}
	// 有效凭据带非法/冲突显式声明时，旧路径仍优先报 entry_path_removed（不先报 invalid_realm/entry_conflict）。
	rec = postEntryChat(h, "/cn/v1/chat/completions", "deepseek-v4.1-flash", "sk-admin-123456", "moon")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_path_removed" {
		t.Fatalf("旧路径 + 非法 X-Realm 应 400 entry_path_removed，status=%d body=%s", rec.Code, rec.Body)
	}
	reqConflict := httptest.NewRequest(http.MethodPost, "/cn/v1/chat/completions?realm=cn",
		strings.NewReader(`{"model":"deepseek-v4.1-flash","messages":[]}`))
	reqConflict.Header.Set("Authorization", "Bearer sk-admin-123456")
	reqConflict.Header.Set("X-Realm", "global")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqConflict)
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_path_removed" {
		t.Fatalf("旧路径 + 显式冲突应 400 entry_path_removed，status=%d body=%s", rec.Code, rec.Body)
	}
	// Anthropic 形状的旧路径同样 400 entry_path_removed。
	req := httptest.NewRequest(http.MethodPost, "/intl/v1/messages",
		strings.NewReader(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("x-api-key", "sk-admin-123456")
	req.Header.Set("anthropic-version", "2023-06-01")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 || anthropicErrorCode(t, rec) != "entry_path_removed" {
		t.Fatalf("Anthropic 旧路径应 400 entry_path_removed，status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "" {
		t.Fatalf("旧路径请求不应打上游，host=%s", host)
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

// TestEntryKeyBindingIgnoresExplicit 入口密钥绑定域最高优先：绑定后忽略 X-Realm /
// ?realm= 显式声明（含非法值），不产生 entry_conflict。
func TestEntryKeyBindingIgnoresExplicit(t *testing.T) {
	f := entryTestFake()
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{
		APIKey:  "sk-admin-123456",
		APIKeys: []entry.APIKey{{ID: "g", Key: "sk-global-111111", Realm: entry.RealmGlobal, Enabled: true}},
	})
	for _, spec := range []struct{ path, header string }{
		{"/v1/chat/completions", "cn"},
		{"/v1/chat/completions", "moon"},
		{"/v1/chat/completions?realm=cn", ""},
	} {
		rec := postEntryChat(h, spec.path, "deepseek-v4.1-flash", "sk-global-111111", spec.header)
		if rec.Code != 200 {
			t.Fatalf("绑定 global 密钥 + %s header=%q 应 200（忽略显式声明），status=%d body=%s", spec.path, spec.header, rec.Code, rec.Body)
		}
		if host, _ := f.last(); host != "gl.example" {
			t.Fatalf("应仍按密钥绑定域打到 global，host=%s", host)
		}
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

// TestEntryLegacyModelPrefixRemoved 旧模型名前缀兼容已彻底移除：任何 cn:/global:/intl:
// 前缀都 400 legacy_model_prefix_removed，不打上游。
func TestEntryLegacyModelPrefixRemoved(t *testing.T) {
	f := entryTestFake()
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{
		APIKey: "sk-admin-123456",
		APIKeys: []entry.APIKey{
			{ID: "g", Key: "sk-global-111111", Realm: entry.RealmGlobal, Enabled: true},
			{ID: "r", Key: "sk-restricted-123456", Enabled: true, Models: []string{"glm-5.2"}},
		},
	})
	for _, spec := range []struct{ model, key string }{
		{"cn:deepseek-v4.1-flash", "sk-admin-123456"},
		{"global:deepseek-v4.1-flash", "sk-admin-123456"},
		{"intl:deepseek-v4.1-flash", "sk-admin-123456"},
		{"cn:deepseek-v4.1-flash", "sk-global-111111"},
	} {
		rec := postEntryChat(h, "/v1/chat/completions", spec.model, spec.key, "")
		if rec.Code != 400 || openAIErrorCode(t, rec) != "legacy_model_prefix_removed" {
			t.Fatalf("旧前缀 %q key=%s 应 400 legacy_model_prefix_removed，status=%d body=%s", spec.model, spec.key, rec.Code, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), "裸模型名") {
			t.Fatalf("错误应提示改用裸模型名: %s", rec.Body)
		}
		if host, _ := f.last(); host != "" {
			t.Fatalf("旧前缀被拒不应打上游，host=%s", host)
		}
	}
	// Anthropic 形状同样映射到 legacy_model_prefix_removed。
	req := httptest.NewRequest(http.MethodPost, "/v1/messages",
		strings.NewReader(`{"model":"cn:deepseek-v4.1-flash","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("x-api-key", "sk-admin-123456")
	req.Header.Set("anthropic-version", "2023-06-01")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 || anthropicErrorCode(t, rec) != "legacy_model_prefix_removed" {
		t.Fatalf("Anthropic 旧前缀应 400 legacy_model_prefix_removed，status=%d body=%s", rec.Code, rec.Body)
	}
	// 白名单受限密钥 + 旧前缀：先报 legacy_model_prefix_removed（400），不是 key_restricted（403）。
	req = httptest.NewRequest(http.MethodPost, "/v1/messages",
		strings.NewReader(`{"model":"cn:not-allowed","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("x-api-key", "sk-restricted-123456")
	req.Header.Set("anthropic-version", "2023-06-01")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 || anthropicErrorCode(t, rec) != "legacy_model_prefix_removed" {
		t.Fatalf("受限密钥旧前缀应优先 400 legacy_model_prefix_removed，status=%d body=%s", rec.Code, rec.Body)
	}
	// /v2/chat/busy 同样拒绝旧模型前缀（不静默降级为 unknown）。
	req = httptest.NewRequest(http.MethodPost, "/v2/chat/busy",
		strings.NewReader(`{"models":["cn:deepseek-v4.1-flash"]}`))
	req.Header.Set("Authorization", "Bearer sk-admin-123456")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 || openAIErrorCode(t, rec) != "legacy_model_prefix_removed" {
		t.Fatalf("/v2/chat/busy 旧前缀应 400 legacy_model_prefix_removed，status=%d body=%s", rec.Code, rec.Body)
	}
}

// TestEntryRealmOnMessagesAndResponses 对话协议共用入口解析与错误形状。
func TestEntryRealmOnMessagesAndResponses(t *testing.T) {
	f := entryTestFake()
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{APIKey: "sk-admin-123456"})

	msgBody := `{"model":"deepseek-v4.1-flash","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(msgBody))
	req.Header.Set("x-api-key", "sk-admin-123456")
	req.Header.Set("X-Realm", "intl")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("/v1/messages X-Realm intl status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "gl.example" {
		t.Fatalf("/v1/messages X-Realm intl 应打到 global，host=%s", host)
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

	// /v1/responses 也认可显式声明（X-Realm）。
	respBody := `{"model":"deepseek-v4.1-flash","input":"hi"}`
	req = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(respBody))
	req.Header.Set("Authorization", "Bearer sk-admin-123456")
	req.Header.Set("X-Realm", "cn")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("/v1/responses X-Realm cn status=%d body=%s", rec.Code, rec.Body)
	}
	if host, _ := f.last(); host != "cn.example" {
		t.Fatalf("/v1/responses X-Realm cn 应打到 cn，host=%s", host)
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
	rec = postEntryChat(h, "/v1/chat/completions", "cn-only", "sk-admin-123456", "global")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "model_not_in_entry" {
		t.Fatalf("global 入口请求仅 cn 有的模型应 400 model_not_in_entry，status=%d body=%s", rec.Code, rec.Body)
	}
	// 本域有的模型正常放行。
	rec = postEntryChat(h, "/v1/chat/completions", "cn-only", "sk-admin-123456", "")
	if rec.Code != 200 {
		t.Fatalf("cn 入口请求 cn 目录模型应 200，status=%d body=%s", rec.Code, rec.Body)
	}
}
