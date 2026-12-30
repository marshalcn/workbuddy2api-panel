package panel

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// #12 前端结构契约：entry.js 必须作为同源带指纹脚本加载，挂载容器、CSP/主题/响应式样式齐全。
func TestEntryFrontendStaticContract(t *testing.T) {
	p := newTestPanel()
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest("GET", "/panel/", nil))
	if rec.Code != 200 {
		t.Fatalf("index code=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, must := range []string{
		`id="entryGatewayBox"`, `id="entryRealmCards"`, `id="entryDefaultCard"`,
		`id="entryRealmSwitch"`, `<script src="entry.js?v=`,
	} {
		if !strings.Contains(body, must) {
			t.Errorf("index.html 缺少入口化挂载契约 %q", must)
		}
	}
	// CSP 保持严格：无内联脚本、脚本同源。
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Errorf("CSP 不符合严格同源策略: %s", csp)
	}
	if strings.Contains(body, "<script>") {
		t.Errorf("index.html 含内联脚本")
	}
	// entry.js 本身作为同源脚本可取，带安全头与正确类型。
	erec := httptest.NewRecorder()
	p.ServeHTTP(erec, httptest.NewRequest("GET", "/panel/entry.js", nil))
	if erec.Code != 200 {
		t.Fatalf("entry.js code=%d body=%s", erec.Code, erec.Body.String())
	}
	if ct := erec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("entry.js Content-Type=%q", ct)
	}
	if erec.Header().Get("Content-Security-Policy") == "" {
		t.Errorf("entry.js 缺 CSP 头")
	}
	js := erec.Body.String()
	for _, must := range []string{
		"gateway/overview", "gateway/default_realm", "entryRealmCards", "entryDefaultCard",
		"entryDefaultSwitch", "当前默认域", "当前视图", "默认域", "切换默认域为",
	} {
		if !strings.Contains(js, must) {
			t.Errorf("entry.js 缺少入口化 API/渲染契约 %q", must)
		}
	}
	// 样式使用现有主题变量与响应式断点，不写死明暗主题色。
	htmlRaw, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(htmlRaw)
	for _, must := range []string{
		".entry-realm-cards", ".entry-realm-card", ".entry-default-card",
		"var(--cn)", "var(--global)", "var(--surface-2)", "@media (max-width: 760px)",
	} {
		if !strings.Contains(h, must) {
			t.Errorf("index.html 缺少入口化样式契约 %q", must)
		}
	}
}

// #12 前端行为契约：卡片/默认域渲染、切换确认与失败保留旧状态、URL/localStorage 同步。
func TestEntryFrontendBehavior(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; entry.js behavior test skipped")
	}
	script := `const fs = require('fs'), vm = require('vm'), assert = require('assert');
const src = fs.readFileSync(process.argv[2], 'utf8');

function loadEntry(initial) {
  const store = Object.create(null);
  Object.assign(store, (initial && initial.store) || {});
  const loc = { pathname: '/panel/', search: (initial && initial.search) || '', hash: (initial && initial.hash) || '#accounts' };
  const els = {};
  const mkEl = id => ({
    id, innerHTML: '', textContent: '', children: (initial && initial.children) || [],
    addEventListener() {}, querySelectorAll() { return []; },
  });
  ['entryRealmCards', 'entryDefaultCard', 'entryCurrentRealmBadge', 'entryRealmSwitch', 'entryGatewayBox'].forEach(id => { els[id] = mkEl(id); });
  const historyCalls = [];
  const toasts = [];
  const root = {
    console, JSON, Math, Date, Number, String, Boolean, Object, Array, Promise, Map, Set, RegExp, Error, TypeError, isNaN, parseInt, parseFloat, encodeURIComponent, decodeURIComponent, Symbol, isFinite,
    URLSearchParams,
    location: loc,
    history: { replaceState(_s, _t, url) { historyCalls.push(url); const u = new URL(url, 'http://localhost'); loc.pathname = u.pathname; loc.search = u.search; loc.hash = u.hash; } },
    localStorage: {
      getItem: k => (k in store ? store[k] : null),
      setItem: (k, v) => { store[k] = String(v); },
      removeItem: k => { delete store[k]; },
    },
    document: {
      readyState: 'loading',
      addEventListener() {},
      getElementById: id => els[id] || null,
      querySelectorAll: () => [],
      createElement: () => mkEl('tmp'),
    },
    confirm: initial && initial.confirm !== undefined ? initial.confirm : () => true,
    toast: (msg, cls) => toasts.push([msg, cls]),
    addEventListener() {},
  };
  root.window = root; root.globalThis = root;
  vm.createContext(root);
  vm.runInContext("'use strict';\n" + src, root, { filename: 'entry.js' });
  return { root, api: root.WB2AEntry, els, store, loc, historyCalls, toasts };
}

(async () => {
  // 1) 渲染：概览值、默认域徽章、当前视图徽章。
  const env = loadEntry({ search: '?realm=intl' });
  const api = env.api;
  assert.strictEqual(api.getCurrentRealm(), 'global', 'URL ?realm=intl 应归一为 global');
  assert.strictEqual(env.store['wb2a.realm'], 'global', 'URL 初始域应写入本地持久化');
  const data = {
    ok: true, default_realm: 'cn', effective_keys: 4, unbound_keys: 1,
    cn: { realm: 'cn', available_credits: 12345, total_credits: 20000, enabled_accounts: 2, total_accounts: 3, bound_keys: 1, default: true },
    global: { realm: 'global', available_credits: 678, total_credits: 1000, enabled_accounts: 1, total_accounts: 2, bound_keys: 2, default: false },
  };
  const cards = api.gatewayCardsHTML(data, 'global');
  for (const s of ['国内版 CN', '国际版 Global', '可用 12,345', '总积分 20,000', '启用 2 / 总 3', '绑定密钥 1', '绑定密钥 2', '默认域', '当前视图']) {
    assert.ok(cards.includes(s), 'cards 缺少 ' + s + '：' + cards);
  }
  // 默认徽章在 cn，当前视图徽章在 global。
  const cnCard = cards.slice(cards.indexOf('entry-realm-cn'), cards.indexOf('entry-realm-global'));
  assert.ok(cnCard.includes('data-entry-badge="default"'), '默认域徽章应在国内版卡片');
  assert.ok(!cnCard.includes('data-entry-badge="current"'), '当前视图徽章不应在国内版卡片');
  const glCard = cards.slice(cards.indexOf('entry-realm-global'));
  assert.ok(glCard.includes('data-entry-badge="current"'), '当前视图徽章应在国际版卡片');
  assert.ok(!glCard.includes('data-entry-badge="default"'), '默认域徽章不应在国际版卡片');
  const defHtml = api.defaultControlHTML(data);
  for (const s of ['当前默认域', '国内版 CN', '生效密钥', '4', '切换默认域为 国际版 Global', 'data-entry-switch="global"']) {
    assert.ok(defHtml.includes(s), '默认域控制卡缺少 ' + s + '：' + defHtml);
  }

  // 2) 切换默认域：需确认、POST 请求体、成功后卡片/默认域同步刷新。
  let calls = [];
  let failSwitch = false;
  env.root.api = (path, opts) => {
    calls.push([path, opts && opts.method || 'GET', opts && opts.body || '']);
    if (path === 'gateway/overview') return Promise.resolve(data);
    if (path === 'gateway/default_realm') {
      if (failSwitch) return Promise.reject(new Error('save failed'));
      return Promise.resolve({
        ok: true, default_realm: 'global', effective_keys: 5, unbound_keys: 1,
        cn: Object.assign({}, data.cn, { default: false }),
        global: Object.assign({}, data.global, { default: true }),
      });
    }
    return Promise.reject(new Error('unexpected ' + path));
  };
  await api.refreshGatewayOverview(true);
  assert.ok(env.els.entryRealmCards.innerHTML.includes('data-entry-realm="cn"'));
  env.root.confirm = () => false;
  assert.strictEqual(await api.switchDefaultRealm('global'), false, '取消确认不应切换');
  assert.ok(!calls.some(c => c[0] === 'gateway/default_realm'), '取消确认不应调用切换 API');
  env.root.confirm = () => true;
  assert.strictEqual(await api.switchDefaultRealm('global'), true);
  const swCall = calls.find(c => c[0] === 'gateway/default_realm');
  assert.ok(swCall && swCall[1] === 'POST', '应调用 POST default_realm');
  assert.deepStrictEqual(JSON.parse(swCall[2]), { realm: 'global' });
  assert.strictEqual(api.getOverview().default_realm, 'global');
  assert.ok(env.els.entryDefaultCard.innerHTML.includes('data-entry-default-realm="global"'));
  assert.ok(env.els.entryRealmCards.innerHTML.includes('data-entry-badge="default"'));
  const glAfter = env.els.entryRealmCards.innerHTML.slice(env.els.entryRealmCards.innerHTML.indexOf('entry-realm-global'));
  assert.ok(glAfter.includes('data-entry-badge="default"'), '切换后国际版卡片应标默认域');
  assert.ok(env.toasts.some(t => t[0].includes('默认域已切换') && t[1] === 'ok'), '成功后应有反馈');

  // 3) 切换失败：保留旧默认域/旧卡片，不产生成功反馈，并提示错误。
  failSwitch = true;
  const before = JSON.stringify(api.getOverview());
  let rejected = false;
  try { await api.switchDefaultRealm('cn'); } catch (e) { rejected = true; }
  assert.ok(rejected, '失败应 reject 供调用方感知');
  assert.strictEqual(JSON.stringify(api.getOverview()), before, '失败不得修改运行态概览');
  assert.ok(env.els.entryDefaultCard.innerHTML.includes('data-entry-default-realm="global"'), '失败后应保留旧默认域显示');
  assert.ok(env.toasts.some(t => t[0].includes('切换默认域失败') && t[1] === 'err'), '失败应有错误提示');

  // 4) 域卡片切换更新当前视图、URL 查询参数与 localStorage。
  api.setCurrentRealm('cn');
  assert.strictEqual(api.getCurrentRealm(), 'cn');
  assert.strictEqual(env.store['wb2a.realm'], 'cn');
  assert.ok(env.loc.search.includes('realm=cn'), 'URL 应带 realm=cn：' + env.loc.search);
  assert.strictEqual(env.els.entryCurrentRealmBadge.textContent, '当前视图：国内版 CN');
  assert.ok(env.els.entryRealmCards.innerHTML.includes('data-entry-realm="cn"'));

  // 5) 从本地存储恢复；非法 URL 值被忽略并回落到存储值。
  const restored = loadEntry({ store: { 'wb2a.realm': 'global' }, search: '?realm=mars' });
  assert.strictEqual(restored.api.getCurrentRealm(), 'global');

  console.log('ENTRY FRONTEND OK');
})().catch(e => { console.error(e && e.stack || e); process.exit(1); });
`
	f, err := os.CreateTemp(t.TempDir(), "entry-frontend-*.cjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(script); err != nil {
		t.Fatal(err)
	}
	f.Close()
	cmd := exec.Command(node, f.Name(), "entry.js")
	cmd.Dir = "."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("entry.js frontend test failed: %v\n%s", err, out)
	}
}

func TestEntryJSSyntaxAndIndexFingerprint(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	path, err := filepath.Abs("entry.js")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, "--check", path).CombinedOutput(); err != nil {
		t.Fatalf("entry.js syntax error:\n%s", out)
	}
	p := newTestPanel()
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest("GET", "/panel/", nil))
	body := rec.Body.String()
	idx := strings.Index(body, `src="entry.js?v=`)
	if idx < 0 {
		t.Fatal("index.html must load entry.js with fingerprint")
	}
	// 指纹与 embed 内容一致。
	want := `src="entry.js?v=` + fingerprint(entryJS) + `"`
	if !strings.Contains(body, want) {
		t.Fatalf("entry.js fingerprint mismatch; want %s", want)
	}
}

// #13 前端契约：全局当前域视图在 URL/localStorage 与跨页面状态之间双向同步。
func TestEntryRealmCrossPageSyncContract(t *testing.T) {
	raw, err := os.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	for _, must := range []string{
		"function applyEntryRealmView(", "function entrySyncRealmFilterState(",
		"entryCurrentRealm()",
	} {
		if !strings.Contains(js, must) {
			t.Errorf("app.js 缺少跨页面同步钩子 %q", must)
		}
	}
	for _, must := range []string{
		"applyEntryRealmView", "entryRealmQueryString", "entryAccountMatchesRealm",
		"entryRuleMatchesRealm", "entryModelMatchesRealm",
		`if (key === 'realm' && window.WB2AEntry`,
		`window.WB2AEntry.setCurrentRealm(r)`,
		`if (activeRealm !== 'all') q.set('realm', activeRealm)`,
		`if (activeRealm !== 'all') rq.set('realm', activeRealm)`,
		`'&realm=' + encodeURIComponent(activeRealm)`,
		`parts.push('realm=' + encodeURIComponent(activeRealm))`,
	} {
		if !strings.Contains(js, must) {
			t.Errorf("app.js 缺少跨页面筛选/查询契约 %q", must)
		}
	}
	entryRaw, err := os.ReadFile("entry.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(entryRaw), "root.applyEntryRealmView(realm") ||
		!strings.Contains(string(entryRaw), "root.applyEntryRealmView(currentRealm") {
		t.Errorf("entry.js 未在初始化/切换时通知 app.js 同步页面筛选")
	}
}

// #13 行为：applyEntryRealmView 同步各页筛选状态/渲染，并遵循 initial 不重复加载；筛选 helper 正确。
func TestEntryRealmCrossPageSyncBehavior(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `const fs = require('fs'), vm = require('vm'), assert = require('assert');
const src = fs.readFileSync(process.argv[2], 'utf8');
const start = src.indexOf('function entryRealmValue');
const end = src.indexOf('/* ── 主题');
assert.ok(start >= 0 && end > start, 'entry realm helper block not found');
const code = src.slice(start, end);
const els = {};
const mkEl = id => ({ id, value: '', innerHTML: '', textContent: '', classList: { contains: () => false } });
const calls = { accounts: [], applyCfg: 0, models: 0, rules: 0, accountsRender: 0, pick: 0, syncOptions: 0, summary: 0, rows: 0, events: 0, loadUsage: 0, loadLogs: 0, loadLimits: [], loadModels: 0, catalog: 0 };
const ctx = {
  console, JSON, Math, Date, Number, String, Boolean, Object, Array, Promise, Map, Set, RegExp, Error, TypeError, isNaN, parseInt, parseFloat, encodeURIComponent, decodeURIComponent, URLSearchParams,
  $: id => (els[id] = els[id] || mkEl(id)),
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  renderAccounts: list => calls.accounts.push(list),
  applyCfgRealmFilter: () => { calls.applyCfg++; },
  renderModels: () => { calls.models++; },
  renderRuleList: () => { calls.rules++; },
  renderRuleAccounts: () => { calls.accountsRender++; },
  renderRulePick: () => { calls.pick++; },
  syncMrlRealmOptions: () => { calls.syncOptions++; },
  renderMrlSummary: () => { calls.summary++; },
  renderMrlRows: () => { calls.rows++; },
  renderMrlEvents: () => { calls.events++; },
  loadUsage: () => { calls.loadUsage++; },
  loadLogs: () => { calls.loadLogs++; },
  loadModelLimits: q => { calls.loadLimits.push(q); },
  loadModels: () => { calls.loadModels++; },
  mrLoadCatalog: () => { calls.catalog++; return Promise.resolve([]); },
};
ctx.window = { WB2AEntry: { getCurrentRealm: () => ctx.__realm } };
ctx.__realm = 'cn';
vm.createContext(ctx);
vm.runInContext("'use strict';\nvar accRealmFilter='all', cfgRealmFilter='all', mdFilter={realm:''}, mrlRealm='all', overviewData=null, lastAccountsList=[], mdAll=[], mrRules=[], mrlView=null, view='accounts';\n" + code +
  '\nthis.apply = applyEntryRealmView; this.sync = entrySyncRealmFilterState; this.query = entryRealmQueryString; this.acct = entryAccountMatchesRealm; this.rule = entryRuleMatchesRealm; this.model = entryModelMatchesRealm;', ctx);

// helpers
assert.strictEqual(ctx.query('?'), '?realm=cn');
assert.strictEqual(ctx.acct({ realm: 'cn' }), true);
assert.strictEqual(ctx.acct({ realm: 'global' }), false);
assert.strictEqual(ctx.acct({}), true, '无域按 cn 口径');
assert.strictEqual(ctx.rule({ models: ['cn:glm'] }), true);
assert.strictEqual(ctx.rule({ models: ['global:gpt'] }), false, '仅另一域的规则应隐藏');
assert.strictEqual(ctx.rule({ models: ['bare-model'] }), true, '共享/裸名规则保持可见');
assert.strictEqual(ctx.rule({ models: [] }), true, '空共享规则保持可见');
assert.strictEqual(ctx.model('cn:glm'), true);
assert.strictEqual(ctx.model('global:gpt'), false);
assert.strictEqual(ctx.model('bare'), true);

// initial=false: 更新四页筛选状态并触发当前页面渲染（不触加载，除非视图需要刷新）。
ctx.overviewData = { accounts: [{ uid: 'u1' }] };
ctx.lastAccountsList = [{ uid: 'u1' }];
ctx.mdAll = [{ id: 'cn:glm' }];
ctx.mrlView = { rows: [] };
ctx.view = 'accounts';
ctx.apply('cn', { initial: false });
assert.strictEqual(ctx.accRealmFilter, 'cn');
assert.strictEqual(ctx.cfgRealmFilter, 'cn');
assert.strictEqual(ctx.mdFilter.realm, 'cn');
assert.strictEqual(ctx.mrlRealm, 'cn');
assert.strictEqual(els.mdRealm.value, 'cn');
assert.ok(calls.applyCfg >= 1 && calls.models >= 1 && calls.rules >= 1 && calls.accountsRender >= 1);
assert.ok(calls.syncOptions >= 1 && calls.summary >= 1 && calls.rows >= 1);
assert.strictEqual(calls.loadUsage, 0);

// 切到 global：各页状态 + query 跟着变；非当前页不触发加载。
ctx.__realm = 'global';
ctx.view = 'usage';
ctx.apply('global', { initial: false });
assert.strictEqual(ctx.accRealmFilter, 'global');
assert.strictEqual(ctx.mdFilter.realm, 'global');
assert.strictEqual(ctx.query('?'), '?realm=global');
assert.strictEqual(calls.loadUsage, 1);
ctx.view = 'logs';
ctx.apply('global', { initial: false });
assert.strictEqual(calls.loadLogs, 1);
ctx.view = 'modellimits';
ctx.apply('global', { initial: false });
assert.deepStrictEqual(calls.loadLimits, [true]);

// all：查询参数清空，筛选回全部。
ctx.__realm = 'all';
ctx.view = 'accounts';
ctx.apply('all', { initial: false });
assert.strictEqual(ctx.accRealmFilter, 'all');
assert.strictEqual(ctx.cfgRealmFilter, 'all');
assert.strictEqual(ctx.mdFilter.realm, '');
assert.strictEqual(ctx.mrlRealm, 'all');
assert.strictEqual(ctx.query('?'), '');

// initial=true（entry.js 首屏恢复 URL/localStorage）：只同步筛选状态，不额外触发加载。
const before = { usage: calls.loadUsage, logs: calls.loadLogs, limits: calls.loadLimits.length, models: calls.loadModels };
ctx.__realm = 'cn';
ctx.apply('cn', { initial: true });
assert.strictEqual(ctx.accRealmFilter, 'cn');
assert.strictEqual(calls.loadUsage, before.usage);
assert.strictEqual(calls.loadLogs, before.logs);
assert.strictEqual(calls.loadLimits.length, before.limits);
assert.strictEqual(calls.loadModels, before.models);
console.log('ENTRY REALM SYNC OK');
`
	f, err := os.CreateTemp(t.TempDir(), "entry-realm-sync-*.cjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(script); err != nil {
		t.Fatal(err)
	}
	f.Close()
	cmd := exec.Command(node, f.Name(), "app.js")
	cmd.Dir = "."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("entry realm sync test failed: %v\n%s", err, out)
	}
}

// #13 行为：只读查询接口带上当前 realm；请求事件本地渲染也按 realm 过滤（旧数据/桩数据一致）。
func TestEntryRealmQueriesAndEventsFilter(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `const fs = require('fs'), vm = require('vm'), assert = require('assert');
const src = fs.readFileSync(process.argv[2], 'utf8');
function extract(a, b) {
  const s = src.indexOf(a), e = src.indexOf(b, s);
  assert.ok(s >= 0 && e > s, 'missing block ' + a);
  return src.slice(s, e);
}
const usageFn = extract('async function loadUsage() {', "if ($('btnUsage'))");
const logsFn = extract('async function loadLogs() {', 'async function loadSysLogs()');
const eventsFn = extract('async function loadEvents() {', 'function populateEventFilterOptions(');
const ctx = {
  console, JSON, String, Number, Array, Object, Date, Promise, Error, URLSearchParams, encodeURIComponent,
  entryCurrentRealm: () => ctx.realm,
  realm: 'global',
  calls: [],
  $: id => ctx.els[id] || (ctx.els[id] = {}),
  els: {},
  overviewData: { accounts: [] },
  usageData: null,
  logTab: 'events',
  trangeQuery: () => new URLSearchParams('hours=24'),
  loadOverview: () => Promise.resolve(),
  warmUsageModelRates: () => Promise.resolve(),
  renderUsage: d => { ctx.used = d; },
  renderRequestMetrics: m => { ctx.metrics = m; },
  populateEventFilterOptions: () => {},
  renderEventTable: () => {},
  loadEvents: () => { ctx.calls.push('loadEvents'); return Promise.resolve(); },
  api: (path, opts) => { ctx.calls.push(path + '|' + ((opts && opts.body) || '')); return Promise.resolve({}); },
};
vm.createContext(ctx);
vm.runInContext("'use strict';\nvar rawEventsData=[], eventRows=[];\n" + usageFn + '\n' + logsFn + '\n' + eventsFn + '\nthis.loadUsage=loadUsage; this.loadLogs=loadLogs; this.loadEvents=loadEvents;', ctx);
(async () => {
  await ctx.loadUsage();
  assert.ok(ctx.calls.some(c => c.startsWith('usage?') && c.includes('realm=global')), 'usage 查询应带 realm: ' + JSON.stringify(ctx.calls));
  ctx.calls.length = 0;
  await ctx.loadLogs();
  assert.ok(ctx.calls.some(c => c.startsWith('request_metrics?') && c.includes('realm=global')), 'request_metrics 应带 realm: ' + JSON.stringify(ctx.calls));
  ctx.calls.length = 0;
  await ctx.loadEvents();
  assert.ok(ctx.calls.some(c => c.startsWith('request_logs?') && c.includes('realm=global')), 'request_logs 应带 realm: ' + JSON.stringify(ctx.calls));
  ctx.realm = 'all';
  ctx.calls.length = 0;
  await ctx.loadEvents();
  assert.ok(ctx.calls.some(c => c.startsWith('request_logs?') && !c.includes('realm=')), '全部视图不应带 realm');
  console.log('ENTRY REALM QUERY OK');
})().catch(e => { console.error(e && e.stack || e); process.exit(1); });
`
	f, err := os.CreateTemp(t.TempDir(), "entry-realm-query-*.cjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(script); err != nil {
		t.Fatal(err)
	}
	f.Close()
	cmd := exec.Command(node, f.Name(), "app.js")
	cmd.Dir = "."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("entry realm query test failed: %v\n%s", err, out)
	}
}
