// gateway_overview.go 分域入口概览与默认域热切换 API（#10）。
//
// 概览统计口径与既有 overview/账号池快照同源（pool.List()）：
//   - available_credits：启用且未暂停、未触发保留积分/每日预算护栏的账号可用积分之和；
//   - total_credits：全部账号（含禁用账号的冻结快照）积分之和；
//   - enabled_accounts/total_accounts：启用（未禁用）账号数 / 全部账号数；
//   - bound_keys：启用且绑定到该域的入口密钥数；
//   - default：当前 gateway.default_realm 是否该域；
//   - effective_keys：当前默认域下真正可用的密钥数（管理密钥 + 启用的未绑定密钥 +
//     启用且绑定默认域的入口密钥），与 hub 的「N 个 Key 生效」口径一致。
package panel

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
)

// RealmOverview 单个域的入口概览。
type RealmOverview struct {
	Realm             string `json:"realm"`
	AvailableCredits  int64  `json:"available_credits"`
	TotalCredits      int64  `json:"total_credits"`
	EnabledAccounts   int    `json:"enabled_accounts"`
	TotalAccounts     int    `json:"total_accounts"`
	BoundKeys         int    `json:"bound_keys"`
	Default           bool   `json:"default"`
	UnlimitedAccounts int    `json:"unlimited_accounts,omitempty"`
}

func normalizeGatewayRealm(raw string) (string, bool) {
	r, err := entry.CanonicalRealm(raw)
	if err != nil {
		return "", false
	}
	return r, true
}

func (p *Panel) gatewayDefaultRealmValue() string {
	if p != nil && p.cfg.Live != nil {
		if raw := strings.TrimSpace(p.cfg.Live.Load().DefaultRealm); raw != "" {
			if r, ok := normalizeGatewayRealm(raw); ok {
				return r
			}
		}
	}
	if p != nil && p.cfg.LoadConfig != nil {
		if cfg, err := p.cfg.LoadConfig(); err == nil && cfg != nil {
			if root, err := configRootMap(cfg); err == nil {
				return defaultRealmFromRoot(root)
			}
		}
	}
	return entry.RealmCN
}

// gatewayAdminRealmValue 读取管理密钥绑定域（live 优先，其次只读配置快照）；
// 空串表示跟随默认域。
func (p *Panel) gatewayAdminRealmValue() string {
	if p != nil && p.cfg.Live != nil {
		if r, ok := normalizeGatewayRealm(p.cfg.Live.Load().AdminRealm); ok {
			return r
		}
		return ""
	}
	if p != nil && p.cfg.LoadConfig != nil {
		if cfg, err := p.cfg.LoadConfig(); err == nil && cfg != nil {
			if root, err := configRootMap(cfg); err == nil {
				gw := sectionMap(root, "gateway")
				if raw, ok := gw["admin_realm"].(string); ok {
					if r, ok := normalizeGatewayRealm(raw); ok {
						return r
					}
				}
			}
		}
	}
	return ""
}

// gatewayEntryKeys 读取当前入口密钥列表（live 优先，其次只读配置快照）。
func (p *Panel) gatewayEntryKeys() []entry.APIKey {
	if p != nil && p.cfg.Live != nil {
		return p.cfg.Live.Load().APIKeys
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

func (p *Panel) gatewayAdminKey() string {
	if p != nil && p.cfg.Live != nil {
		return strings.TrimSpace(p.cfg.Live.Load().APIKey)
	}
	if p != nil && strings.TrimSpace(p.cfg.APIKey) != "" {
		return strings.TrimSpace(p.cfg.APIKey)
	}
	if p != nil && p.cfg.LoadConfig != nil {
		if cfg, err := p.cfg.LoadConfig(); err == nil && cfg != nil {
			if root, err := configRootMap(cfg); err == nil {
				if s, ok := root["api_key"].(string); ok {
					return strings.TrimSpace(s)
				}
			}
		}
	}
	return ""
}

type gatewayRealmStats struct {
	availableCredits  int64
	totalCredits      int64
	enabledAccounts   int
	totalAccounts     int
	unlimitedAccounts int
	boundKeys         int
}

// buildGatewayOverview 计算分域概览与生效密钥数。纯读取、不改状态。
func (p *Panel) buildGatewayOverview() map[string]any {
	return p.buildGatewayOverviewFor(p.gatewayDefaultRealmValue())
}

func (p *Panel) buildGatewayOverviewFor(defaultRealm string) map[string]any {
	// 域默认顺序固定 cn / global，响应稳定。
	stats := map[string]*gatewayRealmStats{
		entry.RealmCN:     {},
		entry.RealmGlobal: {},
	}
	if p != nil && p.cfg.Pool != nil {
		for _, st := range p.cfg.Pool.List() {
			realm, ok := normalizeGatewayRealm(st.Realm)
			if !ok {
				realm = entry.RealmCN // 与既有 overview/前端分桶口径一致：无域按国内版
			}
			rs := stats[realm]
			if rs == nil {
				rs = &gatewayRealmStats{}
				stats[realm] = rs
			}
			rs.totalAccounts++
			if !st.Disabled {
				rs.enabledAccounts++
			}
			if st.CreditsTotal == -1 {
				rs.unlimitedAccounts++
			}
			// 总积分 = 全部账号（含禁用账号冻结快照）；可用积分只算当前真正可接单的账号。
			rem := st.CreditsRaw
			if rem == 0 && st.Credits != 0 {
				rem = st.Credits
			}
			if rem < 0 {
				rem = 0
			}
			rs.totalCredits += rem
			if !st.Disabled && !st.Paused && !st.ReserveBlocked && !st.DailyCreditCapped {
				avail := st.Credits
				if avail < 0 {
					avail = 0
				}
				rs.availableCredits += avail
			}
		}
	}

	keys := p.gatewayEntryKeys()
	unboundEnabled := 0
	for _, k := range keys {
		if !k.Enabled || strings.TrimSpace(k.Key) == "" {
			continue
		}
		realm, ok := normalizeGatewayRealm(k.Realm)
		if !ok || realm == "" {
			unboundEnabled++
			continue
		}
		if rs := stats[realm]; rs != nil {
			rs.boundKeys++
		}
	}
	effective := unboundEnabled
	if p.gatewayAdminKey() != "" {
		// 管理密钥也可调用推理：未绑定域时跟随默认域；绑定域时计入对应域。
		if adminRealm, ok := normalizeGatewayRealm(p.gatewayAdminRealmValue()); ok && adminRealm != "" {
			if rs := stats[adminRealm]; rs != nil {
				rs.boundKeys++
			}
		} else {
			effective++
		}
	}
	if rs := stats[defaultRealm]; rs != nil {
		effective += rs.boundKeys
	}

	mkRealm := func(realm string) RealmOverview {
		rs := stats[realm]
		if rs == nil {
			rs = &gatewayRealmStats{}
		}
		return RealmOverview{
			Realm:             realm,
			AvailableCredits:  rs.availableCredits,
			TotalCredits:      rs.totalCredits,
			EnabledAccounts:   rs.enabledAccounts,
			TotalAccounts:     rs.totalAccounts,
			BoundKeys:         rs.boundKeys,
			Default:           realm == defaultRealm,
			UnlimitedAccounts: rs.unlimitedAccounts,
		}
	}
	cn := mkRealm(entry.RealmCN)
	global := mkRealm(entry.RealmGlobal)
	return map[string]any{
		"ok":              true,
		"default_realm":   defaultRealm,
		"effective_keys":  effective,
		"unbound_keys":    unboundEnabled,
		"realms":          map[string]RealmOverview{entry.RealmCN: cn, entry.RealmGlobal: global},
		entry.RealmCN:     cn,
		entry.RealmGlobal: global,
	}
}

// gatewayOverview GET /panel/api/gateway/overview
func (p *Panel) gatewayOverview(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, p.buildGatewayOverview())
}

// setGatewayDefaultRealm POST /panel/api/gateway/default_realm
//
// 校验 → 原子持久化（经注入回调/既有配置保存路径）→ 热更新 live 快照。
// 任一步失败都不改运行期默认域；入口密钥在面板鉴权层已被拒绝。
func (p *Panel) setGatewayDefaultRealm(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	var req struct {
		Realm        string `json:"realm"`
		DefaultRealm string `json:"default_realm"`
	}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
	}
	rawRealm := strings.TrimSpace(req.Realm)
	if rawRealm == "" {
		rawRealm = strings.TrimSpace(req.DefaultRealm)
	} else if strings.TrimSpace(req.DefaultRealm) != "" {
		r2, _ := normalizeGatewayRealm(req.DefaultRealm)
		r1, _ := normalizeGatewayRealm(req.Realm)
		if r1 == "" || r2 == "" || r1 != r2 {
			writeErr(w, http.StatusBadRequest, "entry_conflict: realm 与 default_realm 不一致")
			return
		}
	}
	if rawRealm == "" {
		writeErr(w, http.StatusBadRequest, "invalid_realm: 缺少 realm（cn / global）")
		return
	}
	realm, ok := normalizeGatewayRealm(rawRealm)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid_realm: 只支持 cn / global / intl")
		return
	}

	// 持久化与热应用：优先注入回调；否则复用面板既有配置保存路径。
	if p.cfg.SetGatewayDefaultRealm != nil {
		if err := p.cfg.SetGatewayDefaultRealm(realm); err != nil {
			writeErr(w, http.StatusInternalServerError, "default_realm save failed: "+err.Error())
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
		gw["default_realm"] = realm
		root["gateway"] = gw
		body, err := json.Marshal(root)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "marshal config: "+err.Error())
			return
		}
		if _, err := p.cfg.SaveConfig(body); err != nil {
			writeErr(w, http.StatusInternalServerError, "default_realm save failed: "+err.Error())
			return
		}
	} else {
		writeErr(w, http.StatusNotImplemented, "gateway default realm API not available")
		return
	}

	// 热生效：写盘成功后才更新 live；下一请求立即按新默认域解析。
	if p.cfg.Live != nil {
		snap := p.cfg.Live.Load()
		snap.DefaultRealm = realm
		p.cfg.Live.Store(snap) // Store 自动重建 EntryRegistry，保留其余热配置字段
	}

	out := p.buildGatewayOverviewFor(realm)
	out["ok"] = true
	writeJSON(w, http.StatusOK, out)
}
