package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

// TestEntryAliasScopedToEntryRealm 别名规则按入口域作用：同域别名把裸目标写回
// 出站 body 且不改域；跨域目标（老配置）在当前域被忽略，保留客户端原名。
func TestEntryAliasScopedToEntryRealm(t *testing.T) {
	resetDynamicModelsCache()
	f := &routeFake{
		cnCatalog:     routeCatalog("gl-alias", "cn-alias", "shared-alias", "shared-target", "gl-target"),
		globalCatalog: routeCatalog("gl-alias", "cn-alias", "shared-alias", "shared-target", "gl-target"),
		globalEnabled: true,
	}
	h := routeTestHandler(t, f, nil, []string{
		"global:gl-alias=gl-target",
		"cn:cn-alias=global:leak",
		"shared-alias=shared-target",
	}, true)

	// 默认 cn 入口：global 作用域别名不生效，原样发 cn。
	postModel(t, h, "gl-alias")
	host, sent := f.last()
	if host != "cn.example" || sentModel(t, sent) != "gl-alias" {
		t.Fatalf("cn 入口不应命中 global 别名: host=%s model=%s", host, sentModel(t, sent))
	}

	// X-Realm intl 入口（global）：同域别名生效，目标裸名出站，仍走 global。
	f.reset()
	resp := postEntryChat(h, "/v1/chat/completions", "gl-alias", "", "intl")
	if resp.Code != 200 {
		t.Fatalf("X-Realm intl alias status=%d body=%s", resp.Code, resp.Body)
	}
	host, sent = f.last()
	if host != "gl.example" || sentModel(t, sent) != "gl-target" {
		t.Fatalf("X-Realm intl 同域别名应改名为 gl-target 且留 global: host=%s model=%s", host, sentModel(t, sent))
	}

	// 老跨域别名（cn:cn-alias=global:leak）在 cn 入口被忽略：不改名、不改域。
	f.reset()
	resp = postEntryChat(h, "/v1/chat/completions", "cn-alias", "", "")
	if resp.Code != 200 {
		t.Fatalf("cn cross alias status=%d body=%s", resp.Code, resp.Body)
	}
	host, sent = f.last()
	if host != "cn.example" || sentModel(t, sent) != "cn-alias" {
		t.Fatalf("跨域别名应被忽略: host=%s model=%s", host, sentModel(t, sent))
	}

	// 共享裸名别名目标为裸名：在两域都生效，并分别留在当前域。
	f.reset()
	resp = postEntryChat(h, "/v1/chat/completions", "shared-alias", "", "intl")
	if resp.Code != 200 {
		t.Fatalf("global shared alias status=%d body=%s", resp.Code, resp.Body)
	}
	host, sent = f.last()
	if host != "gl.example" || sentModel(t, sent) != "shared-target" {
		t.Fatalf("global 共享别名: host=%s model=%s", host, sentModel(t, sent))
	}
}

// TestEntryAnthropicAliasSkipsCrossDomain 目录别名视图也按当前域过滤并跳过跨域目标。
func TestEntryAnthropicAliasSkipsCrossDomain(t *testing.T) {
	aliases := livecfg.NormalizeModelAliases([]string{
		"cn:ok=cn-target",
		"cn:bad=global:leak",
		"global:g=global:gt",
		"shared=shared-target",
	})
	gotCN := anthropicModelList(nil, aliases, "cn")
	ids := map[string]bool{}
	for _, m := range gotCN["data"].([]map[string]any) {
		ids[m["id"].(string)] = true
	}
	if !ids["ok"] || !ids["shared"] || ids["bad"] || ids["g"] {
		t.Fatalf("cn 别名目录应跳过跨域/他域目标: %v", ids)
	}
	gotGL := anthropicModelList(nil, aliases, "global")
	ids = map[string]bool{}
	for _, m := range gotGL["data"].([]map[string]any) {
		ids[m["id"].(string)] = true
	}
	if !ids["g"] || !ids["shared"] || ids["ok"] || ids["bad"] {
		t.Fatalf("global 别名目录应只含 global/共享且跳过跨域目标: %v", ids)
	}
}

// TestEntryModelFallbackTargetScopedToRealm 降级目标必须留在当前入口域：
// 跨域旧目标被忽略；同域前缀目标去掉前缀后正常降级。
func TestEntryModelFallbackTargetScopedToRealm(t *testing.T) {
	up := &modelAwareUpstream{}
	up.reply = append(up.reply, struct {
		status int
		body   string
	}{429, rateLimit6004Body})
	up.reply = append(up.reply, struct {
		status int
		body   string
	}{200, okChatSSE})
	h := newFallbackHandler(map[string]string{"m": "global:other"}, up.client())
	doFallbackChat(h, "m")
	for _, model := range up.seen() {
		if strings.Contains(model, "other") {
			t.Fatalf("跨域降级目标不得触达上游: %v", up.seen())
		}
	}

	up2 := &modelAwareUpstream{}
	up2.reply = append(up2.reply, struct {
		status int
		body   string
	}{429, rateLimit6004Body})
	up2.reply = append(up2.reply, struct {
		status int
		body   string
	}{200, okChatSSE})
	h2 := newFallbackHandler(map[string]string{"m": "cn:other"}, up2.client())
	rec := doFallbackChat(h2, "m")
	if rec.Code != 200 {
		t.Fatalf("同域降级应成功 status=%d body=%s", rec.Code, rec.Body)
	}
	if got := up2.seen(); len(got) != 2 || got[0] != "m" || got[1] != "other" {
		t.Fatalf("同域降级应依次发 m/other，实际 %v", got)
	}
}

// TestEntryBareRealmConfigIgnoredForRouting models.bare_realm 已废弃：快照里残留
// 原值也不得改变入口域路由（默认域仍为 cn）。
func TestEntryBareRealmConfigIgnoredForRouting(t *testing.T) {
	resetDynamicModelsCache()
	f := &routeFake{cnCatalog: routeCatalog("shared"), globalCatalog: routeCatalog("shared"), globalEnabled: true}
	h := NewHandler(Config{
		Pool: testPoolWith(
			&auth.Auth{UID: "c1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"},
			&auth.Auth{UID: "g1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"},
		),
		Upstream:      f.client(),
		GlobalEnabled: true,
		Live: livecfg.New(livecfg.Snapshot{
			BareRealm: "global",
		}),
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"shared","messages":[{"role":"user","content":"hi"}]}`)))
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	host, _ := f.last()
	if host != "cn.example" {
		t.Fatalf("bare_realm 废弃后默认仍应走 cn，实际 host=%s", host)
	}
}

// TestEntryThinkingDefaultScopedToRealm 思考档位默认值按域隔离（cn: 覆盖不串到 global）。
func TestEntryThinkingDefaultScopedToRealm(t *testing.T) {
	up := &upstream.Client{}
	up.SetEffortPolicy(&upstream.EffortPolicy{
		Enabled:       true,
		DefaultEffort: "max",
		ModelDefaults: map[string]string{"cn:glm-5.2": "low"},
	})
	h := &Handler{cfg: Config{Upstream: up}}
	e := map[string]any{"reasoning_default_effort": "high"}
	h.declareReasoning(e, "global", "glm-5.2", []string{"low", "high"})
	if e["reasoning_default_effort"] != "high" {
		t.Fatalf("cn 思考默认值不应串到 global: %v", e)
	}
	e = map[string]any{"reasoning_default_effort": "high"}
	h.declareReasoning(e, "cn", "glm-5.2", []string{"low", "high"})
	if e["reasoning_default_effort"] != "low" {
		t.Fatalf("cn 思考默认值应生效: %v", e)
	}
}
