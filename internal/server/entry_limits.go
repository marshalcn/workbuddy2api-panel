// entry_limits.go 入口密钥限制执行：模型白名单（通配 + 别名前后任一匹配）、
// 账号白名单（选号/粘性阶段过滤）、在途并发上限与每日 CST credit 限额。
// 所有判定都在选号与上游调用之前完成；超限不扣费、不写冷却。
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/cst"
	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
)

// entryKeyTracker 进程内入口密钥运行期计数（并发在途 + 当日 credit）。
// 零值可用；配置/限制热更新时下一请求按新策略判定，计数仍按 Key ID 累计。
type entryKeyTracker struct {
	mu       sync.Mutex
	inflight map[string]int
	day      string
	daily    map[string]float64
}

func (t *entryKeyTracker) rollLocked(now time.Time) {
	today := cst.Day(now)
	if t.day != today {
		t.day = today
		t.daily = map[string]float64{}
	}
}

// acquire 申请一个在途名额；max<=0 不限。返回幂等 release。
func (t *entryKeyTracker) acquire(keyID string, max int) (func(), bool) {
	if keyID == "" || max <= 0 {
		return func() {}, true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.inflight == nil {
		t.inflight = map[string]int{}
	}
	if t.inflight[keyID] >= max {
		return nil, false
	}
	t.inflight[keyID]++
	released := false
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if released {
			return
		}
		released = true
		if n := t.inflight[keyID]; n > 1 {
			t.inflight[keyID] = n - 1
		} else {
			delete(t.inflight, keyID)
		}
	}, true
}

// admitDaily 检查该密钥当日已观测 credit 是否已达上限（严格小于才放行）。
func (t *entryKeyTracker) admitDaily(keyID string, limit float64) bool {
	if keyID == "" || limit <= 0 {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rollLocked(time.Now())
	return t.daily[keyID] < limit
}

// addCredit 累加一次已观测 credit（缺失/0 不计）。日界按 CST 自然日滚动。
func (t *entryKeyTracker) addCredit(keyID string, credit float64, observed bool) {
	if keyID == "" || !observed || credit <= 0 || math.IsNaN(credit) || math.IsInf(credit, 0) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.daily == nil {
		t.daily = map[string]float64{}
	}
	t.rollLocked(time.Now())
	t.daily[keyID] += credit
}

// dailyUsed 读取该密钥当日已累计 credit（测试/诊断用）。
func (t *entryKeyTracker) dailyUsed(keyID string) float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rollLocked(time.Now())
	return t.daily[keyID]
}

// entryKeyAllowedUIDs 把密钥账号白名单转集合；空/全空白 = 不限制（nil）。
func entryKeyAllowedUIDs(info entryAuthInfo) map[string]struct{} {
	if info.Admin || len(info.Limits.Accounts) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(info.Limits.Accounts))
	for _, uid := range info.Limits.Accounts {
		if uid = strings.TrimSpace(uid); uid != "" {
			out[uid] = struct{}{}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (h *Handler) entryAllowedUIDs(r *http.Request) map[string]struct{} {
	return entryKeyAllowedUIDs(entryAuthFrom(r))
}

func (h *Handler) entryAllowedUIDsContext(ctx context.Context) map[string]struct{} {
	return entryKeyAllowedUIDs(entryAuthFromContext(ctx))
}

// entryKeyModelsAllow 模型白名单匹配：裸名 + 现有 wildcardMatch 口径（* / ?，
// 大小写不敏感）；任一候选（客户端原名 / 解析后目标名）命中任一模式即放行。
// 空白模式忽略；非空白模式列表但候选全空则拒绝。
func entryKeyModelsAllow(patterns []string, candidates ...string) bool {
	hasPattern := false
	for _, pat := range patterns {
		if strings.TrimSpace(pat) != "" {
			hasPattern = true
			break
		}
	}
	if !hasPattern {
		return true
	}
	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		for _, cand := range candidates {
			cand = strings.TrimSpace(cand)
			if cand == "" {
				continue
			}
			if wildcardMatch(pat, cand) {
				return true
			}
			// 候选带旧域前缀时也按裸名比对（入口解析后通常已是裸名）。
			if _, bare, ok := entry.SplitModelPrefix(cand); ok && bare != "" && wildcardMatch(pat, bare) {
				return true
			}
		}
	}
	return false
}

func (h *Handler) entryKeyAllowsModels(r *http.Request, candidates ...string) bool {
	info := entryAuthFrom(r)
	return entryKeyModelsAllow(info.Limits.Models, candidates...)
}

// checkEntryKeyModelAccess 校验当前入口密钥的模型白名单；不允许时写 403
// key_restricted 并返回 false。管理密钥/未配置限制直接放行。
func (h *Handler) checkEntryKeyModelAccess(w http.ResponseWriter, r *http.Request, candidates ...string) bool {
	if h.entryKeyAllowsModels(r, candidates...) {
		return true
	}
	writeEntryKeyLimitError(w, r, http.StatusForbidden, "key_restricted",
		"this entry API key is not allowed to use the requested model")
	return false
}

// writeEntryKeyLimitError 按协议形状写入口密钥限制错误（OpenAI / Anthropic）。
func writeEntryKeyLimitError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	if _, ok := w.(*messagesWriter); ok {
		// messagesWriter.finish 会把 error JSON 转成 Anthropic 形状并保留 code。
		writeOpenAIError(w, status, code, msg)
		return
	}
	if r != nil && (wantsAnthropicAuthError(r) || r.URL.Path == "/v1/messages" || r.URL.Path == "/messages") {
		writeAnthropicErrorCode(w, status, anthropicErrType(status), code, msg)
		return
	}
	writeOpenAIError(w, status, code, msg)
}

// isEntryKeyMeteredPath 计入入口密钥在途并发/每日限额的推理请求路径（POST）。
// 任务查询/下载/本地模型目录/本地计数/水印裁切等不在此列。
func isEntryKeyMeteredPath(r *http.Request) bool {
	if r == nil || r.Method != http.MethodPost {
		return false
	}
	switch r.URL.Path {
	case "/v1/chat/completions", "/v1/responses", "/v1/messages", "/messages",
		"/v1/images/generations", "/v1/images/edits",
		"/v1/videos", "/v1/videos/generations",
		"/v1/3d/generations",
		"/v1/embeddings", "/v1/audio/speech", "/v1/audio/transcriptions",
		"/v1/search", "/v1/fetch", "/v1/tools/search", "/v1/tools/fetch",
		"/mcp":
		return true
	}
	return false
}

// admitEntryKeyRequest 在推理请求进入 handler/选号/上游前执行并发与每日额度闸。
// 返回 release（未限制时 no-op）与是否放行；拒绝时已写出 429 错误。
func (h *Handler) admitEntryKeyRequest(w http.ResponseWriter, r *http.Request) (func(), bool) {
	info := entryAuthFrom(r)
	if info.Admin || info.KeyID == "" {
		return func() {}, true
	}
	lim := info.Limits
	if lim.MaxConcurrent <= 0 && lim.DailyCreditLimit <= 0 {
		return func() {}, true
	}
	release, ok := h.entryLimits.acquire(info.KeyID, lim.MaxConcurrent)
	if !ok {
		w.Header().Set("Retry-After", "1")
		writeEntryKeyLimitError(w, r, http.StatusTooManyRequests, "key_concurrency_limit",
			fmt.Sprintf("entry API key concurrency limit reached (max_concurrent=%d); retry after in-flight requests finish", lim.MaxConcurrent))
		return nil, false
	}
	if lim.DailyCreditLimit > 0 && !h.entryLimits.admitDaily(info.KeyID, lim.DailyCreditLimit) {
		release()
		used := h.entryLimits.dailyUsed(info.KeyID)
		writeEntryKeyLimitError(w, r, http.StatusTooManyRequests, "key_daily_limit",
			fmt.Sprintf("entry API key daily credit limit reached (used %.2f of %.2f, resets at 00:00 CST)", used, lim.DailyCreditLimit))
		return nil, false
	}
	return release, true
}

// bindEntryStat / bindEntryStatContext 把请求的入口密钥身份挂到 chatStat 上，
// 请求收口（done）时把已观测 credit 计入该密钥当日用量。
func (h *Handler) bindEntryStat(st *chatStat, r *http.Request) {
	if st == nil || r == nil {
		return
	}
	info := entryAuthFrom(r)
	if info.KeyID == "" || info.Admin {
		return
	}
	st.entryKeyID = info.KeyID
	st.entryKeyName = info.KeyName
	st.entryTracker = &h.entryLimits
}

func (h *Handler) bindEntryStatContext(st *chatStat, ctx context.Context) {
	if st == nil || ctx == nil {
		return
	}
	info := entryAuthFromContext(ctx)
	if info.KeyID == "" || info.Admin {
		return
	}
	st.entryKeyID = info.KeyID
	st.entryKeyName = info.KeyName
	st.entryTracker = &h.entryLimits
}

// entryKeyAllowsChatModel 用于 /v1/messages、/v1/responses 在托管工具探测/出图
// 之前做一次与 chat 同口径的模型白名单检查，避免被拒模型先触达上游。
func (h *Handler) entryKeyAllowsChatModel(r *http.Request, rawModel string) bool {
	info := entryAuthFrom(r)
	if len(info.Limits.Models) == 0 {
		return true
	}
	raw := strings.TrimSpace(rawModel)
	if raw == "" {
		raw = "auto"
	}
	res, err := h.resolveEntryModel(r, raw)
	if err != nil {
		return true // 入口/前缀错误交给后续正常错误路径
	}
	bare := res.Bare
	final := bare
	routed := false
	if bare == raw && raw != "auto" {
		if target, ok := h.routeModelTarget(res.Realm, bare); ok && target != "" {
			final = target
			routed = true
		}
	}
	if !routed {
		if target, ok := h.modelAlias(res.Realm, bare); ok && target != "" {
			final = target
		}
	}
	return entryKeyModelsAllow(info.Limits.Models, bare, final)
}

// chatBodyModel 从 chat 请求体取 model 字段（messages/responses 早检用）。
func chatBodyModel(body []byte) string {
	var peek struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &peek)
	return peek.Model
}
