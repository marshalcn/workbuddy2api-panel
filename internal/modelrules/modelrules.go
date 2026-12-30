// Package modelrules 模型规则的域作用域纯逻辑：裸名/精确域条目的读取与替换、
// 别名/路由目标解析与跨域校验/警告。配置层、服务端运行期与面板共用同一口径。
//
// 约定：内部存储允许 "realm:model" 精确条目与裸名共享条目（手工配置兼容），
// 面板在当前域编辑时按当前域写入精确条目并保留另一域；别名/路由目标永远不得
// 跨出当前入口域。
package modelrules

import (
	"fmt"
	"strings"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
)

const SharedRealm = ""

// OtherRealm 返回另一域（输入必须已归一化为 cn/global）。
func OtherRealm(realm string) string {
	if realm == entry.RealmGlobal {
		return entry.RealmCN
	}
	return entry.RealmGlobal
}

// SplitModelKey 把可能带旧域前缀的规则键拆成 (是否带前缀, 归一化域, 裸名)。
func SplitModelKey(raw string) (scoped bool, realm, bare string) {
	trimmed := strings.TrimSpace(raw)
	if prefix, rest, has := entry.SplitModelPrefix(trimmed); has {
		if r, ok := entry.NormalizeRealm(prefix); ok {
			return true, r, rest
		}
	}
	return false, "", trimmed
}

// ParseTargetInRealm 把目标模型名解析到当前入口域。目标可写裸名或带同域前缀；
// 指向另一域或非法前缀返回 ok=false（调用方忽略该规则，不改道到另一域）。
func ParseTargetInRealm(realm, target string) (bare string, ok bool) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return "", false
	}
	scoped, targetRealm, rest := SplitModelKey(trimmed)
	if !scoped {
		return trimmed, true
	}
	if rest == "" || targetRealm != realm {
		return "", false
	}
	return rest, true
}

// —— 隐藏 / 白名单列表 ——

// ScopeList 返回某域当前生效的裸名规则列表（共享裸名 + 该域精确条目）。
func ScopeList(list []string, realm string) []string {
	out := make([]string, 0, len(list))
	for _, raw := range list {
		scoped, r, bare := SplitModelKey(raw)
		if bare == "" {
			continue
		}
		if !scoped || r == realm {
			out = append(out, bare)
		}
	}
	return out
}

// ReplaceList 用当前域提交的裸名规则替换该域条目，另一域配置保留。
// 共享裸名条目会被物化为另一域的精确条目，避免编辑当前域时悄悄改变另一域行为。
// 当前域提交带别域前缀的条目会报错并指出冲突。
func ReplaceList(list []string, realm string, submitted []string) ([]string, error) {
	other := OtherRealm(realm)
	out := make([]string, 0, len(list)+len(submitted))
	hasEntry := func(want string) bool {
		low := strings.ToLower(want)
		for _, it := range out {
			if strings.ToLower(strings.TrimSpace(it)) == low {
				return true
			}
		}
		return false
	}
	for _, raw := range list {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		scoped, r, bare := SplitModelKey(trimmed)
		if bare == "" {
			continue
		}
		if scoped {
			if r == realm {
				continue // 当前域条目由新提交替换
			}
			out = append(out, trimmed) // 另一域原样保留
			continue
		}
		// 共享裸名：原值属于两域；为保留另一域，物化为另一域精确条目。
		materialized := other + ":" + bare
		if !hasEntry(materialized) {
			out = append(out, materialized)
		}
	}
	for _, raw := range submitted {
		scoped, r, bare := SplitModelKey(raw)
		if bare == "" {
			continue
		}
		if scoped && r != realm {
			return nil, fmt.Errorf("models 规则条目 %q 属于 %s 域，与当前域 %s 冲突；当前域只能提交裸名或 %s: 条目", raw, r, realm, realm)
		}
		exact := realm + ":" + bare
		if !hasEntry(exact) {
			out = append(out, exact)
		}
	}
	return out, nil
}

// SetListMember 原子增删当前域的单个模型条目（行内「下游可见」开关用），
// 保留另一域配置；共享裸名在改动该模型时物化为另一域精确条目。
func SetListMember(list []string, realm, bare string, present bool) []string {
	other := OtherRealm(realm)
	bare = strings.TrimSpace(bare)
	out := make([]string, 0, len(list)+1)
	for _, raw := range list {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		scoped, r, b := SplitModelKey(trimmed)
		if b == "" {
			continue
		}
		sameModel := strings.EqualFold(b, bare)
		if scoped && r == realm && sameModel {
			continue // 当前域精确条目由本次开关决定
		}
		if !scoped && sameModel {
			// 共享裸名对该模型两域生效；改写成另一域精确条目，保持另一域行为。
			materialized := other + ":" + b
			if !containsFold(out, materialized) {
				out = append(out, materialized)
			}
			continue
		}
		out = append(out, trimmed)
	}
	if present {
		exact := realm + ":" + bare
		if !containsFold(out, exact) {
			out = append(out, exact)
		}
	}
	return out
}

func containsFold(list []string, want string) bool {
	low := strings.ToLower(strings.TrimSpace(want))
	for _, it := range list {
		if strings.ToLower(strings.TrimSpace(it)) == low {
			return true
		}
	}
	return false
}

// —— 别名列表 ——

// AliasEntry 一条 "客户端名=目标模型名" 规则解析结果。
type AliasEntry struct {
	Raw         string
	KeyRaw      string
	TargetRaw   string
	KeyScoped   bool
	KeyRealm    string
	KeyBare     string
	TargetScope bool
	TargetRealm string
	TargetBare  string
	HasEquals   bool
	Valid       bool
}

// ParseAlias 解析别名条目。缺 "="、空键、空目标 → Valid=false。
func ParseAlias(raw string) AliasEntry {
	e := AliasEntry{Raw: raw}
	k, v, ok := strings.Cut(raw, "=")
	e.HasEquals = ok
	e.KeyRaw = strings.TrimSpace(k)
	e.TargetRaw = strings.TrimSpace(v)
	if !ok || e.KeyRaw == "" || e.TargetRaw == "" {
		return e
	}
	e.KeyScoped, e.KeyRealm, e.KeyBare = SplitModelKey(e.KeyRaw)
	e.TargetScope, e.TargetRealm, e.TargetBare = SplitModelKey(e.TargetRaw)
	e.Valid = true
	return e
}

// AliasCrossMessage 若别名跨域返回带源/目标的告警文案。
func AliasCrossMessage(raw string) (string, bool) {
	e := ParseAlias(raw)
	if !e.Valid || !e.TargetScope {
		return "", false
	}
	if !e.KeyScoped || e.KeyRealm != e.TargetRealm {
		src := "共享（两域）"
		if e.KeyScoped {
			src = e.KeyRealm
		}
		return fmt.Sprintf("models.aliases 条目 %q 跨域：源 %q 作用域=%s，目标 %q 属于 %s 域；请将目标改为同域内裸名（面板按当前域保存会写精确条目）",
			raw, e.KeyRaw, src, e.TargetRaw, e.TargetRealm), true
	}
	return "", false
}

// ScopeAliases 返回某域对外可见的别名（裸名键=裸名目标；跨域目标被忽略）。
func ScopeAliases(list []string, realm string) []string {
	out := make([]string, 0, len(list))
	for _, raw := range list {
		e := ParseAlias(raw)
		if !e.Valid {
			continue
		}
		if e.KeyScoped && e.KeyRealm != realm {
			continue
		}
		bare, ok := ParseTargetInRealm(realm, e.TargetRaw)
		if !ok {
			continue
		}
		out = append(out, e.KeyBare+"="+bare)
	}
	return out
}

// ReplaceAliases 用当前域提交的裸名别名替换该域条目，另一域保留。
// 提交条目不得带别域源/目标；结果写为当前域精确键 + 同域裸目标。
func ReplaceAliases(list []string, realm string, submitted []string) ([]string, error) {
	other := OtherRealm(realm)
	out := make([]string, 0, len(list)+len(submitted))
	for _, raw := range list {
		e := ParseAlias(raw)
		if !e.Valid {
			if strings.TrimSpace(raw) != "" {
				out = append(out, strings.TrimSpace(raw))
			}
			continue
		}
		if e.KeyScoped {
			if e.KeyRealm == realm {
				continue
			}
			out = append(out, strings.TrimSpace(raw)) // 另一域原样保留
			continue
		}
		// 共享源：为另一域保留其生效部分；当前域由新提交替换。
		bareTarget, ok := ParseTargetInRealm(other, e.TargetRaw)
		if !ok {
			continue // 对另一域本来就跨域/无效，无需保留
		}
		out = append(out, other+":"+e.KeyBare+"="+bareTarget)
	}
	for _, raw := range submitted {
		e := ParseAlias(raw)
		if !e.Valid {
			return nil, fmt.Errorf("models.aliases 条目 %q 格式应为 客户端名=目标模型名", raw)
		}
		if e.KeyScoped && e.KeyRealm != realm {
			return nil, fmt.Errorf("models.aliases 条目 %q 的源 %q 属于 %s 域，与当前域 %s 冲突", raw, e.KeyRaw, e.KeyRealm, realm)
		}
		if e.TargetScope && e.TargetRealm != realm {
			return nil, fmt.Errorf("models.aliases 条目 %q 跨域：源作用域=%s，目标 %q 属于 %s 域；不得把请求改到另一域", raw, realm, e.TargetRaw, e.TargetRealm)
		}
		// 新条目按当前域写精确源键，目标统一裸名（同域）。
		keyBare := e.KeyBare
		targetBare := e.TargetBare
		if !e.TargetScope {
			targetBare = e.TargetRaw
		}
		out = append(out, realm+":"+keyBare+"="+targetBare)
	}
	return out, nil
}

// —— 路由列表 ——

// Route 一条模型路由（与 livecfg.ModelRoute 同构）。Realm 为空表示共享规则
// （对两域都生效，但 target 必须是裸名）；非空表示仅在该域生效。
type Route struct {
	Realm           string `json:"realm,omitempty"`
	Match           string `json:"match"`
	Target          string `json:"target"`
	OverrideCatalog bool   `json:"override_catalog,omitempty"`
}

// RouteEffectiveForRealm 返回路由在当前域是否生效及当前域内裸目标。
func RouteEffectiveForRealm(rt Route, realm string) (Route, bool) {
	if rt.Realm != "" {
		r, err := entry.CanonicalRealm(rt.Realm)
		if err != nil {
			return Route{}, false
		}
		rt.Realm = r
	}
	if rt.Realm != "" && rt.Realm != realm {
		return Route{}, false
	}
	bare, ok := ParseTargetInRealm(realm, rt.Target)
	if !ok {
		return Route{}, false
	}
	cp := rt
	cp.Target = bare
	return cp, true
}

// RouteCrossMessage 若路由目标跨域返回带源/目标的告警文案。
func RouteCrossMessage(index int, rt Route) (string, bool) {
	scoped, targetRealm, _ := SplitModelKey(rt.Target)
	if !scoped {
		return "", false
	}
	if rt.Realm != "" {
		if r, err := entry.CanonicalRealm(rt.Realm); err == nil {
			rt.Realm = r
		}
	}
	if rt.Realm == "" || rt.Realm != targetRealm {
		src := "共享（两域）"
		if rt.Realm != "" {
			src = rt.Realm
		}
		return fmt.Sprintf("models.routes[%d] 跨域：match %q 作用域=%s，target %q 属于 %s 域；新保存请设置 realm=%s 并把 target 改为该域内裸名",
			index, rt.Match, src, rt.Target, targetRealm, targetRealm), true
	}
	return "", false
}

// ScopeRoutes 返回当前域生效的路由（输出目标为裸名，Realm 清空供 UI 展示）。
func ScopeRoutes(routes []Route, realm string) []Route {
	out := make([]Route, 0, len(routes))
	for _, rt := range routes {
		eff, ok := RouteEffectiveForRealm(rt, realm)
		if !ok {
			continue
		}
		eff.Realm = ""
		out = append(out, eff)
	}
	return out
}

// ReplaceRoutes 用当前域提交的路由替换该域条目，另一域保留。
func ReplaceRoutes(routes []Route, realm string, submitted []Route) ([]Route, error) {
	other := OtherRealm(realm)
	out := make([]Route, 0, len(routes)+len(submitted))
	for _, rt := range routes {
		if rt.Realm != "" {
			if r, err := entry.CanonicalRealm(rt.Realm); err == nil {
				rt.Realm = r
			}
		}
		if rt.Realm == realm {
			continue
		}
		if rt.Realm != "" {
			out = append(out, rt) // 另一域保留
			continue
		}
		// 共享规则：为另一域保留生效部分，当前域由新提交替换。
		eff, ok := RouteEffectiveForRealm(rt, other)
		if !ok {
			continue
		}
		eff.Realm = other
		out = append(out, eff)
	}
	for i, rt := range submitted {
		rt.Match = strings.TrimSpace(rt.Match)
		rt.Target = strings.TrimSpace(rt.Target)
		rt.Realm = strings.TrimSpace(rt.Realm)
		if rt.Match == "" || rt.Target == "" {
			return nil, fmt.Errorf("models.routes[%d]: match 和 target 都不能为空", i)
		}
		if strings.ContainsAny(rt.Target, "*?") {
			return nil, fmt.Errorf("models.routes[%d]: target %q 不能带通配", i, rt.Target)
		}
		if scoped, _, _ := SplitModelKey(rt.Match); scoped {
			return nil, fmt.Errorf("models.routes[%d]: match %q 不能带域前缀", i, rt.Match)
		}
		if rt.Realm != "" {
			r, err := entry.CanonicalRealm(rt.Realm)
			if err != nil {
				return nil, fmt.Errorf("models.routes[%d]: realm %q 不是合法域（cn / global）", i, rt.Realm)
			}
			if r != realm {
				return nil, fmt.Errorf("models.routes[%d]: realm=%s 与当前域 %s 冲突；只能编辑当前域路由", i, r, realm)
			}
		}
		scoped, targetRealm, bare := SplitModelKey(rt.Target)
		if scoped {
			if targetRealm != realm {
				return nil, fmt.Errorf("models.routes[%d] 跨域：match %q（%s 域）目标 %q 属于 %s 域；不得把请求改到另一域", i, rt.Match, realm, rt.Target, targetRealm)
			}
			rt.Target = bare
		}
		rt.Realm = realm
		out = append(out, rt)
	}
	return out, nil
}

// —— 按模型键的字符串映射（thinking.model_defaults / session_sticky.model_ttl） ——

func normalizedMapKey(raw string) (scoped bool, realm, bare string) {
	scoped, realm, bare = SplitModelKey(raw)
	return scoped, realm, strings.ToLower(strings.TrimSpace(bare))
}

// ScopeStringMap 返回某域当前生效的映射（共享裸键 + 该域精确键覆盖，键为裸名）。
func ScopeStringMap(m map[string]string, realm string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		scoped, _, bare := normalizedMapKey(k)
		if bare == "" || scoped {
			continue
		}
		out[bare] = v
	}
	for k, v := range m {
		scoped, r, bare := normalizedMapKey(k)
		if !scoped || bare == "" || r != realm {
			continue
		}
		out[bare] = v
	}
	return out
}

// ReplaceStringMap 用当前域提交的裸名映射替换该域条目，另一域保留。
func ReplaceStringMap(m map[string]string, realm string, submitted map[string]string) (map[string]string, error) {
	other := OtherRealm(realm)
	out := make(map[string]string, len(m)+len(submitted))
	// 先收另一域精确键（覆盖共享键）
	for k, v := range m {
		scoped, r, bare := normalizedMapKey(k)
		if scoped && r == other && bare != "" {
			out[other+":"+bare] = v
		}
	}
	// 共享裸键物化给另一域（若另一域已有精确键则不覆盖）
	for k, v := range m {
		scoped, _, bare := normalizedMapKey(k)
		if !scoped && bare != "" {
			key := other + ":" + bare
			if _, exists := out[key]; !exists {
				out[key] = v
			}
		}
	}
	for k, v := range submitted {
		scoped, r, bare := normalizedMapKey(k)
		if bare == "" {
			continue
		}
		if scoped && r != realm {
			return nil, fmt.Errorf("模型规则键 %q 属于 %s 域，与当前域 %s 冲突；当前域只能提交裸名或 %s: 键", k, r, realm, realm)
		}
		out[realm+":"+bare] = strings.TrimSpace(v)
	}
	return out, nil
}

// —— 校验与警告 ——

// ValidateScopes 校验别名/路由无跨域配置；返回的错误明确包含源与目标。
func ValidateScopes(aliases []string, routes []Route) error {
	var errs []string
	for _, raw := range aliases {
		if msg, bad := AliasCrossMessage(raw); bad {
			errs = append(errs, msg)
		}
	}
	for i, rt := range routes {
		if msg, bad := RouteCrossMessage(i, rt); bad {
			errs = append(errs, msg)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("模型规则跨域：%s", strings.Join(errs, "；"))
	}
	return nil
}

// Warnings 汇总加载期需要提示的迁移项（跨域别名/路由 + bare_realm 废弃）。
func Warnings(aliases []string, routes []Route, bareRealm string) []string {
	out := make([]string, 0)
	if strings.TrimSpace(bareRealm) != "" {
		out = append(out, fmt.Sprintf("models.bare_realm=%q 已废弃：原值保留但不再参与路由，请改用入口密钥绑定域或 /cn、/intl 路径入口", strings.TrimSpace(bareRealm)))
	}
	for _, raw := range aliases {
		if msg, bad := AliasCrossMessage(raw); bad {
			out = append(out, msg+"（旧配置保留原值但运行期忽略跨域改道；保存前必须修正）")
		}
	}
	for i, rt := range routes {
		if msg, bad := RouteCrossMessage(i, rt); bad {
			out = append(out, msg+"（旧配置保留原值但运行期忽略跨域改道；保存前必须修正）")
		}
	}
	return out
}
