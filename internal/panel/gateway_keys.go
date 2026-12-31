// gateway_keys.go 面板入口密钥管理 API（#11）：列表脱敏、创建/半更新、软删除、
// 显式 reveal。密钥原文只允许出现在创建请求（可选人工指定）与 reveal 响应中，
// 不写日志/归档；所有落盘复用 main 注入的网关配置保存路径（原子替换、未知键保留）。
package panel

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
)

const gatewayAdminKeyID = "__admin__"

var errGatewayKeysUnavailable = errors.New("gateway keys api not available")

var gatewayAdminReservedIDs = map[string]bool{
	gatewayAdminKeyID: true,
	"admin":           true,
	"management":      true,
	"master":          true,
	"_admin":          true,
}

func isGatewayAdminReservedID(id string) bool {
	return gatewayAdminReservedIDs[strings.ToLower(strings.TrimSpace(id))]
}

func maskGatewayKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if len(raw) <= 8 {
		return strings.Repeat("*", len(raw))
	}
	return raw[:4] + strings.Repeat("*", 6) + raw[len(raw)-4:]
}

func gatewayKeyRow(k entry.APIKey, isAdmin bool) map[string]any {
	masked := maskGatewayKey(k.Key)
	row := map[string]any{
		"id":                 k.ID,
		"name":               k.Name,
		"realm":              k.Realm,
		"enabled":            k.Enabled,
		"masked":             masked,
		"key_masked":         masked,
		"models":             nonNilStrings(k.Models),
		"accounts":           nonNilStrings(k.Accounts),
		"max_concurrent":     k.MaxConcurrent,
		"daily_credit_limit": k.DailyCreditLimit,
		"created_at":         k.CreatedAt,
		"deleted_at":         k.DeletedAt,
		"is_admin":           isAdmin,
		"management":         isAdmin,
		"deletable":          !isAdmin && !k.Deleted(),
	}
	if isAdmin {
		row["role"] = "admin"
	} else if k.Deleted() {
		row["role"] = "deleted"
	} else {
		row["role"] = "entry"
	}
	return row
}

func (p *Panel) gatewayAdminRow(admin string) map[string]any {
	realm := p.gatewayAdminRealmValue()
	row := gatewayKeyRow(entry.APIKey{
		ID: gatewayAdminKeyID, Name: "管理密钥", Key: admin, Realm: realm, Enabled: true,
	}, true)
	row["realm"] = realm
	row["verify"] = p.gatewayAdminVerifyResult(admin)
	return row
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return append([]string(nil), in...)
}

// allGatewayKeys 返回配置中的全部入口密钥条目（含软删除元数据）。
func (p *Panel) allGatewayKeys() []entry.APIKey {
	if p != nil && p.cfg.Live != nil {
		return entry.CloneKeys(p.cfg.Live.Load().APIKeys)
	}
	if p != nil && p.cfg.LoadConfig != nil {
		if cfg, err := p.cfg.LoadConfig(); err == nil && cfg != nil {
			if root, err := configRootMap(cfg); err == nil {
				raw, _ := json.Marshal(sectionMap(root, "gateway")["api_keys"])
				var keys []entry.APIKey
				if json.Unmarshal(raw, &keys) == nil {
					return keys
				}
			}
		}
	}
	return nil
}

func (p *Panel) gatewayKeysPayload() map[string]any {
	all := p.allGatewayKeys()
	keys := make([]map[string]any, 0, len(all))
	entryKeys := make([]map[string]any, 0, len(all))
	deleted := make([]map[string]any, 0)
	admin := p.gatewayAdminKey()
	if admin != "" {
		keys = append(keys, p.gatewayAdminRow(admin))
	}
	for _, k := range all {
		if k.Deleted() {
			deleted = append(deleted, map[string]any{
				"id":         k.ID,
				"name":       k.Name,
				"realm":      k.Realm,
				"created_at": k.CreatedAt,
				"deleted_at": k.DeletedAt,
				"deleted":    true,
				"is_admin":   false,
			})
			continue
		}
		row := gatewayKeyRow(k, false)
		row["verify"] = p.gatewayKeyVerifyResult(k)
		keys = append(keys, row)
		entryKeys = append(entryKeys, row)
	}
	out := map[string]any{
		"ok":           true,
		"keys":         keys,
		"entry_keys":   entryKeys,
		"deleted_keys": deleted,
	}
	if admin != "" {
		ar := p.gatewayAdminRow(admin)
		out["admin_key"] = ar
		out["management_key"] = ar
	} else {
		out["admin_key"] = nil
		out["management_key"] = nil
	}
	return out
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func randomEntryID(existing map[string]bool) (string, error) {
	for i := 0; i < 20; i++ {
		hexPart, err := randomHex(6)
		if err != nil {
			return "", err
		}
		id := "key-" + hexPart
		if !existing[id] && !isGatewayAdminReservedID(id) {
			return id, nil
		}
	}
	return "", errors.New("无法生成唯一密钥 ID")
}

func randomEntrySecret() (string, error) {
	hexPart, err := randomHex(24)
	if err != nil {
		return "", err
	}
	return "sk-" + hexPart, nil
}

type gatewayKeyPatch struct {
	ID               *string   `json:"id"`
	Name             *string   `json:"name"`
	Key              *string   `json:"key"`
	Realm            *string   `json:"realm"`
	Enabled          *bool     `json:"enabled"`
	Models           *[]string `json:"models"`
	Accounts         *[]string `json:"accounts"`
	MaxConcurrent    *int      `json:"max_concurrent"`
	DailyCreditLimit *float64  `json:"daily_credit_limit"`
}

type gatewayKeysBulk struct {
	Keys       []gatewayKeyPatch `json:"keys"`
	DeletedIDs []string          `json:"deleted_ids"`
	DeleteIDs  []string          `json:"delete_ids"`
}

// applyGatewayKeyPatch 把半更新字段合并到现有条目；未提交（指针为 nil）的字段保留原值。
func applyGatewayKeyPatch(k *entry.APIKey, patch gatewayKeyPatch, isNew bool) {
	if patch.Name != nil {
		k.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.Key != nil {
		if v := strings.TrimSpace(*patch.Key); v != "" {
			k.Key = v
		}
	}
	if patch.Realm != nil {
		raw := strings.TrimSpace(*patch.Realm)
		if raw == "" {
			k.Realm = ""
		} else if r, err := entry.CanonicalRealm(raw); err == nil {
			k.Realm = r
		} else {
			// 保留非法原值，交给 NormalizeKeys 统一报明确错误。
			k.Realm = raw
		}
	}
	if patch.Enabled != nil {
		k.Enabled = *patch.Enabled
	}
	if patch.Models != nil {
		k.Models = append([]string(nil), (*patch.Models)...)
	}
	if patch.Accounts != nil {
		k.Accounts = append([]string(nil), (*patch.Accounts)...)
	}
	if patch.MaxConcurrent != nil {
		k.MaxConcurrent = *patch.MaxConcurrent
	}
	if patch.DailyCreditLimit != nil {
		k.DailyCreditLimit = *patch.DailyCreditLimit
	}
	if isNew && k.CreatedAt == "" {
		k.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
}

func (p *Panel) persistGatewayKeys(keys []entry.APIKey) error {
	if p.cfg.SaveGatewayKeys != nil {
		return p.cfg.SaveGatewayKeys(keys)
	}
	if p.cfg.LoadConfig != nil && p.cfg.SaveConfig != nil {
		cfg, err := p.cfg.LoadConfig()
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}
		root, err := configRootMap(cfg)
		if err != nil {
			return fmt.Errorf("parse config: %w", err)
		}
		gw := sectionMap(root, "gateway")
		gw["api_keys"] = keys
		root["gateway"] = gw
		body, err := json.Marshal(root)
		if err != nil {
			return fmt.Errorf("marshal config: %w", err)
		}
		if _, err := p.cfg.SaveConfig(body); err != nil {
			return err
		}
		return nil
	}
	return errGatewayKeysUnavailable
}

func (p *Panel) applyGatewayKeysToLive(keys []entry.APIKey) {
	if p == nil || p.cfg.Live == nil {
		return
	}
	snap := p.cfg.Live.Load()
	snap.APIKeys = entry.CloneKeys(keys)
	snap.EntryRegistry = entry.NewRegistry(snap.APIKeys)
	p.cfg.Live.Store(snap)
}

// validateGatewayKeys 在落盘前统一校验：保留软删除条目允许空 key；重复 id/key、
// 与管理员密钥冲突、非法域/限额都由 entry.NormalizeKeys 报清晰错误。
func (p *Panel) validateGatewayKeys(all []entry.APIKey) ([]entry.APIKey, error) {
	admin := p.gatewayAdminKey()
	// 先拒绝占用保留管理员 id。
	for _, k := range all {
		id := strings.TrimSpace(k.ID)
		if !k.Deleted() && isGatewayAdminReservedID(id) {
			return nil, fmt.Errorf("密钥 id %q 为管理密钥保留标识，不能使用", id)
		}
		if k.Deleted() && strings.EqualFold(id, gatewayAdminKeyID) {
			return nil, fmt.Errorf("管理密钥不能软删除")
		}
	}
	normalized, err := entry.NormalizeKeys(all)
	if err != nil {
		return nil, err
	}
	for _, k := range normalized {
		if !k.Deleted() && admin != "" && k.Key == admin {
			return nil, fmt.Errorf("密钥 %q 与管理密钥重复（入口密钥不能复用管理密钥）", k.ID)
		}
	}
	return normalized, nil
}

func (p *Panel) writeKeyValidation(w http.ResponseWriter, err error) {
	if errors.Is(err, errGatewayKeysUnavailable) {
		writeErr(w, http.StatusNotImplemented, err.Error())
		return
	}
	writeErr(w, http.StatusBadRequest, err.Error())
}

func (p *Panel) persistAndApplyKeys(w http.ResponseWriter, keys []entry.APIKey) bool {
	normalized, err := p.validateGatewayKeys(keys)
	if err != nil {
		p.writeKeyValidation(w, err)
		return false
	}
	if err := p.persistGatewayKeys(normalized); err != nil {
		if errors.Is(err, errGatewayKeysUnavailable) {
			writeErr(w, http.StatusNotImplemented, err.Error())
		} else {
			writeErr(w, http.StatusInternalServerError, "save gateway keys failed: "+err.Error())
		}
		return false
	}
	p.applyGatewayKeysToLive(normalized)
	return true
}

// listGatewayKeys GET /panel/api/gateway/keys
func (p *Panel) listGatewayKeys(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, p.gatewayKeysPayload())
}

func allKeyIDs(keys []entry.APIKey) map[string]bool {
	out := map[string]bool{}
	for _, k := range keys {
		if id := strings.TrimSpace(k.ID); id != "" {
			out[id] = true
		}
	}
	return out
}

func findLiveKeyIndex(keys []entry.APIKey, id string) int {
	for i := range keys {
		if strings.TrimSpace(keys[i].ID) == id && !keys[i].Deleted() {
			return i
		}
	}
	return -1
}

func hasDeletedKeyID(keys []entry.APIKey, id string) bool {
	for _, k := range keys {
		if strings.TrimSpace(k.ID) == id && k.Deleted() {
			return true
		}
	}
	return false
}

// applySingleKeyPatch 把单条 patch 合并进 all：id 命中且 allowExisting 时半更新，
// 否则创建（单条 POST 新建不允许复用已有 id）。返回实际生效的密钥 id。
// 返回 (实际 id, 新建时的一次性明文, error)；更新已有条目时第二个返回值为空，
// 调用方只允许在创建响应里把明文返回给前端一次。
func (p *Panel) applySingleKeyPatch(all *[]entry.APIKey, patch gatewayKeyPatch, forcedID string, allowExisting bool) (string, string, error) {
	id := strings.TrimSpace(forcedID)
	if id == "" && patch.ID != nil {
		id = strings.TrimSpace(*patch.ID)
	}
	if id != "" && isGatewayAdminReservedID(id) {
		return "", "", fmt.Errorf("管理密钥不能通过入口密钥 API 修改或删除")
	}
	if id != "" {
		if idx := findLiveKeyIndex(*all, id); idx >= 0 {
			if !allowExisting {
				return "", "", fmt.Errorf("密钥 id %q 已存在（重复 id）", id)
			}
			applyGatewayKeyPatch(&(*all)[idx], patch, false)
			return id, "", nil
		}
		if hasDeletedKeyID(*all, id) {
			return "", "", fmt.Errorf("密钥 id %q 已软删除，不能复用", id)
		}
	} else {
		gen, err := randomEntryID(allKeyIDs(*all))
		if err != nil {
			return "", "", err
		}
		id = gen
	}
	k := entry.APIKey{ID: id, Enabled: true}
	if patch.Enabled != nil {
		k.Enabled = *patch.Enabled
	}
	if patch.Key == nil || strings.TrimSpace(*patch.Key) == "" {
		secret, err := randomEntrySecret()
		if err != nil {
			return "", "", err
		}
		k.Key = secret
		if patch.Key != nil {
			// 显式空串在新建时按「默认随机生成」处理（不把空密钥写进配置）。
			patch.Key = nil
		}
	}
	applyGatewayKeyPatch(&k, patch, true)
	*all = append(*all, k)
	return id, k.Key, nil
}

func (p *Panel) softDeleteKey(all *[]entry.APIKey, id string) error {
	id = strings.TrimSpace(id)
	if isGatewayAdminReservedID(id) {
		return fmt.Errorf("管理密钥不可删除")
	}
	if idx := findLiveKeyIndex(*all, id); idx >= 0 {
		k := &(*all)[idx]
		k.Key = "" // 密钥原文立即抹除，永不再能认证
		k.Enabled = false
		if strings.TrimSpace(k.DeletedAt) == "" {
			k.DeletedAt = time.Now().UTC().Format(time.RFC3339)
		}
		return nil
	}
	if hasDeletedKeyID(*all, id) {
		return nil
	}
	return fmt.Errorf("未找到密钥 %q", id)
}

// checkPatchListDuplicates 拒绝同一请求里重复出现的 id / 非空 key（必须报错且不落盘）。
func checkPatchListDuplicates(patches []gatewayKeyPatch) error {
	seenID := map[string]bool{}
	seenKey := map[string]bool{}
	for _, patch := range patches {
		if patch.ID != nil {
			id := strings.TrimSpace(*patch.ID)
			if id != "" {
				if isGatewayAdminReservedID(id) {
					return fmt.Errorf("管理密钥不能通过入口密钥 API 修改或删除")
				}
				if seenID[id] {
					return fmt.Errorf("重复 id：%q", id)
				}
				seenID[id] = true
			}
		}
		if patch.Key != nil {
			key := strings.TrimSpace(*patch.Key)
			if key != "" {
				if seenKey[key] {
					return fmt.Errorf("重复 key（同一请求内出现多次）")
				}
				seenKey[key] = true
			}
		}
	}
	return nil
}

// createOrSaveGatewayKeys POST /panel/api/gateway/keys
// 支持三种形态：单条新建（平铺对象）、批量 upsert（{"keys":[...],"deleted_ids":[...]}）、
// JSON 数组（等价于 keys 列表）。缺省未提交字段保留；只有显式 deleted_ids 才软删除。
func (p *Panel) createOrSaveGatewayKeys(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		writeErr(w, http.StatusBadRequest, "请求体不能为空")
		return
	}
	all := p.allGatewayKeys()

	// 批量数组形态。
	if strings.HasPrefix(trimmed, "[") {
		var patches []gatewayKeyPatch
		if err := json.Unmarshal([]byte(trimmed), &patches); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if err := checkPatchListDuplicates(patches); err != nil {
			p.writeKeyValidation(w, err)
			return
		}
		createdSecrets := map[string]string{}
		for _, patch := range patches {
			id, createdSecret, err := p.applySingleKeyPatch(&all, patch, "", true)
			if err != nil {
				p.writeKeyValidation(w, err)
				return
			}
			if createdSecret != "" {
				createdSecrets[id] = createdSecret
			}
		}
		if !p.persistAndApplyKeys(w, all) {
			return
		}
		out := p.gatewayKeysPayload()
		if len(createdSecrets) > 0 {
			out["plaintexts"] = createdSecrets
		}
		writeJSON(w, http.StatusOK, out)
		return
	}

	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &probe); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if _, isBulk := probe["keys"]; isBulk {
		var bulk gatewayKeysBulk
		if err := json.Unmarshal([]byte(trimmed), &bulk); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if err := checkPatchListDuplicates(bulk.Keys); err != nil {
			p.writeKeyValidation(w, err)
			return
		}
		createdSecrets := map[string]string{}
		for _, patch := range bulk.Keys {
			id, createdSecret, err := p.applySingleKeyPatch(&all, patch, "", true)
			if err != nil {
				p.writeKeyValidation(w, err)
				return
			}
			if createdSecret != "" {
				createdSecrets[id] = createdSecret
			}
		}
		ids := append(append([]string(nil), bulk.DeletedIDs...), bulk.DeleteIDs...)
		for _, id := range ids {
			if err := p.softDeleteKey(&all, id); err != nil {
				p.writeKeyValidation(w, err)
				return
			}
		}
		if !p.persistAndApplyKeys(w, all) {
			return
		}
		out := p.gatewayKeysPayload()
		if len(createdSecrets) > 0 {
			out["plaintexts"] = createdSecrets
		}
		writeJSON(w, http.StatusOK, out)
		return
	}

	// 单条创建（可带 id；若 id 命中现有 live 条目则按半更新语义处理）。
	var patch gatewayKeyPatch
	if err := json.Unmarshal([]byte(trimmed), &patch); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	affectedID, createdSecret, err := p.applySingleKeyPatch(&all, patch, "", false)
	if err != nil {
		p.writeKeyValidation(w, err)
		return
	}
	if !p.persistAndApplyKeys(w, all) {
		return
	}
	out := p.gatewayKeysPayload()
	for _, row := range out["entry_keys"].([]map[string]any) {
		if row["id"] == affectedID {
			out["key"] = row
			break
		}
	}
	if createdSecret != "" {
		out["plaintext"] = createdSecret
	}
	writeJSON(w, http.StatusOK, out)
}

// updateGatewayKey PUT/PATCH /panel/api/gateway/keys/{id}
func (p *Panel) updateGatewayKey(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "缺少密钥 id")
		return
	}
	if isGatewayAdminReservedID(id) {
		if !strings.EqualFold(id, gatewayAdminKeyID) {
			writeErr(w, http.StatusBadRequest, "管理密钥不能通过入口密钥 API 修改或删除")
			return
		}
		p.updateGatewayAdminRealm(w, r)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	var patch gatewayKeyPatch
	if err := json.Unmarshal(raw, &patch); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	all := p.allGatewayKeys()
	if findLiveKeyIndex(all, id) < 0 {
		writeErr(w, http.StatusNotFound, "未找到密钥 "+id)
		return
	}
	if _, _, err := p.applySingleKeyPatch(&all, patch, id, true); err != nil {
		p.writeKeyValidation(w, err)
		return
	}
	if !p.persistAndApplyKeys(w, all) {
		return
	}
	out := p.gatewayKeysPayload()
	for _, row := range out["entry_keys"].([]map[string]any) {
		if row["id"] == id {
			out["key"] = row
			break
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// updateGatewayAdminRealm PATCH /panel/api/gateway/keys/__admin__：
// 只允许修改管理密钥绑定域；明文、名称、启停、限制与删除仍走既有配置/拒绝路径。
func (p *Panel) updateGatewayAdminRealm(w http.ResponseWriter, r *http.Request) {
	if p.gatewayAdminKey() == "" {
		writeErr(w, http.StatusBadRequest, "尚未配置管理密钥")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if len(fields) != 1 {
		writeErr(w, http.StatusBadRequest, "管理密钥只允许修改绑定域 realm")
		return
	}
	realmRaw, ok := fields["realm"]
	if !ok {
		writeErr(w, http.StatusBadRequest, "管理密钥只允许修改绑定域 realm")
		return
	}
	var rawRealm string
	if err := json.Unmarshal(realmRaw, &rawRealm); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_realm: realm 必须是字符串")
		return
	}
	realm := ""
	if trimmed := strings.TrimSpace(rawRealm); trimmed != "" {
		normalized, err := entry.CanonicalRealm(trimmed)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		realm = normalized
	}
	// 持久化：优先注入回调；否则复用既有 LoadConfig/SaveConfig 路径。
	if p.cfg.SetGatewayAdminRealm != nil {
		if err := p.cfg.SetGatewayAdminRealm(realm); err != nil {
			writeErr(w, http.StatusInternalServerError, "admin_realm save failed: "+err.Error())
			return
		}
	} else if p.cfg.LoadConfig != nil && p.cfg.SaveConfig != nil {
		cfg, err := p.cfg.LoadConfig()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "load config: "+err.Error())
			return
		}
		root, err := configRootMap(cfg)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "parse config: "+err.Error())
			return
		}
		gw := sectionMap(root, "gateway")
		gw["admin_realm"] = realm
		root["gateway"] = gw
		body, err := json.Marshal(root)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "marshal config: "+err.Error())
			return
		}
		if _, err := p.cfg.SaveConfig(body); err != nil {
			writeErr(w, http.StatusInternalServerError, "admin_realm save failed: "+err.Error())
			return
		}
	} else {
		writeErr(w, http.StatusNotImplemented, "gateway admin realm API not available")
		return
	}
	// 写盘成功后才更新 live；只改管理密钥绑定域，其余热配置字段保持不变。
	if p.cfg.Live != nil {
		snap := p.cfg.Live.Load()
		snap.AdminRealm = realm
		p.cfg.Live.Store(snap)
	}
	out := p.gatewayKeysPayload()
	out["key"] = out["admin_key"]
	writeJSON(w, http.StatusOK, out)
}

// deleteGatewayKey DELETE /panel/api/gateway/keys/{id}：软删除，明文抹除，元数据保留。
func (p *Panel) deleteGatewayKey(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "缺少密钥 id")
		return
	}
	if isGatewayAdminReservedID(id) {
		writeErr(w, http.StatusBadRequest, "管理密钥不可删除")
		return
	}
	all := p.allGatewayKeys()
	if err := p.softDeleteKey(&all, id); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if !p.persistAndApplyKeys(w, all) {
		return
	}
	out := p.gatewayKeysPayload()
	out["deleted_id"] = id
	out["deleted"] = true
	writeJSON(w, http.StatusOK, out)
}

// revealGatewayKey POST /panel/api/gateway/keys/{id}/reveal：显式返回明文，
// 仅管理密钥可调用（面板鉴权层保证），响应禁止缓存，日志/归档不落明文。
func (p *Panel) revealGatewayKey(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "缺少密钥 id")
		return
	}
	if isGatewayAdminReservedID(id) {
		writeErr(w, http.StatusBadRequest, "管理密钥请通过既有配置接口管理")
		return
	}
	all := p.allGatewayKeys()
	idx := findLiveKeyIndex(all, id)
	if idx < 0 {
		if hasDeletedKeyID(all, id) {
			writeErr(w, http.StatusNotFound, "密钥已软删除，明文不可恢复")
		} else {
			writeErr(w, http.StatusNotFound, "未找到密钥 "+id)
		}
		return
	}
	secret := strings.TrimSpace(all[idx].Key)
	if secret == "" {
		writeErr(w, http.StatusNotFound, "密钥明文不可用")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"id":        id,
		"key":       secret,
		"plaintext": secret,
	})
}
