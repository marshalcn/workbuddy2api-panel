// media_tasks.go 面板视频/3D 异步任务列表只读接口。
// 实际任务台账在 internal/server，由 main 注入 MediaTasks 回调；面板只做 HTTP 编排。
package panel

import (
	"net/http"
	"strconv"
	"strings"
)

func (p *Panel) mediaTasks(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 200 {
		limit = 200
	}
	if p.cfg.MediaTasks == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"tasks": []any{},
			"stats": map[string]any{"total": 0, "video": 0, "three_d": 0, "pending": 0},
		})
		return
	}
	data := p.cfg.MediaTasks(limit)
	if data == nil {
		data = map[string]any{}
	}
	out := map[string]any{"ok": true}
	for k, v := range data {
		out[k] = v
	}
	if _, ok := out["tasks"]; !ok {
		out["tasks"] = []any{}
	}
	writeJSON(w, http.StatusOK, out)
}
