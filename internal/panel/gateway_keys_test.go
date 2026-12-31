package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
)

func keysPanelReq(t *testing.T, p *Panel, admin, method, path, body string) (int, map[string]any, []byte) {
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
	return rec.Code, out, rec.Body.Bytes()
}

func keysRows(t *testing.T, out map[string]any, field string) []map[string]any {
	t.Helper()
	raw, ok := out[field].([]any)
	if !ok {
		t.Fatalf("%s 缺失或类型不对: %+v", field, out)
	}
	rows := make([]map[string]any, 0, len(raw))
	for _, it := range raw {
		rows = append(rows, it.(map[string]any))
	}
	return rows
}

func findRow(rows []map[string]any, id string) map[string]any {
	for _, r := range rows {
		if r["id"] == id {
			return r
		}
	}
	return nil
}

func TestGatewayKeysListCreateRevealAndAuth(t *testing.T) {
	const admin = "sk-admin-keys-secret-123456"
	const oldSecret = "sk-existing-entry-secret-123456"
	live := livecfg.New(livecfg.Snapshot{
		APIKey: admin,
		APIKeys: []entry.APIKey{
			{ID: "k-old", Name: "Old", Key: oldSecret, Realm: entry.RealmCN, Enabled: true},
			{ID: "k-dead", Name: "Dead", Key: "", Realm: entry.RealmGlobal, Enabled: false,
				CreatedAt: "2026-01-01T00:00:00Z", DeletedAt: "2026-01-02T00:00:00Z"},
		},
	})
	var savedCalls int
	var saved []entry.APIKey
	p := New(Config{
		Version: "test", APIKey: admin, Live: live, Pool: pool.New(""),
		SaveGatewayKeys: func(keys []entry.APIKey) error {
			savedCalls++
			saved = entry.CloneKeys(keys)
			return nil
		},
	})

	// 入口密钥/未授权访问管理 API 被拒。
	for _, spec := range []struct{ method, path, body string }{
		{http.MethodGet, "/panel/api/gateway/keys", ""},
		{http.MethodPost, "/panel/api/gateway/keys", `{"name":"x"}`},
		{http.MethodDelete, "/panel/api/gateway/keys/k-old", ""},
		{http.MethodPost, "/panel/api/gateway/keys/k-old/reveal", ""},
	} {
		code, _, _ := keysPanelReq(t, p, oldSecret, spec.method, spec.path, spec.body)
		if code != http.StatusUnauthorized {
			t.Fatalf("入口密钥访问 %s %s 应 401，got %d", spec.method, spec.path, code)
		}
		code, _, _ = keysPanelReq(t, p, "", spec.method, spec.path, spec.body)
		if code != http.StatusUnauthorized {
			t.Fatalf("未授权访问 %s %s 应 401，got %d", spec.method, spec.path, code)
		}
	}
	if savedCalls != 0 {
		t.Fatalf("未授权请求不应落盘保存")
	}

	// 列表：管理密钥明显标记且不可删除；入口密钥脱敏；已删除密钥单列；任何明文都不出现。
	code, out, raw := keysPanelReq(t, p, admin, http.MethodGet, "/panel/api/gateway/keys", "")
	if code != 200 {
		t.Fatalf("list status=%d body=%s", code, raw)
	}
	if strings.Contains(string(raw), admin) || strings.Contains(string(raw), oldSecret) {
		t.Fatalf("列表泄露密钥明文：%s", raw)
	}
	keys := keysRows(t, out, "keys")
	adminRow := findRow(keys, gatewayAdminKeyID)
	if adminRow == nil || adminRow["is_admin"] != true || adminRow["management"] != true ||
		adminRow["deletable"] != false || adminRow["masked"] == "" {
		t.Fatalf("管理密钥标记不对：%+v", adminRow)
	}
	oldRow := findRow(keys, "k-old")
	if oldRow == nil || oldRow["masked"] == "" || oldRow["key"] != nil || oldRow["is_admin"] != false ||
		oldRow["deletable"] != true {
		t.Fatalf("入口密钥行不对/未脱敏：%+v", oldRow)
	}
	if strings.Contains(oldRow["masked"].(string), oldSecret) {
		t.Fatalf("masked 不得含明文")
	}
	deleted := keysRows(t, out, "deleted_keys")
	if len(deleted) != 1 || deleted[0]["id"] != "k-dead" || deleted[0]["name"] != "Dead" {
		t.Fatalf("deleted_keys 不对：%+v", deleted)
	}
	if out["admin_key"].(map[string]any)["is_admin"] != true {
		t.Fatalf("admin_key 字段缺失/未标记")
	}

	// 新建：默认随机生成高强度密钥（仅创建响应一次性返回明文；列表/更新不含明文），字段持久化并热生效。
	code, out, raw = keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys",
		`{"name":"团队A","realm":"intl","models":["glm-*"],"accounts":["u1"],"max_concurrent":2,"daily_credit_limit":5}`)
	if code != 200 {
		t.Fatalf("create status=%d body=%s", code, raw)
	}
	if savedCalls != 1 {
		t.Fatalf("create 应调用保存回调一次，got %d", savedCalls)
	}
	createdRow := out["key"].(map[string]any)
	createdID := createdRow["id"].(string)
	if createdID == "" || createdID == gatewayAdminKeyID || createdRow["name"] != "团队A" ||
		createdRow["realm"] != "global" || createdRow["enabled"] != true || createdRow["created_at"] == "" {
		t.Fatalf("created row = %+v", createdRow)
	}
	if createdRow["max_concurrent"].(float64) != 2 || createdRow["daily_credit_limit"].(float64) != 5 {
		t.Fatalf("限制字段未写入：%+v", createdRow)
	}
	if strings.Contains(string(raw), "sk-") && createdRow["masked"] == "" {
		t.Fatalf("响应未脱敏：%s", raw)
	}
	// 找到持久化的密钥原文（仅测试内部检查长度/强度；创建响应仅一次性返回它，列表不出现）。
	var createdSecret string
	for _, k := range saved {
		if k.ID == createdID {
			createdSecret = k.Key
		}
	}
	if len(createdSecret) < 32 {
		t.Fatalf("随机密钥强度不足：len=%d", len(createdSecret))
	}
	if out["plaintext"] != createdSecret {
		t.Fatalf("创建响应应一次性返回后端生成的明文：got=%v want=%q", out["plaintext"], createdSecret)
	}
	if strings.Contains(string(raw), admin) {
		t.Fatalf("创建响应不应泄露管理密钥：%s", raw)
	}
	liveKeys := live.Load().APIKeys
	if k, ok := live.Load().LookupEntryKey(createdSecret); !ok || k.ID != createdID {
		t.Fatalf("新密钥应热生效可鉴权：%+v ok=%v", k, ok)
	}
	_ = liveKeys

	// 显式 reveal 才返回明文。
	code, out, raw = keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/"+createdID+"/reveal", "")
	if code != 200 || out["key"] != createdSecret {
		t.Fatalf("reveal status=%d out=%+v", code, out)
	}
	if strings.Contains(string(raw), admin) {
		t.Fatalf("reveal 不应包含管理密钥")
	}
	// 列表仍无明文。
	_, _, listRaw := keysPanelReq(t, p, admin, http.MethodGet, "/panel/api/gateway/keys", "")
	if strings.Contains(string(listRaw), createdSecret) {
		t.Fatalf("列表泄露明文")
	}

	// 人工指定密钥合法；重复 key / 过短 key / 非法域 / 重复 id 均 400 且不落盘不改 live。
	manualSecret := "sk-manual-secret-1234567890"
	code, out, raw = keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys",
		`{"id":"k-manual","name":"Manual","key":"`+manualSecret+`","realm":"cn"}`)
	if code != 200 {
		t.Fatalf("manual create status=%d body=%s", code, raw)
	}
	if out["key"].(map[string]any)["id"] != "k-manual" || savedCalls != 2 {
		t.Fatalf("manual create 结果不对：%+v calls=%d", out["key"], savedCalls)
	}
	_, revealOut, _ := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/k-manual/reveal", "")
	if revealOut["key"] != manualSecret {
		t.Fatalf("manual reveal = %v", revealOut["key"])
	}
	beforeCalls := savedCalls
	beforeSnap := live.Load()
	for _, body := range []string{
		`{"id":"k-dupe-key","key":"` + manualSecret + `"}`,
		`{"id":"k-short","key":"short"}`,
		`{"id":"k-bad-realm","name":"bad","realm":"mars"}`,
		`{"id":"k-manual","name":"duplicate id"}`,
	} {
		code, out, _ := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys", body)
		if code != http.StatusBadRequest {
			t.Fatalf("非法创建 %s 应 400，got %d out=%+v", body, code, out)
		}
	}
	if savedCalls != beforeCalls || len(live.Load().APIKeys) != len(beforeSnap.APIKeys) {
		t.Fatalf("校验失败不得落盘/热更新")
	}
}

func TestGatewayKeysPartialUpdateDeleteAndBulkSafety(t *testing.T) {
	const admin = "sk-admin-keys-ops-123456"
	live := livecfg.New(livecfg.Snapshot{
		APIKey: admin,
		APIKeys: []entry.APIKey{
			{ID: "k1", Name: "K1", Key: "sk-k1-secret-1234567890", Realm: entry.RealmCN, Enabled: true,
				Models: []string{"glm-*"}, Accounts: []string{"u1"}, MaxConcurrent: 2, DailyCreditLimit: 5,
				CreatedAt: "2026-01-01T00:00:00Z"},
			{ID: "k2", Name: "K2", Key: "sk-k2-secret-1234567890", Realm: entry.RealmGlobal, Enabled: true,
				CreatedAt: "2026-01-02T00:00:00Z"},
			{ID: "k3", Name: "K3", Key: "sk-k3-secret-1234567890", Realm: entry.RealmCN, Enabled: true,
				CreatedAt: "2026-01-03T00:00:00Z"},
		},
	})
	var saved []entry.APIKey
	var failSave bool
	p := New(Config{
		Version: "test", APIKey: admin, Live: live, Pool: pool.New(""),
		SaveGatewayKeys: func(keys []entry.APIKey) error {
			if failSave {
				return errTestSaveFailed
			}
			saved = entry.CloneKeys(keys)
			return nil
		},
	})
	secretOf := func(keys []entry.APIKey, id string) string {
		for _, k := range keys {
			if k.ID == id {
				return k.Key
			}
		}
		return ""
	}

	// 半更新：只提交 name/enabled，其余字段保留。
	code, out, raw := keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/k1",
		`{"name":"K1-new","enabled":false}`)
	if code != 200 {
		t.Fatalf("patch k1 status=%d body=%s", code, raw)
	}
	if len(saved) != 3 {
		t.Fatalf("patch 不应增删条目：%d", len(saved))
	}
	k1 := saved[0]
	if k1.ID != "k1" || k1.Name != "K1-new" || k1.Enabled || k1.Key != "sk-k1-secret-1234567890" ||
		k1.Realm != entry.RealmCN || len(k1.Models) != 1 || len(k1.Accounts) != 1 ||
		k1.MaxConcurrent != 2 || k1.DailyCreditLimit != 5 || k1.CreatedAt == "" {
		t.Fatalf("半更新后的 k1 = %+v", k1)
	}
	// 显式清空列表、限额归零、解除绑定域。
	code, _, raw = keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/k1",
		`{"realm":"","models":[],"accounts":[],"max_concurrent":0,"daily_credit_limit":0}`)
	if code != 200 {
		t.Fatalf("patch clear status=%d body=%s", code, raw)
	}
	k1 = saved[0]
	if k1.Realm != "" || len(k1.Models) != 0 || len(k1.Accounts) != 0 || k1.MaxConcurrent != 0 || k1.DailyCreditLimit != 0 {
		t.Fatalf("显式清空未生效：%+v", k1)
	}
	// 再次只改名字时清空后的空值也应保留（不被重置）。
	_, _, _ = keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/k1", `{"name":"K1-again"}`)
	if saved[0].Realm != "" || len(saved[0].Models) != 0 || saved[0].Key != "sk-k1-secret-1234567890" {
		t.Fatalf("再次半更新覆盖了已清空字段：%+v", saved[0])
	}

	// 保存失败：返回错误且不改 live（旧名称仍在 live）。
	liveBefore := live.Load().APIKeys[0].Name
	failSave = true
	code, _, _ = keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/k1", `{"name":"FAIL"}`)
	if code < 400 || live.Load().APIKeys[0].Name != liveBefore {
		t.Fatalf("保存失败应报错且不改 live：code=%d liveName=%s", code, live.Load().APIKeys[0].Name)
	}
	failSave = false

	// 批量 upsert 半更新：只提交 k2 的 name，不提交 k1/k3，绝不误删/改其它密钥。
	code, _, raw = keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys",
		`{"keys":[{"id":"k2","name":"K2-renamed"}],"deleted_ids":[]}`)
	if code != 200 {
		t.Fatalf("bulk upsert status=%d body=%s", code, raw)
	}
	if len(saved) != 3 || secretOf(saved, "k1") != "sk-k1-secret-1234567890" ||
		secretOf(saved, "k2") != "sk-k2-secret-1234567890" ||
		secretOf(saved, "k3") != "sk-k3-secret-1234567890" ||
		saved[1].Name != "K2-renamed" || saved[1].Enabled != true || saved[1].Realm != entry.RealmGlobal {
		t.Fatalf("bulk upsert 半更新/保留其它密钥失败：%+v", saved)
	}

	// 缺失 deleted_ids 的不完整列表不得删除任何密钥。
	code, _, raw = keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys",
		`{"keys":[{"id":"k3","name":"K3-only"}]}`)
	if code != 200 || len(saved) != 3 || secretOf(saved, "k1") == "" || secretOf(saved, "k2") == "" {
		t.Fatalf("不完整列表误删密钥或失败：code=%d saved=%+v body=%s", code, saved, raw)
	}

	// 显式 deleted_ids 才软删除 k2：明文抹除、禁用、保留元数据；旧密钥立刻不能鉴权。
	code, out, raw = keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys",
		`{"keys":[],"deleted_ids":["k2"]}`)
	if code != 200 {
		t.Fatalf("bulk delete status=%d body=%s", code, raw)
	}
	var dead *entry.APIKey
	for i := range saved {
		if saved[i].ID == "k2" {
			dead = &saved[i]
		}
	}
	if dead == nil || !dead.Deleted() || dead.Key != "" || dead.Enabled || dead.Name != "K2-renamed" ||
		dead.Realm != entry.RealmGlobal || dead.CreatedAt != "2026-01-02T00:00:00Z" || dead.DeletedAt == "" {
		t.Fatalf("软删除元数据不对：%+v", dead)
	}
	if _, ok := live.Load().LookupEntryKey("sk-k2-secret-1234567890"); ok {
		t.Fatalf("软删除密钥不应再通过鉴权")
	}
	liveDead := false
	for _, k := range live.Load().APIKeys {
		if k.ID == "k2" && k.Deleted() && k.Name == "K2-renamed" {
			liveDead = true
		}
	}
	if !liveDead {
		t.Fatalf("live 快照应保留软删除密钥元数据用于历史归属")
	}
	if rows := keysRows(t, out, "deleted_keys"); findRow(rows, "k2") == nil {
		t.Fatalf("deleted_keys 应含 k2：%+v", rows)
	}
	if findRow(keysRows(t, out, "keys"), "k2") != nil {
		t.Fatalf("软删除密钥不应在 live keys 中")
	}
	if code, _, _ := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/k2/reveal", ""); code != http.StatusNotFound {
		t.Fatalf("已删除密钥 reveal 应 404，got %d", code)
	}
	if code, _, _ := keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/k2", `{"name":"x"}`); code != http.StatusNotFound {
		t.Fatalf("已删除密钥更新应 404，got %d", code)
	}

	// 批量重复 id/key 校验失败不落盘；删除管理密钥 id 被拒。
	before := append([]entry.APIKey(nil), saved...)
	for _, body := range []string{
		`{"keys":[{"id":"k1","key":"sk-dup-key-1234567890"},{"id":"k4","key":"sk-dup-key-1234567890"}]}`,
		`{"keys":[{"id":"k1","name":"a"},{"id":"k1","name":"b"}]}`,
		`{"keys":[],"deleted_ids":["` + gatewayAdminKeyID + `"]}`,
		`{"keys":[],"deleted_ids":["admin"]}`,
	} {
		code, out, _ := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys", body)
		if code != http.StatusBadRequest {
			t.Fatalf("非法批量 %s 应 400，got %d out=%+v", body, code, out)
		}
	}
	if len(saved) != len(before) || secretOf(saved, "k1") != secretOf(before, "k1") {
		t.Fatalf("非法批量不得落盘修改")
	}

	// DELETE 端点软删除 + 管理密钥不可删除。
	if code, _, _ := keysPanelReq(t, p, admin, http.MethodDelete, "/panel/api/gateway/keys/k3", ""); code != 200 {
		t.Fatalf("DELETE k3 failed: %d", code)
	}
	for _, id := range []string{gatewayAdminKeyID, "admin"} {
		if code, _, _ := keysPanelReq(t, p, admin, http.MethodDelete, "/panel/api/gateway/keys/"+id, ""); code < 400 {
			t.Fatalf("删除管理密钥 %s 应被拒，got %d", id, code)
		}
		if code, _, _ := keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/"+id, `{"name":"hack"}`); code < 400 {
			t.Fatalf("修改管理密钥 %s 应被拒，got %d", id, code)
		}
	}
	// admin 仍在列表且标记明显。
	_, listOut, listRaw := keysPanelReq(t, p, admin, http.MethodGet, "/panel/api/gateway/keys", "")
	if strings.Contains(string(listRaw), admin) {
		t.Fatalf("列表泄露管理密钥明文")
	}
	ar := findRow(keysRows(t, listOut, "keys"), gatewayAdminKeyID)
	if ar == nil || ar["is_admin"] != true || ar["deletable"] != false {
		t.Fatalf("管理密钥应始终在列表并标记：%+v", ar)
	}
}

// TestGatewayKeysFallbackConfigSaveAndPersistence 未注入 SaveGatewayKeys 时复用
// LoadConfig/SaveConfig；保存失败不改 live；配置保留未知键与软删除元数据。
func TestGatewayKeysFallbackConfigSaveAndPersistence(t *testing.T) {
	const admin = "sk-admin-keys-fallback-123"
	live := livecfg.New(livecfg.Snapshot{
		APIKey: admin,
		APIKeys: []entry.APIKey{
			{ID: "k1", Name: "K1", Key: "sk-k1-fallback-123456", Realm: entry.RealmCN, Enabled: true},
		},
	})
	config := map[string]any{
		"api_key": admin,
		"gateway": map[string]any{"default_realm": "cn", "api_keys": []any{}},
		"unknown": map[string]any{"keep": true},
	}
	var savedRaw []byte
	fail := true
	p := New(Config{
		Version: "test", APIKey: admin, Live: live, Pool: pool.New(""),
		LoadConfig: func() (any, error) { return config, nil },
		SaveConfig: func(raw []byte) ([]string, error) {
			if fail {
				return nil, errTestSaveFailed
			}
			savedRaw = append([]byte(nil), raw...)
			return nil, nil
		},
	})

	// 保存失败：报错且 live 不变。
	fail = true
	code, _, _ := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys", `{"name":"N","realm":"global"}`)
	if code < 400 {
		t.Fatalf("保存失败应报错，got %d", code)
	}
	if len(live.Load().APIKeys) != 1 || live.Load().APIKeys[0].ID != "k1" {
		t.Fatalf("保存失败不应改 live：%+v", live.Load().APIKeys)
	}

	// 保存成功：配置保留未知键、新密钥生效、软删除保留元数据。
	fail = false
	code, out, raw := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys", `{"name":"N","realm":"global"}`)
	if code != 200 {
		t.Fatalf("创建失败：%d %s", code, raw)
	}
	newID := out["key"].(map[string]any)["id"].(string)
	var sent map[string]any
	if err := json.Unmarshal(savedRaw, &sent); err != nil {
		t.Fatal(err)
	}
	if sent["unknown"] == nil {
		t.Fatalf("未保留未知配置键：%s", savedRaw)
	}
	if len(live.Load().APIKeys) != 2 {
		t.Fatalf("新密钥未热生效：%+v", live.Load().APIKeys)
	}
	if code, _, raw := keysPanelReq(t, p, admin, http.MethodDelete, "/panel/api/gateway/keys/"+newID, ""); code != 200 {
		t.Fatalf("删除失败：%d %s", code, raw)
	}
	var sent2 map[string]any
	if err := json.Unmarshal(savedRaw, &sent2); err != nil {
		t.Fatal(err)
	}
	keysList := sent2["gateway"].(map[string]any)["api_keys"].([]any)
	if len(keysList) != 2 {
		t.Fatalf("软删除应保留条目：%+v", keysList)
	}
	var deleted map[string]any
	for _, it := range keysList {
		row := it.(map[string]any)
		if row["id"] == newID {
			deleted = row
		}
	}
	if deleted == nil || deleted["key"] != nil || deleted["enabled"] != false ||
		deleted["deleted_at"] == nil || deleted["name"] != "N" || deleted["realm"] != "global" {
		t.Fatalf("落盘的软删除条目不对：%+v", deleted)
	}

	// 模拟重启：把落盘的 gateway.api_keys 重新解析为配置并构建 live，确认旧密钥
	// 无法鉴权、元数据/历史名称仍保留。
	rawKeys, _ := json.Marshal(keysList)
	var parsed []entry.APIKey
	if err := json.Unmarshal(rawKeys, &parsed); err != nil {
		t.Fatal(err)
	}
	normalized, err := entry.NormalizeKeys(parsed)
	if err != nil {
		t.Fatalf("软删除条目应能通过配置规范化：%v", err)
	}
	live2 := livecfg.New(livecfg.Snapshot{APIKey: admin, APIKeys: normalized})
	dead := false
	for _, k := range normalized {
		if k.ID == newID {
			dead = k.Deleted() && k.Key == "" && !k.Enabled && k.Name == "N"
		}
	}
	if !dead {
		t.Fatalf("重启后软删除元数据/明文擦除不对：%+v", normalized)
	}
	if _, ok := live2.Load().LookupEntryKey(""); ok {
		t.Fatal("空密钥不应可鉴权")
	}
}
