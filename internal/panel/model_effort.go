// model_effort.go 模型能力页的行内「网关档位」下拉：按当前域写
// config thinking.model_defaults 的精确键（cn:模型 / global:模型），保留另一域
// 配置。支持旧 "id":"cn:模型" 契约与当前域裸名 + realm。
package panel

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

func (p *Panel) setModelEffort(w http.ResponseWriter, r *http.Request) {
	if p.cfg.LoadConfig == nil || p.cfg.SaveConfig == nil {
		writeErr(w, http.StatusNotImplemented, "config api not available")
		return
	}
	var req struct {
		ID     string `json:"id"`
		Realm  string `json:"realm"`
		Effort string `json:"effort"`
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
	effort := strings.ToLower(strings.TrimSpace(req.Effort))
	if effort == "" {
		writeErr(w, http.StatusBadRequest, "effort 不能为空（默认取模型支持的最高档；off = 关闭该模型思考）")
		return
	}
	if !upstream.IsEffortLevel(effort) {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("effort %q 不是合法档位（max/xhigh/high/medium/low/minimal/off）", req.Effort))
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
	// 保留既有条目（裸名两域共用、别的域的精确键、已删除模型的残留键都原样带上），
	// 只覆盖当前域当前模型的精确键；键统一小写，与 EffortPolicy.DefaultEffortFor 一致。
	entries := map[string]string{}
	for k, v := range stringMapAt(root, "thinking", "model_defaults") {
		entries[k] = v
	}
	key := realm + ":" + strings.ToLower(bare)
	entries[key] = effort
	body, err := json.Marshal(map[string]any{"thinking": map[string]any{"model_defaults": entries}})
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
		"id":      key,
		"realm":   realm,
		"model":   bare,
		"effort":  effort,
		"entries": len(entries),
	})
}
