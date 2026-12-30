package server

import (
	"net/http"
	"sort"
	"strings"

	"github.com/misakano7545/workbuddy2api-panel/internal/modelrules"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

// reasoningOffEffort 是「关闭思考」在档位表里的声明值。上游 supportedEfforts 不含
// 它（它是开关不是档位），但网关与面板都允许 off，客户端要把它当合法选项就必须在
// 列表里看到——否则「支持哪些档位」与「能不能关」两份声明会互相矛盾。
const reasoningOffEffort = "off"

// declareReasoning 修正 /v1/models 里两份「客户端会直接读」的思考档位声明：
//
//  1. reasoning_default_effort —— 客户端据此预填默认档。上游给的值是「上游自己的
//     默认档」（典型 high），而网关实际会在缺档时补 thinking.default_effort
//     （默认 max，或按模型覆盖）。沿用上游值会让客户端预填 high，把网关的补档
//     抵消掉，所以策略开启时改写为网关解析后的**实际生效档**；策略关闭时保持
//     上游原值（网关不再干预）。
//  2. reasoning_supported_efforts 追加 off —— 仅 can_disable_thinking 的模型：
//     网关允许 off 关闭思考，档位表里也要能选到。
//
// 不新增网关专有字段：下游只看到列表里既有的通用字段（id/context_length/
// max_output_tokens/能力旗标/reasoning_*），标准客户端忽略未知键、认得的客户端
// 直接拿到正确值。
//
// supported 为空（模型没有档位表）时不声明任何字段：不编造档位。
func (h *Handler) declareReasoning(entry map[string]any, realm, bare string, supported []string) {
	if len(supported) == 0 {
		return
	}
	if policy := h.effortPolicy(); policy != nil && policy.Enabled {
		target := upstream.ResolveGatewayEffort(policy.DefaultEffortFor(realm, bare), supported)
		if target == reasoningOffEffort {
			// 网关默认关思考：别把 off 写进「默认档」（它不是一个可发送的档位），
			// 客户端不填档位即可，网关会关掉；填了档位则按客户端优先生效。
			delete(entry, "reasoning_default_effort")
		} else if target != "" {
			entry["reasoning_default_effort"] = target
		}
	}
	if disable, _ := entry["can_disable_thinking"].(bool); disable && !hasEffort(supported, reasoningOffEffort) {
		entry["reasoning_supported_efforts"] = append(append([]string(nil), supported...), reasoningOffEffort)
	}
}

// effortPolicy 取当前网关思考档位策略（热更后的快照）；未接入上游客户端时 nil。
func (h *Handler) effortPolicy() *upstream.EffortPolicy {
	if h.cfg.Upstream == nil {
		return nil
	}
	return h.cfg.Upstream.EffortPolicy()
}

// hasEffort 精确匹配档位（大小写不敏感，与 payload 侧归一化同口径）。
func hasEffort(efforts []string, want string) bool {
	for _, e := range efforts {
		if strings.EqualFold(strings.TrimSpace(e), want) {
			return true
		}
	}
	return false
}

// Anthropic 形状的 GET /v1/models（口径照上游 bridge/server.mjs:anthropicModelList）。
//
// 同一个端点两种协议共用（见 withDualAuth 与 handler.go:models）：OpenAI 系客户端要
// object:list + data[]，Anthropic SDK / Claude Code 的 models.list() 要
// type/display_name/created_at + has_more/first_id/last_id。按 anthropic-version 头或
// `?beta` 参数区分请求方，与上游同一判据。
//
// 刻意不加「带 x-api-key 就算 Anthropic」：OpenAI 形状的客户端也可能用 x-api-key
// 携带密钥，判据放宽会让它们突然收到解析不了的响应；官方 Anthropic SDK 必定带
// anthropic-version。
//
// 不内置 Claude 模型别名表：本仓别名只有一个来源 config models.aliases（issue #30），
// 写死一张 claude-* 表会变成第二个事实源，配置里没有的名字列出来也调不通。

// anthropicModelCreatedAt 固定时间戳：上游目录没有 created 字段，Anthropic 只要求
// 是 RFC3339 串；不按请求时间生成——同一份目录每次列的 created_at 必须稳定。
const anthropicModelCreatedAt = "2025-01-01T00:00:00Z"

// wantsAnthropicModelShape 报告这次 /v1/models 是否按 Anthropic 形状回。
func wantsAnthropicModelShape(r *http.Request) bool {
	if r.Header.Get("anthropic-version") != "" {
		return true
	}
	return r.URL.Query().Has("beta")
}

// anthropicModelList 把当前入口域的条目与 models.aliases 映射成 Anthropic
// ListModelsResponse 形状。id 统一为裸名（不带域前缀），别名只列当前入口域
// 配置的那些；通配键是模式不是模型 id，跳过。
//
// limit / after_id 不实现分页：上游同样忽略，has_more 恒 false，客户端一次拿全量。
func anthropicModelList(entries []map[string]any, aliases map[string]string, realm string) map[string]any {
	if realm != "global" {
		realm = "cn"
	}
	data := make([]map[string]any, 0, len(entries)+len(aliases))
	seen := make(map[string]struct{}, len(entries)+len(aliases))
	add := func(id, name string) {
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		if name == "" {
			name = id
		}
		data = append(data, map[string]any{
			"type":         "model",
			"id":           id,
			"display_name": name,
			"created_at":   anthropicModelCreatedAt,
		})
	}

	// 真实模型：沿用 modelList 的 id/name（当前入口域、裸名、已含黑/白名单过滤）。
	for _, e := range entries {
		id, _ := e["id"].(string)
		name, _ := e["name"].(string)
		add(id, name)
	}

	keys := make([]string, 0, len(aliases))
	for key := range aliases {
		keys = append(keys, key)
	}
	sort.Strings(keys) // map 无序；固定顺序让客户端与测试拿到稳定列表
	prefix := realm + ":"
	for _, key := range keys {
		if strings.ContainsAny(key, "*?") {
			continue
		}
		bare, ok := strings.CutPrefix(key, prefix)
		if !ok || bare == "" {
			continue // 另一域的别名不在此入口暴露
		}
		if _, valid := modelrules.ParseTargetInRealm(realm, aliases[key]); !valid {
			continue // 跨域旧别名被忽略，不对外暴露
		}
		add(bare, bare)
	}

	body := map[string]any{
		"data":     data,
		"has_more": false,
		"first_id": nil,
		"last_id":  nil,
	}
	if len(data) > 0 {
		body["first_id"] = data[0]["id"]
		body["last_id"] = data[len(data)-1]["id"]
	}
	return body
}
