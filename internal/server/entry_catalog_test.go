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
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

const entryCatalogCN = `{"code":0,"data":{"models":[` +
	`{"id":"shared","name":"CN Shared","maxInputTokens":64000,"maxOutputTokens":8000},` +
	`{"id":"cn-only","name":"CN Only","maxInputTokens":32000,"maxOutputTokens":4000},` +
	`{"id":"cn-image","name":"CN Image","tags":["text-to-image"]},` +
	`{"id":"cn-video","name":"CN Video","tags":["text-to-video"]},` +
	`{"id":"cn-paid","name":"CN Paid","maxInputTokens":64000,"maxOutputTokens":8000}],` +
	`"agents":[{"name":"cli","models":["shared","cn-only"]}],` +
	`"productFeaturesConfig":{"ModelRateLimitCap":{"lines":[{"freeId":"cn-only","paidId":"cn-paid"}]}}}}`

const entryCatalogGlobal = `{"code":0,"data":{"models":[` +
	`{"id":"shared","name":"Global Shared","maxInputTokens":128000,"maxOutputTokens":16000},` +
	`{"id":"gl-only","name":"Global Only","maxInputTokens":96000,"maxOutputTokens":12000},` +
	`{"id":"gl-image","name":"Global Image","tags":["text-to-image"]},` +
	`{"id":"gl-video","name":"Global Video","tags":["text-to-video"]},` +
	`{"id":"gl-paid","name":"Global Paid","maxInputTokens":128000,"maxOutputTokens":16000}],` +
	`"agents":[{"name":"cli","models":["shared","gl-only"]}],` +
	`"productFeaturesConfig":{"ModelRateLimitCap":{"lines":[{"freeId":"gl-only","paidId":"gl-paid"}]}}}}`

func entryCatalogUpstream(t *testing.T) *upstream.Client {
	t.Helper()
	up := newFakeUpstream(t, func(authz string) (int, string, bool) {
		if strings.Contains(authz, "at-global") {
			return 200, entryCatalogGlobal, false
		}
		return 200, entryCatalogCN, false
	})
	up.ChatBaseGlobal = "https://gl.example"
	up.GlobalEnabled = true
	return up
}

func entryCatalogTestHandler(t *testing.T) *Handler {
	t.Helper()
	live := livecfg.New(livecfg.Snapshot{
		APIKey:  "sk-admin-123456",
		APIKeys: []entry.APIKey{{ID: "g", Key: "sk-global-111111", Realm: entry.RealmGlobal, Enabled: true}},
		ModelAliases: livecfg.NormalizeModelAliases([]string{
			"cn:cn-alias=cn-only",
			"global:gl-alias=gl-only",
		}),
		ModelRoutes: []livecfg.ModelRoute{
			{Match: "cn-route", Target: "cn-only", OverrideCatalog: true},
			{Match: "gl-route", Target: "global:gl-only", OverrideCatalog: true},
		},
	})
	return NewHandler(Config{
		Pool: testPoolWith(
			&auth.Auth{UID: "c1", AccessToken: "at-cn", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"},
			&auth.Auth{UID: "g1", AccessToken: "at-global", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"},
		),
		Upstream:      entryCatalogUpstream(t),
		GlobalEnabled: true,
		Live:          live,
	})
}

func getJSON(t *testing.T, h *Handler, path, key string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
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

func modelIDsFromList(t *testing.T, rec *httptest.ResponseRecorder) map[string]map[string]any {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("GET /v1/models status=%d body=%s", rec.Code, rec.Body)
	}
	var out struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("list response invalid JSON: %v body=%s", err, rec.Body)
	}
	ids := map[string]map[string]any{}
	for _, e := range out.Data {
		id, _ := e["id"].(string)
		if strings.Contains(id, ":") {
			t.Errorf("目录输出不得带域前缀: %q", id)
		}
		ids[id] = e
	}
	return ids
}

// TestEntryCatalogScopesModelsPerRealm 目录端点只返回当前入口域模型，裸名输出，
// 两域同名模型保留各自元数据；媒体/路由/别名条目按入口域过滤。
func TestEntryCatalogScopesModelsPerRealm(t *testing.T) {
	resetDynamicModelsCache()
	h := entryCatalogTestHandler(t)

	// 默认 cn 入口：只看到 CN 模型，无 global 模型/前缀。
	cn := modelIDsFromList(t, getJSON(t, h, "/v1/models", "sk-admin-123456", nil))
	if _, ok := cn["shared"]; !ok {
		t.Fatalf("cn 目录缺 shared: %v", cn)
	}
	if cn["shared"]["name"] != "CN Shared" {
		t.Errorf("cn shared 元数据应为 CN Shared，got %v", cn["shared"]["name"])
	}
	if _, ok := cn["cn-only"]; !ok {
		t.Errorf("cn 目录缺 cn-only: %v", cn)
	}
	for _, absent := range []string{"gl-only", "gl-image", "gl-video", "gl-route"} {
		if _, ok := cn[absent]; ok {
			t.Errorf("cn 入口不应出现另一域条目 %q", absent)
		}
	}
	if _, ok := cn["cn-image"]; !ok {
		t.Errorf("cn 入口应列出 cn-image 媒体条目: %v", cn)
	}
	if _, ok := cn["cn-route"]; !ok {
		t.Errorf("cn 入口应列出 cn-route 路由条目: %v", cn)
	}
	if cn["cn-route"]["routed_to"] != "cn-only" {
		t.Errorf("cn-route routed_to 应为裸名 cn-only: %v", cn["cn-route"])
	}
	if _, ok := cn["cn-paid"]; !ok {
		t.Errorf("cn 入口应列出 cn-paid 付费变体裸名: %v", cn)
	}
	if _, ok := cn["cn-paid"]["paid_variant_of"]; !ok {
		t.Errorf("付费变体应含 paid_variant_of: %v", cn["cn-paid"])
	} else if v := cn["cn-paid"]["paid_variant_of"]; v != "cn-only" {
		t.Errorf("paid_variant_of 应为裸名 cn-only，got %v", v)
	}

	// global 入口（密钥绑定）：只看到 global 模型，共享模型保留 global 元数据。
	gl := modelIDsFromList(t, getJSON(t, h, "/v1/models", "sk-global-111111", nil))
	if gl["shared"]["name"] != "Global Shared" {
		t.Errorf("global shared 元数据应为 Global Shared，got %v", gl["shared"]["name"])
	}
	if _, ok := gl["gl-only"]; !ok {
		t.Errorf("global 目录缺 gl-only: %v", gl)
	}
	for _, absent := range []string{"cn-only", "cn-image", "cn-video", "cn-route", "cn-paid"} {
		if _, ok := gl[absent]; ok {
			t.Errorf("global 入口不应出现另一域条目 %q", absent)
		}
	}
	if _, ok := gl["gl-image"]; !ok {
		t.Errorf("global 入口应列出 gl-image 媒体条目: %v", gl)
	}
	if _, ok := gl["gl-route"]; !ok {
		t.Errorf("global 入口应列出 gl-route 路由条目: %v", gl)
	}
	if gl["gl-route"]["routed_to"] != "gl-only" {
		t.Errorf("gl-route routed_to 应为裸名 gl-only: %v", gl["gl-route"])
	}

	// 显式声明 X-Realm intl 等价于 global。
	glPath := modelIDsFromList(t, getJSON(t, h, "/v1/models", "sk-admin-123456", map[string]string{"X-Realm": "intl"}))
	if _, ok := glPath["shared"]; !ok || glPath["shared"]["name"] != "Global Shared" {
		t.Errorf("X-Realm intl /v1/models 应返回 global 目录: %v", glPath)
	}
	if _, ok := glPath["cn-only"]; ok {
		t.Errorf("X-Realm intl /v1/models 不应含 CN 模型: %v", glPath)
	}
}

// TestEntryCatalogAnthropicAliasesScoped Anthropic 形状保持字段，别名按入口域过滤成裸名。
func TestEntryCatalogAnthropicAliasesScoped(t *testing.T) {
	resetDynamicModelsCache()
	h := entryCatalogTestHandler(t)
	cnRec := getJSON(t, h, "/v1/models", "sk-admin-123456", map[string]string{"anthropic-version": "2023-06-01"})
	var cnBody struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(cnRec.Body.Bytes(), &cnBody); err != nil {
		t.Fatalf("decode: %v", err)
	}
	cnIDs := map[string]map[string]any{}
	for _, m := range cnBody.Data {
		id, _ := m["id"].(string)
		if strings.Contains(id, ":") {
			t.Errorf("Anthropic 目录 id 不得带前缀: %q", id)
		}
		cnIDs[id] = m
	}
	if _, ok := cnIDs["cn-alias"]; !ok {
		t.Errorf("cn Anthropic 目录应含 cn-alias: %v", cnIDs)
	}
	if _, ok := cnIDs["gl-alias"]; ok {
		t.Errorf("cn Anthropic 目录不应含 global 别名: %v", cnIDs)
	}

	glRec := getJSON(t, h, "/v1/models", "sk-admin-123456", map[string]string{"anthropic-version": "2023-06-01", "X-Realm": "intl"})
	var glBody struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(glRec.Body.Bytes(), &glBody); err != nil {
		t.Fatalf("decode: %v", err)
	}
	glIDs := map[string]bool{}
	for _, m := range glBody.Data {
		id, _ := m["id"].(string)
		if strings.Contains(id, ":") {
			t.Errorf("Anthropic global 目录 id 不得带前缀: %q", id)
		}
		glIDs[id] = true
	}
	if !glIDs["gl-alias"] || glIDs["cn-alias"] {
		t.Errorf("global Anthropic 目录别名过滤不对: %v", glIDs)
	}
}

// TestEntryCatalogCodexScoped /codex/models 按入口域输出裸名 slug。
func TestEntryCatalogCodexScoped(t *testing.T) {
	resetDynamicModelsCache()
	h := entryCatalogTestHandler(t)
	rec := getJSON(t, h, "/codex/models", "sk-admin-123456", map[string]string{"X-Realm": "intl"})
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	var out struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range out.Models {
		slug, _ := m["slug"].(string)
		if strings.Contains(slug, ":") {
			t.Errorf("Codex slug 不得带前缀: %q", slug)
		}
		seen[slug] = true
	}
	if !seen["shared"] || !seen["gl-only"] || seen["cn-only"] {
		t.Errorf("Codex global 目录范围不对: %v", seen)
	}
}

// TestEntryCatalogCapacityAndErrors 容量端点按入口域计算；冲突/非法域返回对应错误。
func TestEntryCatalogCapacityAndErrors(t *testing.T) {
	resetDynamicModelsCache()
	h := entryCatalogTestHandler(t)
	// cn 池 1 号、global 池 1 号：cn 入口报 cn 容量，global 入口报 global 容量。
	cnRec := getJSON(t, h, "/v1/capacity?model=shared", "sk-admin-123456", nil)
	if cnRec.Code != 200 {
		t.Fatalf("cn capacity status=%d body=%s", cnRec.Code, cnRec.Body)
	}
	var cnCap struct {
		ModelAvail int `json:"model_available_accounts"`
		Avail      int `json:"available_accounts"`
	}
	if err := json.Unmarshal(cnRec.Body.Bytes(), &cnCap); err != nil {
		t.Fatal(err)
	}
	if cnCap.ModelAvail != 1 || cnCap.Avail != 2 {
		t.Fatalf("cn capacity=%+v want 1/1", cnCap)
	}
	// 用入口密钥绑定 global 查询裸名：容量应来自 global 账户。
	glRec := getJSON(t, h, "/v1/capacity?model=shared", "sk-global-111111", nil)
	if glRec.Code != 200 {
		t.Fatalf("global capacity status=%d body=%s", glRec.Code, glRec.Body)
	}
	var glCap struct {
		ModelAvail int `json:"model_available_accounts"`
		Avail      int `json:"available_accounts"`
	}
	if err := json.Unmarshal(glRec.Body.Bytes(), &glCap); err != nil {
		t.Fatal(err)
	}
	if glCap.ModelAvail != 1 || glCap.Avail != 2 {
		t.Fatalf("global capacity=%+v want 1/1", glCap)
	}
	// 未绑定密钥的显式冲突：query realm=cn 与 X-Realm global。
	conflict := getJSON(t, h, "/v1/capacity?model=shared&realm=cn", "sk-admin-123456", map[string]string{"X-Realm": "global"})
	if conflict.Code != 400 || openAIErrorCode(t, conflict) != "entry_conflict" {
		t.Fatalf("capacity 冲突应 400 entry_conflict: status=%d body=%s", conflict.Code, conflict.Body)
	}
	// 旧路径已移除：绑定密钥也不接受 /cn 前缀。
	removed := getJSON(t, h, "/cn/v1/capacity?model=shared", "sk-global-111111", nil)
	if removed.Code != 400 || openAIErrorCode(t, removed) != "entry_path_removed" {
		t.Fatalf("capacity 旧路径应 400 entry_path_removed: status=%d body=%s", removed.Code, removed.Body)
	}
	// 绑定密钥忽略显式声明：global 密钥带 X-Realm cn 仍走 global。
	bound := getJSON(t, h, "/v1/capacity?model=shared", "sk-global-111111", map[string]string{"X-Realm": "cn"})
	if bound.Code != 200 {
		t.Fatalf("绑定 global 密钥应忽略 X-Realm cn: status=%d body=%s", bound.Code, bound.Body)
	}
	// 非法域。
	bad := getJSON(t, h, "/v1/capacity?model=shared", "sk-admin-123456", map[string]string{"X-Realm": "moon"})
	if bad.Code != 400 || openAIErrorCode(t, bad) != "invalid_realm" {
		t.Fatalf("capacity 非法域应 400 invalid_realm: status=%d body=%s", bad.Code, bad.Body)
	}
}
