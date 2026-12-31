package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

type entryEndpointFake struct {
	mu            sync.Mutex
	hosts         []string
	paths         []string
	bodies        []string
	rejectFetchCN bool
}

func (f *entryEndpointFake) client() *upstream.Client {
	return &upstream.Client{
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			f.mu.Lock()
			f.hosts = append(f.hosts, r.URL.Host)
			f.paths = append(f.paths, r.URL.Path)
			f.bodies = append(f.bodies, string(raw))
			f.mu.Unlock()
			status := http.StatusOK
			contentType := "application/json"
			body := `{"ok":true}`
			switch r.URL.Path {
			case "/v2/audio/speech":
				contentType = "text/event-stream"
				frame := ttsFrame(map[string]any{"type": "speech.audio.delta",
					"audio": map[string]string{"data": base64.StdEncoding.EncodeToString([]byte{1, 2, 3, 4})}})
				body = frame + ttsFrame(map[string]any{"type": "speech.audio.done"}) + "data: [DONE]\n\n"
			case "/agenttool/v1/asr":
				body = `{"code":0,"text":"ok"}`
			case "/v2/embeddings":
				body = `{"code":0,"model":"bge-m3","data":[{"embedding":[0.1,0.2]}],"usage":{"prompt_tokens":1,"total_tokens":1}}`
			case "/agenttool/v1/search":
				body = searchOKBody
			case "/agenttool/v1/webfetch":
				if f.rejectFetchCN && r.URL.Host == "cn.example" {
					status = http.StatusForbidden
					body = `{"code":15021,"msg":"domain rejected by via routing policy"}`
				} else {
					body = `{"url":"https://example.com/a","title":"t","content":"ok"}`
				}
			}
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{contentType}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		})},
		ChatBaseCN:        "https://cn.example",
		BillingBaseCN:     "https://cn.example",
		ChatBaseGlobal:    "https://gl.example",
		BillingBaseGlobal: "https://gl.example",
		GlobalEnabled:     true,
	}
}

func (f *entryEndpointFake) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hosts, f.paths, f.bodies = nil, nil, nil
}

func (f *entryEndpointFake) lastHost() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.hosts) == 0 {
		return ""
	}
	return f.hosts[len(f.hosts)-1]
}

func (f *entryEndpointFake) lastBody() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodies) == 0 {
		return ""
	}
	return f.bodies[len(f.bodies)-1]
}

func (f *entryEndpointFake) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.hosts)
}

func entryEndpointsHandler(t *testing.T, f *entryEndpointFake) *Handler {
	t.Helper()
	live := livecfg.New(livecfg.Snapshot{
		APIKey: "sk-admin-123456",
		APIKeys: []entry.APIKey{
			{ID: "gl", Name: "global", Key: "sk-global-111111", Realm: entry.RealmGlobal, Enabled: true},
			{ID: "cn", Name: "cn", Key: "sk-cn-222222", Realm: entry.RealmCN, Enabled: true},
		},
		TTSEnabled:        true,
		ASREnabled:        true,
		EmbeddingsEnabled: true,
	})
	return NewHandler(Config{
		Pool: testPoolWith(
			&auth.Auth{UID: "c1", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"},
			&auth.Auth{UID: "g1", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"},
		),
		Upstream:          f.client(),
		GlobalEnabled:     true,
		Live:              live,
		TTSEnabled:        true,
		ASREnabled:        true,
		EmbeddingsEnabled: true,
	})
}

func entryEndpointPost(t *testing.T, h *Handler, path, body, key string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestEntryMediaAuxEndpoints 音频/嵌入/检索/抓取按入口域选号，请求体 realm 仅能覆盖
// 默认域；与密钥/路径/显式头冲突时报 entry_conflict 且不触达上游。
func TestEntryMediaAuxEndpoints(t *testing.T) {
	f := &entryEndpointFake{}
	h := entryEndpointsHandler(t, f)

	// 音频 speech：X-Realm intl + 裸占位模型。
	rec := entryEndpointPost(t, h, "/v1/audio/speech",
		`{"model":"tts-1","input":"hi","response_format":"pcm"}`, "sk-admin-123456", map[string]string{"X-Realm": "intl"})
	if rec.Code != 200 || f.lastHost() != "gl.example" {
		t.Fatalf("audio X-Realm intl status=%d host=%s body=%s", rec.Code, f.lastHost(), rec.Body)
	}
	// 绑定 global 密钥忽略请求体 realm=cn（密钥绑定域优先）。
	f.reset()
	rec = entryEndpointPost(t, h, "/v1/audio/speech",
		`{"model":"tts-1","input":"hi","realm":"cn"}`, "sk-global-111111", nil)
	if rec.Code != 200 || f.lastHost() != "gl.example" {
		t.Fatalf("绑定 global 密钥应忽略请求体 realm=cn: status=%d host=%s body=%s",
			rec.Code, f.lastHost(), rec.Body)
	}
	// 未绑定密钥的显式声明与请求体 realm 冲突仍 400 entry_conflict 且零上游。
	f.reset()
	rec = entryEndpointPost(t, h, "/v1/audio/speech?realm=cn",
		`{"model":"tts-1","input":"hi","realm":"global"}`, "sk-admin-123456", nil)
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_conflict" || f.calls() != 0 {
		t.Fatalf("未绑定密钥 realm 冲突应 400 entry_conflict 且零上游: status=%d calls=%d body=%s",
			rec.Code, f.calls(), rec.Body)
	}

	// 音频 transcriptions：multipart 的 realm 字段可覆盖默认域。
	f.reset()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", "a.wav")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("RIFF....WAVEfmt "))
	_ = mw.WriteField("realm", "intl")
	_ = mw.WriteField("model", "asr-1")
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer sk-admin-123456")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || f.lastHost() != "gl.example" {
		t.Fatalf("transcriptions body realm 应覆盖默认域到 global: status=%d host=%s body=%s",
			rec.Code, f.lastHost(), rec.Body)
	}

	// 嵌入：X-Realm intl + 裸模型出站，以及 body realm 覆盖默认域。
	f.reset()
	rec = entryEndpointPost(t, h, "/v1/embeddings",
		`{"model":"bge-m3","input":"hi"}`, "sk-admin-123456", map[string]string{"X-Realm": "intl"})
	if rec.Code != 200 || f.lastHost() != "gl.example" {
		t.Fatalf("embeddings X-Realm intl status=%d host=%s body=%s", rec.Code, f.lastHost(), rec.Body)
	}
	var sentEmbed struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal([]byte(f.lastBody()), &sentEmbed)
	if sentEmbed.Model != "bge-m3" {
		t.Fatalf("embeddings 出站应为裸名 bge-m3，got %q", sentEmbed.Model)
	}
	f.reset()
	rec = entryEndpointPost(t, h, "/v1/embeddings",
		`{"model":"bge-m3","realm":"global","input":"hi"}`, "sk-admin-123456", nil)
	if rec.Code != 200 || f.lastHost() != "gl.example" {
		t.Fatalf("embeddings body realm global status=%d host=%s body=%s",
			rec.Code, f.lastHost(), rec.Body)
	}
	f.reset()
	rec = entryEndpointPost(t, h, "/v1/embeddings",
		`{"model":"intl:bge-m3","input":"hi"}`, "sk-admin-123456", nil)
	if rec.Code != 400 || openAIErrorCode(t, rec) != "legacy_model_prefix_removed" || f.calls() != 0 {
		t.Fatalf("embeddings 旧模型前缀应 400 legacy_model_prefix_removed 且零上游: status=%d calls=%d body=%s",
			rec.Code, f.calls(), rec.Body)
	}
	f.reset()
	rec = entryEndpointPost(t, h, "/v1/embeddings",
		`{"model":"bge-m3","realm":"cn","input":"hi"}`, "sk-global-111111", nil)
	if rec.Code != 200 || f.lastHost() != "gl.example" {
		t.Fatalf("绑定 global 密钥应忽略 body realm=cn: status=%d host=%s body=%s",
			rec.Code, f.lastHost(), rec.Body)
	}

	// 检索与抓取：X-Realm intl 走 global；旧模型前缀已移除；旧路径已移除。
	f.reset()
	rec = entryEndpointPost(t, h, "/v1/tools/search",
		`{"query":"hello","model":"bge-m3"}`, "sk-admin-123456", map[string]string{"X-Realm": "intl"})
	if rec.Code != 200 || f.lastHost() != "gl.example" {
		t.Fatalf("tools/search X-Realm intl status=%d host=%s body=%s", rec.Code, f.lastHost(), rec.Body)
	}
	f.reset()
	rec = entryEndpointPost(t, h, "/v1/search",
		`{"query":"hello","model":"global:any"}`, "sk-admin-123456", nil)
	if rec.Code != 400 || openAIErrorCode(t, rec) != "legacy_model_prefix_removed" {
		t.Fatalf("search 旧模型前缀应 400 legacy_model_prefix_removed: status=%d body=%s", rec.Code, rec.Body)
	}
	f.reset()
	rec = entryEndpointPost(t, h, "/v1/fetch",
		`{"url":"https://example.com/a"}`, "sk-admin-123456", map[string]string{"X-Realm": "intl"})
	if rec.Code != 200 || f.lastHost() != "gl.example" {
		t.Fatalf("fetch X-Realm intl status=%d host=%s body=%s", rec.Code, f.lastHost(), rec.Body)
	}
	rec = entryEndpointPost(t, h, "/intl/v1/fetch",
		`{"url":"https://example.com/a"}`, "sk-admin-123456", nil)
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_path_removed" {
		t.Fatalf("fetch 旧路径应 400 entry_path_removed: status=%d body=%s", rec.Code, rec.Body)
	}
	f.reset()
	rec = entryEndpointPost(t, h, "/v1/fetch",
		`{"url":"https://example.com/a","realm":"intl"}`, "sk-admin-123456", nil)
	if rec.Code != 200 || f.lastHost() != "gl.example" {
		t.Fatalf("fetch body realm intl 应走 global: status=%d host=%s body=%s", rec.Code, f.lastHost(), rec.Body)
	}
}

// TestEntryFetchNoCrossDomainFallbackForExplicitEntry 既有 CN→global 域名兜底只在
// 默认域请求上生效；绑定密钥或 /cn 路径明确域后不得跨域重试。
func TestEntryFetchNoCrossDomainFallbackForExplicitEntry(t *testing.T) {
	f := &entryEndpointFake{rejectFetchCN: true}
	h := entryEndpointsHandler(t, f)

	// 默认域（无显式入口）保留既有兜底：先 cn 后 global。
	rec := entryEndpointPost(t, h, "/v1/fetch", `{"url":"https://googlesource.com/x"}`, "sk-admin-123456", nil)
	if rec.Code != 200 || f.calls() != 2 || f.lastHost() != "gl.example" {
		t.Fatalf("默认域 fetch 应保留跨域兜底: status=%d calls=%d host=%s body=%s",
			rec.Code, f.calls(), f.lastHost(), rec.Body)
	}
	// 绑定 cn 密钥：显式入口，不跨域。
	f.reset()
	rec = entryEndpointPost(t, h, "/v1/fetch", `{"url":"https://googlesource.com/x"}`, "sk-cn-222222", nil)
	if rec.Code != http.StatusForbidden || f.calls() != 1 || f.lastHost() != "cn.example" {
		t.Fatalf("cn 绑定密钥不应跨域: status=%d calls=%d host=%s body=%s",
			rec.Code, f.calls(), f.lastHost(), rec.Body)
	}
	// 显式 X-Realm cn + 管理密钥：显式入口，不跨域。
	f.reset()
	rec = entryEndpointPost(t, h, "/v1/fetch", `{"url":"https://googlesource.com/x"}`, "sk-admin-123456", map[string]string{"X-Realm": "cn"})
	if rec.Code != http.StatusForbidden || f.calls() != 1 || f.lastHost() != "cn.example" {
		t.Fatalf("X-Realm cn fetch 不应跨域: status=%d calls=%d host=%s body=%s",
			rec.Code, f.calls(), f.lastHost(), rec.Body)
	}
	// 旧路径前缀已移除：直接 400 entry_path_removed，不打上游。
	f.reset()
	rec = entryEndpointPost(t, h, "/cn/v1/fetch", `{"url":"https://googlesource.com/x"}`, "sk-admin-123456", nil)
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_path_removed" || f.calls() != 0 {
		t.Fatalf("/cn 旧路径 fetch 应 400 entry_path_removed 且零上游: status=%d calls=%d body=%s",
			rec.Code, f.calls(), rec.Body)
	}
}

// TestEntryAliasPathsAndMCPPrefix 无 /v1 的别名端点按显式声明/密钥域工作；旧路径前缀
// 已移除；MCP 工具目录按入口域过滤并输出裸名。
func TestEntryAliasPathsAndMCPPrefix(t *testing.T) {
	resetDynamicModelsCache()
	f := entryTestFake()
	h := entryRealmTestHandler(t, f, livecfg.Snapshot{
		APIKey:  "sk-admin-123456",
		APIKeys: []entry.APIKey{{ID: "gl", Key: "sk-global-111111", Realm: entry.RealmGlobal, Enabled: true}},
	})
	msgBody := `{"model":"deepseek-v4.1-flash","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/messages", strings.NewReader(msgBody))
	req.Header.Set("x-api-key", "sk-admin-123456")
	req.Header.Set("X-Realm", "intl")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if host, _ := f.last(); rec.Code != 200 || host != "gl.example" {
		t.Fatalf("/messages X-Realm intl status=%d host=%s body=%s", rec.Code, host, rec.Body)
	}
	// 旧路径前缀 /intl/messages 已移除：Anthropic 形状 400 entry_path_removed。
	req = httptest.NewRequest(http.MethodPost, "/intl/messages", strings.NewReader(msgBody))
	req.Header.Set("x-api-key", "sk-admin-123456")
	req.Header.Set("anthropic-version", "2023-06-01")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 || anthropicErrorCode(t, rec) != "entry_path_removed" {
		t.Fatalf("/intl/messages 旧路径应 400 entry_path_removed: status=%d body=%s", rec.Code, rec.Body)
	}
	for _, tc := range []struct{ header, wantHost string }{{"cn", "cn.example"}, {"intl", "gl.example"}} {
		rec = entryEndpointPost(t, h, "/messages/count_tokens",
			`{"model":"x","messages":[{"role":"user","content":"hi"}]}`,
			"sk-admin-123456", map[string]string{"anthropic-version": "2023-06-01", "X-Realm": tc.header})
		if rec.Code != 200 {
			t.Fatalf("/messages/count_tokens X-Realm %s status=%d body=%s", tc.header, rec.Code, rec.Body)
		}
	}
	// 旧路径 /cn/mcp 已移除；正常 /mcp + X-Realm cn 可完成 initialize。
	rec = entryEndpointPost(t, h, "/cn/mcp",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		"sk-admin-123456", nil)
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_path_removed" {
		t.Fatalf("/cn/mcp 旧路径应 400 entry_path_removed: status=%d body=%s", rec.Code, rec.Body)
	}
	rec = entryEndpointPost(t, h, "/mcp",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		"sk-admin-123456", map[string]string{"X-Realm": "cn"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"serverInfo"`) {
		t.Fatalf("/mcp X-Realm cn initialize status=%d body=%s", rec.Code, rec.Body)
	}

	// MCP 工具目录：两域各有生成模型时，按入口域过滤并输出裸名。
	resetDynamicModelsCache()
	h2 := entryCatalogTestHandler(t)
	if got := h2.fetchDynamicModels(); len(got) == 0 {
		t.Fatal("CN 目录预热失败")
	}
	if names, _ := h2.fetchGlobalModels(); len(names) == 0 {
		t.Fatal("global 目录预热失败")
	}
	for _, tc := range []struct {
		realmHeader, realm, want string
	}{{"cn", "cn", "cn-video"}, {"global", "global", "gl-video"}} {
		rec = entryEndpointPost(t, h2, "/mcp",
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_generation_models","arguments":{"kind":"video"}}}`,
			"sk-admin-123456", map[string]string{"X-Realm": tc.realmHeader})
		if rec.Code != 200 {
			t.Fatalf("/mcp X-Realm %s status=%d body=%s", tc.realmHeader, rec.Code, rec.Body)
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		result, _ := out["result"].(map[string]any)
		sc, _ := result["structuredContent"].(map[string]any)
		models, _ := sc["models"].([]any)
		if sc["realm"] != tc.realm {
			t.Fatalf("/mcp X-Realm %s realm=%v want=%s", tc.realmHeader, sc["realm"], tc.realm)
		}
		if len(models) != 1 {
			t.Fatalf("/mcp X-Realm %s 应只列本域一个视频模型: %v", tc.realmHeader, models)
		}
		m, _ := models[0].(map[string]any)
		if m["id"] != tc.want || strings.Contains(m["id"].(string), ":") {
			t.Fatalf("/mcp X-Realm %s 应输出裸名 %s: %v", tc.realmHeader, tc.want, m)
		}
	}
}

// TestProtectedRoutesRequireGatewayAuth 受保护端点审计：每个推理/管理路由都挂入口鉴权，
// /cn、/intl 前缀归一化后仍先鉴权；管理任务路由只认管理密钥。
func TestProtectedRoutesRequireGatewayAuth(t *testing.T) {
	live := livecfg.New(livecfg.Snapshot{
		APIKey:  "sk-admin-123456",
		APIKeys: []entry.APIKey{{ID: "gl", Key: "sk-global-111111", Realm: entry.RealmGlobal, Enabled: true}},
	})
	h := NewHandler(Config{
		Pool:           testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at", ExpiresAt: 9999999999}),
		Live:           live,
		AdminEnabled:   true,
		MetricsEnabled: true,
	})
	routes := []struct{ method, path string }{
		{"POST", "/v1/chat/completions"},
		{"POST", "/v1/responses"},
		{"GET", "/v1/responses"},
		{"GET", "/v1/responses/resp_1"},
		{"DELETE", "/v1/responses/resp_1"},
		{"POST", "/v1/responses/resp_1/cancel"},
		{"GET", "/v1/responses/resp_1/input_items"},
		{"POST", "/v1/images/generations"},
		{"POST", "/v1/images/edits"},
		{"POST", "/v1/images/strip-watermark"},
		{"POST", "/v1/videos"},
		{"POST", "/v1/videos/generations"},
		{"POST", "/v1/videos/tasks"},
		{"GET", "/v1/videos/task_1/content"},
		{"GET", "/v1/videos/task_1"},
		{"POST", "/v1/3d/generations"},
		{"POST", "/v1/3d/tasks"},
		{"GET", "/v1/3d/job_1"},
		{"GET", "/v1/media/tasks"},
		{"POST", "/mcp"},
		{"GET", "/mcp"},
		{"POST", "/v1/embeddings"},
		{"POST", "/v1/audio/speech"},
		{"POST", "/v1/audio/transcriptions"},
		{"POST", "/v1/messages"},
		{"POST", "/messages"},
		{"POST", "/v1/messages/count_tokens"},
		{"POST", "/messages/count_tokens"},
		{"POST", "/v1/search"},
		{"POST", "/v1/fetch"},
		{"POST", "/v1/tools/search"},
		{"POST", "/v1/tools/fetch"},
		{"POST", "/v2/chat/busy"},
		{"GET", "/v1/models"},
		{"GET", "/codex/models"},
		{"GET", "/v1/capacity?model=glm-5.2"},
		{"GET", "/status"},
		{"GET", "/metrics"},
	}
	for _, rt := range routes {
		prefixes := []string{"", "/cn", "/intl"}
		if rt.path == "/status" || rt.path == "/metrics" {
			prefixes = []string{""}
		}
		for _, prefix := range prefixes {
			path := prefix + rt.path
			req := httptest.NewRequest(rt.method, path, strings.NewReader("{}"))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("缺鉴权 %s %s status=%d want 401 body=%s", rt.method, path, rec.Code, rec.Body)
			}
			req = httptest.NewRequest(rt.method, path, strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer sk-bad-key-000000")
			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("坏密钥 %s %s status=%d want 401 body=%s", rt.method, path, rec.Code, rec.Body)
			}
		}
	}
	// 旧路径前缀 /cn、/intl 已移除：无凭据 401；有效管理密钥 400 entry_path_removed。
	for _, path := range []string{"/cn/status", "/intl/status", "/cn/metrics", "/intl/metrics", "/cn/healthz", "/intl/healthz"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("旧路径 %s 无凭据应 401，status=%d body=%s", path, rec.Code, rec.Body)
		}
		req = httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer sk-admin-123456")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || openAIErrorCode(t, rec) != "entry_path_removed" {
			t.Fatalf("旧路径 %s 有效凭据应 400 entry_path_removed，status=%d body=%s", path, rec.Code, rec.Body)
		}
	}
	// 管理任务端点：无密钥或入口密钥都 401，管理密钥放行到业务层（缺 runner → 503）。
	for _, key := range []string{"", "sk-global-111111"} {
		req := httptest.NewRequest(http.MethodPost, "/admin/tasks/x/run", nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("admin route key=%q status=%d want 401 body=%s", key, rec.Code, rec.Body)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/tasks/x/run", nil)
	req.Header.Set("Authorization", "Bearer sk-admin-123456")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code == http.StatusUnauthorized {
		t.Fatalf("admin key 应通过管理鉴权: status=%d body=%s", rec.Code, rec.Body)
	}
}
