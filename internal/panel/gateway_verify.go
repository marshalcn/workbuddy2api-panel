// gateway_verify.go 入口密钥「配置是否生效」校验（#20）：
// 不触达上游、不扣费，仅用当前 live 配置快照模拟一次入口密钥鉴权与入口域解析，
// 报告密钥是否在运行期配置/注册表中、启用状态、绑定域与实际落域及失败原因。
// 响应与列表 verify 字段都不包含密钥原文。
package panel

import (
	"net/http"
	"strings"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
)

func findLiveKeyInList(keys []entry.APIKey, id string) (entry.APIKey, bool) {
	for _, k := range keys {
		if k.ID == id && !k.Deleted() {
			return k, true
		}
	}
	return entry.APIKey{}, false
}

func normalizedRealmOrEmpty(raw string) string {
	r, err := entry.CanonicalRealm(raw)
	if err != nil {
		return ""
	}
	return r
}

// gatewayKeyVerifyResult 校验单个入口密钥在当前运行期快照中的生效状态。
func (p *Panel) gatewayKeyVerifyResult(k entry.APIKey) map[string]any {
	bound := normalizedRealmOrEmpty(k.Realm)
	defaultRealm := normalizedRealmOrEmpty(p.gatewayDefaultRealmValue())
	if defaultRealm == "" {
		defaultRealm = entry.RealmCN
	}
	out := map[string]any{
		"ok":              true,
		"id":              k.ID,
		"name":            k.Name,
		"enabled":         k.Enabled,
		"bound_realm":     bound,
		"default_realm":   defaultRealm,
		"effective":       false,
		"effective_realm": "",
		"realm_source":    "",
		"in_config":       true,
		"in_live":         false,
		"in_registry":     false,
		"reason":          "",
		"checked_at":      time.Now().UTC().Format(time.RFC3339),
	}
	if p == nil || p.cfg.Live == nil {
		out["reason"] = "当前未接入运行期配置快照，无法校验生效状态"
		return out
	}
	snap := p.cfg.Live.Load()
	if liveDefault := normalizedRealmOrEmpty(snap.DefaultRealm); liveDefault != "" {
		defaultRealm = liveDefault
		out["default_realm"] = defaultRealm
	}
	liveKey, inLive := findLiveKeyInList(snap.APIKeys, k.ID)
	out["in_live"] = inLive
	if !k.Enabled {
		out["reason"] = "入口密钥已停用"
		return out
	}
	if strings.TrimSpace(k.Key) == "" {
		out["reason"] = "密钥原文为空，无法参与鉴权"
		return out
	}
	if !inLive {
		out["reason"] = "未在当前运行期配置快照中生效"
		return out
	}
	if !liveKey.Enabled {
		out["reason"] = "运行期配置中该密钥处于停用状态"
		return out
	}
	if liveKey.Key != k.Key {
		out["reason"] = "运行期密钥原文与当前配置不一致"
		return out
	}
	matched, ok := snap.LookupEntryKey(k.Key)
	out["in_registry"] = ok
	if !ok {
		out["reason"] = "未进入当前运行期鉴权注册表（可能已停用或密钥无效）"
		return out
	}
	if matched.ID != k.ID {
		out["reason"] = "密钥命中了其他入口条目（" + matched.ID + "）"
		return out
	}
	resolved, err := entry.ResolveEntry(entry.EntryInput{
		KeyRealm:     matched.Realm,
		DefaultRealm: snap.DefaultRealm,
	})
	if err != nil {
		out["reason"] = "入口域解析失败：" + err.Error()
		return out
	}
	out["effective"] = true
	out["effective_realm"] = resolved.Realm
	out["realm_source"] = string(resolved.Source)
	out["bound_realm"] = normalizedRealmOrEmpty(matched.Realm)
	out["reason"] = ""
	return out
}

// gatewayAdminVerifyResult 校验管理密钥在当前 live 快照中的生效状态：
// 明文必须是当前运行期管理密钥；绑定域空则跟随默认域；不触达上游。
func (p *Panel) gatewayAdminVerifyResult(admin string) map[string]any {
	defaultRealm := normalizedRealmOrEmpty(p.gatewayDefaultRealmValue())
	if defaultRealm == "" {
		defaultRealm = entry.RealmCN
	}
	bound := normalizedRealmOrEmpty(p.gatewayAdminRealmValue())
	out := map[string]any{
		"ok":              true,
		"id":              gatewayAdminKeyID,
		"name":            "管理密钥",
		"enabled":         true,
		"bound_realm":     bound,
		"default_realm":   defaultRealm,
		"effective":       false,
		"effective_realm": "",
		"realm_source":    "",
		"in_config":       strings.TrimSpace(admin) != "",
		"in_live":         false,
		"in_registry":     false,
		"reason":          "",
		"checked_at":      time.Now().UTC().Format(time.RFC3339),
	}
	if p == nil || p.cfg.Live == nil {
		out["reason"] = "当前未接入运行期配置快照，无法校验生效状态"
		return out
	}
	snap := p.cfg.Live.Load()
	if liveDefault := normalizedRealmOrEmpty(snap.DefaultRealm); liveDefault != "" {
		defaultRealm = liveDefault
		out["default_realm"] = defaultRealm
	}
	bound = normalizedRealmOrEmpty(snap.AdminRealm)
	out["bound_realm"] = bound
	liveAdmin := strings.TrimSpace(snap.APIKey)
	inLive := liveAdmin != "" && strings.TrimSpace(admin) != "" && liveAdmin == strings.TrimSpace(admin)
	out["in_live"] = inLive
	out["in_registry"] = inLive
	if !out["in_config"].(bool) {
		out["reason"] = "尚未配置管理密钥"
		return out
	}
	if !inLive {
		out["reason"] = "当前运行期管理密钥与配置不一致"
		return out
	}
	resolved, err := entry.ResolveEntry(entry.EntryInput{
		KeyRealm:     bound,
		DefaultRealm: snap.DefaultRealm,
	})
	if err != nil {
		out["reason"] = "入口域解析失败：" + err.Error()
		return out
	}
	out["effective"] = true
	out["effective_realm"] = resolved.Realm
	out["realm_source"] = string(resolved.Source)
	out["reason"] = ""
	return out
}

// verifyGatewayKey POST /panel/api/gateway/keys/{id}/verify
func (p *Panel) verifyGatewayKey(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "缺少密钥 id")
		return
	}
	if strings.EqualFold(id, gatewayAdminKeyID) {
		admin := p.gatewayAdminKey()
		if admin == "" {
			writeErr(w, http.StatusNotFound, "尚未配置管理密钥")
			return
		}
		writeJSON(w, http.StatusOK, p.gatewayAdminVerifyResult(admin))
		return
	}
	if isGatewayAdminReservedID(id) {
		writeErr(w, http.StatusBadRequest, "管理密钥请使用管理密钥行校验")
		return
	}
	all := p.allGatewayKeys()
	idx := findLiveKeyIndex(all, id)
	if idx < 0 {
		if hasDeletedKeyID(all, id) {
			writeErr(w, http.StatusNotFound, "密钥已软删除，无法校验")
		} else {
			writeErr(w, http.StatusNotFound, "未找到密钥 "+id)
		}
		return
	}
	writeJSON(w, http.StatusOK, p.gatewayKeyVerifyResult(all[idx]))
}
