package panel

import (
	"net/http"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
)

// TestGatewayKeyVerifyEndpoint 配置生效校验：用当前 live 快照模拟鉴权与域解析，
// 返回是否生效/实际落域/来源/原因，不触达上游、不泄露明文。
func TestGatewayKeyVerifyEndpoint(t *testing.T) {
	const admin = "sk-admin-verify-secret-123456"
	const cnSecret = "sk-cn-verify-secret-123456"
	const glSecret = "sk-gl-verify-secret-123456"
	const unboundSecret = "sk-unbound-verify-secret-123456"
	const offSecret = "sk-off-verify-secret-123456"
	live := livecfg.New(livecfg.Snapshot{
		APIKey:       admin,
		DefaultRealm: entry.RealmCN,
		APIKeys: []entry.APIKey{
			{ID: "k-cn", Name: "CN", Key: cnSecret, Realm: entry.RealmCN, Enabled: true},
			{ID: "k-gl", Name: "GL", Key: glSecret, Realm: entry.RealmGlobal, Enabled: true},
			{ID: "k-unbound", Name: "Unbound", Key: unboundSecret, Realm: "", Enabled: true},
			{ID: "k-off", Name: "Off", Key: offSecret, Realm: entry.RealmCN, Enabled: false},
			{ID: "k-dead", Name: "Dead", Key: "", Realm: entry.RealmCN, Enabled: false, DeletedAt: "2026-01-02T00:00:00Z"},
		},
	})
	p := New(Config{Version: "test", APIKey: admin, Live: live, Pool: pool.New("")})

	// 入口密钥不能访问校验接口；管理密钥可以。
	if code, _, _ := keysPanelReq(t, p, cnSecret, http.MethodPost, "/panel/api/gateway/keys/k-cn/verify", ""); code != http.StatusUnauthorized {
		t.Fatalf("入口密钥访问 verify 应 401，got %d", code)
	}

	code, out, raw := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/k-cn/verify", "")
	if code != 200 || out["effective"] != true || out["effective_realm"] != "cn" ||
		out["realm_source"] != "key" || out["bound_realm"] != "cn" ||
		out["in_live"] != true || out["in_registry"] != true || out["reason"] != "" {
		t.Fatalf("k-cn verify 结果不对：code=%d out=%+v raw=%s", code, out, raw)
	}
	if strings.Contains(string(raw), cnSecret) || strings.Contains(string(raw), admin) {
		t.Fatalf("verify 响应泄露密钥明文：%s", raw)
	}

	_, out, _ = keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/k-unbound/verify", "")
	if out["effective"] != true || out["effective_realm"] != "cn" || out["realm_source"] != "default" {
		t.Fatalf("未绑定域密钥应按默认域 cn 生效：%+v", out)
	}
	// 默认域热切换后，校验结果立即反映新的实际落域。
	snap := live.Load()
	snap.DefaultRealm = entry.RealmGlobal
	live.Store(snap)
	_, out, _ = keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/k-unbound/verify", "")
	if out["effective"] != true || out["effective_realm"] != "global" || out["realm_source"] != "default" {
		t.Fatalf("默认域切换后校验应反映 global：%+v", out)
	}

	_, out, _ = keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/k-off/verify", "")
	if out["effective"] != false || !strings.Contains(out["reason"].(string), "停用") {
		t.Fatalf("停用密钥应校验为未生效并给出原因：%+v", out)
	}

	if code, _, _ := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/k-dead/verify", ""); code != http.StatusNotFound {
		t.Fatalf("软删除密钥 verify 应 404，got %d", code)
	}
	if code, _, _ := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/missing/verify", ""); code != http.StatusNotFound {
		t.Fatalf("不存在密钥 verify 应 404，got %d", code)
	}
	_, adminVerify, _ := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys/__admin__/verify", "")
	if adminVerify["effective"] != true || adminVerify["effective_realm"] != "global" || adminVerify["realm_source"] != "default" {
		t.Fatalf("管理密钥 verify 应生效并跟随当前默认域 global：%+v", adminVerify)
	}

	// 列表每行带 verify 摘要，页面首屏即可显示是否生效；响应仍不含明文。
	_, listOut, listRaw := keysPanelReq(t, p, admin, http.MethodGet, "/panel/api/gateway/keys", "")
	if strings.Contains(string(listRaw), cnSecret) || strings.Contains(string(listRaw), glSecret) ||
		strings.Contains(string(listRaw), unboundSecret) || strings.Contains(string(listRaw), offSecret) {
		t.Fatalf("列表泄露明文：%s", listRaw)
	}
	rows := keysRows(t, listOut, "entry_keys")
	cnRow := findRow(rows, "k-cn")
	if cnRow == nil {
		t.Fatalf("列表缺少 k-cn：%+v", rows)
	}
	v, ok := cnRow["verify"].(map[string]any)
	if !ok || v["effective"] != true || v["effective_realm"] != "cn" {
		t.Fatalf("列表行缺少生效校验摘要：%+v", cnRow)
	}
	offRow := findRow(rows, "k-off")
	ov, _ := offRow["verify"].(map[string]any)
	if ov == nil || ov["effective"] != false || ov["reason"] == "" {
		t.Fatalf("停用行校验摘要不对：%+v", offRow)
	}
}
