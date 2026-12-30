// entry_fallback.go 跨入口回退（gateway.realm_fallback_enabled）：
// 仅“未显式绑定入口的 global 请求”在尚未向客户端写出上游响应前，遇到可重试的
// 域级不可用（429/6004 或本地无可用账号）且模型两域都提供时，改由 cn 重试一次。
// 禁止 cn→global、禁止显式入口（密钥绑定/路径/X-Realm/?realm=/请求体 realm）回退，
// 禁止风控/参数/鉴权错误回退；回退事件写入请求日志/归档，用量按实际服务域归属。
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
	"github.com/misakano7545/workbuddy2api-panel/internal/usage"
)

const realmFallbackMaxBuffer = 4 << 20

type realmFallbackStateKey struct{}

// realmFallbackState 首次尝试期间暂存用量写入（失败不扣费但原实现会把失败尝试计入
// 用量请求数）；只有确定不回退时才落账，回退时丢弃原域尝试，只按实际服务域记账。
type realmFallbackState struct {
	active  bool
	pending []func()
}

func realmFallbackStateFrom(r *http.Request) *realmFallbackState {
	if r == nil {
		return nil
	}
	st, _ := r.Context().Value(realmFallbackStateKey{}).(*realmFallbackState)
	return st
}

func withRealmFallbackState(r *http.Request, st *realmFallbackState) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), realmFallbackStateKey{}, st))
}

// realmFallbackPaths 允许跨入口回退的 POST 上游端点（路径已去掉 /cn、/intl 前缀）。
// 计数/纯本地端点不在此列，避免没有上游语义的请求被无谓缓冲。
func realmFallbackPathAllowed(p string) bool {
	switch p {
	case "/v1/chat/completions", "/v1/responses", "/v1/messages", "/messages",
		"/v1/images/generations", "/v1/images/edits",
		"/v1/videos", "/v1/videos/generations", "/v1/videos/tasks",
		"/v1/3d/generations", "/v1/3d/tasks",
		"/v1/embeddings", "/v1/audio/speech",
		"/v1/search", "/v1/fetch", "/v1/tools/search", "/v1/tools/fetch":
		return true
	}
	return false
}

type realmFallbackRequestInfo struct {
	model string
	body  []byte
}

// entryRealmFallbackCandidate 判断请求是否允许尝试跨入口回退，并预读可重放请求体。
// 只在候选请求上读取 body；其他请求零开销。条件不满足时原样返回（body 已复位）。
func (h *Handler) entryRealmFallbackCandidate(r *http.Request) (realmFallbackRequestInfo, bool) {
	var info realmFallbackRequestInfo
	if h == nil || r == nil || r.Method != http.MethodPost {
		return info, false
	}
	snap := h.loadLive()
	if !snap.RealmFallbackEnabled || h.cfg.Upstream == nil {
		return info, false
	}
	if !realmFallbackPathAllowed(r.URL.Path) {
		return info, false
	}
	ea := entryAuthFrom(r)
	if ea.Realm != entry.RealmGlobal {
		return info, false
	}
	// 路径 / 密钥绑定 / X-Realm / ?realm= 任一显式声明都不得跨域回退。
	if !entryFallbackAllowed(r) || ea.KeyBound || ea.PathExplicit {
		return info, false
	}
	if strings.TrimSpace(r.URL.Query().Get("realm")) != "" || strings.TrimSpace(r.Header.Get("X-Realm")) != "" {
		return info, false
	}
	// 仅 JSON 请求体（transcriptions multipart 不在此列）。
	raw := r.Header.Get("Content-Type")
	if raw != "" && !strings.Contains(strings.ToLower(raw), "application/json") &&
		!strings.Contains(strings.ToLower(raw), "+json") {
		return info, false
	}
	if r.Body == nil {
		return info, false
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return info, false
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	if len(body) == 0 {
		return info, false
	}
	var top struct {
		Model string `json:"model"`
		Realm any    `json:"realm"`
	}
	if err := json.Unmarshal(body, &top); err != nil {
		return info, false
	}
	// 请求体 realm 与此前入口决策确认过的显式声明等价：带任何 realm 声明即不回退。
	if top.Realm != nil {
		if s, ok := top.Realm.(string); !ok || strings.TrimSpace(s) != "" {
			return info, false
		}
	}
	model := strings.TrimSpace(top.Model)
	if model == "" || model == "auto" {
		return info, false
	}
	// 旧前缀显式点名了域（或兼容窗口会再次把重试改回 global），不参与跨入口回退。
	if _, _, has := entry.SplitModelPrefix(model); has {
		return info, false
	}
	if h.hiddenModel(entry.RealmCN, model) || !h.allowedModel(entry.RealmCN, model) {
		return info, false
	}
	if !h.realmFallbackModelCommon(model) {
		return info, false
	}
	info.model = model
	info.body = body
	return info, true
}

// realmFallbackCatalogNames 返回某域已知模型目录（含出图/视频旁路目录）。
func (h *Handler) realmFallbackCatalogNames(realm string) ([]string, bool) {
	names, known := h.realmKnownCatalog(realm)
	if h.cfg.Upstream != nil {
		for _, mi := range h.cfg.Upstream.GenerationModels(realm) {
			if mi.ID == "" {
				continue
			}
			names = append(names, mi.ID)
			known = true
		}
	}
	return names, known
}

// realmFallbackModelCommon 报告模型是否两域都提供。任一域目录已知且缺少该模型 →
// 专属模型不回退；两域都未知（冷缓存）时保留旧行为不猜，允许由上游判定。
func (h *Handler) realmFallbackModelCommon(model string) bool {
	cnNames, cnKnown := h.realmFallbackCatalogNames(entry.RealmCN)
	glNames, glKnown := h.realmFallbackCatalogNames(entry.RealmGlobal)
	if cnKnown && !containsModelName(cnNames, model) {
		return false
	}
	if glKnown && !containsModelName(glNames, model) {
		return false
	}
	return true
}

// realmFallbackRetryReason 从首次尝试的响应状态/正文判定是否为可重试的域级不可用。
// 风控 11140/403、参数/鉴权错误、本地预算/密钥限制一律不回退。
func realmFallbackRetryReason(status int, body []byte) (string, bool) {
	low := strings.ToLower(string(body))
	code := ""
	if len(body) > 0 {
		var obj map[string]any
		if json.Unmarshal(body, &obj) == nil {
			if e, ok := obj["error"].(map[string]any); ok {
				if v, ok := e["code"]; ok {
					code = strings.ToLower(fmt.Sprint(v))
				}
			}
			if v, ok := obj["code"]; ok && code == "" {
				code = strings.ToLower(fmt.Sprint(v))
			}
		}
	}
	// 14024 模型池限额是主分支新增的模型级限流（可能随 403 返回）：按域级可重试处理，
	// 与 6004 同义，放在 403 一票否决之前识别。
	if strings.Contains(low, "14024") || code == "14024" {
		return "upstream_14024_model_pool_limit", true
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return "", false
	}
	// 明确不可回退：风控/账号限制、参数/鉴权/模型不存在、密钥/预算限制。
	for _, bad := range []string{
		"11140", "request illegal", "account_restricted_hold", "waf_ip_blocked", "11158", "11102",
		"invalid_api_key", "authentication_error", "key_daily_limit", "key_concurrency_limit",
		"key_restricted", "key_disabled", "daily_budget_exceeded", "credit_guard_tripped",
		"model_not_in_entry", "model_unavailable", "invalid_request", "invalid_realm",
		"entry_conflict", "realm_mismatch", "payload_too_large", "tts_disabled",
		"embeddings_disabled", "three_d_disabled", "asr_disabled",
	} {
		if strings.Contains(low, bad) || strings.Contains(code, bad) {
			return "", false
		}
	}
	// 6004 模型级限流是明确的跨入口可重试域级错误（状态可能被包成 429/400/503）。
	if status != http.StatusForbidden && (strings.Contains(low, "6004") || code == "6004") {
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return "", false
		}
		return "upstream_429_6004", true
	}
	if status == http.StatusTooManyRequests {
		return "upstream_429_or_6004", true
	}
	if status == http.StatusServiceUnavailable {
		localNoAccount := strings.Contains(low, "all accounts are temporarily unavailable") ||
			strings.Contains(low, "没有可用的") ||
			strings.Contains(low, `"code":"no_account"`)
		if code == "no_account" || code == "model_busy" || code == "all_accounts_unavailable" || localNoAccount {
			return "no_available_account", true
		}
	}
	// 协议转换层（/messages、/responses）在流式错误场景可能先写 200 error 事件；
	// 客户端尚未收到首帧，按正文里的错误语义判定可重试域级不可用。
	if status >= 200 && status < 300 {
		if strings.Contains(low, "rate_limit_error") || strings.Contains(low, "rate limit") ||
			strings.Contains(low, "rate_limit_exceeded") || strings.Contains(low, "6004") {
			if strings.Contains(low, "6004") {
				return "upstream_429_6004", true
			}
			return "upstream_429_or_6004", true
		}
		if strings.Contains(low, "temporarily unavailable") || strings.Contains(low, "no_healthy_account") ||
			strings.Contains(low, "no available account") || strings.Contains(low, "model_busy") ||
			strings.Contains(low, "没有可用的") {
			return "no_available_account", true
		}
	}
	return "", false
}

// fallbackBufferWriter 缓冲首次尝试的响应直到能判断是否可回退：
// 2xx 正常响应/SSE 首个有效帧立即透传（之后不再回退）；错误响应（>=400 或错误事件）
// 先缓冲，处理器返回后再决定丢弃重试还是原样发给客户端。
type fallbackBufferWriter struct {
	dst       http.ResponseWriter
	hdr       http.Header
	status    int
	body      bytes.Buffer
	committed bool
	hold      bool
}

func newFallbackBufferWriter(dst http.ResponseWriter) *fallbackBufferWriter {
	return &fallbackBufferWriter{dst: dst, hdr: dst.Header().Clone()}
}

func (b *fallbackBufferWriter) Header() http.Header { return b.hdr }

func (b *fallbackBufferWriter) WriteHeader(code int) {
	if b.committed || b.status != 0 {
		return
	}
	if code >= 100 && code < 200 {
		return // 1xx 信息头不记录为最终状态
	}
	b.status = code
}

func looksLikeErrorEnvelope(p []byte) bool {
	trim := bytes.TrimSpace(p)
	if len(trim) == 0 {
		return false
	}
	if trim[0] == '{' {
		var obj map[string]json.RawMessage
		if json.Unmarshal(trim, &obj) == nil {
			if _, ok := obj["error"]; ok {
				return true
			}
			if raw, ok := obj["type"]; ok {
				var typ string
				if json.Unmarshal(raw, &typ) == nil {
					return typ == "error" || typ == "response.failed" || strings.HasSuffix(typ, "_error")
				}
			}
		}
	}
	s := string(trim)
	if strings.HasPrefix(s, "event: error") || strings.HasPrefix(s, "event: response.failed") {
		return true
	}
	return strings.Contains(s, `"type":"error"`) || strings.Contains(s, `"type":"response.failed"`)
}

func (b *fallbackBufferWriter) Write(p []byte) (int, error) {
	if b.committed {
		return b.dst.Write(p)
	}
	if b.status == 0 {
		b.status = http.StatusOK
	}
	if b.hold || b.status >= 400 || looksLikeErrorEnvelope(p) {
		b.hold = true
		if b.body.Len()+len(p) > realmFallbackMaxBuffer {
			if err := b.commit(); err != nil {
				return 0, err
			}
			return b.dst.Write(p)
		}
		_, _ = b.body.Write(p)
		return len(p), nil
	}
	// 首个有效成功帧：立即提交并透传，后续字节不再可回退。
	if err := b.commit(); err != nil {
		return 0, err
	}
	return b.dst.Write(p)
}

func (b *fallbackBufferWriter) Flush() {
	if !b.committed {
		if b.hold || b.status >= 400 {
			return
		}
		_ = b.commit()
	}
	if f, ok := b.dst.(http.Flusher); ok {
		f.Flush()
	}
}

func (b *fallbackBufferWriter) commit() error {
	if b.committed {
		return nil
	}
	b.committed = true
	dstHdr := b.dst.Header()
	for k := range dstHdr {
		delete(dstHdr, k)
	}
	for k, v := range b.hdr {
		dstHdr[k] = append([]string(nil), v...)
	}
	status := b.status
	if status == 0 {
		status = http.StatusOK
	}
	b.dst.WriteHeader(status)
	if b.body.Len() > 0 {
		if _, err := b.dst.Write(b.body.Bytes()); err != nil {
			return err
		}
		b.body.Reset()
	}
	return nil
}

// serveEntryRequest 在三个认证包装器完成入口解析/密钥限制后统一接入回退判断。
func (h *Handler) serveEntryRequest(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	info, ok := h.entryRealmFallbackCandidate(r)
	if !ok {
		next(w, r)
		return
	}
	state := &realmFallbackState{active: true}
	firstReq := withRealmFallbackState(r, state)
	tr := requestTraceFrom(r)
	bw := newFallbackBufferWriter(w)
	next(bw, firstReq)
	if bw.committed {
		state.active = false
		state.flushPending()
		return
	}
	status := bw.status
	if status == 0 {
		status = http.StatusOK
	}
	reason, retryable := realmFallbackRetryReason(status, bw.body.Bytes())
	if !retryable {
		state.active = false
		state.flushPending()
		_ = bw.commit()
		return
	}
	// 确认回退：丢弃首次尝试的用量记录/响应缓冲，原域只保留在回退事件字段里。
	state.active = false
	state.pending = nil
	if tr != nil {
		tr.fallbackFrom = entry.RealmGlobal
		tr.fallbackTo = entry.RealmCN
		tr.fallbackReason = reason
		tr.realm = entry.RealmCN
		tr.entrySource = string(entry.SourceFallback)
	}
	log.Printf("realm fallback: %s -> %s reason=%s model=%s", entry.RealmGlobal, entry.RealmCN, reason, info.model)
	retryReq := h.realmFallbackRetryRequest(firstReq, info.body)
	rw := newFallbackBufferWriter(w)
	next(rw, retryReq)
	if !rw.committed {
		_ = rw.commit()
	}
}

func (s *realmFallbackState) flushPending() {
	if s == nil {
		return
	}
	for _, fn := range s.pending {
		fn()
	}
	s.pending = nil
}

func (h *Handler) realmFallbackRetryRequest(r *http.Request, body []byte) *http.Request {
	info := entryAuthFrom(r)
	info.Realm = entry.RealmCN
	info.Source = entry.SourceFallback
	ctx := context.WithValue(r.Context(), entryAuthKey{}, info)
	retry := r.Clone(ctx)
	retry.Body = io.NopCloser(bytes.NewReader(body))
	retry.ContentLength = int64(len(body))
	return retry
}

// recordUsageAttempt 把 chat 的用量写入统一收口：首次回退候选尝试期间延迟到
// 是否回退确定后再落账，保证用量按实际服务域归属。
func (h *Handler) recordUsageAttempt(r *http.Request, uid string, delta pool.TokenUsageDelta, credit float64, hasCredit bool, modelRate, bareModel, keyID, keyName string) {
	if h.cfg.Usage == nil {
		return
	}
	record := func() {
		realm := "cn"
		if a, ok := h.cfg.Pool.Status(uid); ok && a.Realm != "" {
			realm = a.Realm
		}
		// 倍率维度同样跟着本轮模型走：降级后实际模型倍率不同，沿用请求原模型的倍率
		// 会让 /panel/api/usage 的按倍率聚合与成本视图对不上真实出站模型。
		rate := modelRate
		if h.cfg.Upstream != nil && delta.Model != bareModel {
			rate = h.cfg.Upstream.ModelRate(realm, delta.Model)
		}
		h.cfg.Usage.Add(time.Now(), realm, uid, delta.Model, usage.Delta{
			KeyID:            keyID,
			KeyName:          keyName,
			PromptTokens:     delta.PromptTokens,
			HasPromptTokens:  delta.HasPromptTokens,
			CompletionTokens: delta.CompletionTokens,
			HasCompletion:    delta.HasCompletionTokens,
			TotalTokens:      delta.TotalTokens,
			HasTotal:         delta.HasTotalTokens,
			Credit:           credit,
			HasCredit:        hasCredit,
			ModelRate:        rate,
			LatencyMs:        delta.LatencyMs,
			HasLatency:       delta.HasLatencyMs,
			TokensPerSecond:  delta.TokensPerSecond,
			HasTPS:           delta.HasTokensPerSecond,
			CacheHitTokens:   delta.CacheHitTokens,
			CacheMissTokens:  delta.CacheMissTokens,
			HasCache:         delta.HasCacheTokens,
		}, delta.HasTotalTokens || delta.HasCompletionTokens || delta.HasPromptTokens)
	}
	if st := realmFallbackStateFrom(r); st != nil && st.active {
		st.pending = append(st.pending, record)
		return
	}
	record()
}
