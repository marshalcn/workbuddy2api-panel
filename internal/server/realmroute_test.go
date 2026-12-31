package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

// routeCatalog 上游目录探测的返回体（v3/config 与企业端点解析的都是这个形状，
// 与 hidden_models_test 的 fake 同口径）。
func routeCatalog(ids ...string) string {
	items := make([]string, 0, len(ids))
	for _, id := range ids {
		items = append(items, fmt.Sprintf(`{"id":%q,"maxInputTokens":200000,"maxOutputTokens":32000}`, id))
	}
	return `{"code":0,"data":{"models":[` + strings.Join(items, ",") + `]}}`
}

// routeFake 两域 fake 上游：GET（目录探测）回 cnCatalog，POST（chat）回 SSE，
// 同时记下每次出站的主机与 body——用来断言「规则把请求打到了哪个域」。
type routeFake struct {
	cnCatalog     string
	globalCatalog string
	globalEnabled bool
	mu            sync.Mutex
	hosts         []string
	bodies        []string
}

func (f *routeFake) client() *upstream.Client {
	return &upstream.Client{
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var raw []byte
			if r.Body != nil {
				raw, _ = io.ReadAll(r.Body)
			}
			f.mu.Lock()
			f.hosts = append(f.hosts, r.URL.Host)
			f.bodies = append(f.bodies, string(raw))
			f.mu.Unlock()
			if r.Method == http.MethodGet {
				body := f.cnCatalog
				if r.URL.Host == "gl.example" && f.globalCatalog != "" {
					body = f.globalCatalog
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseOK)),
			}, nil
		})},
		ChatBaseCN:     "https://cn.example",
		BillingBaseCN:  "https://cn.example",
		ChatBaseGlobal: "https://gl.example",
		GlobalEnabled:  f.globalEnabled,
	}
}

func (f *routeFake) last() (host, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.hosts) == 0 {
		return "", ""
	}
	return f.hosts[len(f.hosts)-1], f.bodies[len(f.bodies)-1]
}

func (f *routeFake) reset() {
	f.mu.Lock()
	f.hosts, f.bodies = nil, nil
	f.mu.Unlock()
}

// routeTestHandler 构造带 models.routes 快照的 handler：池里 cn 号走 codebuddy.cn、
// global 号走 workbuddy.ai（realm 由 domain 推），出站域名因此可区分。
func routeTestHandler(t *testing.T, f *routeFake, routes []livecfg.ModelRoute, aliases []string, globalEnabled bool) *Handler {
	t.Helper()
	return NewHandler(Config{
		Pool: testPoolWith(
			&auth.Auth{UID: "c1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"},
			&auth.Auth{UID: "g1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"},
		),
		Upstream:      f.client(),
		GlobalEnabled: globalEnabled,
		Live: livecfg.New(livecfg.Snapshot{
			ModelRoutes:  routes,
			ModelAliases: livecfg.NormalizeModelAliases(aliases),
		}),
	})
}

// postModel 发一条 chat 请求，返回响应记录器与出站 body 里的 model。
func postModel(t *testing.T, h *Handler, model string) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]}`, model)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("model=%q status=%d body=%s", model, rec.Code, rec.Body)
	}
	return rec
}

func sentModel(t *testing.T, body string) string {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("出站 body 解析失败: %v (%s)", err, body)
	}
	m, _ := out["model"].(string)
	return m
}

// TestModelRouteScopedToEntryRealm 路由按当前入口域作用：同域精确路由生效，
// 老配置里指向另一域的跨域路由被忽略，不得把请求改到其他域。
func TestModelRouteScopedToEntryRealm(t *testing.T) {
	resetDynamicModelsCache()
	f := &routeFake{cnCatalog: routeCatalog("m-both", "gpt-5.5"), globalEnabled: true}
	h := routeTestHandler(t, f, []livecfg.ModelRoute{
		{Realm: "global", Match: "m-both", Target: "m-both", OverrideCatalog: true},
		{Match: "legacy-cross", Target: "global:m-both", OverrideCatalog: true},
	}, nil, true)

	// /intl 入口的 global 作用域路由：留在 global 且出站裸名。
	postModel(t, h, "m-both")
	host, sent := f.last()
	if host != "cn.example" {
		t.Fatalf("默认 cn 入口不应命中 global 作用域路由，实际 host=%s", host)
	}
	if got := sentModel(t, sent); got != "m-both" {
		t.Fatalf("出站 model=%q want m-both", got)
	}

	// 显式 X-Realm intl + global 作用域路由应命中（出站域仍是 global，不改域）。
	resp := postEntryChat(h, "/v1/chat/completions", "m-both", "sk-admin-123456", "intl")
	if resp.Code != 200 {
		t.Fatalf("X-Realm intl 路由请求 status=%d body=%s", resp.Code, resp.Body)
	}
	host, sent = f.last()
	if host != "gl.example" {
		t.Fatalf("X-Realm intl 入口应走 global，实际 host=%s", host)
	}
	if got := sentModel(t, sent); got != "m-both" {
		t.Fatalf("出站 model=%q want m-both", got)
	}

	// 老跨域路由在 cn 入口被忽略：不按 target 改道到 global，仍走 cn。
	f.reset()
	postModel(t, h, "legacy-cross")
	host, sent = f.last()
	if host != "cn.example" {
		t.Fatalf("跨域旧路由不得改道到 global，实际 host=%s", host)
	}
	if got := sentModel(t, sent); got != "legacy-cross" {
		t.Fatalf("跨域旧路由被忽略后应保留原模型名，got %q", got)
	}
}

// TestModelRouteWildcardRenameIsCaseInsensitive 通配 match 改名：大小写不敏感，
// 目标不带域前缀 = 只换名、域按现状（cn）。
func TestModelRouteWildcardRenameIsCaseInsensitive(t *testing.T) {
	resetDynamicModelsCache()
	f := &routeFake{cnCatalog: routeCatalog("gpt-5.5")}
	h := routeTestHandler(t, f, []livecfg.ModelRoute{
		{Match: "claude-*", Target: "gpt-5.5", OverrideCatalog: true},
	}, nil, false)

	postModel(t, h, "Claude-Sonnet-4-5")
	host, sent := f.last()
	if host != "cn.example" {
		t.Fatalf("目标不带前缀应留在 cn 域，实际 host=%s", host)
	}
	if got := sentModel(t, sent); got != "gpt-5.5" {
		t.Fatalf("出站 model=%q want gpt-5.5（大小写不敏感命中 claude-*）", got)
	}
}

// TestModelRouteFirstMatchWins 数组顺序即优先级：首条命中后不再看后面的规则。
func TestModelRouteFirstMatchWins(t *testing.T) {
	resetDynamicModelsCache()
	f := &routeFake{cnCatalog: routeCatalog("gpt-5.5", "glm-5.2"), globalEnabled: true}
	h := routeTestHandler(t, f, []livecfg.ModelRoute{
		{Match: "m-*", Target: "gpt-5.5", OverrideCatalog: true},
		{Match: "m-both", Target: "global:glm-5.2", OverrideCatalog: true},
	}, nil, true)

	postModel(t, h, "m-both")
	host, sent := f.last()
	if host != "cn.example" {
		t.Fatalf("首条 m-* 已命中，不该再走第二条规则，实际 host=%s", host)
	}
	if got := sentModel(t, sent); got != "gpt-5.5" {
		t.Fatalf("出站 model=%q want gpt-5.5", got)
	}
}

// TestModelRouteDoesNotHijackCatalogModels override_catalog 缺省（false）时，目录里
// 已有的模型不被兜底规则劫持；目录里没有的名字才按规则改写。
func TestModelRouteDoesNotHijackCatalogModels(t *testing.T) {
	resetDynamicModelsCache()
	f := &routeFake{cnCatalog: routeCatalog("glm-5.2", "gpt-5.5")}
	h := routeTestHandler(t, f, []livecfg.ModelRoute{
		{Match: "*", Target: "gpt-5.5"},
	}, nil, false)

	postModel(t, h, "glm-5.2")
	_, sent := f.last()
	if got := sentModel(t, sent); got != "glm-5.2" {
		t.Fatalf("目录里已有的 glm-5.2 不该被兜底规则劫持，出站 model=%q", got)
	}

	f.reset()
	postModel(t, h, "claude-sonnet-4-5")
	_, sent = f.last()
	if got := sentModel(t, sent); got != "gpt-5.5" {
		t.Fatalf("目录里没有的名字应被兜底规则改写，出站 model=%q want gpt-5.5", got)
	}
}

// TestModelRouteKeepsModelWhenCatalogUnknown 目录未知（没有号 / 探测失败）时，
// override_catalog=false 的规则一律不生效：判断不了名字在不在目录里就不改。
func TestModelRouteKeepsModelWhenCatalogUnknown(t *testing.T) {
	resetDynamicModelsCache()
	f := &routeFake{cnCatalog: routeCatalog()}
	h := NewHandler(Config{
		Pool:     testPoolWith(),
		Upstream: f.client(),
		Live: livecfg.New(livecfg.Snapshot{
			ModelRoutes: []livecfg.ModelRoute{{Match: "*", Target: "gpt-5.5"}},
		}),
	})
	if target, ok := h.routeModelTarget("cn", "anything"); ok {
		t.Fatalf("目录未知时不应路由，got %q", target)
	}
}

// TestModelRouteSkipsAliases 路由命中后 aliases 整段跳过：只按 routes 改写一次。
func TestModelRouteSkipsAliases(t *testing.T) {
	resetDynamicModelsCache()
	f := &routeFake{cnCatalog: routeCatalog("glm-5.2", "gpt-5.5")}
	h := routeTestHandler(t, f, []livecfg.ModelRoute{
		{Match: "my-gpt", Target: "gpt-5.5", OverrideCatalog: true},
	}, []string{"my-gpt=glm-5.2"}, false)

	postModel(t, h, "my-gpt")
	_, sent := f.last()
	if got := sentModel(t, sent); got != "gpt-5.5" {
		t.Fatalf("routes 应优先于 aliases，出站 model=%q want gpt-5.5", got)
	}
}

// TestModelRoutedEntriesListed 精确 match 的路由名透出到 /v1/models（id=match、
// routed_to=target）；通配规则不列。
func TestModelRoutedEntriesListed(t *testing.T) {
	resetDynamicModelsCache()
	f := &routeFake{cnCatalog: routeCatalog("gpt-5.5", "glm-5.2")}
	h := routeTestHandler(t, f, []livecfg.ModelRoute{
		{Match: "my-gpt-5.5", Target: "gpt-5.5", OverrideCatalog: true},
		{Match: "claude-*", Target: "gpt-5.5", OverrideCatalog: true},
	}, nil, false)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var out struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("列表解析失败: %v (%s)", err, rec.Body)
	}
	found, wildcard := false, false
	for _, e := range out.Data {
		id, _ := e["id"].(string)
		if id == "my-gpt-5.5" {
			found = true
			if to, _ := e["routed_to"].(string); to != "gpt-5.5" {
				t.Fatalf("routed_to=%v want gpt-5.5", e["routed_to"])
			}
		}
		if strings.Contains(id, "*") {
			wildcard = true
		}
	}
	if !found {
		t.Fatalf("精确路由名 my-gpt-5.5 应出现在 /v1/models 里")
	}
	if wildcard {
		t.Fatalf("通配规则不该出现在 /v1/models 里：%s", rec.Body)
	}
}
