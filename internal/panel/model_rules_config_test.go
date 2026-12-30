package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func panelModelRulesRequest(pn *Panel, method, path, body string) *httptest.ResponseRecorder {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.Header.Set("Authorization", "Bearer k")
	rec := httptest.NewRecorder()
	pn.ServeHTTP(rec, req)
	return rec
}

func modelRulesTestConfig() map[string]any {
	return map[string]any{
		"gateway": map[string]any{"default_realm": "cn"},
		"models": map[string]any{
			"hidden":  []any{"shared-old", "cn:old-cn", "global:keep-global"},
			"allowed": []any{"cn:old-allowed", "global:keep-allowed"},
			"aliases": []any{"shared-alias=oldtarget", "cn:old-alias=oldtarget2", "global:keep-alias=keep-target"},
			"routes": []any{
				map[string]any{"realm": "cn", "match": "old-route", "target": "old-target"},
				map[string]any{"realm": "global", "match": "keep-route", "target": "keep-target"},
				map[string]any{"match": "shared-route", "target": "shared-target"},
			},
			"bare_realm": "global",
		},
		"thinking": map[string]any{
			"model_defaults": map[string]any{"shared-model": "high", "cn:old-model": "low", "global:keep-model": "xhigh"},
		},
		"session_sticky": map[string]any{
			"model_ttl": map[string]any{"shared-model": "15m", "cn:old-model": "1h", "global:keep-model": "2h"},
		},
	}
}

func TestModelRulesConfigGETRealmScopedBareNames(t *testing.T) {
	cfg := modelRulesTestConfig()
	pn := New(Config{Version: "test", APIKey: "k", LoadConfig: func() (any, error) { return cfg, nil }})
	rec := panelModelRulesRequest(pn, http.MethodGet, "/panel/api/model_rules_config?realm=cn", "")
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var out struct {
		Realm  string         `json:"realm"`
		Rules  map[string]any `json:"rules"`
		Warns  []string       `json:"warnings"`
		Deprec []string       `json:"deprecated_fields"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad json: %v body=%s", err, rec.Body)
	}
	if out.Realm != "cn" {
		t.Fatalf("realm=%q want cn", out.Realm)
	}
	assertJSONStringSlice(t, out.Rules["hidden"], []string{"shared-old", "old-cn"})
	assertJSONStringSlice(t, out.Rules["allowed"], []string{"old-allowed"})
	assertJSONStringSlice(t, out.Rules["aliases"], []string{"shared-alias=oldtarget", "old-alias=oldtarget2"})
	routes := out.Rules["routes"].([]any)
	if len(routes) != 2 {
		t.Fatalf("cn routes=%v want 2 (old-route + shared-route)", routes)
	}
	routeIDs := map[string]string{}
	for _, r := range routes {
		m := r.(map[string]any)
		routeIDs[m["match"].(string)] = m["target"].(string)
	}
	if routeIDs["old-route"] != "old-target" || routeIDs["shared-route"] != "shared-target" {
		t.Fatalf("cn routes=%v", routeIDs)
	}
	eff := out.Rules["thinking_model_defaults"].(map[string]any)
	if eff["shared-model"] != "high" || eff["old-model"] != "low" || eff["keep-model"] != nil {
		t.Fatalf("cn effort=%v", eff)
	}
	ttl := out.Rules["session_model_ttl"].(map[string]any)
	if ttl["shared-model"] != "15m" || ttl["old-model"] != "1h" || ttl["keep-model"] != nil {
		t.Fatalf("cn ttl=%v", ttl)
	}
	if len(out.Warns) == 0 || !strings.Contains(strings.Join(out.Warns, "\n"), "bare_realm") {
		t.Fatalf("应提示 bare_realm 废弃: %v", out.Warns)
	}
	foundDep := false
	for _, f := range out.Deprec {
		if f == "models.bare_realm" {
			foundDep = true
		}
	}
	if !foundDep {
		t.Fatalf("deprecated_fields 缺 models.bare_realm: %v", out.Deprec)
	}

	// global 视图：只含 global 精确条目 + 共享裸名；不出现 cn 条目。
	rec = panelModelRulesRequest(pn, http.MethodGet, "/panel/api/model_rules_config?realm=global", "")
	out.Rules = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	assertJSONStringSlice(t, out.Rules["hidden"], []string{"shared-old", "keep-global"})
	assertJSONStringSlice(t, out.Rules["allowed"], []string{"keep-allowed"})
	assertJSONStringSlice(t, out.Rules["aliases"], []string{"shared-alias=oldtarget", "keep-alias=keep-target"})
}

func assertJSONStringSlice(t *testing.T, v any, want []string) {
	t.Helper()
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("不是数组: %#v", v)
	}
	got := make([]string, 0, len(arr))
	for _, it := range arr {
		got = append(got, it.(string))
	}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestModelRulesConfigSaveCurrentRealmPreservesOther(t *testing.T) {
	cfg := modelRulesTestConfig()
	var saved map[string]any
	pn := New(Config{
		Version: "test", APIKey: "k",
		LoadConfig: func() (any, error) { return cfg, nil },
		SaveConfig: func(raw []byte) ([]string, error) {
			if err := json.Unmarshal(raw, &saved); err != nil {
				t.Fatalf("saved body not JSON: %v %s", err, raw)
			}
			return nil, nil
		},
	})
	body := `{
		"realm":"cn",
		"rules":{
			"hidden":["new-hide"],
			"allowed":["new-allow"],
			"aliases":["new-alias=new-target"],
			"routes":[{"match":"new-route","target":"new-target","override_catalog":true}],
			"thinking_model_defaults":{"new-model":"max"},
			"session_model_ttl":{"new-model":"30m"}
		}
	}`
	rec := panelModelRulesRequest(pn, http.MethodPost, "/panel/api/model_rules_config", body)
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	models := saved["models"].(map[string]any)
	assertJSONStringSlice(t, models["hidden"], []string{"global:shared-old", "global:keep-global", "cn:new-hide"})
	assertJSONStringSlice(t, models["allowed"], []string{"global:keep-allowed", "cn:new-allow"})
	aliases := models["aliases"].([]any)
	gotAliases := make([]string, 0, len(aliases))
	for _, it := range aliases {
		gotAliases = append(gotAliases, it.(string))
	}
	wantAliases := []string{"global:shared-alias=oldtarget", "global:keep-alias=keep-target", "cn:new-alias=new-target"}
	if strings.Join(gotAliases, "|") != strings.Join(wantAliases, "|") {
		t.Fatalf("aliases=%v want %v", gotAliases, wantAliases)
	}
	routes := models["routes"].([]any)
	gotRoutes := map[string]string{}
	for _, it := range routes {
		m := it.(map[string]any)
		key := m["realm"].(string) + "|" + m["match"].(string)
		gotRoutes[key] = m["target"].(string)
	}
	if gotRoutes["global|keep-route"] != "keep-target" ||
		gotRoutes["global|shared-route"] != "shared-target" ||
		gotRoutes["cn|new-route"] != "new-target" {
		t.Fatalf("routes=%v", gotRoutes)
	}
	if _, ok := gotRoutes["cn|old-route"]; ok {
		t.Fatalf("旧 cn 路由应被替换: %v", gotRoutes)
	}
	eff := saved["thinking"].(map[string]any)["model_defaults"].(map[string]any)
	if eff["global:shared-model"] != "high" || eff["global:keep-model"] != "xhigh" ||
		eff["cn:new-model"] != "max" || eff["cn:old-model"] != nil || eff["shared-model"] != nil {
		t.Fatalf("effort map=%v", eff)
	}
	ttl := saved["session_sticky"].(map[string]any)["model_ttl"].(map[string]any)
	if ttl["global:shared-model"] != "15m" || ttl["global:keep-model"] != "2h" ||
		ttl["cn:new-model"] != "30m" || ttl["cn:old-model"] != nil || ttl["shared-model"] != nil {
		t.Fatalf("ttl map=%v", ttl)
	}
	// 响应里的规则视图也已按新值计算。
	var out struct {
		Rules map[string]any `json:"rules"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	assertJSONStringSlice(t, out.Rules["hidden"], []string{"new-hide"})
}

func TestModelRulesConfigRejectsCrossDomainSave(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"alias-target-other", `{"realm":"cn","rules":{"aliases":["x=global:y"]}}`, "跨域"},
		{"alias-source-other", `{"realm":"cn","rules":{"aliases":["global:x=y"]}}`, "global"},
		{"route-target-other", `{"realm":"cn","rules":{"routes":[{"match":"m","target":"global:t"}]}}`, "跨域"},
		{"route-realm-other", `{"realm":"cn","rules":{"routes":[{"realm":"global","match":"m","target":"t"}]}}`, "global"},
		{"thinking-key-other", `{"realm":"cn","rules":{"thinking_model_defaults":{"global:m":"high"}}}`, "global"},
		{"ttl-key-other", `{"realm":"cn","rules":{"session_model_ttl":{"global:m":"30m"}}}`, "global"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			saved := false
			pn := New(Config{
				Version: "test", APIKey: "k",
				LoadConfig: func() (any, error) { return modelRulesTestConfig(), nil },
				SaveConfig: func([]byte) ([]string, error) { saved = true; return nil, nil },
			})
			rec := panelModelRulesRequest(pn, http.MethodPost, "/panel/api/model_rules_config", tc.body)
			if rec.Code != 400 || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("status=%d body=%s want contains %q", rec.Code, rec.Body, tc.want)
			}
			if saved {
				t.Fatal("非法跨域规则不应触发保存")
			}
		})
	}
}

func TestModelRulesConfigLegacyWarnings(t *testing.T) {
	cfg := map[string]any{
		"models": map[string]any{
			"aliases": []any{"cn:opus=global:gpt-5.4"},
			"routes": []any{
				map[string]any{"match": "legacy", "target": "global:gpt-5.4"},
			},
			"bare_realm": "auto",
		},
	}
	pn := New(Config{Version: "test", APIKey: "k", LoadConfig: func() (any, error) { return cfg, nil }})
	rec := panelModelRulesRequest(pn, http.MethodGet, "/panel/api/model_rules_config?realm=cn", "")
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var out struct {
		Warnings []string `json:"warnings"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	joined := strings.Join(out.Warnings, "\n")
	for _, needle := range []string{"models.aliases", "cn:opus", "global:gpt-5.4", "models.routes", "legacy", "bare_realm"} {
		if !strings.Contains(joined, needle) {
			t.Fatalf("warnings 缺 %q: %v", needle, out.Warnings)
		}
	}
}

func TestModelRulesConfigGetConfigExposesWarningsAndDeprecated(t *testing.T) {
	pn := New(Config{Version: "test", APIKey: "k", LoadConfig: func() (any, error) { return modelRulesTestConfig(), nil }})
	rec := panelModelRulesRequest(pn, http.MethodGet, "/panel/api/config", "")
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var out struct {
		Warnings   []string `json:"model_rule_warnings"`
		Deprecated []string `json:"deprecated_fields"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Warnings) == 0 || !strings.Contains(strings.Join(out.Warnings, "\n"), "bare_realm") {
		t.Fatalf("配置接口应透出废弃提示: %v", out.Warnings)
	}
	if len(out.Deprecated) == 0 || out.Deprecated[0] != "models.bare_realm" {
		t.Fatalf("deprecated_fields=%v", out.Deprecated)
	}
}
