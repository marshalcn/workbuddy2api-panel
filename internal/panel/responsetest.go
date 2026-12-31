package panel

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

// accountResponseTest POST /panel/api/accounts/{uid}/response_test {model, message}
//
// 账号响应测试：把一条最小对话（默认 hi）钉在指定账号上，只回报是否收到响应与片段。
// 与模型页的能力探针共用「旁路诊断」口径：不改账号池冷却/熔断/权重/额度窗口/选号。
func (p *Panel) accountResponseTest(w http.ResponseWriter, r *http.Request) {
	uid := strings.TrimSpace(r.PathValue("uid"))
	var req struct {
		Model   string `json:"model"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	req.Model = strings.TrimSpace(req.Model)
	req.Message = strings.TrimSpace(req.Message)
	if uid == "" {
		writeErr(w, http.StatusBadRequest, "uid 必填")
		return
	}
	if req.Model == "" {
		writeErr(w, http.StatusBadRequest, "model 必填")
		return
	}
	if req.Message == "" {
		req.Message = "hi"
	}
	if p.cfg.Scheduler == nil {
		writeErr(w, http.StatusNotImplemented, "调度器未接入，无法发测试请求")
		return
	}
	st, ok := p.cfg.Pool.Status(uid)
	if !ok {
		writeErr(w, http.StatusNotFound, "account not found")
		return
	}
	wantRealm, bare := "", req.Model
	if strings.HasPrefix(req.Model, "cn:") || strings.HasPrefix(req.Model, "global:") {
		wantRealm, bare = upstream.SplitRealmPrefix(req.Model)
	}
	if bare == "" {
		writeErr(w, http.StatusBadRequest, "model 必填")
		return
	}
	acctRealm := st.Realm
	if acctRealm == "" {
		acctRealm = "cn"
	}
	res := p.cfg.Scheduler.ProbeResponse(r.Context(), uid, bare, req.Message)
	resp := map[string]any{
		"uid":           uid,
		"model":         req.Model,
		"bare":          bare,
		"message":       req.Message,
		"account_realm": acctRealm,
		"ok":            res.OK,
		"limited":       res.Limited,
		"elapsed_ms":    res.Elapsed.Milliseconds(),
		"detail":        res.Detail,
		"reply":         res.Reply,
	}
	if wantRealm != "" {
		resp["realm"] = wantRealm
		if wantRealm != acctRealm {
			resp["realm_mismatch"] = true
		}
	}
	if !res.ResetAt.IsZero() {
		resp["reset_at"] = res.ResetAt.Format(time.RFC3339)
	}
	log.Printf("panel: account response test uid=%s model=%s ok=%v limited=%v %s",
		uid, req.Model, res.OK, res.Limited, res.Elapsed.Round(time.Millisecond))
	writeJSON(w, http.StatusOK, resp)
}
