package server

import (
	"strings"

	"github.com/misakano7545/workbuddy2api-panel/internal/modelrules"
)

// routeModelTarget 返回裸模型名在**当前入口域**命中的第一条路由的裸目标。
// ok=false 表示不路由，或命中的是老配置里的跨域规则（运行期忽略跨域改道）。
// catalog 门（override_catalog=false）见 routeCandidate。
//
// 与 models.aliases 的分工：aliases 是「客户端名 → 真实名」的改名，命中后响应
// model 回显客户端原名；routes 是运维改道：有序首命中、显式 cn:/global: 点名永远
// 优先、默认不劫持目录里已有的模型，响应 model 按上游实际值返回。两者同时配置时
// routes 优先（命中即跳过 aliases），见 handler.chatCompletions。
func (h *Handler) routeModelTarget(realm, bare string) (string, bool) {
	routes := h.loadLive().ModelRoutes
	if bare == "" || len(routes) == 0 {
		return "", false
	}
	for _, rt := range routes {
		eff, ok := modelrules.RouteEffectiveForRealm(rt, realm)
		if !ok {
			continue
		}
		match := strings.TrimSpace(eff.Match)
		if match == "" || eff.Target == "" {
			continue // 配置校验已拦；裸用/测试路径兜底
		}
		if !wildcardMatch(match, bare) {
			continue
		}
		if !rt.OverrideCatalog && !h.routeCandidateForRealm(realm, bare) {
			continue
		}
		return eff.Target, true
	}
	return "", false
}

// routeCandidateForRealm 报告裸名在当前域目录里是否属于「没有」的可兜底名字。
// 目录未知时不改（返回 false）：判断不了就不动。
func (h *Handler) routeCandidateForRealm(realm, bare string) bool {
	if h.cfg.Upstream == nil {
		return false
	}
	if realm == "global" {
		if !h.cfg.GlobalEnabled {
			return false
		}
		names := h.cfg.Upstream.GlobalModelsSnapshot()
		if len(names) == 0 {
			names, _ = h.fetchGlobalModels()
		}
		if len(names) == 0 {
			return false
		}
		for _, name := range names {
			if name == bare {
				return false
			}
		}
		return true
	}
	cn := h.fetchDynamicModels()
	if len(cn) == 0 {
		return false
	}
	for _, mi := range cn {
		if mi.ID == bare {
			return false
		}
	}
	return true
}

// routedModelEntries 把「精确 match（不含通配）+ 规则确实命中 + 目标条目在本次
// 当前入口域可见列表里」的路由名追加到 /v1/models：克隆目标条目、id 换成 match
// 并附裸名 routed_to。跨域/另一作用域规则不在本入口暴露；通配规则不列。
func (h *Handler) routedModelEntries(listed []map[string]any, realm string) []map[string]any {
	if realm != "global" {
		realm = "cn"
	}
	routes := h.loadLive().ModelRoutes
	if len(listed) == 0 || len(routes) == 0 {
		return listed
	}
	byID := make(map[string]map[string]any, len(listed))
	for _, e := range listed {
		if id, _ := e["id"].(string); id != "" {
			byID[id] = e
		}
	}
	seen := make(map[string]bool, len(routes))
	for _, rt := range routes {
		eff, applies := modelrules.RouteEffectiveForRealm(rt, realm)
		if !applies {
			continue
		}
		match := strings.TrimSpace(eff.Match)
		if match == "" || strings.ContainsAny(match, "*?") || strings.Contains(match, ":") {
			continue
		}
		key := strings.ToLower(match)
		if seen[key] {
			continue
		}
		seen[key] = true
		target, ok := h.routeModelTarget(realm, match)
		if !ok {
			continue
		}
		bare := target
		// 客户端名字本身被 hidden 时不再透出（目标可见 ≠ 允许用这个别名点名）。
		if h.hiddenModel(realm, match) {
			continue
		}
		src := byID[bare]
		if src == nil {
			continue
		}
		entry := make(map[string]any, len(src)+1)
		for k, v := range src {
			entry[k] = v
		}
		entry["id"] = match
		entry["routed_to"] = bare
		listed = append(listed, entry)
	}
	return listed
}
