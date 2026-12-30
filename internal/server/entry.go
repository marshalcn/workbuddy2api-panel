// entry.go 入口化的请求鉴权与上下文。入口密钥注册表、域解析与错误形状
// 统一收在这里，让所有复用认证包装器的端点自动获得同一口径。
package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/misakano7545/workbuddy2api-panel/internal/httpauth"
)

// entryAuthInfo 请求级入口身份上下文（不含密钥原文）。后续入口域解析会在此
// 基础上补充最终域、来源等字段；日志/归档只允许读取身份信息。
type entryAuthInfo struct {
	KeyID    string
	KeyName  string
	KeyRealm string
	KeyBound bool
	Admin    bool
}

type entryAuthKey struct{}

func withEntryAuth(r *http.Request, info entryAuthInfo) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), entryAuthKey{}, info))
}

func entryAuthFrom(r *http.Request) entryAuthInfo {
	if info, ok := r.Context().Value(entryAuthKey{}).(entryAuthInfo); ok {
		return info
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

// authenticateGateway 校验推理端点凭据：管理密钥（api_key）或启用中的入口密钥。
// 没有任何管理密钥且未配置入口密钥时保持老的“不鉴权”行为。
func (h *Handler) authenticateGateway(r *http.Request) gatewayAuthResult {
	snap := h.loadLive()
	adminKey := strings.TrimSpace(snap.APIKey)
	if adminKey == "" && len(snap.APIKeys) == 0 {
		return gatewayAuthResult{OK: true}
	}
	if adminKey != "" && httpauth.VerifyBearer(r, adminKey) {
		return gatewayAuthResult{Info: entryAuthInfo{Admin: true}, OK: true}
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
		return gatewayAuthResult{Info: entryAuthInfo{Admin: true}, OK: true}
	}
	return gatewayAuthResult{}
}

// wantsAnthropicAuthError 与既有双协议鉴权判据一致：官方 SDK 必带 anthropic-version，
// 或使用 x-api-key 携带凭据。
func wantsAnthropicAuthError(r *http.Request) bool {
	return r.Header.Get("x-api-key") != "" || r.Header.Get("anthropic-version") != ""
}
