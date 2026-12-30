package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
)

// TestPanelModelsRealmQueryBareAndScoped（#15）：面板模型目录按 ?realm= 只返回当前域
// 且 id 为裸名；不带 realm 保持旧双域前缀契约；非法域明确 400。
func TestPanelModelsRealmQueryBareAndScoped(t *testing.T) {
	live := livecfg.New(livecfg.Snapshot{
		HiddenModels: map[string]struct{}{"cn:glm-5.2": {}},
	})
	pn := New(Config{Version: "test", APIKey: "k", Live: live})
	pn.storeModelsCache(&modelsCacheEntry{
		globalSource: "v3-desktop",
		models: []map[string]any{
			{"id": "cn:glm-5.2", "realm": "cn", "name": "GLM-5.2", "paid_variant_of": "cn:glm-5.2-sg"},
			{"id": "cn:glm-5.2-sg", "realm": "cn", "name": "GLM-5.2 SG"},
			{"id": "global:gpt-5.4", "realm": "global", "name": "GPT-5.4"},
		},
	})
	get := func(path string) (int, map[string]any, string) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer k")
		rec := httptest.NewRecorder()
		pn.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}

	// cn 域：裸名、只含 cn、运行期 hidden 标记仍按原精确条目计算、变体引用剥前缀。
	code, out, raw := get("/panel/api/models?realm=cn")
	if code != 200 {
		t.Fatalf("cn status=%d body=%s", code, raw)
	}
	if out["realm"] != "cn" {
		t.Fatalf("realm=%v", out["realm"])
	}
	models := out["models"].([]any)
	if len(models) != 2 {
		t.Fatalf("cn models=%v want 2", models)
	}
	byID := map[string]map[string]any{}
	for _, it := range models {
		m := it.(map[string]any)
		id := m["id"].(string)
		if strings.Contains(id, ":") {
			t.Fatalf("cn 模型 id 应为裸名，不应带前缀：%q", id)
		}
		byID[id] = m
	}
	if byID["glm-5.2"] == nil || byID["glm-5.2"]["hidden"] != true ||
		byID["glm-5.2"]["realm"] != "cn" || byID["glm-5.2"]["paid_variant_of"] != "glm-5.2-sg" {
		t.Fatalf("cn 主模型字段不对：%v", byID["glm-5.2"])
	}
	if strings.Contains(raw, "global:gpt") || strings.Contains(raw, `"id":"cn:`) {
		t.Fatalf("cn 响应泄露另一域或带前缀 id：%s", raw)
	}

	// intl 归一 global：只含 global 域裸名。
	code, out, raw = get("/panel/api/models?realm=intl")
	if code != 200 || out["realm"] != "global" {
		t.Fatalf("intl status=%d body=%s", code, raw)
	}
	models = out["models"].([]any)
	if len(models) != 1 || models[0].(map[string]any)["id"] != "gpt-5.4" ||
		models[0].(map[string]any)["realm"] != "global" {
		t.Fatalf("global models=%v", models)
	}
	if strings.Contains(raw, "cn:glm") || strings.Contains(raw, "global:gpt") {
		t.Fatalf("global 响应泄露另一域或带前缀 id：%s", raw)
	}

	// 不带 realm：保持旧双域前缀输出（既有面板/测试兼容）。
	code, out, raw = get("/panel/api/models")
	if code != 200 {
		t.Fatalf("legacy status=%d body=%s", code, raw)
	}
	if len(out["models"].([]any)) != 3 {
		t.Fatalf("legacy models=%v want 3", out["models"])
	}

	// 非法域明确 400 invalid_realm。
	code, _, raw = get("/panel/api/models?realm=mars")
	if code != http.StatusBadRequest || !strings.Contains(raw, "invalid_realm") {
		t.Fatalf("invalid realm status=%d body=%s", code, raw)
	}
}
