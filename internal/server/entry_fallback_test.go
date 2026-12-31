package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/reqlog"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
	"github.com/misakano7545/workbuddy2api-panel/internal/usage"
)

// fallbackFake 两域假上游：GET 返回目录（按 host 区分），POST 按域返回可配置失败/成功。
type fallbackFake struct {
	mu            sync.Mutex
	hosts         []string
	paths         []string
	methods       []string
	cnCatalog     string
	globalCatalog string
	globalStatus  int
	globalBody    string
	globalCT      string
	cnStatus      int
	cnBody        string
	cnCT          string
}

func (f *fallbackFake) client() *upstream.Client {
	return &upstream.Client{
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw := []byte{}
			if r.Body != nil {
				raw, _ = io.ReadAll(r.Body)
			}
			f.mu.Lock()
			f.hosts = append(f.hosts, r.URL.Host)
			f.paths = append(f.paths, r.URL.Path)
			f.methods = append(f.methods, r.Method)
			f.mu.Unlock()
			if r.Method == http.MethodGet {
				body := f.cnCatalog
				if r.URL.Host == "gl.example" && f.globalCatalog != "" {
					body = f.globalCatalog
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			status, body, ct := 200, sseOK, "text/event-stream"
			if r.URL.Host == "gl.example" {
				if f.globalStatus != 0 {
					status, body, ct = f.globalStatus, f.globalBody, f.globalCT
					if ct == "" {
						ct = "application/json"
					}
				}
			} else {
				if f.cnStatus != 0 {
					status, body, ct = f.cnStatus, f.cnBody, f.cnCT
					if ct == "" {
						ct = "application/json"
					}
				}
			}
			_ = raw
			return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{ct}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})},
		ChatBaseCN:        "https://cn.example",
		BillingBaseCN:     "https://cn.example",
		ChatBaseGlobal:    "https://gl.example",
		BillingBaseGlobal: "https://gl.example",
		GlobalEnabled:     true,
	}
}

func (f *fallbackFake) resetTraffic() {
	f.mu.Lock()
	f.hosts, f.paths, f.methods = nil, nil, nil
	f.mu.Unlock()
}

func (f *fallbackFake) postHosts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for i, h := range f.hosts {
		if i < len(f.methods) && f.methods[i] == http.MethodPost {
			out = append(out, h)
		}
	}
	return out
}

func newRealmFallbackHandler(t *testing.T, f *fallbackFake, live *livecfg.Holder, includeGlobalAccount bool) *Handler {
	t.Helper()
	auths := []*auth.Auth{{UID: "c1", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"}}
	if includeGlobalAccount {
		auths = append(auths, &auth.Auth{UID: "g1", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"})
	}
	if live == nil {
		live = livecfg.New(livecfg.Snapshot{APIKey: "sk-admin-123456", DefaultRealm: entry.RealmGlobal, RealmFallbackEnabled: true})
	}
	return NewHandler(Config{
		Pool:          testPoolWith(auths...),
		Upstream:      f.client(),
		GlobalEnabled: true,
		Live:          live,
	})
}

func fallbackSnapshot(t *testing.T, h *Handler, f *fallbackFake) {
	t.Helper()
	resetDynamicModelsCache()
	if got := h.fetchDynamicModels(); len(got) == 0 {
		t.Fatalf("CN 目录预热失败: %+v", got)
	}
	if names, _ := h.fetchGlobalModels(); len(names) == 0 {
		t.Fatalf("global 目录预热失败: %q", names)
	}
	f.resetTraffic()
}

func postFallbackChat(t *testing.T, h *Handler, path, model, key string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`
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

// TestRealmFallbackMatrix 开关关闭/热生效、global→cn 成功、事件归档与用量归属。
func TestRealmFallbackMatrix(t *testing.T) {
	f := &fallbackFake{
		cnCatalog:     routeCatalog("shared", "cn-only"),
		globalCatalog: routeCatalog("shared", "gl-only"),
		globalStatus:  429,
		globalBody:    `{"code":6004,"msg":"model rate limit"}`,
	}
	// 1) 开关默认关闭：不跨域重试。
	live := livecfg.New(livecfg.Snapshot{APIKey: "sk-admin-123456", DefaultRealm: entry.RealmGlobal})
	h := newRealmFallbackHandler(t, f, live, true)
	fallbackSnapshot(t, h, f)
	rec := postFallbackChat(t, h, "/v1/chat/completions", "shared", "sk-admin-123456", nil)
	if rec.Code != 429 {
		t.Fatalf("开关关闭应返回原 429：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 1 || hosts[0] != "gl.example" {
		t.Fatalf("开关关闭不应回退 CN，post hosts=%v", hosts)
	}

	// 2) 热开启开关 + 归档/用量归属：仅 CN 成功，首个 global 失败尝试不落用量。
	reqLog := reqlog.New(reqlog.Config{})
	usageRec := usage.New("")
	h.cfg.RequestLog = reqLog
	h.cfg.Usage = usageRec
	live.Store(livecfg.Snapshot{APIKey: "sk-admin-123456", DefaultRealm: entry.RealmGlobal, RealmFallbackEnabled: true})
	// 首次关闭场景的 6004 模型冷却还留在池里；清掉后再测开启回退。
	h.cfg.Pool.ClearCooldown("g1", "shared")
	fallbackSnapshot(t, h, f)
	rec = postFallbackChat(t, h, "/v1/chat/completions", "shared", "sk-admin-123456", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "你好") {
		t.Fatalf("开启回退应成功：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 2 || hosts[0] != "gl.example" || hosts[1] != "cn.example" {
		t.Fatalf("回退顺序应为 global→cn，post hosts=%v", hosts)
	}
	recent := reqLog.Snapshot().Recent
	if len(recent) != 1 {
		t.Fatalf("回退请求应只归档一条事件：%+v", recent)
	}
	ev := recent[0]
	if ev.Realm != "cn" || ev.FallbackFrom != "global" || ev.FallbackTo != "cn" ||
		!strings.Contains(ev.FallbackReason, "6004") {
		t.Fatalf("回退事件归属/字段不对：%+v", ev)
	}
	snap := usageRec.Snapshot(0, nil)
	if len(snap.ByRealm) != 1 || snap.ByRealm[0].Key != "cn" || snap.ByRealm[0].Requests != 1 {
		t.Fatalf("用量应按实际服务域 cn 归属且不含 global 失败尝试：%+v", snap.ByRealm)
	}

	// 3) 热关闭开关立即生效（同一 handler 不再回退）。
	live.Store(livecfg.Snapshot{APIKey: "sk-admin-123456", DefaultRealm: entry.RealmGlobal})
	h.cfg.Pool.ClearCooldown("g1", "shared")
	fallbackSnapshot(t, h, f)
	rec = postFallbackChat(t, h, "/v1/chat/completions", "shared", "sk-admin-123456", nil)
	if rec.Code != 429 {
		t.Fatalf("热关闭后应返回 429：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 1 {
		t.Fatalf("热关闭后不应回退：%v", hosts)
	}
}

// TestRealmFallbackLocalNoAccount 本地无可用 global 账号同样触发回退。
func TestRealmFallbackLocalNoAccount(t *testing.T) {
	f := &fallbackFake{
		cnCatalog:     routeCatalog("shared"),
		globalCatalog: routeCatalog("shared"),
	}
	h := newRealmFallbackHandler(t, f, nil, false) // 池里只有 CN 账号
	live := h.cfg.Live
	_ = live
	// 仅预热 CN 目录（无 global 账号无法探测 global 目录）。
	resetDynamicModelsCache()
	if got := h.fetchDynamicModels(); len(got) == 0 {
		t.Fatalf("CN 目录预热失败: %+v", got)
	}
	f.resetTraffic()
	rec := postFallbackChat(t, h, "/v1/chat/completions", "shared", "sk-admin-123456", nil)
	if rec.Code != 200 {
		t.Fatalf("无 global 账号应回退 CN 成功：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 1 || hosts[0] != "cn.example" {
		t.Fatalf("本地无号回退只应实际请求 CN，post hosts=%v", hosts)
	}
}

// TestRealmFallbackBlockedMatrix 显式入口/反向/专属/风控/参数/流已开始均不回退。
func TestRealmFallbackBlockedMatrix(t *testing.T) {
	f := &fallbackFake{
		cnCatalog:     routeCatalog("shared", "cn-only"),
		globalCatalog: routeCatalog("shared", "gl-only"),
		globalStatus:  429,
		globalBody:    `{"code":6004,"msg":"rate limit"}`,
	}
	live := livecfg.New(livecfg.Snapshot{
		APIKey:               "sk-admin-123456",
		DefaultRealm:         entry.RealmGlobal,
		RealmFallbackEnabled: true,
		APIKeys: []entry.APIKey{
			{ID: "kg", Name: "global-bound", Key: "sk-global-111111", Realm: entry.RealmGlobal, Enabled: true},
			{ID: "ku", Name: "unbound", Key: "sk-unbound-333333", Enabled: true},
		},
	})
	h := newRealmFallbackHandler(t, f, live, true)
	fallbackSnapshot(t, h, f)

	// 入口密钥绑定 global → 不回退。
	rec := postFallbackChat(t, h, "/v1/chat/completions", "shared", "sk-global-111111", nil)
	if rec.Code != 429 {
		t.Fatalf("绑定 global 密钥不应回退：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 1 || hosts[0] != "gl.example" {
		t.Fatalf("绑定 global 密钥 post hosts=%v", hosts)
	}
	h.cfg.Pool.ClearCooldown("g1", "shared")

	// 未绑定入口密钥（默认 global）允许回退：验证不是“凡入口密钥都不回退”。
	f.resetTraffic()
	rec = postFallbackChat(t, h, "/v1/chat/completions", "shared", "sk-unbound-333333", nil)
	if rec.Code != 200 {
		t.Fatalf("未绑定入口密钥应允许回退：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 2 {
		t.Fatalf("未绑定入口密钥应回退 CN：%v", hosts)
	}
	h.cfg.Pool.ClearCooldown("g1", "shared")

	cases := []struct {
		name    string
		path    string
		key     string
		headers map[string]string
	}{
		{"header", "/v1/chat/completions", "sk-admin-123456", map[string]string{"X-Realm": "global"}},
		{"query", "/v1/chat/completions?realm=global", "sk-admin-123456", nil},
	}
	for _, tc := range cases {
		f.resetTraffic()
		rec = postFallbackChat(t, h, tc.path, "shared", tc.key, tc.headers)
		if rec.Code != 429 {
			t.Fatalf("%s：显式入口不应回退，code=%d body=%s", tc.name, rec.Code, rec.Body)
		}
		if hosts := f.postHosts(); len(hosts) != 1 || hosts[0] != "gl.example" {
			t.Fatalf("%s：显式入口 post hosts=%v", tc.name, hosts)
		}
		h.cfg.Pool.ClearCooldown("g1", "shared")
	}

	// 专属模型（仅 global 有；CN 目录不含）不回退。
	f.resetTraffic()
	rec = postFallbackChat(t, h, "/v1/chat/completions", "gl-only", "sk-admin-123456", nil)
	if rec.Code != 429 {
		t.Fatalf("专属模型不应回退：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 1 || hosts[0] != "gl.example" {
		t.Fatalf("专属模型 post hosts=%v", hosts)
	}
	h.cfg.Pool.ClearCooldown("g1", "gl-only")

	// 参数错误 400 不回退。
	f.globalStatus, f.globalBody = 400, `{"code":11101,"msg":"invalid param"}`
	f.resetTraffic()
	rec = postFallbackChat(t, h, "/v1/chat/completions", "shared", "sk-admin-123456", nil)
	if rec.Code != 400 {
		t.Fatalf("参数错误应透传 400：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 1 || hosts[0] != "gl.example" {
		t.Fatalf("400 post hosts=%v", hosts)
	}

	// 上游鉴权/未知 4xx 错误（ErrClient 末端可能包成 503 no_healthy_account）也不回退。
	for _, upstreamErr := range []struct {
		status int
		body   string
	}{
		{401, `{"code":9999,"msg":"bad token"}`},
		{400, `{"msg":"unknown parameter failure"}`},
		{403, `<html>403 Forbidden</html>`},
	} {
		f.globalStatus, f.globalBody = upstreamErr.status, upstreamErr.body
		h.cfg.Pool.ClearCooldown("g1", "")
		f.resetTraffic()
		rec = postFallbackChat(t, h, "/v1/chat/completions", "shared", "sk-admin-123456", nil)
		if rec.Code == 200 || strings.Contains(rec.Body.String(), "你好") {
			t.Fatalf("上游错误 %d 不应回退成功：code=%d body=%s", upstreamErr.status, rec.Code, rec.Body)
		}
		if hosts := f.postHosts(); len(hosts) != 1 || hosts[0] != "gl.example" {
			t.Fatalf("上游错误 %d post hosts=%v", upstreamErr.status, hosts)
		}
		h.cfg.Pool.ClearCooldown("g1", "")
	}

	// CN 默认域 → global 永不反向回退。
	f.globalStatus = 0
	f.cnStatus, f.cnBody = 429, `{"code":6004,"msg":"rate limit"}`
	live.Store(livecfg.Snapshot{APIKey: "sk-admin-123456", DefaultRealm: entry.RealmCN, RealmFallbackEnabled: true})
	fallbackSnapshot(t, h, f)
	rec = postFallbackChat(t, h, "/v1/chat/completions", "shared", "sk-admin-123456", nil)
	if rec.Code != 429 {
		t.Fatalf("cn→global 应禁止回退：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 1 || hosts[0] != "cn.example" {
		t.Fatalf("反向回退 post hosts=%v", hosts)
	}
}

// TestRealmFallbackBoundAdminNoFallback 管理密钥绑定 global 时不触发跨域回退。
func TestRealmFallbackBoundAdminNoFallback(t *testing.T) {
	f := &fallbackFake{
		cnCatalog:     routeCatalog("shared"),
		globalCatalog: routeCatalog("shared"),
		globalStatus:  429,
		globalBody:    `{"code":6004,"msg":"model rate limit"}`,
	}
	live := livecfg.New(livecfg.Snapshot{
		APIKey:               "sk-admin-123456",
		AdminRealm:           entry.RealmGlobal,
		DefaultRealm:         entry.RealmGlobal,
		RealmFallbackEnabled: true,
	})
	h := newRealmFallbackHandler(t, f, live, true)
	fallbackSnapshot(t, h, f)
	rec := postFallbackChat(t, h, "/v1/chat/completions", "shared", "sk-admin-123456", nil)
	if rec.Code != 429 {
		t.Fatalf("绑定 global 的管理密钥不应回退：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 1 || hosts[0] != "gl.example" {
		t.Fatalf("绑定管理密钥 post hosts=%v", hosts)
	}
}

// TestRealmFallbackStreamCommittedNoRetry 已写出 SSE 首帧后即使后续失败也不回退。
func TestRealmFallbackStreamCommittedNoRetry(t *testing.T) {
	const firstFrame = "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"model\":\"shared\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hi\"}}]}\n\n"
	f := &fallbackFake{
		cnCatalog:     routeCatalog("shared"),
		globalCatalog: routeCatalog("shared"),
		globalStatus:  200,
		globalBody:    firstFrame, // 只有首帧无 finish/DONE，制造流异常
		globalCT:      "text/event-stream",
	}
	live := livecfg.New(livecfg.Snapshot{APIKey: "sk-admin-123456", DefaultRealm: entry.RealmGlobal, RealmFallbackEnabled: true})
	h := newRealmFallbackHandler(t, f, live, true)
	fallbackSnapshot(t, h, f)
	rec := postFallbackChat(t, h, "/v1/chat/completions", "shared", "sk-admin-123456", map[string]string{})
	if !strings.Contains(rec.Body.String(), `"content":"hi"`) && !strings.Contains(rec.Body.String(), "hi") {
		t.Fatalf("首帧应已透传：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 1 || hosts[0] != "gl.example" {
		t.Fatalf("SSE 首帧后不应回退：post hosts=%v", hosts)
	}
}

// TestRealmFallbackNoRetryOnRestricted403 风控 403/11140 不回退且仍保留风控处置。
func TestRealmFallbackNoRetryOnRestricted403(t *testing.T) {
	f := &fallbackFake{
		cnCatalog:     routeCatalog("shared"),
		globalCatalog: routeCatalog("shared"),
		globalStatus:  403,
		globalBody:    `{"code":11140,"msg":"request illegal"}`,
	}
	live := livecfg.New(livecfg.Snapshot{APIKey: "sk-admin-123456", DefaultRealm: entry.RealmGlobal, RealmFallbackEnabled: true})
	h := newRealmFallbackHandler(t, f, live, true)
	fallbackSnapshot(t, h, f)
	rec := postFallbackChat(t, h, "/v1/chat/completions", "shared", "sk-admin-123456", nil)
	if rec.Code == 200 || strings.Contains(rec.Body.String(), "你好") {
		t.Fatalf("11140 风控错误不应回退成功：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 1 || hosts[0] != "gl.example" {
		t.Fatalf("11140 post hosts=%v", hosts)
	}
}

// TestRealmFallbackProtocols /v1/messages、/v1/responses（非流式/流式）与 chat 流式在
// 首帧写出前都会回退一次；回退后返回 CN 成功响应。
func TestRealmFallbackProtocols(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		body    string
		headers map[string]string
	}{
		{"chat-stream", "/v1/chat/completions", `{"model":"shared","stream":true,"messages":[{"role":"user","content":"hi"}]}`, nil},
		{"messages-json", "/v1/messages", `{"model":"shared","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`, map[string]string{"x-api-key": "sk-admin-123456", "anthropic-version": "2023-06-01"}},
		{"messages-stream", "/v1/messages", `{"model":"shared","stream":true,"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`, map[string]string{"x-api-key": "sk-admin-123456", "anthropic-version": "2023-06-01"}},
		{"responses-json", "/v1/responses", `{"model":"shared","input":"hi"}`, nil},
		{"responses-stream", "/v1/responses", `{"model":"shared","stream":true,"input":"hi"}`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fallbackFake{
				cnCatalog:     routeCatalog("shared"),
				globalCatalog: routeCatalog("shared"),
				globalStatus:  429,
				globalBody:    `{"code":6004,"msg":"model rate limit"}`,
			}
			live := livecfg.New(livecfg.Snapshot{APIKey: "sk-admin-123456", DefaultRealm: entry.RealmGlobal, RealmFallbackEnabled: true})
			h := newRealmFallbackHandler(t, f, live, true)
			fallbackSnapshot(t, h, f)
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer sk-admin-123456")
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != 200 {
				t.Fatalf("%s 应回退成功：code=%d body=%s", tc.name, rec.Code, rec.Body)
			}
			if hosts := f.postHosts(); len(hosts) != 2 || hosts[0] != "gl.example" || hosts[1] != "cn.example" {
				t.Fatalf("%s 应 global→cn 回退：hosts=%v body=%s", tc.name, hosts, rec.Body)
			}
			if html := rec.Body.String(); !strings.Contains(html, "你好") && !strings.Contains(html, `"text":"`) {
				t.Fatalf("%s 响应缺少 CN 成功内容：%s", tc.name, html)
			}
		})
	}
}

// TestRealmFallbackImages 媒体出图端点同样在首帧前回退，并按 CN 实际域记账。
func TestRealmFallbackImages(t *testing.T) {
	f := &fallbackFake{
		cnCatalog:     routeCatalog("shared"),
		globalCatalog: routeCatalog("shared"),
		globalStatus:  429,
		globalBody:    `{"code":6004,"msg":"model rate limit"}`,
	}
	imageOK := `{"code":0,"data":[{"url":"https://img.example/cat.png"}],"usage":{"credit":0.1}}`
	// 继承 fallbackFake 的 transport，但 POST /v1/images/generations 的 CN 响应换成图片成功体。
	base := f.client()
	origTransport := base.HTTP.Transport
	base.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			raw, _ := io.ReadAll(r.Body)
			_ = raw
			f.mu.Lock()
			f.hosts = append(f.hosts, r.URL.Host)
			f.paths = append(f.paths, r.URL.Path)
			f.methods = append(f.methods, r.Method)
			f.mu.Unlock()
			if r.URL.Host == "gl.example" {
				return &http.Response{StatusCode: 429, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"code":6004,"msg":"model rate limit"}`))}, nil
			}
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(imageOK))}, nil
		}
		return origTransport.RoundTrip(r)
	})}
	live := livecfg.New(livecfg.Snapshot{APIKey: "sk-admin-123456", DefaultRealm: entry.RealmGlobal, RealmFallbackEnabled: true})
	h := NewHandler(Config{
		Pool: testPoolWith(
			&auth.Auth{UID: "c1", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"},
			&auth.Auth{UID: "g1", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"},
		),
		Upstream:      base,
		GlobalEnabled: true,
		Live:          live,
	})
	resetDynamicModelsCache()
	fallbackSnapshot(t, h, f)
	rec := entryEndpointPost(t, h, "/v1/images/generations", `{"model":"shared","prompt":"cat"}`, "sk-admin-123456", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "cat.png") {
		t.Fatalf("出图回退应成功：code=%d body=%s", rec.Code, rec.Body)
	}
	if hosts := f.postHosts(); len(hosts) != 2 || hosts[0] != "gl.example" || hosts[1] != "cn.example" {
		t.Fatalf("出图回退顺序不对：%v", hosts)
	}
}

// TestRealmFallbackModelPool14024 主分支新增 14024（模型池限额，可能随 403 返回）：
// 与 6004 同属模型级限流，应允许 global→cn 回退，且不被 403 风控规则误杀。
func TestRealmFallbackModelPool14024(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		reason, ok := realmFallbackRetryReason(status, []byte(`{"code":14024,"msg":"model pool limit exceeded"}`))
		if !ok || !strings.Contains(reason, "14024") {
			t.Fatalf("status=%d 14024 应可回退: reason=%q ok=%v", status, reason, ok)
		}
	}
}
