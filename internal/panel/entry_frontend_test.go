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

// #14 结构契约：入口密钥管理区块/表单字段/管理密钥与入口地址提示齐全，脚本通过同源 API 管理。
func TestEntryKeysFrontendStaticContract(t *testing.T) {
	htmlRaw, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(htmlRaw)
	for _, want := range []string{
		`id="entryKeysBox"`, `id="entryKeysList"`, `id="entryKeysNote"`,
		`id="entryKeysRefresh"`, `id="entryKeyAdd"`, `id="entryKeyFormWrap"`,
		`id="entryKeyForm"`, `id="entryKeyName"`, `id="entryKeySecret"`,
		`id="entryKeyRealm"`, `id="entryKeyEnabled"`, `id="entryKeyModels"`,
		`id="entryKeyAccounts"`, `id="entryKeyMaxConcurrent"`, `id="entryKeyDailyLimit"`,
		`id="entryKeySave"`, `id="entryKeyCancel"`, `id="entryKeyFormError"`,
		"/v1", "/cn/v1", "/intl/v1", "管理密钥", "不可删除", "软删除",
		`class="tbl-wrap"`[:0], // 保持列表可横向滚动（由 entry.js 输出）
	} {
		if want == "" {
			continue
		}
		if !strings.Contains(h, want) {
			t.Errorf("index.html 缺少入口密钥管理契约 %q", want)
		}
	}
	jsRaw, err := os.ReadFile("entry.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(jsRaw)
	for _, want := range []string{
		"gateway/keys", "/reveal", "entryKeysHTML", "entryKeyRowHTML",
		"entryKeyAdd", "entryKeyForm", "entryKeySecret", "entryKeyModels",
		"entryKeyAccounts", "entryKeyMaxConcurrent", "entryKeyDailyLimit",
		"管理密钥", "不可删除", "已软删除", "显示明文", "隐藏明文", "复制", "编辑", "停用", "启用", "删除",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("entry.js 缺少入口密钥管理行为/文案契约 %q", want)
		}
	}
	// 密钥原文不得写入 localStorage / console.log / 归档相关调用。
	for _, banned := range []string{"localStorage.setItem('wb2a.key", "localStorage.setItem(\"wb2a.key", "console.log(revealed", "console.log(sec"} {
		if strings.Contains(js, banned) {
			t.Errorf("entry.js 不得持久化/打印密钥明文：%q", banned)
		}
	}
}

// #14 行为契约：列表脱敏、新建/编辑/启停/软删除、按需 reveal/复制、错误提示与确认。
func TestEntryKeysFrontendBehavior(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `const fs = require('fs'), vm = require('vm'), assert = require('assert');
const src = fs.readFileSync(process.argv[2], 'utf8');

function makeEnv() {
  const els = {};
  const mk = id => ({
    id, value: '', checked: false, hidden: false, disabled: false, textContent: '', innerHTML: '', placeholder: '',
    style: {}, focus() {}, scrollIntoView() {},
    setAttribute() {}, classList: { contains: () => false, toggle() {}, add() {}, remove() {} },
  });
  const get = id => els[id] || (els[id] = mk(id));
  const store = Object.create(null);
  const calls = [];
  const toasts = [];
  const copied = [];
  let apiImpl = async () => ({});
  let confirmResult = true;
  const root = {
    console, JSON, Math, Date, Number, String, Boolean, Object, Array, Promise, Map, Set, RegExp, Error, TypeError, isNaN, parseInt, parseFloat, encodeURIComponent, decodeURIComponent, isFinite,
    document: {
      readyState: 'loading', addEventListener() {},
      getElementById: id => get(id),
      createElement: () => mk('tmp'),
      body: { appendChild() {}, removeChild() {} },
      execCommand: () => true,
      querySelectorAll: () => [],
    },
    localStorage: {
      getItem: k => (k in store ? store[k] : null),
      setItem: (k, v) => { store[k] = String(v); },
      removeItem: k => { delete store[k]; },
    },
    location: { pathname: '/panel/', search: '', hash: '#config' },
    history: { replaceState() {} },
    navigator: { clipboard: { writeText: t => { copied.push(t); return Promise.resolve(); } } },
    confirm: () => confirmResult,
    toast: (m, c) => toasts.push([m, c]),
    api: (path, opts) => { calls.push([path, (opts && opts.method) || 'GET', (opts && opts.body) || '']); return apiImpl(path, opts); },
    addEventListener() {},
  };
  root.window = root; root.globalThis = root;
  vm.createContext(root);
  vm.runInContext("'use strict';\n" + src, root, { filename: 'entry.js' });
  return {
    root, api: root.WB2AEntry, els, get, store, calls, toasts, copied,
    setApi(fn) { apiImpl = fn; },
    setConfirm(v) { confirmResult = v; },
  };
}

const payload = (over = {}) => ({
  ok: true,
  admin_key: { id: '__admin__', name: '管理密钥', is_admin: true, deletable: false, masked: 'sk-a******3456' },
  entry_keys: [
    { id: 'k1', name: '团队A', realm: 'global', enabled: true, masked: 'sk-e******1234',
      models: ['glm-*'], accounts: ['u1'], max_concurrent: 2, daily_credit_limit: 5, created_at: '2026-01-01T00:00:00Z' },
    { id: 'k2', name: '备用', realm: '', enabled: false, masked: 'sk-b******9999',
      models: [], accounts: [], max_concurrent: 0, daily_credit_limit: 0 },
  ],
  keys: [],
  deleted_keys: [{ id: 'k-dead', name: '旧密钥', realm: 'cn', created_at: '2025-12-01T00:00:00Z', deleted_at: '2026-01-02T00:00:00Z' }],
  ...(over || {}),
});

(async () => {
  const env = makeEnv();
  const api = env.api;
  const secret = 'sk-revealed-secret-1234567890';

  // 1) 列表：脱敏、管理密钥明显标记且无删除/编辑入口、已删除单列。
  env.setApi(async (p, o) => {
    if (p === 'gateway/keys' && !o) return payload();
    return payload();
  });
  await api.refreshGatewayKeys(true);
  let listHtml = env.els.entryKeysList.innerHTML;
  assert.ok(listHtml.includes('管理密钥') && listHtml.includes('不可删除'), '管理密钥应标记且不可删除：' + listHtml);
  assert.ok(listHtml.includes('sk-a******3456'), '管理密钥脱敏值应展示');
  assert.ok(listHtml.includes('团队A') && listHtml.includes('sk-e******1234'), '入口密钥脱敏值应展示');
  assert.ok(!listHtml.includes(secret) && !listHtml.includes('sk-e******1234'.replace(/\*/g, '')), '列表不得含明文');
  assert.ok(!listHtml.includes('data-key-act="delete" data-key-id="__admin__"'), '管理密钥行不应有删除按钮');
  // 管理密钥行应位于 entry-key-admin-row，且该行内不含 data-key-act。
  const adminStart = listHtml.indexOf('entry-key-admin-row');
  const rowEnd = listHtml.indexOf('</tr>', adminStart);
  const adminRow = listHtml.slice(adminStart, rowEnd);
  assert.ok(adminStart >= 0 && !adminRow.includes('data-key-act='), '管理密钥行不应提供操作按钮/删除：' + adminRow);
  assert.ok(listHtml.includes('k-dead') && listHtml.includes('已软删除') && listHtml.includes('旧密钥'), '软删除密钥应单列保留元数据');
  assert.ok(listHtml.includes('已停用'), '禁用状态应体现');

  // 2) 新建：默认留空密钥不发送 key 字段，字段解析与限制字段提交；成功后关闭表单并刷新。
  api.openEntryKeyForm(null);
  assert.strictEqual(env.els.entryKeyFormWrap.hidden, false, '新建时表单应可见');
  env.els.entryKeyName.value = '团队B';
  env.els.entryKeySecret.value = '';
  env.els.entryKeyRealm.value = 'global';
  env.els.entryKeyEnabled.checked = true;
  env.els.entryKeyModels.value = 'glm-*\n gpt-4 , deepseek-*';
  env.els.entryKeyAccounts.value = 'u1, u2\nu3';
  env.els.entryKeyMaxConcurrent.value = '2';
  env.els.entryKeyDailyLimit.value = '3.5';
  let posted = null;
  env.setApi(async (p, o) => {
    if (p === 'gateway/keys' && o.method === 'POST') {
      posted = JSON.parse(o.body);
      return payload({ entry_keys: payload().entry_keys.concat([{ id: 'k3', name: '团队B', realm: 'global', enabled: true, masked: 'sk-n******8888', models: [], accounts: [], max_concurrent: 2, daily_credit_limit: 3.5 }]) });
    }
    return payload();
  });
  assert.strictEqual(await api.saveEntryKeyForm(), true);
  assert.ok(posted, '应发起 POST 创建');
  assert.strictEqual(posted.name, '团队B');
  assert.strictEqual(posted.realm, 'global');
  assert.strictEqual(posted.enabled, true);
  assert.deepStrictEqual(posted.models, ['glm-*', 'gpt-4', 'deepseek-*']);
  assert.deepStrictEqual(posted.accounts, ['u1', 'u2', 'u3']);
  assert.strictEqual(posted.max_concurrent, 2);
  assert.strictEqual(posted.daily_credit_limit, 3.5);
  assert.ok(!('key' in posted), '留空密钥不应发送空 key 字段');
  assert.strictEqual(env.els.entryKeyFormWrap.hidden, true, '保存成功应关闭表单');
  assert.ok(env.toasts.some(t => t[0].includes('已创建') && t[1] === 'ok'));

  // 3) 表单/服务端校验错误：清晰展示、保留表单、不更新列表状态。
  env.setApi(async () => payload());
  api.openEntryKeyForm(null);
  env.els.entryKeyMaxConcurrent.value = '-1';
  assert.strictEqual(await api.saveEntryKeyForm(), false);
  assert.ok(env.els.entryKeyFormError.textContent.includes('非负'), '客户端校验错误应展示');
  assert.strictEqual(env.els.entryKeyFormWrap.hidden, false, '校验失败不应关闭表单');
  env.els.entryKeyMaxConcurrent.value = '0';
  env.els.entryKeySecret.value = 'short';
  env.setApi(async (p, o) => { if (p === 'gateway/keys' && o.method === 'POST') throw new Error('key 长度不足 8'); return payload(); });
  assert.strictEqual(await api.saveEntryKeyForm(), false);
  assert.ok(env.els.entryKeyFormError.textContent.includes('key 长度不足 8'), '服务端错误应展示');
  assert.ok(env.toasts.some(t => t[1] === 'err' && t[0].includes('保存失败')));
  assert.strictEqual(env.els.entryKeyFormWrap.hidden, false);

  // 4) 编辑：预填字段、密钥留空不提交 key；PATCH 半更新并热生效反馈。
  api.openEntryKeyForm(payload().entry_keys[0]);
  assert.strictEqual(env.els.entryKeyName.value, '团队A');
  assert.strictEqual(env.els.entryKeyRealm.value, 'global');
  assert.strictEqual(env.els.entryKeyEnabled.checked, true);
  assert.strictEqual(env.els.entryKeyMaxConcurrent.value, '2');
  assert.strictEqual(env.els.entryKeyDailyLimit.value, '5');
  env.els.entryKeyName.value = '团队A-改名';
  env.els.entryKeyEnabled.checked = false;
  env.els.entryKeySecret.value = '';
  let patched = null;
  env.setApi(async (p, o) => {
    if (p === 'gateway/keys/k1' && o.method === 'PATCH') {
      patched = JSON.parse(o.body);
      const p0 = payload();
      p0.entry_keys[0] = Object.assign({}, p0.entry_keys[0], { name: '团队A-改名', enabled: false });
      return p0;
    }
    return payload();
  });
  assert.strictEqual(await api.saveEntryKeyForm(), true);
  assert.ok(patched && patched.name === '团队A-改名' && patched.enabled === false);
  assert.ok(!('key' in patched), '编辑时留空密钥不应覆盖原密钥');
  assert.ok(env.els.entryKeysList.innerHTML.includes('团队A-改名') && env.els.entryKeysList.innerHTML.includes('已停用'));

  // 5) reveal 与复制：默认不显示明文；点击才取明文并显示/复制；隐藏后从 DOM 与内存清除。
  env.setApi(async (p, o) => {
    if (p === 'gateway/keys/k1/reveal' && o.method === 'POST') return { ok: true, id: 'k1', key: secret };
    return payload();
  });
  assert.ok(!env.els.entryKeysList.innerHTML.includes(secret), '默认列表不含明文');
  await api.toggleRevealEntryKey('k1', true);
  assert.ok(env.els.entryKeysList.innerHTML.includes(secret), 'reveal 后应显示明文');
  assert.ok(env.els.entryKeysList.innerHTML.includes('隐藏明文'), 'reveal 后应可隐藏');
  assert.ok(!env.copied.length, 'reveal 不应自动写剪贴板');
  await api.copyEntryKey('k1');
  assert.strictEqual(env.copied[env.copied.length - 1], secret, '复制应写入明文到剪贴板');
  assert.ok(env.toasts.some(t => t[0].includes('已复制') && t[1] === 'ok'));
  // 未 reveal 时点击复制：先显式 reveal 再复制。
  env.copied.length = 0;
  await api.toggleRevealEntryKey('k1', false);
  assert.ok(!env.els.entryKeysList.innerHTML.includes(secret), '隐藏后 DOM 不应保留明文');
  await api.copyEntryKey('k1');
  assert.strictEqual(env.copied[env.copied.length - 1], secret, '未 reveal 复制也应取回明文并复制');
  assert.ok(env.els.entryKeysList.innerHTML.includes(secret), '复制后明文应在页面显示');

  // 6) 启停：PATCH 只提交 enabled，不提交其它字段（半更新）。
  let toggleBody = null;
  env.setApi(async (p, o) => {
    if (p === 'gateway/keys/k2' && o.method === 'PATCH') {
      toggleBody = JSON.parse(o.body);
      const p0 = payload();
      p0.entry_keys[1] = Object.assign({}, p0.entry_keys[1], { enabled: true });
      return p0;
    }
    return payload();
  });
  assert.strictEqual(await api.toggleEntryKey('k2'), true);
  assert.deepStrictEqual(toggleBody, { enabled: true });
  assert.ok(env.els.entryKeysList.innerHTML.includes('启用'));

  // 7) 删除：需确认；确认后 DELETE，软删除后活动列表不再出现，已删除区出现，明文清理。
  let deleteCalls = 0;
  env.setConfirm(false);
  env.setApi(async (p, o) => { if (o && o.method === 'DELETE') deleteCalls++; return payload(); });
  assert.strictEqual(await api.deleteEntryKey('k1'), false);
  assert.strictEqual(deleteCalls, 0, '取消确认不应删除');
  env.setConfirm(true);
  env.setApi(async (p, o) => {
    if (p === 'gateway/keys/k1' && o.method === 'DELETE') {
      deleteCalls++;
      return payload({
        entry_keys: payload().entry_keys.filter(k => k.id !== 'k1'),
        deleted_keys: payload().deleted_keys.concat([{ id: 'k1', name: '团队A-改名', realm: 'global', created_at: '2026-01-01T00:00:00Z', deleted_at: '2026-02-01T00:00:00Z' }]),
      });
    }
    return payload();
  });
  assert.strictEqual(await api.deleteEntryKey('k1'), true);
  assert.strictEqual(deleteCalls, 1);
  listHtml = env.els.entryKeysList.innerHTML;
  assert.ok(!listHtml.includes('data-key-id="k1"'), '软删除后活动列表不应再有该密钥行');
  assert.ok(listHtml.includes('data-deleted-key-id="k1"') && listHtml.includes('团队A-改名'), '已删除区应保留元数据');
  assert.ok(!listHtml.includes(secret), '软删除后页面内存/列表不应残留明文');
  assert.ok(!JSON.stringify(env.store).includes(secret), 'localStorage 不应保存密钥明文');

  // 8) 刷新失败：显式错误，不伪造空列表。
  env.setApi(async () => { throw new Error('网络断开'); });
  let errThrown = false;
  try { await api.refreshGatewayKeys(false); } catch (e) { errThrown = true; }
  assert.ok(errThrown, '读取失败应 reject');
  assert.ok(env.els.entryKeysList.innerHTML.includes('读取入口密钥失败') || env.els.entryKeysList.innerHTML.includes('读取失败'), '读取失败应显式提示');
  console.log('ENTRY KEYS FRONTEND OK');
})().catch(e => { console.error(e && e.stack || e); process.exit(1); });
`
	f, err := os.CreateTemp(t.TempDir(), "entry-keys-frontend-*.cjs")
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
		t.Fatalf("entry keys frontend test failed: %v\n%s", err, out)
	}
}

// #15 静态契约：模型规则按当前域作用编辑、废弃 bare_realm 只读、告警/错误容器存在。
func TestEntryModelScopeFrontendStaticContract(t *testing.T) {
	indexBytes, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	index := string(indexBytes)
	for _, must := range []string{
		`id="entryModelRulesBox"`, `id="entryModelHidden"`, `id="entryModelAllowed"`,
		`id="entryModelAliases"`, `id="entryModelRoutes"`,
		`id="entryModelEffortDefaults"`, `id="entryModelSessionTTL"`,
		`id="entryModelRulesWarnings"`, `id="entryModelRulesError"`,
		`id="entryBareRealmNote"`, `name="models_bare_realm" disabled`,
		`models.bare_realm`, `已废弃`,
	} {
		if !strings.Contains(index, must) {
			t.Errorf("index.html 缺少模型域作用域契约 %q", must)
		}
	}
	entryJS, err := os.ReadFile("entry.js")
	if err != nil {
		t.Fatal(err)
	}
	es := string(entryJS)
	for _, must := range []string{
		`model_rules_config?realm=`, `model_rules_config`, `thinking_model_defaults`,
		`session_model_ttl`, `override_catalog`, `entryModelRulesWarnings`,
		`entryModelRulesError`, `refreshEntryModelRules`, `saveEntryModelRules`,
	} {
		if !strings.Contains(es, must) {
			t.Errorf("entry.js 缺少模型规则域作用域逻辑 %q", must)
		}
	}
	appJS, err := os.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	as := string(appJS)
	for _, must := range []string{
		`function mdNormalizeModel`, `mq.set('realm', mr)`,
		`name === 'models_bare_realm'`, `bareEl.disabled = true`,
		`data-model-realm`, `data-test-realm`,
	} {
		if !strings.Contains(as, must) {
			t.Errorf("app.js 缺少当前域裸名/废弃字段契约 %q", must)
		}
	}
}

// #15 行为：模型页只显示当前域裸名；行内开关/测速按当前域作用域提交；探测键关联正常。
func TestEntryModelBareDisplayFrontendBehavior(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node 不可用")
	}
	script := `
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');
const src = fs.readFileSync('app.js', 'utf8');
const start = src.indexOf('function mdNormalizeModel');
const end = src.indexOf('function renderModels');
assert.ok(start >= 0 && end > start, '找不到模型裸名切片');
const slice = src.slice(start, end);
const ctx = {
  console,
  mdLocks: [], mdRecent: [], mdProbes: {}, mdUsageCost: {}, mdTestResults: {},
  BUSY_WORDS: { busy: '繁忙', congested: '拥堵', unavailable: '不可用' },
  esc: s => String(s == null ? '' : s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;'),
  outCell: () => '<td class="out"></td>',
  rateCell: () => '<td class="rate"></td>',
};
vm.createContext(ctx);
vm.runInContext(slice, ctx);

const cn = ctx.mdNormalizeModel({ id: 'cn:glm-5.2', realm: 'cn', name: 'GLM-5.2', supported_efforts: ['high'] });
assert.strictEqual(cn.id, 'glm-5.2', 'cn 模型应转为裸名');
assert.strictEqual(cn._realm, 'cn');
assert.strictEqual(cn.realm, 'cn');
assert.strictEqual(ctx.mdMatch(cn, { q: '', realm: 'cn' }), true);
assert.strictEqual(ctx.mdMatch(cn, { q: '', realm: 'global' }), false);
const cnHtml = ctx.mdRowHtml(cn, null);
assert.ok(cnHtml.includes('data-model-id="glm-5.2"'), '模型行应以裸名作为 id');
assert.ok(cnHtml.includes('data-model-realm="cn"'), '模型行应带域标记');
assert.ok(cnHtml.includes('data-effort-id="glm-5.2"'), '档位编辑应使用裸名');
assert.ok(cnHtml.includes('data-test-id="glm-5.2"'), '测速应使用裸名');
assert.ok(!cnHtml.includes('cn:glm-5.2'), '展示/行内容不应再出现 cn: 前缀：' + cnHtml);

const gl = ctx.mdNormalizeModel({ id: 'global:gpt-5.4', name: 'GPT-5.4', paid_variant_of: 'global:gpt-5.4-sg' });
assert.strictEqual(gl.id, 'gpt-5.4');
assert.strictEqual(gl._realm, 'global');
assert.strictEqual(gl.paid_variant_of, 'gpt-5.4-sg', '付费变体引用也应剥前缀');
assert.strictEqual(ctx.mdMatch(gl, { q: '', realm: 'global' }), true);
assert.strictEqual(ctx.mdMatch(gl, { q: '', realm: 'cn' }), false);
// 裸名模型的可用性/降级判断仍按 global 域精确匹配（锁 + 最近事件）。
const av = ctx.mdAvailabilityOf(gl, [{ realm: 'global', model: 'gpt-5.4', state: 'limited' }], []);
assert.ok(av && av.cls === 'warn', '裸名模型应命中同域模型锁');
const avOk = ctx.mdAvailabilityOf(gl, [], [{ model: 'gpt-5.4', realm: 'global', status: 200, output_tokens: 12 }]);
assert.ok(avOk && avOk.cls === 'ok', '裸名模型应命中同域最近成功事件');
assert.strictEqual(ctx.mdAvailabilityOf(cn, [], [{ model: 'glm-5.2', realm: 'cn', status: 200 }]), null, 'cn 模型不做 global 可用性判断');
const glHtml = ctx.mdRowHtml(gl, null);
assert.ok(glHtml.includes('data-model-id="gpt-5.4"') && !glHtml.includes('global:gpt-5.4'), 'global 模型展示裸名');

(async () => {
  // 取数：按当前域 query，并把后端返回统一规范为裸名对象。
  const src2 = fs.readFileSync('app.js', 'utf8');
  const ls = src2.indexOf('async function loadModels');
  const le = src2.indexOf('/* mdNormalizeModel');
  assert.ok(ls >= 0 && le > ls, '找不到 loadModels 切片');
  const calls = [];
  const els = {};
  const call = [];
  const ctx2 = {
    console, URLSearchParams,
    mdAll: [], mdProbes: {}, mdLocks: [], mdRecent: [], mdUsageCost: {}, mdProbeOf: null,
    esc: s => String(s == null ? '' : s),
    $: id => (els[id] = els[id] || { innerHTML: '', textContent: '' }),
    entryCurrentRealm: () => 'cn',
    renderModels: () => call.push('render'),
    refreshEffortDowngradeNote: () => {},
    api: async (p) => {
      calls.push(p);
      if (p.indexOf('models') === 0) return { models: [{ id: 'glm-5.2', realm: 'cn', name: 'GLM-5.2' }] };
      if (p === 'model_probes') return { probes: { 'cn:glm-5.2': { ok: true } } };
      if (p === 'overview') return { model_locks: [] };
      if (p.indexOf('request_metrics') === 0) return { recent: [] };
      return { deepseek_ref_by_model: [] };
    },
  };
  vm.createContext(ctx2);
  vm.runInContext(src2.slice(ls, le) + '\n' + slice, ctx2);
  await ctx2.loadModels(false);
  assert.ok(calls.some(p => p === 'models?realm=cn'), '模型取数应带当前域 realm 参数：' + JSON.stringify(calls));
  assert.ok(calls.some(p => p === 'request_metrics?realm=cn'), '请求指标应带当前域');
  assert.ok(calls.some(p => p === 'usage?hours=24&realm=cn'), '用量成本应带当前域');
  assert.strictEqual(ctx2.mdAll.length, 1);
  assert.strictEqual(ctx2.mdAll[0].id, 'glm-5.2', 'loadModels 应统一成裸名');
  assert.strictEqual(ctx2.mdAll[0]._realm, 'cn');
  assert.ok(ctx2.mdProbeOf(ctx2.mdAll[0]), '探测键应按域关联到裸名模型');
  assert.ok(!els.mdBody.innerHTML.includes('cn:glm'), '模型表不应出现前缀');
  console.log('MODEL BARE FRONTEND OK');
})().catch(e => { console.error(e && e.stack || e); process.exit(1); });
`
	f, err := os.CreateTemp(t.TempDir(), "model-bare-frontend-*.cjs")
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
		t.Fatalf("model bare frontend test failed: %v\n%s", err, out)
	}
}

// #15 行为：按当前域读写模型规则；老跨域告警可见；跨域保存错误显式展示且不覆盖旧状态。
func TestEntryModelRulesFrontendBehavior(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node 不可用")
	}
	script := `
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');
const ids = [
  'entryModelRulesBox', 'entryModelRulesRealm', 'entryModelRulesNote',
  'entryModelRulesWarnings', 'entryModelRulesError', 'entryModelRulesSave',
  'entryModelRulesRefresh', 'entryModelHidden', 'entryModelAllowed',
  'entryModelAliases', 'entryModelRoutes', 'entryModelEffortDefaults',
  'entryModelSessionTTL', 'entryBareRealmNote',
];
const els = {};
ids.forEach(id => { els[id] = { id, value: '', textContent: '', innerHTML: '', hidden: false, disabled: false, addEventListener() {} }; });
const toasts = [];
const gets = [];
let postBody = null;
let postFail = '';
const apiReplies = {
  cn: {
    ok: true, realm: 'cn',
    rules: {
      hidden: ['cn-hide'], allowed: ['cn-allow'], aliases: ['a=cn-model'],
      routes: [{ match: 'r1', target: 't1' }],
      thinking_model_defaults: { 'glm-5.2': 'high' },
      session_model_ttl: { 'glm-5.2': '30m' },
    },
    warnings: ['旧跨域别名 a=global:g 已忽略'],
    deprecated_fields: ['models.bare_realm'],
  },
  global: {
    ok: true, realm: 'global',
    rules: { hidden: ['g-hide'], allowed: [], aliases: [], routes: [], thinking_model_defaults: {}, session_model_ttl: {} },
    warnings: [],
    deprecated_fields: [],
  },
};
const root = {
  console,
  location: { search: '?realm=cn', pathname: '/panel/', hash: '' },
  history: { replaceState() {} },
  localStorage: { getItem() { return null; }, setItem() {}, removeItem() {} },
  document: {
    readyState: 'loading',
    getElementById: id => els[id] || null,
    addEventListener() {},
  },
  applyEntryRealmView() {},
  toast: (msg, cls) => toasts.push([msg, cls]),
  api: async (path, opts) => {
    if (path.indexOf('model_rules_config?realm=') === 0) {
      const realm = path.split('=')[1];
      gets.push(realm);
      return JSON.parse(JSON.stringify(apiReplies[realm] || apiReplies.cn));
    }
    if (path === 'model_rules_config') {
      postBody = JSON.parse(opts.body);
      if (postFail) throw new Error(postFail);
      return { ok: true, realm: postBody.realm, rules: postBody.rules };
    }
    return { ok: true };
  },
};
root.window = root;
vm.createContext(root);
vm.runInContext(fs.readFileSync('entry.js', 'utf8'), root);
const api = root.WB2AEntry;

(async () => {
  // 1) 按当前域读取并填充字段；老跨域告警与废弃字段可见。
  await api.refreshEntryModelRules(true);
  assert.deepStrictEqual(gets, ['cn'], '应读取当前域 cn 的规则');
  assert.strictEqual(els.entryModelHidden.value, 'cn-hide');
  assert.strictEqual(els.entryModelAllowed.value, 'cn-allow');
  assert.strictEqual(els.entryModelAliases.value, 'a=cn-model');
  assert.strictEqual(els.entryModelRoutes.value, 'r1=t1');
  assert.strictEqual(els.entryModelEffortDefaults.value, 'glm-5.2=high');
  assert.strictEqual(els.entryModelSessionTTL.value, 'glm-5.2=30m');
  assert.ok(els.entryModelRulesRealm.textContent.includes('国内版 CN'));
  assert.strictEqual(els.entryModelRulesWarnings.hidden, false);
  assert.ok(els.entryModelRulesWarnings.innerHTML.includes('旧跨域别名'), '老配置跨域警告应可见');
  assert.ok(!els.entryModelRulesWarnings.innerHTML.includes('bare_realm'), 'bare_realm 由固定迁移提示展示，不在告警列表重复');
  assert.strictEqual(els.entryModelRulesError.hidden, true);

  // 2) 跨域保存错误：显式展示、保留用户输入，不覆盖旧规则数据。
  apiReplies.cn.rules.hidden = ['old-hidden'];
  await api.refreshEntryModelRules(true);
  els.entryModelAliases.value = 'x=global:bad';
  postFail = '别名 x 的目标 global:bad 跨域（当前域 cn）';
  assert.strictEqual(await api.saveEntryModelRules(), false);
  assert.strictEqual(els.entryModelRulesError.hidden, false);
  assert.ok(els.entryModelRulesError.textContent.includes('跨域'), '跨域保存错误应可见');
  assert.strictEqual(els.entryModelAliases.value, 'x=global:bad', '失败后保留用户输入便于修正');
  assert.deepStrictEqual(api.getModelRules().rules.hidden, ['old-hidden'], '保存失败不应覆盖旧数据');
  assert.ok(toasts.some(t => t[0].includes('保存失败') && t[1] === 'err'));
  assert.deepStrictEqual(postBody.rules.aliases, ['x=global:bad']);

  // 3) 合法保存：提交当前域作用域完整规则，路由/映射解析为后端结构。
  postFail = '';
  toasts.length = 0;
  els.entryModelHidden.value = 'h1, h2\nh1';
  els.entryModelAllowed.value = 'a1\na2';
  els.entryModelAliases.value = 'alias=glm\nalias2=glm2';
  els.entryModelRoutes.value = 'r1=t1\nr2=t2|override';
  els.entryModelEffortDefaults.value = 'glm=high\nother=low';
  els.entryModelSessionTTL.value = 'glm=30m';
  assert.strictEqual(await api.saveEntryModelRules(), true);
  assert.strictEqual(postBody.realm, 'cn');
  assert.deepStrictEqual(postBody.rules.hidden, ['h1', 'h2']);
  assert.deepStrictEqual(postBody.rules.allowed, ['a1', 'a2']);
  assert.deepStrictEqual(postBody.rules.aliases, ['alias=glm', 'alias2=glm2']);
  assert.deepStrictEqual(postBody.rules.routes, [
    { match: 'r1', target: 't1' },
    { match: 'r2', target: 't2', override_catalog: true },
  ]);
  assert.deepStrictEqual(postBody.rules.thinking_model_defaults, { glm: 'high', other: 'low' });
  assert.deepStrictEqual(postBody.rules.session_model_ttl, { glm: '30m' });
  assert.strictEqual(els.entryModelRulesError.hidden, true, '保存成功后清空错误');
  assert.ok(toasts.some(t => t[0].includes('已保存当前域模型规则') && t[1] === 'ok'));

  // 4) 格式错误：不发 POST，错误可见。
  let postCount = 0;
  const oldApi = root.api;
  root.api = async (p, o) => { if (p === 'model_rules_config') postCount++; return oldApi(p, o); };
  els.entryModelRoutes.value = 'broken-line';
  assert.strictEqual(await api.saveEntryModelRules(), false);
  assert.strictEqual(postCount, 0, '路由格式错误不应发保存请求');
  assert.ok(els.entryModelRulesError.textContent.includes('路由格式错误'));

  // 5) 切换全局域视图后自动按另一域重载（不混用域规则）。
  root.api = oldApi;
  els.entryModelRoutes.value = 'r1=t1';
  api.setCurrentRealm('global', { skipURL: true });
  await new Promise(r => setTimeout(r, 0));
  await new Promise(r => setTimeout(r, 0));
  assert.ok(gets[gets.length - 1] === 'global', '切换域应重载 global 规则：' + JSON.stringify(gets));
  assert.strictEqual(els.entryModelHidden.value, 'g-hide', '应显示 global 域隐藏列表');
  assert.ok(els.entryModelRulesRealm.textContent.includes('国际版 Global'));
  assert.strictEqual(els.entryModelRulesWarnings.hidden, true);
  console.log('MODEL RULES FRONTEND OK');
})().catch(e => { console.error(e && e.stack || e); process.exit(1); });
`
	f, err := os.CreateTemp(t.TempDir(), "model-rules-frontend-*.cjs")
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
		t.Fatalf("model rules frontend test failed: %v\n%s", err, out)
	}
}
