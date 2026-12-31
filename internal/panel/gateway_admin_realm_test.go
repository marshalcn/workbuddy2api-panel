package panel

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
)

// TestGatewayAdminRealmPanelAPI 管理密钥绑定域：列表/校验/单密钥更新端到端；
// 只允许改绑定域，不改明文、不影响其它入口密钥与管理面鉴权。
func TestGatewayAdminRealmPanelAPI(t *testing.T) {
	const admin = "sk-admin-realm-secret-123456"
	const cnSecret = "sk-cn-entry-secret-123456"
	const glSecret = "sk-gl-entry-secret-123456"
	keys := []entry.APIKey{
		{ID: "k-cn", Name: "CN", Key: cnSecret, Realm: entry.RealmCN, Enabled: true},
		{ID: "k-gl", Name: "GL", Key: glSecret, Realm: entry.RealmGlobal, Enabled: true},
	}
	live := livecfg.New(livecfg.Snapshot{
		APIKey:       admin,
		AdminRealm:   entry.RealmCN,
		DefaultRealm: entry.RealmCN,
		APIKeys:      entry.CloneKeys(keys),
	})
	var savedRealms []string
	p := New(Config{
		Version: "test", APIKey: admin, Live: live, Pool: pool.New(""),
		SetGatewayAdminRealm: func(realm string) error {
			savedRealms = append(savedRealms, realm)
			return nil
		},
	})

	// 列表包含管理密钥绑定域与校验摘要，且不泄露明文。
	code, out, raw := keysPanelReq(t, p, admin, http.MethodGet, "/panel/api/gateway/keys", "")
	if code != 200 {
		t.Fatalf("list status=%d body=%s", code, raw)
	}
	if strings.Contains(string(raw), admin) || strings.Contains(string(raw), cnSecret) || strings.Contains(string(raw), glSecret) {
		t.Fatalf("列表泄露密钥明文：%s", raw)
	}
	adminRow := findRow(keysRows(t, out, "keys"), gatewayAdminKeyID)
	if adminRow == nil || adminRow["realm"] != "cn" {
		t.Fatalf("管理密钥行缺少绑定域：%+v", adminRow)
	}
	v, _ := adminRow["verify"].(map[string]any)
	if v == nil || v["effective"] != true || v["effective_realm"] != "cn" || v["realm_source"] != "key" || v["bound_realm"] != "cn" {
		t.Fatalf("管理密钥行校验摘要不对：%+v", v)
	}
	if findRow(keysRows(t, out, "entry_keys"), "k-cn") == nil || findRow(keysRows(t, out, "entry_keys"), "k-gl") == nil {
		t.Fatalf("入口密钥列表不应受影响：%+v", out["entry_keys"])
	}

	// 管理密钥校验端点可用，返回实际落域。
	code, vout, vraw := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/__admin__/verify", "")
	if code != 200 || vout["effective"] != true || vout["effective_realm"] != "cn" || vout["realm_source"] != "key" {
		t.Fatalf("管理密钥 verify 不对：code=%d out=%+v raw=%s", code, vout, vraw)
	}

	// 切换为 global：成功热生效，明文与其它密钥保持不变。
	code, patched, praw := keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/__admin__", `{"realm":"intl"}`)
	if code != 200 {
		t.Fatalf("切换管理密钥绑定域失败：code=%d body=%s", code, praw)
	}
	if len(savedRealms) != 1 || savedRealms[0] != "global" {
		t.Fatalf("持久化回调未收到归一化 global：%v", savedRealms)
	}
	snap := live.Load()
	if snap.APIKey != admin || snap.AdminRealm != "global" {
		t.Fatalf("管理密钥或绑定域错误：key=%q realm=%q", snap.APIKey, snap.AdminRealm)
	}
	if len(snap.APIKeys) != 2 || snap.APIKeys[0].Key != cnSecret || snap.APIKeys[1].Key != glSecret {
		t.Fatalf("改管理密钥绑定域不应影响入口密钥：%+v", snap.APIKeys)
	}
	ar := findRow(keysRows(t, patched, "keys"), gatewayAdminKeyID)
	av, _ := ar["verify"].(map[string]any)
	if ar == nil || ar["realm"] != "global" || av == nil || av["effective"] != true || av["effective_realm"] != "global" || av["realm_source"] != "key" {
		t.Fatalf("更新响应管理密钥行不对：row=%+v verify=%+v", ar, av)
	}
	// 旧管理密钥明文仍可访问管理 API（目录列表本身即鉴权通过）。
	if code, _, _ := keysPanelReq(t, p, admin, http.MethodGet, "/panel/api/gateway/keys", ""); code != 200 {
		t.Fatalf("修改绑定域后旧管理密钥应仍有效，got %d", code)
	}

	// 非法域拒绝且不改 live/持久化。
	before := len(savedRealms)
	if code, _, _ := keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/__admin__", `{"realm":"moon"}`); code != 400 {
		t.Fatalf("非法绑定域应 400，got %d", code)
	}
	if live.Load().AdminRealm != "global" || len(savedRealms) != before {
		t.Fatalf("非法绑定域不应修改 live 或落盘")
	}
	// 除 realm 外的任何字段都拒绝；空对象/缺 realm 拒绝。
	for _, body := range []string{
		`{"name":"改名"}`, `{"key":"sk-hack-123456"}`, `{"enabled":false}`,
		`{"realm":"cn","name":"改名"}`, `{"models":["glm-5.2"]}`,
		`{"accounts":["u1"]}`, `{"max_concurrent":1}`, `{"daily_credit_limit":2}`,
		`{"id":"x"}`, `{}`,
	} {
		if code, _, _ := keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/__admin__", body); code != 400 {
			t.Fatalf("管理密钥只允许改绑定域，body=%s got %d", body, code)
		}
	}
	if live.Load().AdminRealm != "global" || live.Load().APIKey != admin || len(savedRealms) != before {
		t.Fatalf("被拒绝的更新不应改 live/落盘")
	}
	// 删除/显示明文仍被拒绝。
	if code, _, _ := keysPanelReq(t, p, admin, http.MethodDelete, "/panel/api/gateway/keys/__admin__", ""); code != 400 {
		t.Fatalf("管理密钥不可删除，got %d", code)
	}
	if code, _, _ := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/__admin__/reveal", ""); code != 400 {
		t.Fatalf("管理密钥不可 reveal，got %d", code)
	}

	// 清空绑定域：跟随默认域；默认域热切换后 verify 结果随之变化。
	code, cleared, craw := keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/__admin__", `{"realm":""}`)
	if code != 200 {
		t.Fatalf("清空绑定域失败：code=%d body=%s", code, craw)
	}
	if savedRealms[len(savedRealms)-1] != "" || live.Load().AdminRealm != "" {
		t.Fatalf("清空绑定域未持久化/热生效：%v", savedRealms)
	}
	cv := findRow(keysRows(t, cleared, "keys"), gatewayAdminKeyID)["verify"].(map[string]any)
	if cv["effective"] != true || cv["effective_realm"] != "cn" || cv["realm_source"] != "default" {
		t.Fatalf("清空后应跟随默认域 cn：%+v", cv)
	}
	snap = live.Load()
	snap.DefaultRealm = entry.RealmGlobal
	live.Store(snap)
	_, vout, _ = keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/__admin__/verify", "")
	if vout["effective"] != true || vout["effective_realm"] != "global" || vout["realm_source"] != "default" {
		t.Fatalf("默认域切换后管理密钥 verify 应跟随 global：%+v", vout)
	}
}

// TestGatewayAdminRealmSaveFailureKeepsLive 持久化失败不修改 live 快照。
func TestGatewayAdminRealmSaveFailureKeepsLive(t *testing.T) {
	const admin = "sk-admin-realm-fail-123456"
	const cnSecret = "sk-cn-entry-keep-123456"
	live := livecfg.New(livecfg.Snapshot{
		APIKey:       admin,
		AdminRealm:   entry.RealmCN,
		DefaultRealm: entry.RealmCN,
		APIKeys:      []entry.APIKey{{ID: "k-cn", Key: cnSecret, Realm: entry.RealmCN, Enabled: true}},
	})
	p := New(Config{
		Version: "test", APIKey: admin, Live: live, Pool: pool.New(""),
		SetGatewayAdminRealm: func(realm string) error { return errors.New("disk full") },
	})
	code, _, _ := keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/__admin__", `{"realm":"global"}`)
	if code != http.StatusInternalServerError {
		t.Fatalf("持久化失败应 500，got %d", code)
	}
	snap := live.Load()
	if snap.AdminRealm != entry.RealmCN || snap.APIKey != admin || len(snap.APIKeys) != 1 || snap.APIKeys[0].Key != cnSecret {
		t.Fatalf("持久化失败不应改 live：%+v", snap)
	}
}

// TestGatewayAdminRealmVerifyNoAdmin 未配置管理密钥时列表不返回管理密钥行。
func TestGatewayAdminRealmVerifyNoAdmin(t *testing.T) {
	live := livecfg.New(livecfg.Snapshot{})
	p := New(Config{Version: "test", Live: live, Pool: pool.New("")})
	out := p.gatewayKeysPayload()
	if out["admin_key"] != nil || out["management_key"] != nil {
		t.Fatalf("无管理密钥时 admin_key/management_key 应为 nil：%+v", out)
	}
	if code, _, _ := keysPanelReq(t, p, "", http.MethodPost, "/panel/api/gateway/keys/__admin__/verify", ""); code != http.StatusUnauthorized && code != http.StatusNotFound && code != http.StatusBadRequest {
		t.Fatalf("无管理密钥时校验管理密钥应拒绝，got %d", code)
	}
}

// TestGatewaySingleKeyMutationIsolation 单把对外 API Key 改名/切域/启停/限制只影响自身；
// 其它密钥与管理密钥的明文、域、启停、白名单、限额保持不变。
func TestGatewaySingleKeyMutationIsolation(t *testing.T) {
	const admin = "sk-admin-isolation-123456"
	const aSecret = "sk-entry-a-secret-123456"
	const bSecret = "sk-entry-b-secret-654321"
	keys := []entry.APIKey{
		{ID: "ka", Name: "A", Key: aSecret, Realm: entry.RealmCN, Enabled: true, Models: []string{"glm-5.2"}, Accounts: []string{"u1"}, MaxConcurrent: 2, DailyCreditLimit: 5},
		{ID: "kb", Name: "B", Key: bSecret, Realm: entry.RealmGlobal, Enabled: true, Models: []string{"deepseek-*"}, Accounts: []string{"u2"}, MaxConcurrent: 3, DailyCreditLimit: 9},
	}
	live := livecfg.New(livecfg.Snapshot{
		APIKey: admin, AdminRealm: entry.RealmGlobal, DefaultRealm: entry.RealmCN,
		APIKeys: entry.CloneKeys(keys),
	})
	p := New(Config{
		Version: "test", APIKey: admin, Live: live, Pool: pool.New(""),
		SaveGatewayKeys:      func(next []entry.APIKey) error { return nil },
		SetGatewayAdminRealm: func(realm string) error { return nil },
	})
	// 多字段更新 ka（改名/切域/停用/限制）。
	code, out, raw := keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/ka",
		`{"name":"A2","realm":"global","enabled":false,"models":["x"],"accounts":["ux"],"max_concurrent":7,"daily_credit_limit":11}`)
	if code != 200 {
		t.Fatalf("更新 ka 失败：code=%d body=%s", code, raw)
	}
	rows := keysRows(t, out, "entry_keys")
	ka, kb := findRow(rows, "ka"), findRow(rows, "kb")
	if ka == nil || kb == nil || ka["name"] != "A2" || ka["enabled"] != false || ka["realm"] != "global" {
		t.Fatalf("ka 更新未生效：%+v", ka)
	}
	if kb["name"] != "B" || kb["realm"] != "global" || kb["enabled"] != true ||
		len(kb["models"].([]any)) != 1 || kb["models"].([]any)[0] != "deepseek-*" ||
		len(kb["accounts"].([]any)) != 1 || kb["accounts"].([]any)[0] != "u2" ||
		int(kb["max_concurrent"].(float64)) != 3 || kb["daily_credit_limit"].(float64) != 9 {
		t.Fatalf("改 ka 不应影响 kb：%+v", kb)
	}
	snap := live.Load()
	if snap.APIKey != admin || snap.AdminRealm != entry.RealmGlobal || len(snap.APIKeys) != 2 {
		t.Fatalf("改 ka 不应影响管理密钥/列表：%+v", snap)
	}
	if snap.APIKeys[1].Key != bSecret || snap.APIKeys[1].Realm != entry.RealmGlobal || !snap.APIKeys[1].Enabled {
		t.Fatalf("改 ka 不应影响 kb 的明文/域/启停：%+v", snap.APIKeys[1])
	}
	// kb 明文仍可显式查看且未变。
	code, rev, revRaw := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/kb/reveal", "")
	if code != 200 || strings.Contains(string(revRaw), bSecret) == false {
		t.Fatalf("kb reveal 应返回原明文：code=%d body=%s", code, revRaw)
	}
	if rev["key"] != bSecret {
		t.Fatalf("kb 明文被意外修改：%+v", rev)
	}
}
