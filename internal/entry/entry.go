// Package entry 入口与域的纯逻辑：域归一化、入口优先级/冲突判定、
// 入口密钥注册表与模型名前缀兼容解析。
//
// 这里不碰 HTTP、配置文件和账号池，便于单测与多处复用；服务端中间件、
// 配置校验与面板都只依赖这一份口径，避免漂移。
package entry

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

const (
	// RealmCN 国内版域（内部 canonical 值）。
	RealmCN = "cn"
	// RealmGlobal 国际版域（内部 canonical 值）。
	RealmGlobal = "global"
	// RealmIntl 国际版对外别名，归一化为 RealmGlobal。
	RealmIntl = "intl"

	// MinKeyLen 入口密钥最小长度：太短的密钥与无鉴权区别不大。
	MinKeyLen = 8
	maxKeyLen = 1024
)

var (
	// ErrInvalidRealm 域值非法（不是 cn / global / intl）。
	ErrInvalidRealm = errors.New("invalid_realm")
	// ErrEntryConflict 同一请求里出现互相矛盾的域来源。
	ErrEntryConflict = errors.New("entry_conflict")
	// ErrRealmMismatch 模型旧前缀与入口域冲突且不允许兼容改道。
	ErrRealmMismatch = errors.New("realm_mismatch")
)

// CanonicalRealm 归一化域值：大小写不敏感、去空白；intl 归一到 global。
func CanonicalRealm(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RealmCN:
		return RealmCN, nil
	case RealmGlobal, RealmIntl:
		return RealmGlobal, nil
	default:
		return "", fmt.Errorf("%w: %q 不是合法域（cn / global / intl）", ErrInvalidRealm, raw)
	}
}

// NormalizeRealm 是 CanonicalRealm 的 (值, ok) 形式。
func NormalizeRealm(raw string) (string, bool) {
	r, err := CanonicalRealm(raw)
	return r, err == nil
}

// APIKey 入口密钥配置项。Enabled 缺省 true（JSON 里省略 enabled 不等于停用）。
type APIKey struct {
	ID               string   `json:"id"`
	Name             string   `json:"name,omitempty"`
	Key              string   `json:"key,omitempty"`
	Realm            string   `json:"realm,omitempty"`
	Enabled          bool     `json:"enabled"`
	Models           []string `json:"models,omitempty"`
	Accounts         []string `json:"accounts,omitempty"`
	MaxConcurrent    int      `json:"max_concurrent,omitempty"`
	DailyCreditLimit float64  `json:"daily_credit_limit,omitempty"`
	// CreatedAt/DeletedAt 生命周期时间（RFC3339 文本；旧配置可为空）。软删除后
	// Key 会被抹成空串、Enabled=false，但 id/name/realm/时间保留用于历史归属。
	CreatedAt string `json:"created_at,omitempty"`
	DeletedAt string `json:"deleted_at,omitempty"`
}

// Deleted 报告该条目是否为软删除的历史记录（永不再参与鉴权）。
func (k APIKey) Deleted() bool { return strings.TrimSpace(k.DeletedAt) != "" }

// UnmarshalJSON 让省略 enabled 时保持默认启用；显式 false 才是停用。
func (k *APIKey) UnmarshalJSON(data []byte) error {
	var raw struct {
		ID               string   `json:"id"`
		Name             string   `json:"name"`
		Key              string   `json:"key"`
		Realm            string   `json:"realm"`
		Enabled          *bool    `json:"enabled"`
		Models           []string `json:"models"`
		Accounts         []string `json:"accounts"`
		MaxConcurrent    int      `json:"max_concurrent"`
		DailyCreditLimit float64  `json:"daily_credit_limit"`
		CreatedAt        string   `json:"created_at"`
		DeletedAt        string   `json:"deleted_at"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*k = APIKey{
		ID:               raw.ID,
		Name:             raw.Name,
		Key:              raw.Key,
		Realm:            raw.Realm,
		Enabled:          true,
		Models:           raw.Models,
		Accounts:         raw.Accounts,
		MaxConcurrent:    raw.MaxConcurrent,
		DailyCreditLimit: raw.DailyCreditLimit,
		CreatedAt:        raw.CreatedAt,
		DeletedAt:        raw.DeletedAt,
	}
	if raw.Enabled != nil {
		k.Enabled = *raw.Enabled
	}
	return nil
}

// NormalizeKeys 校验并归一化入口密钥列表。
// 校验项：id/key 非空且唯一、密钥长度与空白字符、域合法、限额非负。
func NormalizeKeys(in []APIKey) ([]APIKey, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]APIKey, 0, len(in))
	seenID := make(map[string]int, len(in))
	seenKey := make(map[string]int, len(in))
	for i, k := range in {
		pos := i + 1
		k.ID = strings.TrimSpace(k.ID)
		k.Name = strings.TrimSpace(k.Name)
		k.Key = strings.TrimSpace(k.Key)
		k.Realm = strings.TrimSpace(k.Realm)
		k.CreatedAt = strings.TrimSpace(k.CreatedAt)
		k.DeletedAt = strings.TrimSpace(k.DeletedAt)
		if k.ID == "" {
			return nil, fmt.Errorf("第 %d 项: id 不能为空", pos)
		}
		if k.Deleted() {
			// 软删除记录：secret 立即抹除且永不可认证；允许空 key 进入配置。
			k.Key = ""
			k.Enabled = false
		} else {
			if k.Key == "" {
				return nil, fmt.Errorf("第 %d 项（%s）: key 不能为空", pos, k.ID)
			}
			if strings.ContainsAny(k.Key, " \t\r\n") {
				return nil, fmt.Errorf("第 %d 项（%s）: key 不能包含空白字符", pos, k.ID)
			}
			if len(k.Key) < MinKeyLen {
				return nil, fmt.Errorf("第 %d 项（%s）: key 长度不足 %d", pos, k.ID, MinKeyLen)
			}
			if len(k.Key) > maxKeyLen {
				return nil, fmt.Errorf("第 %d 项（%s）: key 长度超过 %d", pos, k.ID, maxKeyLen)
			}
		}
		if j, dup := seenID[k.ID]; dup {
			return nil, fmt.Errorf("第 %d 项: id %q 与第 %d 项重复", pos, k.ID, j+1)
		}
		if k.Key != "" {
			if j, dup := seenKey[k.Key]; dup {
				return nil, fmt.Errorf("第 %d 项（%s）: key 与第 %d 项重复", pos, k.ID, j+1)
			}
			seenKey[k.Key] = i
		}
		if k.Realm != "" {
			r, err := CanonicalRealm(k.Realm)
			if err != nil {
				return nil, fmt.Errorf("第 %d 项（%s）: %w", pos, k.ID, err)
			}
			k.Realm = r
		}
		if k.MaxConcurrent < 0 {
			return nil, fmt.Errorf("第 %d 项（%s）: max_concurrent 不能为负", pos, k.ID)
		}
		if k.DailyCreditLimit < 0 || math.IsNaN(k.DailyCreditLimit) || math.IsInf(k.DailyCreditLimit, 0) {
			return nil, fmt.Errorf("第 %d 项（%s）: daily_credit_limit 必须为非负有限数", pos, k.ID)
		}
		k.Models = cleanList(k.Models)
		k.Accounts = cleanList(k.Accounts)
		seenID[k.ID] = i
		out = append(out, k)
	}
	return out, nil
}

func cleanList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if v := strings.TrimSpace(s); v != "" {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneKey(k APIKey) APIKey {
	k.Models = append([]string(nil), k.Models...)
	k.Accounts = append([]string(nil), k.Accounts...)
	return k
}

// CloneKeys 深拷贝入口密钥列表（调用方用于生成只读快照）。
func CloneKeys(in []APIKey) []APIKey {
	if len(in) == 0 {
		return nil
	}
	out := make([]APIKey, len(in))
	for i, k := range in {
		out[i] = cloneKey(k)
	}
	return out
}

// Registry 是启用中入口密钥的只读查找表。
type Registry struct {
	entries []APIKey
	digests [][32]byte
}

// NewRegistry 构建查找表：停用或空密钥不进入（永远不能通过鉴权）。
func NewRegistry(keys []APIKey) *Registry {
	r := &Registry{}
	for _, k := range keys {
		if !k.Enabled || strings.TrimSpace(k.Key) == "" {
			continue
		}
		r.entries = append(r.entries, cloneKey(k))
		r.digests = append(r.digests, sha256.Sum256([]byte(k.Key)))
	}
	return r
}

// Len 返回启用密钥数量。
func (r *Registry) Len() int {
	if r == nil {
		return 0
	}
	return len(r.entries)
}

// Lookup 按密钥找入口密钥。摘要 + 常量时间比较；遍历全部条目，不因命中提前返回。
func (r *Registry) Lookup(key string) (APIKey, bool) {
	if r == nil || key == "" || len(r.digests) == 0 {
		return APIKey{}, false
	}
	sum := sha256.Sum256([]byte(key))
	found := -1
	for i := range r.digests {
		if subtle.ConstantTimeCompare(sum[:], r.digests[i][:]) == 1 {
			found = i
		}
	}
	if found < 0 {
		return APIKey{}, false
	}
	return cloneKey(r.entries[found]), true
}

// entryPathRoots 允许挂在 /cn、/intl 下的顶层路由段。面板路径不在此列。
var entryPathRoots = map[string]bool{
	"v1": true, "messages": true, "mcp": true, "codex": true, "v2": true,
}

// ParseEntryPath 解析显式路径入口：/cn/... 或 /intl/...。
// 返回归一化域与剥离前缀后的路径（保留前导 /）。
func ParseEntryPath(path string) (realm, rest string, ok bool) {
	if !strings.HasPrefix(path, "/") {
		return "", "", false
	}
	trimmed := strings.TrimPrefix(path, "/")
	seg, after, cut := strings.Cut(trimmed, "/")
	if !cut || after == "" {
		return "", "", false
	}
	switch seg {
	case "cn":
		realm = RealmCN
	case "intl":
		realm = RealmGlobal
	default:
		return "", "", false
	}
	root, _, _ := strings.Cut(after, "/")
	if !entryPathRoots[root] {
		return "", "", false
	}
	return realm, "/" + after, true
}

// ParseExplicitRealm 合并校验 X-Realm 头与 ?realm= 查询参数。
// 两者都空返回 ""；同时存在且不一致返回 ErrEntryConflict；非法值返回 ErrInvalidRealm。
func ParseExplicitRealm(header, query string) (string, error) {
	h := strings.TrimSpace(header)
	q := strings.TrimSpace(query)
	if h == "" && q == "" {
		return "", nil
	}
	var hr, qr string
	var err error
	if h != "" {
		if hr, err = CanonicalRealm(h); err != nil {
			return "", fmt.Errorf("X-Realm: %w", err)
		}
	}
	if q != "" {
		if qr, err = CanonicalRealm(q); err != nil {
			return "", fmt.Errorf("realm 参数: %w", err)
		}
	}
	if h != "" && q != "" && hr != qr {
		return "", fmt.Errorf("%w: X-Realm=%s 与 realm=%s 不一致", ErrEntryConflict, hr, qr)
	}
	if h != "" {
		return hr, nil
	}
	return qr, nil
}

// Source 入口域最终来源。
type Source string

const (
	SourcePath       Source = "path"
	SourceKeyBinding Source = "key"
	SourceExplicit   Source = "explicit"
	SourceDefault    Source = "default"
	SourceFallback   Source = "fallback"
)

// EntryInput 一次请求的入口解析输入。各域值允许为空。
type EntryInput struct {
	PathRealm     string // 显式路径前缀解析出的域
	KeyRealm      string // 入口密钥绑定域
	ExplicitRealm string // X-Realm / ?realm=
	DefaultRealm  string // 网关默认域
}

// EntryResolution 解析结果。
type EntryResolution struct {
	Realm     string
	Source    Source
	KeyBound  bool
	PathRealm string
}

// Explicit 报告请求是否显式指定了入口/域（路径 / 密钥绑定 / 显式声明）。
// 跨域回退与旧前缀跨域兼容只对非显式请求生效。
func (r EntryResolution) Explicit() bool {
	return r.Source == SourcePath || r.Source == SourceKeyBinding || r.Source == SourceExplicit
}

// ResolveEntry 按权威优先级解析域：路径 → 密钥绑定 → 显式声明 → 默认域 → cn。
// 任一来源之间冲突返回 ErrEntryConflict；非法值返回 ErrInvalidRealm。
func ResolveEntry(in EntryInput) (EntryResolution, error) {
	norm := func(label, raw string) (string, error) {
		if strings.TrimSpace(raw) == "" {
			return "", nil
		}
		r, err := CanonicalRealm(raw)
		if err != nil {
			return "", fmt.Errorf("%s: %w", label, err)
		}
		return r, nil
	}
	pathR, err := norm("路径入口", in.PathRealm)
	if err != nil {
		return EntryResolution{}, err
	}
	keyR, err := norm("密钥绑定域", in.KeyRealm)
	if err != nil {
		return EntryResolution{}, err
	}
	explicitR, err := norm("显式域", in.ExplicitRealm)
	if err != nil {
		return EntryResolution{}, err
	}
	if pathR != "" && keyR != "" && pathR != keyR {
		return EntryResolution{}, fmt.Errorf("%w: 路径入口=%s 与密钥绑定域=%s 冲突", ErrEntryConflict, pathR, keyR)
	}
	if pathR != "" && explicitR != "" && pathR != explicitR {
		return EntryResolution{}, fmt.Errorf("%w: 路径入口=%s 与显式域=%s 冲突", ErrEntryConflict, pathR, explicitR)
	}
	if keyR != "" && explicitR != "" && keyR != explicitR {
		return EntryResolution{}, fmt.Errorf("%w: 密钥绑定域=%s 与显式域=%s 冲突", ErrEntryConflict, keyR, explicitR)
	}
	res := EntryResolution{KeyBound: keyR != "", PathRealm: pathR}
	switch {
	case pathR != "":
		res.Realm, res.Source = pathR, SourcePath
	case keyR != "":
		res.Realm, res.Source = keyR, SourceKeyBinding
	case explicitR != "":
		res.Realm, res.Source = explicitR, SourceExplicit
	default:
		if strings.TrimSpace(in.DefaultRealm) != "" {
			r, derr := CanonicalRealm(in.DefaultRealm)
			if derr != nil {
				return EntryResolution{}, fmt.Errorf("默认域: %w", derr)
			}
			res.Realm, res.Source = r, SourceDefault
		} else {
			res.Realm, res.Source = RealmCN, SourceFallback
		}
	}
	return res, nil
}

// SplitModelPrefix 剥离旧模型域前缀（cn: / global: / intl:）。
// 只有冒号前恰为合法域 token 才剥离，其余冒号属于模型名本身。
func SplitModelPrefix(model string) (prefixRealm, bare string, has bool) {
	i := strings.IndexByte(model, ':')
	if i < 0 {
		return "", model, false
	}
	switch model[:i] {
	case "cn":
		return RealmCN, model[i+1:], true
	case "global", "intl":
		return RealmGlobal, model[i+1:], true
	default:
		return "", model, false
	}
}

// ParseModelRef 解析内部保存的带旧前缀模型引用（别名/路由目标、粘性会话键等）。
// 与请求入口无关：裸名归 cn，前缀为 cn / global / intl 时剥掉并归一到内部域。
// 请求模型入口解析仍必须走 ResolveModelName，不能用本函数替代。
func ParseModelRef(model string) (realm, bare string) {
	prefix, bare, has := SplitModelPrefix(model)
	if !has {
		return RealmCN, model
	}
	r, ok := NormalizeRealm(prefix)
	if !ok {
		return RealmCN, model
	}
	return r, bare
}

// ModelResolution 模型名解析结果。
type ModelResolution struct {
	Realm         string
	Bare          string
	PrefixRealm   string
	Legacy        bool // 输入带了旧前缀
	LegacyReroute bool // 兼容窗口下按旧前缀改道到了另一域
}

// ResolveModelName 按入口域解析请求模型名。
//
//   - 裸名：直接用入口域。
//   - 旧前缀与入口域一致：剥离前缀，标记 Legacy（调用方可记废弃日志）。
//   - 旧前缀与入口域不一致：
//   - allowLegacyCross=true（兼容窗口且请求未显式绑定入口）：按前缀改道；
//   - 否则返回 ErrRealmMismatch（不静默打到另一域）。
func ResolveModelName(entryRealm, rawModel string, allowLegacyCross bool) (ModelResolution, error) {
	er, err := CanonicalRealm(entryRealm)
	if err != nil {
		return ModelResolution{}, fmt.Errorf("入口域: %w", err)
	}
	prefix, bare, has := SplitModelPrefix(rawModel)
	if !has {
		return ModelResolution{Realm: er, Bare: rawModel}, nil
	}
	pr, err := CanonicalRealm(prefix)
	if err != nil {
		return ModelResolution{}, fmt.Errorf("模型前缀: %w", err)
	}
	if pr == er {
		return ModelResolution{Realm: er, Bare: bare, PrefixRealm: pr, Legacy: true}, nil
	}
	if allowLegacyCross {
		return ModelResolution{Realm: pr, Bare: bare, PrefixRealm: pr, Legacy: true, LegacyReroute: true}, nil
	}
	return ModelResolution{}, fmt.Errorf("%w: 模型 %q 的旧前缀 %s 与入口域 %s 冲突；请改用对应入口的密钥或切换默认域",
		ErrRealmMismatch, rawModel, pr, er)
}
