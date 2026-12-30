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

const (
	testAdminKey  = "sk-admin-123456"
	testGlobalKey = "sk-global-111111"
	testCNKey     = "sk-cn-222222"
)

func entryAuthTestKeys() []entry.APIKey {
	return []entry.APIKey{
		{ID: "k-global", Name: "国际版 Key", Key: testGlobalKey, Realm: entry.RealmGlobal, Enabled: true},
		{ID: "k-cn", Name: "国内版 Key", Key: testCNKey, Realm: entry.RealmCN, Enabled: true},
		{ID: "k-off", Name: "停用 Key", Key: "sk-off-333333", Realm: entry.RealmCN, Enabled: false},
	}
}

func entryAuthTestHandler(t *testing.T, admin string, keys []entry.APIKey) (*Handler, *livecfg.Holder) {
	t.Helper()
	live := livecfg.New(livecfg.Snapshot{APIKey: admin, APIKeys: keys})
	up := newFakeUpstream(t, func(string) (int, string, bool) {
		return 200, `{"code":0,"data":{"models":[{"id":"glm-5.2","maxInputTokens":200000,"maxOutputTokens":32000}]}}`, false
	})
	h := NewHandler(Config{
		Pool:     testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at", ExpiresAt: 9999999999}),
		Upstream: up,
		APIKey:   admin,
		Live:     live,
	})
	return h, live
}

func doAuthReq(h *Handler, method, path, authz string, headers map[string]string, body string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if authz != "" {
		r.Header.Set("Authorization", authz)
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestEntryKeyAuthenticatesInferenceAndAdminStaysAllowed(t *testing.T) {
	h, _ := entryAuthTestHandler(t, testAdminKey, entryAuthTestKeys())

	for _, tc := range []struct{ name, authz string }{
		{"entry-global", "Bearer " + testGlobalKey},
		{"entry-cn", "Bearer " + testCNKey},
		{"admin", "Bearer " + testAdminKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doAuthReq(h, http.MethodGet, "/status", tc.authz, nil, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("推理鉴权应通过，code=%d body=%s", rec.Code, rec.Body)
			}
		})
	}
}

func TestEntryKeyAuthViaAnthropicXAPIKeyAndDualAuth(t *testing.T) {
	h, _ := entryAuthTestHandler(t, testAdminKey, entryAuthTestKeys())

	// withDualAuth（/v1/models）：x-api-key + anthropic-version 应放行。
	resetDynamicModelsCache()
	rec := doAuthReq(h, http.MethodGet, "/v1/models", "", map[string]string{
		"x-api-key":         testGlobalKey,
		"anthropic-version": "2023-06-01",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/models x-api-key 入口密钥应放行，code=%d body=%s", rec.Code, rec.Body)
	}

	// withAnthropicAuth（/v1/messages）：x-api-key 鉴权通过后进入 handler，
	// 坏 body 应返回 400 而不是 401。
	rec = doAuthReq(h, http.MethodPost, "/v1/messages", "", map[string]string{
		"x-api-key":         testCNKey,
		"anthropic-version": "2023-06-01",
	}, "{")
	if rec.Code == http.StatusUnauthorized {
		t.Fatalf("入口密钥通过 x-api-key 不应 401: %s", rec.Body)
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("鉴权通过后坏 body 应 400，got %d body=%s", rec.Code, rec.Body)
	}
}

func TestEntryKeyRejectedWhenUnknownOrDisabled(t *testing.T) {
	h, live := entryAuthTestHandler(t, testAdminKey, entryAuthTestKeys())

	for _, tc := range []struct{ name, authz string }{
		{"missing", ""},
		{"unknown", "Bearer sk-unknown-999999"},
		{"disabled", "Bearer sk-off-333333"},
		{"wrong-scheme", "Basic " + testGlobalKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doAuthReq(h, http.MethodGet, "/status", tc.authz, nil, "")
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("应 401，got %d body=%s", rec.Code, rec.Body)
			}
			var body struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code != "invalid_api_key" {
				t.Fatalf("OpenAI 401 形状不对: %s", rec.Body)
			}
		})
	}

	// Anthropic 形状错误：x-api-key + anthropic-version 的错误体应是 Anthropic 形状。
	rec := doAuthReq(h, http.MethodGet, "/v1/models", "Bearer sk-unknown-999999", map[string]string{
		"anthropic-version": "2023-06-01",
	}, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("应 401，got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"type":"error"`) || !strings.Contains(rec.Body.String(), "authentication_error") {
		t.Fatalf("Anthropic 401 形状不对: %s", rec.Body)
	}

	// 热停用：下一个请求立即 401。
	keys := entryAuthTestKeys()
	keys[0].Enabled = false
	live.Store(livecfg.Snapshot{APIKey: testAdminKey, APIKeys: keys})
	rec = doAuthReq(h, http.MethodGet, "/status", "Bearer "+testGlobalKey, nil, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("热停用后应立即 401，got %d", rec.Code)
	}
}

func TestEntryAuthContextCarriesKeyIdentity(t *testing.T) {
	h, _ := entryAuthTestHandler(t, testAdminKey, entryAuthTestKeys())
	var got entryAuthInfo
	h.mux.HandleFunc("GET /_test/entry-auth", h.withAuth(func(w http.ResponseWriter, r *http.Request) {
		got = entryAuthFrom(r)
		w.WriteHeader(http.StatusOK)
	}))

	rec := doAuthReq(h, http.MethodGet, "/_test/entry-auth", "Bearer "+testGlobalKey, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	if got.KeyID != "k-global" || got.KeyName != "国际版 Key" || got.KeyRealm != "global" || !got.KeyBound || got.Admin {
		t.Fatalf("入口密钥上下文不对: %+v", got)
	}

	rec = doAuthReq(h, http.MethodGet, "/_test/entry-auth", "Bearer "+testAdminKey, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin code=%d", rec.Code)
	}
	if !got.Admin || got.KeyID != "" {
		t.Fatalf("管理密钥上下文不对: %+v", got)
	}
}

func TestAdminRouteRejectsEntryKey(t *testing.T) {
	block := make(chan struct{})
	h := NewHandler(Config{
		Pool:         testPoolWith(&auth.Auth{UID: "u1"}),
		Upstream:     newFakeUpstream(t, func(string) (int, string, bool) { return 200, "", false }),
		APIKey:       testAdminKey,
		Live:         livecfg.New(livecfg.Snapshot{APIKey: testAdminKey, APIKeys: entryAuthTestKeys()}),
		AdminEnabled: true,
		Tasks:        &fakeTasks{block: block},
	})
	rec := doAuthReq(h, http.MethodPost, "/admin/tasks/checkin/run", "Bearer "+testGlobalKey, nil, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("入口密钥访问 /admin 应 401，got %d body=%s", rec.Code, rec.Body)
	}
}

func TestNoAuthLegacyStillAllowedWhenNoKeysConfigured(t *testing.T) {
	h := NewHandler(Config{
		Pool:     testPoolWith(&auth.Auth{UID: "u1"}),
		Upstream: newFakeUpstream(t, func(string) (int, string, bool) { return 200, "", false }),
	})
	rec := doAuthReq(h, http.MethodGet, "/status", "", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("零密钥老行为应不鉴权放行，got %d", rec.Code)
	}
}
