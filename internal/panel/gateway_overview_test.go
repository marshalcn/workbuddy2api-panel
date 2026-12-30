package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
)

func gatewayTestPool(t *testing.T) *pool.Pool {
	t.Helper()
	p := pool.New("")
	p.Add(&auth.Auth{UID: "c1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"})
	p.Add(&auth.Auth{UID: "c2", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"})
	p.Add(&auth.Auth{UID: "c3", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"})
	p.Add(&auth.Auth{UID: "g1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"})
	p.SetCredits("c1", 100, 1000)
	p.SetCredits("c2", 50, 500)
	p.SetCredits("c3", 70, 700)
	p.SetCredits("g1", 200, 2000)
	p.Disable("c2", "test disabled")
	p.Pause("c3")
	return p
}

func panelJSONReq(t *testing.T, p *Panel, admin, method, path, body string) (int, map[string]any) {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	if admin != "" {
		req.Header.Set("Authorization", "Bearer "+admin)
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s 响应不是 JSON: %v (%s)", method, path, err, rec.Body)
		}
	}
	return rec.Code, out
}

// TestGatewayOverviewAndDefaultRealmSwitch 分域概览统计口径、权限隔离、非法值/写盘
// 失败不改运行状态；合法切换经回调持久化并立即热生效（下一次默认域解析用新值）。
func TestGatewayOverviewAndDefaultRealmSwitch(t *testing.T) {
	const admin = "sk-admin-gateway-123"
	live := livecfg.New(livecfg.Snapshot{
		APIKey:       admin,
		DefaultRealm: entry.RealmCN,
		APIKeys: []entry.APIKey{
			{ID: "k-cn", Name: "cn", Key: "sk-cn-entry-111", Realm: entry.RealmCN, Enabled: true},
			{ID: "k-gl", Name: "gl", Key: "sk-gl-entry-222", Realm: entry.RealmGlobal, Enabled: true},
			{ID: "k-intl", Name: "intl", Key: "sk-intl-entry-333", Realm: entry.RealmIntl, Enabled: true},
			{ID: "k-any", Name: "any", Key: "sk-any-entry-444", Enabled: true},
			{ID: "k-off", Name: "off", Key: "sk-off-entry-555", Realm: entry.RealmCN, Enabled: false},
		},
	})
	var calls []string
	p := New(Config{
		Version: "test", APIKey: admin, Live: live, Pool: gatewayTestPool(t),
		SetGatewayDefaultRealm: func(realm string) error {
			calls = append(calls, realm)
			return nil
		},
	})

	// 入口密钥与未授权请求不能访问网关概览/切换 API。
	if code, _ := panelJSONReq(t, p, "sk-cn-entry-111", http.MethodGet, "/panel/api/gateway/overview", ""); code != http.StatusUnauthorized {
		t.Fatalf("入口密钥访问 overview 应 401，got %d", code)
	}
	if code, _ := panelJSONReq(t, p, "", http.MethodPost, "/panel/api/gateway/default_realm", `{"realm":"global"}`); code != http.StatusUnauthorized {
		t.Fatalf("未授权切换应 401，got %d", code)
	}
	if len(calls) != 0 {
		t.Fatalf("未授权请求不应调用保存回调：%v", calls)
	}

	code, out := panelJSONReq(t, p, admin, http.MethodGet, "/panel/api/gateway/overview", "")
	if code != http.StatusOK {
		t.Fatalf("overview status=%d out=%+v", code, out)
	}
	if out["default_realm"] != "cn" {
		t.Fatalf("default_realm=%v want cn", out["default_realm"])
	}
	realms := out["realms"].(map[string]any)
	cn := realms["cn"].(map[string]any)
	global := realms["global"].(map[string]any)
	// cn: c1 可用 100；c2 禁用（总积分含冻结 50，可用不算）；c3 暂停（总积分 70，可用不算）。
	if cn["available_credits"].(float64) != 100 || cn["total_credits"].(float64) != 220 ||
		cn["enabled_accounts"].(float64) != 2 || cn["total_accounts"].(float64) != 3 {
		t.Fatalf("cn overview = %+v，want avail=100 total=220 enabled=2 total=3", cn)
	}
	if global["available_credits"].(float64) != 200 || global["total_credits"].(float64) != 200 ||
		global["enabled_accounts"].(float64) != 1 || global["total_accounts"].(float64) != 1 {
		t.Fatalf("global overview = %+v", global)
	}
	if cn["bound_keys"].(float64) != 1 || global["bound_keys"].(float64) != 2 {
		t.Fatalf("bound_keys cn=%v global=%v，want 1/2（禁用/未绑定不计入绑定）", cn["bound_keys"], global["bound_keys"])
	}
	if cn["default"] != true || global["default"] != false {
		t.Fatalf("默认域标记不对：cn=%v global=%v", cn["default"], global["default"])
	}
	// 生效密钥 = 管理密钥 + 未绑定启用 k-any + 绑定默认域 cn 的 k-cn = 3。
	if out["effective_keys"].(float64) != 3 {
		t.Fatalf("effective_keys=%v want 3", out["effective_keys"])
	}
	if out["cn"].(map[string]any)["available_credits"].(float64) != 100 {
		t.Fatalf("顶层 cn 别名应与 realms.cn 一致: %+v", out["cn"])
	}

	// 非法值不调用保存、不改默认域。
	for _, body := range []string{`{"realm":"moon"}`, `{"realm":""}`, `{"realm":"cn","default_realm":"global"}`} {
		code, out := panelJSONReq(t, p, admin, http.MethodPost, "/panel/api/gateway/default_realm", body)
		if code != http.StatusBadRequest {
			t.Fatalf("非法切换 %s 应 400，got %d out=%+v", body, code, out)
		}
	}
	if len(calls) != 0 || live.Load().DefaultRealm != "cn" {
		t.Fatalf("非法切换不应改变状态：calls=%v live=%q", calls, live.Load().DefaultRealm)
	}

	// 合法切换：intl 归一为 global；回调持久化 + live 热更新；原有密钥等字段保留。
	code, out = panelJSONReq(t, p, admin, http.MethodPost, "/panel/api/gateway/default_realm", `{"realm":"intl"}`)
	if code != http.StatusOK {
		t.Fatalf("切换 global status=%d out=%+v", code, out)
	}
	if len(calls) != 1 || calls[0] != "global" {
		t.Fatalf("保存回调 calls=%v want [global]", calls)
	}
	if out["default_realm"] != "global" || out["realms"].(map[string]any)["global"].(map[string]any)["default"] != true ||
		out["realms"].(map[string]any)["cn"].(map[string]any)["default"] != false {
		t.Fatalf("切换后响应默认域标记不对：%+v", out)
	}
	// 默认域变 global：生效密钥 = 管理密钥 + k-any + k-gl + k-intl = 4。
	if out["effective_keys"].(float64) != 4 {
		t.Fatalf("切换后 effective_keys=%v want 4", out["effective_keys"])
	}
	snap := live.Load()
	if snap.DefaultRealm != "global" || len(snap.APIKeys) != 5 || snap.APIKey != admin {
		t.Fatalf("热更新后快照异常：%+v", snap)
	}
	if k, ok := snap.LookupEntryKey("sk-cn-entry-111"); !ok || k.ID != "k-cn" {
		t.Fatalf("切换默认域不应丢失入口密钥注册表：%+v ok=%v", k, ok)
	}
	// 下一个未绑定请求（无路径/密钥/显式声明）按新默认域解析。
	res, err := entry.ResolveEntry(entry.EntryInput{DefaultRealm: snap.DefaultRealm})
	if err != nil || res.Realm != entry.RealmGlobal {
		t.Fatalf("下一请求默认域解析 = %v err=%v，want global", res, err)
	}
}

// TestGatewayDefaultRealmSaveFailureKeepsState 写盘失败时返回错误且不改 live 默认域，
// 之后仍按旧默认域解析。
func TestGatewayDefaultRealmSaveFailureKeepsState(t *testing.T) {
	const admin = "sk-admin-fail-123"
	live := livecfg.New(livecfg.Snapshot{APIKey: admin, DefaultRealm: "cn"})
	p := New(Config{
		Version: "test", APIKey: admin, Live: live, Pool: pool.New(""),
		SetGatewayDefaultRealm: func(realm string) error {
			return errTestSaveFailed
		},
	})
	code, out := panelJSONReq(t, p, admin, http.MethodPost, "/panel/api/gateway/default_realm", `{"realm":"global"}`)
	if code < 400 {
		t.Fatalf("写盘失败应返回错误状态，got %d out=%+v", code, out)
	}
	if live.Load().DefaultRealm != "cn" {
		t.Fatalf("写盘失败不得先改运行期默认域，got %q", live.Load().DefaultRealm)
	}
	code, out = panelJSONReq(t, p, admin, http.MethodGet, "/panel/api/gateway/overview", "")
	if code != 200 || out["default_realm"] != "cn" {
		t.Fatalf("失败后概览应保持 cn：%d %+v", code, out)
	}
}

type testSaveError struct{}

func (testSaveError) Error() string { return "disk full" }

var errTestSaveFailed = testSaveError{}

// TestGatewayDefaultRealmFallbackConfigSave 未注入专用回调时，走既有
// LoadConfig + SaveConfig 路径；保存失败不改 live，成功则落盘请求体含新默认域并热生效。
func TestGatewayDefaultRealmFallbackConfigSave(t *testing.T) {
	const admin = "sk-admin-fallback-123"
	live := livecfg.New(livecfg.Snapshot{APIKey: admin, DefaultRealm: "cn"})
	config := map[string]any{
		"api_key": admin,
		"gateway": map[string]any{"default_realm": "cn"},
		"unknown": map[string]any{"keep": true},
	}
	fail := true
	var savedBody []byte
	p := New(Config{
		Version: "test", APIKey: admin, Live: live, Pool: pool.New(""),
		LoadConfig: func() (any, error) { return config, nil },
		SaveConfig: func(raw []byte) ([]string, error) {
			if fail {
				return nil, errTestSaveFailed
			}
			savedBody = append([]byte(nil), raw...)
			return nil, nil
		},
	})
	if code, _ := panelJSONReq(t, p, admin, http.MethodPost, "/panel/api/gateway/default_realm", `{"realm":"global"}`); code < 400 {
		t.Fatalf("SaveConfig 失败应返回错误，got %d", code)
	}
	if live.Load().DefaultRealm != "cn" {
		t.Fatalf("SaveConfig 失败不应热改 live")
	}
	fail = false
	code, out := panelJSONReq(t, p, admin, http.MethodPost, "/panel/api/gateway/default_realm", `{"default_realm":"global"}`)
	if code != http.StatusOK || out["default_realm"] != "global" {
		t.Fatalf("fallback 保存应成功：%d %+v", code, out)
	}
	if live.Load().DefaultRealm != "global" {
		t.Fatalf("成功保存后应热更新 live")
	}
	var sent map[string]any
	if err := json.Unmarshal(savedBody, &sent); err != nil {
		t.Fatal(err)
	}
	if sent["gateway"].(map[string]any)["default_realm"] != "global" {
		t.Fatalf("提交给 SaveConfig 的 gateway.default_realm 不对：%s", savedBody)
	}
	if _, ok := sent["unknown"]; !ok {
		t.Fatalf("fallback 保存不应丢失未知配置键：%s", savedBody)
	}
}
