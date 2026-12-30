// model_hidden.go 模型能力页的行内「下游可见」开关：把单个模型增删进
// config models.hidden，并经 main 注入的 SaveConfig 走校验+落盘+热生效。
//
// 当前域视图下可提交裸模型名 + realm（请求体/查询/X-Realm）；落盘写当前域精确
// 条目（cn:/global:），保留另一域配置。旧接口 "id":"cn:glm-5.2" 继续兼容。
package panel

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/misakano7545/workbuddy2api-panel/internal/modelrules"
)

func (p *Panel) setModelHidden(w http.ResponseWriter, r *http.Request) {
	if p.cfg.LoadConfig == nil || p.cfg.SaveConfig == nil {
		writeErr(w, http.StatusNotImplemented, "config api not available")
		return
	}
	var req struct {
		ID     string `json:"id"`
		Realm  string `json:"realm"`
		Hidden bool   `json:"hidden"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "parse body: "+err.Error())
		return
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id 不能为空")
		return
	}

	cfgAny, err := p.cfg.LoadConfig()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "load config: "+err.Error())
		return
	}
	root, err := configRootMap(cfgAny)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "decode config: "+err.Error())
		return
	}
	realm, bare, err := resolvePanelRuleTarget(r, id, req.Realm, defaultRealmFromRoot(root))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	out := modelrules.SetListMember(stringSliceAt(root, "models", "hidden"), realm, bare, req.Hidden)
	body, err := json.Marshal(map[string]any{"models": map[string]any{"hidden": out}})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "marshal config: "+err.Error())
		return
	}
	if _, err := p.cfg.SaveConfig(body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"id":      realm + ":" + bare,
		"realm":   realm,
		"model":   bare,
		"hidden":  req.Hidden,
		"entries": len(out),
	})
}
