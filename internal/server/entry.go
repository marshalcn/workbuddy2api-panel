// entry.go 入口化的请求鉴权与上下文。入口密钥注册表、域解析与错误形状
// 统一收在这里，让所有复用认证包装器的端点自动获得同一口径。
package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/httpauth"
)

// entryAuthInfo 请求级入口身份上下文（不含密钥原文）。后续入口域解析会在此
// 基础上补充最终域、来源等字段；日志/归档只允许读取身份信息。
// entryKeyLimits 入口密钥的运行期限制策略（来自鉴权时的热快照，不含密钥原文）。
type entryKeyLimits struct {
	Models           []string
	Accounts         []string
	MaxConcurrent    int
	DailyCreditLimit float64
}

type entryAuthInfo struct {
	KeyID    string
	KeyName  string
	KeyRealm string
	KeyBound bool
	Admin    bool
	Limits   entryKeyLimits
	// Realm 是入口解析后的最终域（cn / global）；Source 标明它来自哪一层。
	Realm  string
	Source entry.Source
}

type entryAuthKey struct{}

func withEntryAuth(r *http.Request, info entryAuthInfo) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), entryAuthKey{}, info))
}

func entryAuthFrom(r *http.Request) entryAuthInfo {
	return entryAuthFromContext(r.Context())
}

// entryAuthFromContext 从 context 取入口身份（imageGenerate 这类只拿 ctx 的复用链路）。
func entryAuthFromContext(ctx context.Context) entryAuthInfo {
	if ctx != nil {
		if info, ok := ctx.Value(entryAuthKey{}).(entryAuthInfo); ok {
			return info
		}
	}
	return entryAuthInfo{}
}

// bearerToken 取 Authorization: Bearer 的令牌片段（方案名大小写与 httpauth 同口径）。
func bearerToken(r *http.Request) string {
	const prefix = "Bearer "
	authz := r.Header.Get("Authorization")
	if !strings.HasPrefix(authz, prefix) {
		return ""
	}
	return authz[len(prefix):]
}

// gatewayAuthResult 鉴权结果：管理密钥与入口密钥分开标记。
type gatewayAuthResult struct {
	Info  entryAuthInfo
	Entry bool // true = 入口密钥；false = 管理密钥或未配置鉴权的匿名
	OK    bool
}

// adminEntryAuthInfo 管理密钥的入口身份：绑定域只影响推理落域，管理面权限由 Admin 标记。
func adminEntryAuthInfo(adminRealm string) entryAuthInfo {
	info := entryAuthInfo{Admin: true}
	if r, ok := entry.NormalizeRealm(adminRealm); ok {
		info.KeyRealm = r
		info.KeyBound = true
	}
	return info
}

// authenticateGateway 校验推理端点凭据：管理密钥（api_key）或启用中的入口密钥。
// 没有任何管理密钥且未配置入口密钥时保持老的“不鉴权”行为。
func (h *Handler) authenticateGateway(r *http.Request) gatewayAuthResult {
	snap := h.loadLive()
	adminKey := strings.TrimSpace(snap.APIKey)
	if adminKey == "" && len(snap.APIKeys) == 0 {
		return gatewayAuthResult{OK: true}
	}
	if adminKey != "" && httpauth.VerifyBearer(r, adminKey) {
		return gatewayAuthResult{Info: adminEntryAuthInfo(snap.AdminRealm), OK: true}
	}
	if tok := bearerToken(r); tok != "" {
		if k, ok := snap.LookupEntryKey(tok); ok {
			return gatewayAuthResult{
				Entry: true,
				OK:    true,
				Info: entryAuthInfo{
					KeyID:    k.ID,
					KeyName:  k.Name,
					KeyRealm: k.Realm,
					KeyBound: k.Realm != "",
					Admin:    false,
					Limits: entryKeyLimits{
						Models:           k.Models,
						Accounts:         k.Accounts,
						MaxConcurrent:    k.MaxConcurrent,
						DailyCreditLimit: k.DailyCreditLimit,
					},
				},
			}
		}
	}
	return gatewayAuthResult{}
}

// authenticateAdmin 管理面只接受管理密钥；入口密钥即使有效也不能管理面板。
// 零密钥部署（无管理密钥且无入口密钥）保持老的不鉴权行为。
func (h *Handler) authenticateAdmin(r *http.Request) gatewayAuthResult {
	snap := h.loadLive()
	adminKey := strings.TrimSpace(snap.APIKey)
	if adminKey == "" && len(snap.APIKeys) == 0 {
		return gatewayAuthResult{OK: true}
	}
	if adminKey != "" && httpauth.VerifyBearer(r, adminKey) {
		return gatewayAuthResult{Info: adminEntryAuthInfo(snap.AdminRealm), OK: true}
	}
	return gatewayAuthResult{}
}

// wantsAnthropicAuthError 与既有双协议鉴权判据一致：官方 SDK 必带 anthropic-version，
// 或使用 x-api-key 携带凭据。
func wantsAnthropicAuthError(r *http.Request) bool {
	return r.Header.Get("x-api-key") != "" || r.Header.Get("anthropic-version") != ""
}

// entryRealm 返回请求入口解析后的域。未经过入口解析（如直接调用内部函数）时兜底 cn。
func entryRealm(r *http.Request) string {
	if info := entryAuthFrom(r); info.Realm != "" {
		return info.Realm
	}
	return entry.RealmCN
}

func entryExplicitSource(src entry.Source) bool {
	return src == entry.SourceKeyBinding || src == entry.SourceExplicit
}

// entryCodedError 携带协议错误码的入口/媒体错误。
type entryCodedError struct {
	code string
	msg  string
}

func (e *entryCodedError) Error() string { return e.msg }

func codedEntryError(code, msg string) error { return &entryCodedError{code: code, msg: msg} }

// entryErrorCodeOr 优先取包装的入口错误码，否则回落调用方给的业务码。
func entryErrorCodeOr(err error, fallback string) string {
	var ce *entryCodedError
	if errors.As(err, &ce) && ce.code != "" {
		return ce.code
	}
	code := entryErrorCode(err)
	if code == "invalid_request" {
		return fallback
	}
	return code
}

// entryErrorCode 把纯逻辑层错误映射到协议错误码。
func entryErrorCode(err error) string {
	switch {
	case errors.Is(err, entry.ErrEntryConflict):
		return "entry_conflict"
	case errors.Is(err, entry.ErrInvalidRealm):
		return "invalid_realm"
	case errors.Is(err, entry.ErrLegacyModelPrefixRemoved):
		return "legacy_model_prefix_removed"
	default:
		return "invalid_request"
	}
}

// resolveEntry 结合密钥绑定域/显式声明/默认域解析入口并写回上下文。
func (h *Handler) resolveEntry(r *http.Request, auth gatewayAuthResult) (*http.Request, error) {
	if tr := requestTraceFrom(r); tr != nil {
		tr.captureEntryAuth(auth.Info)
	}
	snap := h.loadLive()
	explicit := ""
	// 入口密钥绑定域优先：绑定后完全忽略 X-Realm / ?realm=（包括非法值）。
	if !auth.Info.KeyBound {
		var err error
		explicit, err = entry.ParseExplicitRealm(r.Header.Get("X-Realm"), r.URL.Query().Get("realm"))
		if err != nil {
			return r, err
		}
	}
	res, err := entry.ResolveEntry(entry.EntryInput{
		KeyRealm:      auth.Info.KeyRealm,
		ExplicitRealm: explicit,
		DefaultRealm:  snap.DefaultRealm,
	})
	if err != nil {
		return r, err
	}
	info := auth.Info
	info.Realm = res.Realm
	info.Source = res.Source
	info.KeyBound = res.KeyBound
	r2 := withEntryAuth(r, info)
	if tr := requestTraceFrom(r2); tr != nil {
		tr.captureEntryAuth(info)
	}
	return r2, nil
}

// writeEntryError 按协议形状输出入口解析错误（400）。
func writeEntryError(w http.ResponseWriter, err error, anthropic bool) {
	code := entryErrorCode(err)
	if anthropic {
		writeAnthropicErrorCode(w, http.StatusBadRequest, "invalid_request_error", code, err.Error())
		return
	}
	writeOpenAIError(w, http.StatusBadRequest, code, err.Error())
}

// resolveEntryModel 解析请求模型名：入口域决定默认域，旧域前缀已移除（带前缀直接 400）。
func (h *Handler) resolveEntryModel(r *http.Request, rawModel string) (entry.ModelResolution, error) {
	return h.resolveEntryModelByInfo(entryAuthFrom(r), rawModel)
}

func (h *Handler) resolveEntryModelByInfo(info entryAuthInfo, rawModel string) (entry.ModelResolution, error) {
	entryRealmValue := info.Realm
	if entryRealmValue == "" {
		entryRealmValue = entry.RealmCN
	}
	return entry.ResolveModelName(entryRealmValue, rawModel)
}

// checkGenerationModelInEntryRealm 已知本域生成模型目录时，若模型不在本域却在另一域
// 存在则返回 model_not_in_entry；目录未知时放行给上游判（不猜）。
func (h *Handler) checkGenerationModelInEntryRealm(realm, bare string) (string, bool) {
	if h.cfg.Upstream == nil {
		return "", true
	}
	own := h.cfg.Upstream.GenerationModels(realm)
	if len(own) == 0 {
		return "", true
	}
	for _, mi := range own {
		if mi.ID == bare {
			return "", true
		}
	}
	otherRealm := entry.RealmGlobal
	if realm == entry.RealmGlobal {
		otherRealm = entry.RealmCN
	}
	for _, mi := range h.cfg.Upstream.GenerationModels(otherRealm) {
		if mi.ID == bare {
			return "model " + bare + " is not available on the " + realm + " entry; use the " + otherRealm + " entry key instead", false
		}
	}
	return "", true
}

// realmKnownCatalog 只读两域模型目录缓存（不触发上游探测），用于判断模型是否
// 属于当前入口域。返回 (名单, 是否已知)；任一域目录尚未探测/为空即视为未知。
func (h *Handler) realmKnownCatalog(realm string) ([]string, bool) {
	switch realm {
	case entry.RealmGlobal:
		if h.cfg.Upstream == nil || !h.cfg.GlobalEnabled {
			return nil, false
		}
		names := h.cfg.Upstream.GlobalModelsSnapshot()
		if len(names) == 0 {
			return nil, false
		}
		return names, true
	case entry.RealmCN:
		infos := cachedModelsSnapshot()
		if len(infos) == 0 {
			return nil, false
		}
		ids := make([]string, 0, len(infos))
		for _, mi := range infos {
			ids = append(ids, mi.ID)
		}
		return ids, true
	default:
		return nil, false
	}
}

func containsModelName(names []string, model string) bool {
	for _, n := range names {
		if n == model {
			return true
		}
	}
	return false
}

// checkModelInEntryRealm 已知两域目录时，若模型只在另一域存在则返回 400
// model_not_in_entry；目录未知时保持既有行为，不做猜测也不跨域重试。
func (h *Handler) checkModelInEntryRealm(realm, bare string) (string, bool) {
	if realm != entry.RealmCN && realm != entry.RealmGlobal {
		return "", true
	}
	own, ownKnown := h.realmKnownCatalog(realm)
	if !ownKnown || containsModelName(own, bare) {
		return "", true
	}
	otherRealm := entry.RealmGlobal
	if realm == entry.RealmGlobal {
		otherRealm = entry.RealmCN
	}
	other, otherKnown := h.realmKnownCatalog(otherRealm)
	if !otherKnown || !containsModelName(other, bare) {
		return "", true
	}
	msg := "model " + bare + " is not available on the " + realm + " entry; use the " + otherRealm + " entry key or X-Realm instead"
	return msg, false
}

// entryRealmFromContext 从 context 取入口解析后的域；未解析时兜底 cn。
func entryRealmFromContext(ctx context.Context) string {
	if info := entryAuthFromContext(ctx); info.Realm != "" {
		return info.Realm
	}
	return entry.RealmCN
}

// resolveEntryBodyRealm 处理非对话端点请求体里的兼容 realm 字段。
// 它等价于显式声明：绑定域密钥优先（完全忽略请求体 realm）；未绑定域时
// 与既有显式声明（X-Realm / ?realm=）不得矛盾；仅默认域/兜底结果可被覆盖。
// 返回可能带有更新后入口上下文的请求。
func (h *Handler) resolveEntryBodyRealm(r *http.Request, raw string) (*http.Request, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return r, entryRealm(r), nil
	}
	info := entryAuthFrom(r)
	// 入口密钥绑定域优先：绑定后忽略请求体 realm（包括非法值）。
	if info.KeyBound {
		current := info.Realm
		if current == "" {
			current = entryRealm(r)
		}
		return r, current, nil
	}
	br, err := entry.CanonicalRealm(raw)
	if err != nil {
		return r, "", err
	}
	if entryExplicitSource(info.Source) {
		current := info.Realm
		if current == "" {
			current = entryRealm(r)
		}
		if current != br {
			return r, "", fmt.Errorf("%w: 请求体 realm=%s 与入口域=%s 冲突", entry.ErrEntryConflict, br, current)
		}
		return r, current, nil
	}
	info.Realm = br
	info.Source = entry.SourceExplicit
	return withEntryAuth(r, info), br, nil
}

// entryFallbackAllowed 判断请求是否允许走既有跨域兜底：仅当域来自配置默认或兜底，
// 密钥绑定、显式声明都不得跨域。
func entryFallbackAllowed(r *http.Request) bool {
	info := entryAuthFrom(r)
	return !entryExplicitSource(info.Source) && !info.KeyBound
}

// defaultEntryRealm 返回无请求上下文（后台 watchdog 等）使用的目录域：配置的
// 默认域归一化结果，缺省/非法时回落 cn。
func (h *Handler) defaultEntryRealm() string {
	if r, ok := entry.NormalizeRealm(h.loadLive().DefaultRealm); ok {
		return r
	}
	return entry.RealmCN
}
