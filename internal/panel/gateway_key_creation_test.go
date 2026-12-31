package panel

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
)

var generatedEntryKeyRE = regexp.MustCompile(`^sk-[0-9a-f]{48}$`)

// TestGatewayKeyCreateRandomPlaintextOnce 新建对外 API Key 默认后端加密随机生成；
// 仅创建响应返回一次明文，列表/校验/更新响应都不含明文。
func TestGatewayKeyCreateRandomPlaintextOnce(t *testing.T) {
	const admin = "sk-admin-create-secret-123456"
	live := livecfg.New(livecfg.Snapshot{
		APIKey: admin, DefaultRealm: entry.RealmCN,
		APIKeys: []entry.APIKey{{ID: "k-old", Name: "Old", Key: "sk-old-secret-123456", Realm: entry.RealmCN, Enabled: true}},
	})
	p := New(Config{
		Version: "test", APIKey: admin, Live: live, Pool: pool.New(""),
		SaveGatewayKeys: func(keys []entry.APIKey) error { return nil },
	})
	code, out, raw := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys",
		`{"name":"默认随机","realm":"global","enabled":true,"models":["glm-*"],"accounts":[],"max_concurrent":2,"daily_credit_limit":5}`)
	if code != 200 {
		t.Fatalf("新建失败：code=%d body=%s", code, raw)
	}
	plain, _ := out["plaintext"].(string)
	if !generatedEntryKeyRE.MatchString(plain) {
		t.Fatalf("后端应生成 sk-+48hex 明文：%q body=%s", plain, raw)
	}
	row, _ := out["key"].(map[string]any)
	if row == nil || row["name"] != "默认随机" || row["realm"] != "global" {
		t.Fatalf("创建响应缺少新密钥行：%+v", out)
	}
	id, _ := row["id"].(string)
	if id == "" || row["masked"] == plain || strings.Contains(row["masked"].(string), plain) {
		t.Fatalf("新密钥行应脱敏且带 id：%+v", row)
	}
	snap := live.Load()
	found := false
	for _, k := range snap.APIKeys {
		if k.ID == id {
			found = true
			if k.Key != plain || k.Realm != entry.RealmGlobal || !k.Enabled || k.MaxConcurrent != 2 || k.DailyCreditLimit != 5 {
				t.Fatalf("落 live 的新密钥与创建响应不一致：%+v", k)
			}
		}
		if k.ID == "k-old" && k.Key != "sk-old-secret-123456" {
			t.Fatalf("新建不应影响旧密钥：%+v", k)
		}
	}
	if !found {
		t.Fatalf("live 未加入新密钥：%+v", snap.APIKeys)
	}
	// 创建响应之后：列表、校验、切域更新均不再返回明文。
	for _, req := range []struct {
		method, path, body string
	}{
		{http.MethodGet, "/panel/api/gateway/keys", ""},
		{http.MethodPost, "/panel/api/gateway/keys/" + id + "/verify", ""},
		{http.MethodPatch, "/panel/api/gateway/keys/" + id, `{"realm":"cn","name":"改名"}`},
		{http.MethodPatch, "/panel/api/gateway/keys/" + id, `{"realm":"global"}`},
	} {
		code, _, body := keysPanelReq(t, p, admin, req.method, req.path, req.body)
		if code != 200 {
			t.Fatalf("%s %s 失败：code=%d body=%s", req.method, req.path, code, body)
		}
		if strings.Contains(string(body), plain) {
			t.Fatalf("%s %s 不应返回一次性明文：%s", req.method, req.path, body)
		}
		if strings.Contains(string(body), "plaintext") {
			t.Fatalf("%s %s 不应包含 plaintext 字段：%s", req.method, req.path, body)
		}
	}
}

// TestGatewayKeyBulkCreateRandomPlaintexts 推荐生成批量创建可缺省 key，由后端分别随机生成；
// 仅批量创建响应返回 plaintexts 映射，之后各自可独立切换绑定域。
func TestGatewayKeyBulkCreateRandomPlaintexts(t *testing.T) {
	const admin = "sk-admin-bulk-secret-123456"
	live := livecfg.New(livecfg.Snapshot{APIKey: admin, DefaultRealm: entry.RealmCN})
	p := New(Config{
		Version: "test", APIKey: admin, Live: live, Pool: pool.New(""),
		SaveGatewayKeys: func(keys []entry.APIKey) error { return nil },
	})
	code, out, raw := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys",
		`{"keys":[{"name":"推荐·国内版 CN","realm":"cn","enabled":true},{"name":"推荐·国际版 Global","realm":"global","enabled":true}]}`)
	if code != 200 {
		t.Fatalf("批量新建失败：code=%d body=%s", code, raw)
	}
	pts, _ := out["plaintexts"].(map[string]any)
	if len(pts) != 2 {
		t.Fatalf("批量创建应为两把新密钥返回 plaintexts：%+v", out["plaintexts"])
	}
	rows := keysRows(t, out, "entry_keys")
	var cnID, glID string
	for _, r := range rows {
		if r["realm"] == "cn" {
			cnID, _ = r["id"].(string)
		} else if r["realm"] == "global" {
			glID, _ = r["id"].(string)
		}
	}
	if cnID == "" || glID == "" || cnID == glID {
		t.Fatalf("批量创建应得到 cn/global 两把不同密钥：%+v", rows)
	}
	cnPlain, _ := pts[cnID].(string)
	glPlain, _ := pts[glID].(string)
	if !generatedEntryKeyRE.MatchString(cnPlain) || !generatedEntryKeyRE.MatchString(glPlain) || cnPlain == glPlain {
		t.Fatalf("批量明文应各自随机且格式正确：%q / %q", cnPlain, glPlain)
	}
	// 列表不应含明文。
	_, listOut, listRaw := keysPanelReq(t, p, admin, http.MethodGet, "/panel/api/gateway/keys", "")
	if strings.Contains(string(listRaw), cnPlain) || strings.Contains(string(listRaw), glPlain) {
		t.Fatalf("列表不应含批量明文：%s", listRaw)
	}
	if len(keysRows(t, listOut, "entry_keys")) != 2 {
		t.Fatalf("列表应含两把密钥：%+v", listOut["entry_keys"])
	}
	// 两把密钥之后仍可各自切换绑定域，且切换不影响另一把。

	// 取旧明文用于确认切换不动明文。
	snap := live.Load()
	before := map[string]string{}
	for _, k := range snap.APIKeys {
		before[k.ID] = k.Key
	}
	code, out, raw = keysPanelReq(t, p, admin, http.MethodPatch, "/panel/api/gateway/keys/"+cnID, `{"realm":"global"}`)
	if code != 200 {
		t.Fatalf("推荐密钥切域失败：code=%d body=%s", code, raw)
	}
	if strings.Contains(string(raw), cnPlain) || strings.Contains(string(raw), glPlain) {
		t.Fatalf("切域响应不应含明文：%s", raw)
	}
	rows = keysRows(t, out, "entry_keys")
	cnRow, glRow := findRow(rows, cnID), findRow(rows, glID)
	if cnRow["realm"] != "global" || glRow["realm"] != "global" || glRow["name"] != "推荐·国际版 Global" {
		t.Fatalf("切 cn 绑定域不应影响另一把：cn=%+v gl=%+v", cnRow, glRow)
	}
	for _, k := range live.Load().APIKeys {
		if k.Key != before[k.ID] {
			t.Fatalf("切绑定域不应改明文：%s %q -> %q", k.ID, before[k.ID], k.Key)
		}
	}
	// 批量 upsert 已有密钥不应返回其明文。
	code, out, raw = keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys",
		`{"keys":[{"id":"`+glID+`","name":"改名"}]}`)
	if code != 200 {
		t.Fatalf("批量改名失败：code=%d body=%s", code, raw)
	}
	if _, has := out["plaintexts"]; has {
		t.Fatalf("仅更新已有密钥不应返回 plaintexts：%s", raw)
	}
	if strings.Contains(string(raw), glPlain) || strings.Contains(string(raw), cnPlain) {
		t.Fatalf("更新已有密钥不应返回明文：%s", raw)
	}
}

// TestGatewayKeyCreateManualSecretStillWorks 手工指定密钥仍可用。
func TestGatewayKeyCreateManualSecretStillWorks(t *testing.T) {
	const admin = "sk-admin-manual-secret-123456"
	const manual = "sk-manual-specified-secret-123456"
	live := livecfg.New(livecfg.Snapshot{APIKey: admin, DefaultRealm: entry.RealmCN})
	p := New(Config{
		Version: "test", APIKey: admin, Live: live, Pool: pool.New(""),
		SaveGatewayKeys: func(keys []entry.APIKey) error { return nil },
	})
	code, out, raw := keysPanelReq(t, p, admin, http.MethodPost, "/panel/api/gateway/keys",
		`{"name":"手工","key":"`+manual+`","realm":"cn"}`)
	if code != 200 {
		t.Fatalf("手工密钥创建失败：code=%d body=%s", code, raw)
	}
	if live.Load().APIKeys[0].Key != manual {
		t.Fatalf("手工密钥未保存：%+v", live.Load().APIKeys)
	}
	if out["plaintext"] != manual {
		t.Fatalf("手工创建响应可返回一次明文，got %q", out["plaintext"])
	}
}
