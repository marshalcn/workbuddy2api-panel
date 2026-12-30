package panel

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/modelrules"
)

// modelRulesConfigPatch 是当前域模型规则的提交形状。字段为指针：省略 = 不改动，
// 显式空数组/空对象 = 清空当前域该类规则。
type modelRulesConfigPatch struct {
	Realm string `json:"realm"`
	Rules struct {
		Hidden                *[]string           `json:"hidden"`
		Allowed               *[]string           `json:"allowed"`
		Aliases               *[]string           `json:"aliases"`
		Routes                *[]modelrules.Route `json:"routes"`
		ThinkingModelDefaults *map[string]string  `json:"thinking_model_defaults"`
		SessionModelTTL       *map[string]string  `json:"session_model_ttl"`
	} `json:"rules"`
}

// modelRuleWarningsProvider / deprecatedFieldProvider 是 cmd/server.Config 暴露的
// 可选能力；面板不直接依赖 cmd/server 类型。
type modelRuleWarningsProvider interface {
	ModelRuleWarnings() []string
}
type deprecatedFieldProvider interface {
	DeprecatedConfigFields() []string
}

func configWarningsFromAny(cfg any) []string {
	if p, ok := cfg.(modelRuleWarningsProvider); ok {
		return p.ModelRuleWarnings()
	}
	root, err := configRootMap(cfg)
	if err != nil {
		return nil
	}
	aliases := stringSliceAt(root, "models", "aliases")
	routes := routeSliceAt(root, "models", "routes")
	bare, _ := stringAt(root, "models", "bare_realm")
	return modelrules.Warnings(aliases, routes, bare)
}

func deprecatedFieldsFromAny(cfg any) []string {
	if p, ok := cfg.(deprecatedFieldProvider); ok {
		return p.DeprecatedConfigFields()
	}
	return []string{"models.bare_realm"}
}

func configRootMap(cfg any) (map[string]any, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	if root == nil {
		root = map[string]any{}
	}
	return root, nil
}

func sectionMap(root map[string]any, section string) map[string]any {
	if m, ok := root[section].(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func stringSliceFromAny(v any) []string {
	switch x := v.(type) {
	case []string:
		return append([]string(nil), x...)
	case []any:
		out := make([]string, 0, len(x))
		for _, it := range x {
			if s, ok := it.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func stringSliceAt(root map[string]any, section, key string) []string {
	return stringSliceFromAny(sectionMap(root, section)[key])
}

func stringAt(root map[string]any, section, key string) (string, bool) {
	s, ok := sectionMap(root, section)[key].(string)
	return s, ok
}

func stringMapFromAny(v any) map[string]string {
	out := map[string]string{}
	m, ok := v.(map[string]any)
	if !ok {
		if sm, ok2 := v.(map[string]string); ok2 {
			for k, val := range sm {
				out[k] = val
			}
		}
		return out
	}
	for k, it := range m {
		if s, ok := it.(string); ok {
			out[k] = s
		}
	}
	return out
}

func stringMapAt(root map[string]any, section, key string) map[string]string {
	return stringMapFromAny(sectionMap(root, section)[key])
}

func routeSliceFromAny(v any) []modelrules.Route {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out []modelrules.Route
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func routeSliceAt(root map[string]any, section, key string) []modelrules.Route {
	return routeSliceFromAny(sectionMap(root, section)[key])
}

func defaultRealmFromRoot(root map[string]any) string {
	if raw, ok := stringAt(root, "gateway", "default_realm"); ok {
		if r, err := entry.CanonicalRealm(raw); err == nil {
			return r
		}
	}
	return entry.RealmCN
}

// modelRuleRealm 从请求体/查询/请求头解析当前域；未提供时回落到网关默认域。
func modelRuleRealm(r *http.Request, bodyRealm, defaultRealm string) (string, error) {
	var found string
	for _, raw := range []string{bodyRealm, r.URL.Query().Get("realm"), r.Header.Get("X-Realm")} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		realm, err := entry.CanonicalRealm(raw)
		if err != nil {
			return "", err
		}
		if found != "" && found != realm {
			return "", fmt.Errorf("%w: 请求里的当前域声明互相冲突（%s vs %s）", entry.ErrEntryConflict, found, realm)
		}
		found = realm
	}
	if found != "" {
		return found, nil
	}
	if def, err := entry.CanonicalRealm(defaultRealm); err == nil {
		return def, nil
	}
	return entry.RealmCN, nil
}

// scopedRulesPayload 按当前域生成模型规则视图（全部裸名）。
func scopedRulesPayload(root map[string]any, realm string) (map[string]any, error) {
	models := sectionMap(root, "models")
	thinking := sectionMap(root, "thinking")
	session := sectionMap(root, "session_sticky")

	hidden := modelrules.ScopeList(stringSliceFromAny(models["hidden"]), realm)
	allowed := modelrules.ScopeList(stringSliceFromAny(models["allowed"]), realm)
	aliases := modelrules.ScopeAliases(stringSliceFromAny(models["aliases"]), realm)
	routes := modelrules.ScopeRoutes(routeSliceFromAny(models["routes"]), realm)
	effort := modelrules.ScopeStringMap(stringMapFromAny(thinking["model_defaults"]), realm)
	ttl := modelrules.ScopeStringMap(stringMapFromAny(session["model_ttl"]), realm)

	if hidden == nil {
		hidden = []string{}
	}
	if allowed == nil {
		allowed = []string{}
	}
	if aliases == nil {
		aliases = []string{}
	}
	if routes == nil {
		routes = []modelrules.Route{}
	}
	if effort == nil {
		effort = map[string]string{}
	}
	if ttl == nil {
		ttl = map[string]string{}
	}
	return map[string]any{
		"hidden":                  hidden,
		"allowed":                 allowed,
		"aliases":                 aliases,
		"routes":                  routes,
		"thinking_model_defaults": effort,
		"session_model_ttl":       ttl,
	}, nil
}

// getModelRulesConfig GET /panel/api/model_rules_config?realm=cn
// 读取当前域模型规则（隐藏/白名单/别名/路由/思考档位默认值/会话粘性 TTL），
// 全部以当前域裸名呈现；附带迁移告警与废弃字段提示。
func (p *Panel) getModelRulesConfig(w http.ResponseWriter, r *http.Request) {
	if p.cfg.LoadConfig == nil {
		writeErr(w, http.StatusNotImplemented, "config api not available")
		return
	}
	cfg, err := p.cfg.LoadConfig()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "load config: "+err.Error())
		return
	}
	root, err := configRootMap(cfg)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "decode config: "+err.Error())
		return
	}
	realm, err := modelRuleRealm(r, "", defaultRealmFromRoot(root))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rules, err := scopedRulesPayload(root, realm)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	warnings := configWarningsFromAny(cfg)
	if warnings == nil {
		warnings = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"realm":             realm,
		"rules":             rules,
		"warnings":          warnings,
		"deprecated_fields": deprecatedFieldsFromAny(cfg),
	})
}

// saveModelRulesConfig POST /panel/api/model_rules_config
// 按当前域保存模型规则：提交裸名即可，当前域写精确条目，另一域配置原样保留；
// 跨域别名/路由与指向别域的规则键直接 400，不落盘。
func (p *Panel) saveModelRulesConfig(w http.ResponseWriter, r *http.Request) {
	if p.cfg.LoadConfig == nil || p.cfg.SaveConfig == nil {
		writeErr(w, http.StatusNotImplemented, "config api not available")
		return
	}
	var patch modelRulesConfigPatch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&patch); err != nil {
		writeErr(w, http.StatusBadRequest, "parse body: "+err.Error())
		return
	}
	cfg, err := p.cfg.LoadConfig()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "load config: "+err.Error())
		return
	}
	root, err := configRootMap(cfg)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "decode config: "+err.Error())
		return
	}
	realm, err := modelRuleRealm(r, patch.Realm, defaultRealmFromRoot(root))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	models := sectionMap(root, "models")
	thinking := sectionMap(root, "thinking")
	session := sectionMap(root, "session_sticky")
	outModels := map[string]any{}
	outThinking := map[string]any{}
	outSession := map[string]any{}
	touched := false

	if patch.Rules.Hidden != nil {
		next, rerr := modelrules.ReplaceList(stringSliceFromAny(models["hidden"]), realm, *patch.Rules.Hidden)
		if rerr != nil {
			writeErr(w, http.StatusBadRequest, "models.hidden: "+rerr.Error())
			return
		}
		outModels["hidden"] = next
		touched = true
	}
	if patch.Rules.Allowed != nil {
		next, rerr := modelrules.ReplaceList(stringSliceFromAny(models["allowed"]), realm, *patch.Rules.Allowed)
		if rerr != nil {
			writeErr(w, http.StatusBadRequest, "models.allowed: "+rerr.Error())
			return
		}
		outModels["allowed"] = next
		touched = true
	}
	if patch.Rules.Aliases != nil {
		next, rerr := modelrules.ReplaceAliases(stringSliceFromAny(models["aliases"]), realm, *patch.Rules.Aliases)
		if rerr != nil {
			writeErr(w, http.StatusBadRequest, rerr.Error())
			return
		}
		outModels["aliases"] = next
		touched = true
	}
	if patch.Rules.Routes != nil {
		next, rerr := modelrules.ReplaceRoutes(routeSliceFromAny(models["routes"]), realm, *patch.Rules.Routes)
		if rerr != nil {
			writeErr(w, http.StatusBadRequest, rerr.Error())
			return
		}
		outModels["routes"] = next
		touched = true
	}
	if patch.Rules.ThinkingModelDefaults != nil {
		next, rerr := modelrules.ReplaceStringMap(stringMapFromAny(thinking["model_defaults"]), realm, *patch.Rules.ThinkingModelDefaults)
		if rerr != nil {
			writeErr(w, http.StatusBadRequest, "thinking.model_defaults: "+rerr.Error())
			return
		}
		outThinking["model_defaults"] = next
		touched = true
	}
	if patch.Rules.SessionModelTTL != nil {
		next, rerr := modelrules.ReplaceStringMap(stringMapFromAny(session["model_ttl"]), realm, *patch.Rules.SessionModelTTL)
		if rerr != nil {
			writeErr(w, http.StatusBadRequest, "session_sticky.model_ttl: "+rerr.Error())
			return
		}
		outSession["model_ttl"] = next
		touched = true
	}
	if !touched {
		writeErr(w, http.StatusBadRequest, "缺少要保存的模型规则（rules）")
		return
	}
	bodyRoot := map[string]any{}
	if len(outModels) > 0 {
		bodyRoot["models"] = outModels
	}
	if len(outThinking) > 0 {
		bodyRoot["thinking"] = outThinking
	}
	if len(outSession) > 0 {
		bodyRoot["session_sticky"] = outSession
	}
	body, err := json.Marshal(bodyRoot)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "marshal config: "+err.Error())
		return
	}
	restartRequired, err := p.cfg.SaveConfig(body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if restartRequired == nil {
		restartRequired = []string{}
	}
	// 用本次提交后的规则重建视图（不依赖 SaveConfig 回调是否同步更新 LoadConfig）。
	for k, v := range outModels {
		models[k] = v
	}
	for k, v := range outThinking {
		thinking[k] = v
	}
	for k, v := range outSession {
		session[k] = v
	}
	root["models"] = models
	root["thinking"] = thinking
	root["session_sticky"] = session
	rules, _ := scopedRulesPayload(root, realm)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"realm":            realm,
		"rules":            rules,
		"restart_required": restartRequired,
	})
}

// resolvePanelRuleTarget 解析行内模型规则接口的 id/realm：支持旧 "cn:模型" 精确
// id（无 realm 时沿用旧契约），也支持当前域裸名 + realm（请求体/查询/X-Realm）。
func resolvePanelRuleTarget(r *http.Request, rawID, bodyRealm, defaultRealm string) (realm, bare string, err error) {
	scoped, idRealm, idBare := modelrules.SplitModelKey(rawID)
	if idBare == "" {
		return "", "", fmt.Errorf("id 不能为空")
	}
	realm, err = modelRuleRealm(r, bodyRealm, defaultRealm)
	if err != nil {
		return "", "", err
	}
	if scoped {
		if strings.TrimSpace(bodyRealm) != "" || r.URL.Query().Get("realm") != "" || r.Header.Get("X-Realm") != "" {
			if realm != idRealm {
				return "", "", fmt.Errorf("%w: id 的域前缀 %s 与当前域 %s 冲突", entry.ErrEntryConflict, idRealm, realm)
			}
		}
		realm = idRealm
	}
	return realm, idBare, nil
}
