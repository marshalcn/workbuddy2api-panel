package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

const sseOKWithCredit5 = "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"glm-5.2\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"}}]}\n\n" +
	"data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"glm-5.2\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2,\"credit\":5}}\n\n" +
	"data: [DONE]\n\n"

type limitTokenRecorder struct {
	mu     sync.Mutex
	tokens []string
	calls  int
}

func (l *limitTokenRecorder) snapshot() (int, []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls, append([]string(nil), l.tokens...)
}

func limitTestUpstream(t *testing.T, rec *limitTokenRecorder, body string, isStream bool) *upstream.Client {
	t.Helper()
	return newFakeUpstream(t, func(authz string) (int, string, bool) {
		rec.mu.Lock()
		rec.calls++
		rec.tokens = append(rec.tokens, authz)
		rec.mu.Unlock()
		return 200, body, isStream
	})
}

func limitChatReq(h *Handler, key, model string) *httptest.ResponseRecorder {
	body := `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestEntryKeyModelRestrictionWildcardAliasAndRoute 模型白名单支持通配、大小写不敏感，
// 别名/路由解析前后原名或目标名任一匹配即放行；不允许返回 403 key_restricted 且不触达上游。
func TestEntryKeyModelRestrictionWildcardAliasAndRoute(t *testing.T) {
	resetDynamicModelsCache()
	rec := &limitTokenRecorder{}
	live := livecfg.New(livecfg.Snapshot{
		APIKey: testAdminKey,
		APIKeys: []entry.APIKey{
			{ID: "k-wild", Key: "sk-wild-111111", Enabled: true, Models: []string{"glm-*"}},
			{ID: "k-alias-target", Key: "sk-target-222222", Enabled: true, Models: []string{"glm-5.2"}},
			{ID: "k-alias-source", Key: "sk-source-333333", Enabled: true, Models: []string{"my-alias"}},
			{ID: "k-route-source", Key: "sk-route-444444", Enabled: true, Models: []string{"r-alias"}},
			{ID: "k-deny", Key: "sk-deny-555555", Enabled: true, Models: []string{"other-*"}},
		},
		ModelAliases: livecfg.NormalizeModelAliases([]string{"my-alias=glm-5.2"}),
		ModelRoutes: []livecfg.ModelRoute{
			{Realm: "cn", Match: "r-alias", Target: "glm-5.2", OverrideCatalog: true},
		},
	})
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at-u1", ExpiresAt: 9999999999})
	h := NewHandler(Config{
		Pool: p, Upstream: limitTestUpstream(t, rec, sseOK, true), Live: live,
	})

	if r := limitChatReq(h, "sk-wild-111111", "GLM-5.2"); r.Code != 200 {
		t.Fatalf("通配+大小写不敏感应放行：%d %s", r.Code, r.Body)
	}
	if r := limitChatReq(h, "sk-wild-111111", "deepseek-v4.1-flash"); r.Code != 403 || openAIErrorCode(t, r) != "key_restricted" {
		t.Fatalf("白名单外模型应 403 key_restricted：%d %s", r.Code, r.Body)
	}
	callsBefore, _ := rec.snapshot()
	if callsBefore != 1 {
		t.Fatalf("被拒模型不应触达上游，calls=%d", callsBefore)
	}
	if st, _ := p.Status("u1"); st.Cooling || st.Disabled || st.ErrTotal != 0 || st.ConsecutiveFails != 0 {
		t.Fatalf("被拒模型不得产生冷却/罚号：%+v", st)
	}

	// 别名：目标名匹配放行；原名匹配放行；两者都不匹配拒绝。
	if r := limitChatReq(h, "sk-target-222222", "my-alias"); r.Code != 200 {
		t.Fatalf("别名目标匹配应放行：%d %s", r.Code, r.Body)
	}
	if r := limitChatReq(h, "sk-source-333333", "my-alias"); r.Code != 200 {
		t.Fatalf("别名原名匹配应放行：%d %s", r.Code, r.Body)
	}
	if r := limitChatReq(h, "sk-source-333333", "glm-5.2"); r.Code != 403 || openAIErrorCode(t, r) != "key_restricted" {
		t.Fatalf("原名/目标名都不匹配应拒绝：%d %s", r.Code, r.Body)
	}
	// 路由：原名/目标名任一匹配。
	if r := limitChatReq(h, "sk-target-222222", "r-alias"); r.Code != 200 {
		t.Fatalf("路由目标匹配应放行：%d %s", r.Code, r.Body)
	}
	if r := limitChatReq(h, "sk-route-444444", "r-alias"); r.Code != 200 {
		t.Fatalf("路由原名匹配应放行：%d %s", r.Code, r.Body)
	}
	if r := limitChatReq(h, "sk-deny-555555", "glm-5.2"); r.Code != 403 || openAIErrorCode(t, r) != "key_restricted" {
		t.Fatalf("拒绝模型应 403：%d %s", r.Code, r.Body)
	}

	// Anthropic /v1/messages 同样拒绝且保持 Anthropic 错误形状与 code。
	callsBefore, _ = rec.snapshot()
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"glm-5.2","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("x-api-key", "sk-deny-555555")
	req.Header.Set("anthropic-version", "2023-06-01")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 403 {
		t.Fatalf("Anthropic 拒绝应 403：%d %s", rr.Code, rr.Body)
	}
	var ae struct {
		Type  string `json:"type"`
		Error struct {
			Type string `json:"type"`
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &ae); err != nil {
		t.Fatalf("Anthropic 错误不是 JSON：%v %s", err, rr.Body)
	}
	if ae.Type != "error" || ae.Error.Type != "permission_error" || ae.Error.Code != "key_restricted" {
		t.Fatalf("Anthropic 错误形状不对：%s", rr.Body)
	}
	if callsAfter, _ := rec.snapshot(); callsAfter != callsBefore {
		t.Fatalf("Anthropic 被拒模型不应触达上游：%d -> %d", callsBefore, callsAfter)
	}
}

// TestEntryKeyAccountRestrictionIntersectsDomain 账号白名单只允许列出的 UID，并与域/模型
// 限制取交集；其他健康账号绝不被选中。
func TestEntryKeyAccountRestrictionIntersectsDomain(t *testing.T) {
	rec := &limitTokenRecorder{}
	live := livecfg.New(livecfg.Snapshot{
		APIKey: testAdminKey,
		APIKeys: []entry.APIKey{
			{ID: "k-cn", Key: "sk-cn-111111", Realm: entry.RealmCN, Enabled: true, Accounts: []string{"cn-2"}},
			{ID: "k-gl", Key: "sk-gl-222222", Realm: entry.RealmGlobal, Enabled: true, Accounts: []string{"cn-1", "gl-1"}},
			{ID: "k-both", Key: "sk-both-333333", Realm: entry.RealmCN, Enabled: true,
				Accounts: []string{"cn-1"}, Models: []string{"glm-*"}},
		},
	})
	p := testPoolWith(
		&auth.Auth{UID: "cn-1", Domain: "www.codebuddy.cn", AccessToken: "at-cn1", ExpiresAt: 9999999999},
		&auth.Auth{UID: "cn-2", Domain: "www.codebuddy.cn", AccessToken: "at-cn2", ExpiresAt: 9999999999},
		&auth.Auth{UID: "gl-1", Domain: "www.workbuddy.ai", AccessToken: "at-gl1", ExpiresAt: 9999999999},
	)
	h := NewHandler(Config{
		Pool: p, Upstream: limitTestUpstream(t, rec, sseOK, true), GlobalEnabled: true, Live: live,
	})

	for i := 0; i < 5; i++ {
		if r := limitChatReq(h, "sk-cn-111111", "glm-5.2"); r.Code != 200 {
			t.Fatalf("cn 账号限制请求失败：%d %s", r.Code, r.Body)
		}
	}
	_, tokens := rec.snapshot()
	for _, tok := range tokens {
		if tok != "Bearer at-cn2" {
			t.Fatalf("cn 密钥只能选 cn-2，实际上游 token=%q 全部=%v", tok, tokens)
		}
	}

	rec.mu.Lock()
	rec.calls, rec.tokens = 0, nil
	rec.mu.Unlock()
	for i := 0; i < 5; i++ {
		if r := limitChatReq(h, "sk-gl-222222", "glm-5.2"); r.Code != 200 {
			t.Fatalf("global 账号限制请求失败：%d %s", r.Code, r.Body)
		}
	}
	_, tokens = rec.snapshot()
	for _, tok := range tokens {
		if tok != "Bearer at-gl1" {
			t.Fatalf("global 密钥只能选 global 域内白名单 gl-1（不能选 cn-1），实际=%q 全部=%v", tok, tokens)
		}
	}

	// 账号与模型限制取交集：模型被拒时不选号、不触达上游。
	rec.mu.Lock()
	rec.calls, rec.tokens = 0, nil
	rec.mu.Unlock()
	if r := limitChatReq(h, "sk-both-333333", "deepseek-v4.1-flash"); r.Code != 403 || openAIErrorCode(t, r) != "key_restricted" {
		t.Fatalf("账号+模型交集应拒绝未允许模型：%d %s", r.Code, r.Body)
	}
	if calls, _ := rec.snapshot(); calls != 0 {
		t.Fatalf("交集拒绝不应触达上游，calls=%d", calls)
	}
	if r := limitChatReq(h, "sk-both-333333", "glm-5.2"); r.Code != 200 {
		t.Fatalf("交集内模型+账号应放行：%d %s", r.Code, r.Body)
	}
	if _, tokens = rec.snapshot(); len(tokens) != 1 || tokens[0] != "Bearer at-cn1" {
		t.Fatalf("交集放行应只选白名单账号 cn-1，实际=%v", tokens)
	}
}

// TestEntryKeyMaxConcurrent 在途并发超限返回 429 key_concurrency_limit，不触达上游；
// 释放后下一请求立即放行。
func TestEntryKeyMaxConcurrent(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	calls := 0
	up := &upstream.Client{
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			once.Do(func() { close(started) })
			<-release
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseOK)),
			}, nil
		})},
		ChatBaseCN:    "https://fake.example",
		BillingBaseCN: "https://fake.example",
	}
	live := livecfg.New(livecfg.Snapshot{
		APIKey: testAdminKey,
		APIKeys: []entry.APIKey{
			{ID: "k-conc", Key: "sk-conc-111111", Enabled: true, MaxConcurrent: 1},
		},
	})
	h := NewHandler(Config{
		Pool:     testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at-u1", ExpiresAt: 9999999999}),
		Upstream: up, Live: live,
	})

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- limitChatReq(h, "sk-conc-111111", "glm-5.2") }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("首个请求未触达上游")
	}
	rec := limitChatReq(h, "sk-conc-111111", "glm-5.2")
	if rec.Code != 429 || openAIErrorCode(t, rec) != "key_concurrency_limit" {
		t.Fatalf("并发超限应 429 key_concurrency_limit：%d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("并发超限应带 Retry-After 可重试提示")
	}
	mu.Lock()
	if calls != 1 {
		mu.Unlock()
		t.Fatalf("并发被拒请求不应触达上游，calls=%d", calls)
	}
	mu.Unlock()
	close(release)
	select {
	case r1 := <-done:
		if r1.Code != 200 {
			t.Fatalf("首个请求应成功：%d %s", r1.Code, r1.Body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("首个请求未结束")
	}
	// release 后并发名额归还：下一请求（阻塞上游已放行）立即成功。
	rec = limitChatReq(h, "sk-conc-111111", "glm-5.2")
	if rec.Code != 200 {
		t.Fatalf("并发名额释放后下一请求应成功：%d %s", rec.Code, rec.Body)
	}
}

// TestEntryKeyDailyCreditLimit 按 CST 日累计观测 credit，超限返回 429 key_daily_limit；
// 不触达上游、不扣费、不冷却；不同密钥额度独立；热改上限与跨 CST 日界生效。
func TestEntryKeyDailyCreditLimit(t *testing.T) {
	rec := &limitTokenRecorder{}
	live := livecfg.New(livecfg.Snapshot{
		APIKey: testAdminKey,
		APIKeys: []entry.APIKey{
			{ID: "k-daily", Key: "sk-daily-111111", Enabled: true, DailyCreditLimit: 5},
			{ID: "k-other", Key: "sk-other-222222", Enabled: true, DailyCreditLimit: 5},
		},
	})
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at-u1", ExpiresAt: 9999999999})
	h := NewHandler(Config{
		Pool: p, Upstream: limitTestUpstream(t, rec, sseOKWithCredit5, true), Live: live,
	})
	if r := limitChatReq(h, "sk-daily-111111", "glm-5.2"); r.Code != 200 {
		t.Fatalf("首次请求应成功：%d %s", r.Code, r.Body)
	}
	if got := h.entryLimits.dailyUsed("k-daily"); got != 5 {
		t.Fatalf("当日 credit 应累计 5，实际 %.2f", got)
	}
	callsBefore, _ := rec.snapshot()
	if r := limitChatReq(h, "sk-daily-111111", "glm-5.2"); r.Code != 429 || openAIErrorCode(t, r) != "key_daily_limit" {
		t.Fatalf("超每日额度应 429 key_daily_limit：%d %s", r.Code, r.Body)
	}
	if callsAfter, _ := rec.snapshot(); callsAfter != callsBefore {
		t.Fatalf("超限请求不应触达上游：%d -> %d", callsBefore, callsAfter)
	}
	if got := h.entryLimits.dailyUsed("k-daily"); got != 5 {
		t.Fatalf("被拒不扣费，used=%.2f", got)
	}
	if st, _ := p.Status("u1"); st.Cooling || st.Disabled || st.ErrTotal != 0 || st.ConsecutiveFails != 0 {
		t.Fatalf("每日额度拒绝不得产生冷却/罚号：%+v", st)
	}
	// 不跨密钥共享额度。
	if r := limitChatReq(h, "sk-other-222222", "glm-5.2"); r.Code != 200 {
		t.Fatalf("另一密钥额度应独立：%d %s", r.Code, r.Body)
	}

	// 热更新 daily_credit_limit：下一请求立即按新上限判定（5 -> 10）。
	keys := live.Load().APIKeys
	keys[0].DailyCreditLimit = 10
	live.Store(livecfg.Snapshot{APIKey: testAdminKey, APIKeys: keys})
	if r := limitChatReq(h, "sk-daily-111111", "glm-5.2"); r.Code != 200 {
		t.Fatalf("提高日限额后下一请求应放行：%d %s", r.Code, r.Body)
	}
	if r := limitChatReq(h, "sk-daily-111111", "glm-5.2"); r.Code != 429 || openAIErrorCode(t, r) != "key_daily_limit" {
		t.Fatalf("达到新上限后应再次拒绝：%d %s", r.Code, r.Body)
	}

	// CST 日界：把内部日键拨到昨天（used 仍很大），下一请求应视为新的一天放行。
	h.entryLimits.mu.Lock()
	h.entryLimits.day = "2000-01-01"
	h.entryLimits.daily["k-daily"] = 100
	h.entryLimits.mu.Unlock()
	if r := limitChatReq(h, "sk-daily-111111", "glm-5.2"); r.Code != 200 {
		t.Fatalf("跨 CST 日界后应重置额度：%d %s", r.Code, r.Body)
	}
}

// TestEntryKeyRestrictionHotUpdateAndDisabledPriority 修改限制热生效；停用密钥仍优先被
// 鉴权 401 拒绝（先于模型/并发/每日限制）。
func TestEntryKeyRestrictionHotUpdateAndDisabledPriority(t *testing.T) {
	rec := &limitTokenRecorder{}
	live := livecfg.New(livecfg.Snapshot{
		APIKey: testAdminKey,
		APIKeys: []entry.APIKey{
			{ID: "k-hot", Key: "sk-hot-111111", Enabled: true, Models: []string{"glm-5.2"}},
		},
	})
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at-u1", ExpiresAt: 9999999999})
	h := NewHandler(Config{
		Pool: p, Upstream: limitTestUpstream(t, rec, sseOK, true), Live: live,
	})
	if r := limitChatReq(h, "sk-hot-111111", "deepseek-v4.1-flash"); r.Code != 403 {
		t.Fatalf("初始限制应拒绝 deepseek：%d %s", r.Code, r.Body)
	}
	// 热改模型白名单：下一请求立即生效。
	live.Store(livecfg.Snapshot{
		APIKey: testAdminKey,
		APIKeys: []entry.APIKey{
			{ID: "k-hot", Key: "sk-hot-111111", Enabled: true, Models: []string{"deepseek-*"}},
		},
	})
	if r := limitChatReq(h, "sk-hot-111111", "deepseek-v4.1-flash"); r.Code != 200 {
		t.Fatalf("热改白名单后下一请求应放行：%d %s", r.Code, r.Body)
	}
	if r := limitChatReq(h, "sk-hot-111111", "glm-5.2"); r.Code != 403 {
		t.Fatalf("热改白名单后旧模型应被拒：%d %s", r.Code, r.Body)
	}
	// 停用密钥：即使同时配置了严格限制，仍先返回 401 invalid_api_key。
	live.Store(livecfg.Snapshot{
		APIKey: testAdminKey,
		APIKeys: []entry.APIKey{
			{ID: "k-hot", Key: "sk-hot-111111", Enabled: false, Models: []string{"none"}, MaxConcurrent: 1, DailyCreditLimit: 0.01},
		},
	})
	if r := limitChatReq(h, "sk-hot-111111", "glm-5.2"); r.Code != 401 || openAIErrorCode(t, r) != "invalid_api_key" {
		t.Fatalf("停用密钥应优先 401 invalid_api_key：%d %s", r.Code, r.Body)
	}
}

// TestEntryKeyModelsAllowUnit 边界：空白模式忽略；非空模式但候选空拒绝；通配 ? 单字符。
func TestEntryKeyModelsAllowUnit(t *testing.T) {
	if !entryKeyModelsAllow(nil, "a") || !entryKeyModelsAllow([]string{"  "}, "a") {
		t.Fatal("空白模式应视为不限")
	}
	if entryKeyModelsAllow([]string{"a"}, "", " ") {
		t.Fatal("有模式但候选为空应拒绝")
	}
	if !entryKeyModelsAllow([]string{"gpt-?"}, "GPT-5") || entryKeyModelsAllow([]string{"gpt-?"}, "GPT-55") {
		t.Fatal("? 应匹配单字符且大小写不敏感")
	}
	if !entryKeyModelsAllow([]string{"glm-*"}, "cn:GLM-5.2") {
		t.Fatal("候选带旧域前缀时应按裸名匹配")
	}
}

// TestEntryKeyLimitsOnMediaEndpoint 出图端点同样执行模型白名单、账号交集与每日额度；
// 被拒请求不触达上游。
func TestEntryKeyLimitsOnMediaEndpoint(t *testing.T) {
	var mu sync.Mutex
	var authz []string
	fake := &upstream.Client{
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			authz = append(authz, r.Header.Get("Authorization"))
			mu.Unlock()
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(imageOK)),
			}, nil
		})},
		ChatBaseCN:     "https://cn.example",
		BillingBaseCN:  "https://cn.example",
		ChatBaseGlobal: "https://global.example",
		GlobalEnabled:  true,
	}
	live := livecfg.New(livecfg.Snapshot{
		APIKey: testAdminKey,
		APIKeys: []entry.APIKey{
			{ID: "k-img-acc", Key: "sk-img-acc-111", Realm: entry.RealmGlobal, Enabled: true,
				Accounts: []string{"g2"}, Models: []string{"hy-image-*"}},
			{ID: "k-img-model", Key: "sk-img-model-222", Realm: entry.RealmGlobal, Enabled: true, Models: []string{"text-*"}},
			{ID: "k-img-daily", Key: "sk-img-daily-333", Realm: entry.RealmGlobal, Enabled: true,
				Models: []string{"hy-image-*"}, DailyCreditLimit: 5},
		},
	})
	p := testPoolWith(
		&auth.Auth{UID: "c1", AccessToken: "tok-c1", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"},
		&auth.Auth{UID: "g1", AccessToken: "tok-g1", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"},
		&auth.Auth{UID: "g2", AccessToken: "tok-g2", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"},
	)
	h := NewHandler(Config{Pool: p, Upstream: fake, GlobalEnabled: true, Live: live})

	for i := 0; i < 4; i++ {
		rec := postMediaEntry(t, h, "/v1/images/generations", `{"model":"hy-image-3.5","prompt":"cat"}`, "sk-img-acc-111", "")
		if rec.Code != 200 {
			t.Fatalf("出图账号交集请求失败：%d %s", rec.Code, rec.Body)
		}
	}
	mu.Lock()
	for _, tok := range authz {
		if tok != "Bearer tok-g2" {
			mu.Unlock()
			t.Fatalf("出图密钥应只选白名单账号 g2，实际 authz=%v", authz)
		}
	}
	authz = nil
	mu.Unlock()

	rec := postMediaEntry(t, h, "/v1/images/generations", `{"model":"hy-image-3.5","prompt":"cat"}`, "sk-img-model-222", "")
	if rec.Code != 403 || openAIErrorCode(t, rec) != "key_restricted" {
		t.Fatalf("出图模型白名单应 403 key_restricted：%d %s", rec.Code, rec.Body)
	}
	mu.Lock()
	if len(authz) != 0 {
		mu.Unlock()
		t.Fatalf("被拒出图请求不应触达上游：%v", authz)
	}
	mu.Unlock()

	if rec := postMediaEntry(t, h, "/v1/images/generations", `{"model":"hy-image-3.5","prompt":"cat"}`, "sk-img-daily-333", ""); rec.Code != 200 {
		t.Fatalf("出图首单应成功：%d %s", rec.Code, rec.Body)
	}
	mu.Lock()
	before := len(authz)
	mu.Unlock()
	if rec := postMediaEntry(t, h, "/v1/images/generations", `{"model":"hy-image-3.5","prompt":"cat"}`, "sk-img-daily-333", ""); rec.Code != 429 || openAIErrorCode(t, rec) != "key_daily_limit" {
		t.Fatalf("出图超日额度应 429 key_daily_limit：%d %s", rec.Code, rec.Body)
	}
	mu.Lock()
	if len(authz) != before {
		mu.Unlock()
		t.Fatalf("出图超限请求不应触达上游")
	}
	mu.Unlock()
}
