package panel

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func readPanelHTMLAndJS(t *testing.T) (string, string) {
	t.Helper()
	h, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	j, err := os.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	return string(h), string(j)
}

// TestNavGroupsSearchAndTopbar 钉住壳层改造（UI-08）：
// 分组标题是可折叠按钮（aria-expanded）、导航链接带 data-navsec、有搜索框，
// 顶栏不再挂着全局「添加账号」主按钮（那是账号池的页面级动作），并有数据新鲜度徽标。
func TestNavGroupsSearchAndTopbar(t *testing.T) {
	html, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		`class="nav-sec-btn"`,
		`data-navsec="res"`, `data-navsec="model"`, `data-navsec="ops"`,
		`aria-expanded="true"`,
		`id="navQ"`, `id="navEmpty"`, `id="navTip"`,
		`id="freshMeta"`,
		`id="navState"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	// 顶栏不可再出现 #btnAdd：它不是全局动作。
	topStart := strings.Index(html, `<div class="topbar">`)
	topEnd := strings.Index(html[topStart:], `<section class="view" id="view-accounts"`)
	if topStart < 0 || topEnd < 0 {
		t.Fatal("找不到 topbar 块")
	}
	if strings.Contains(html[topStart:topStart+topEnd], `id="btnAdd"`) {
		t.Error("顶栏仍挂着 #btnAdd（添加账号）：它应作为账号池页的页面级主操作")
	}
	if !strings.Contains(html, `id="btnAdd"`) {
		t.Error("index.html 里找不到 #btnAdd（被删了而不是搬家？）")
	}
	// 连接状态要有 aria-live，且 JS 只在文案变化时写 textContent（否则每 5s 重复播报）。
	if !strings.Contains(html, `id="navState"`) || !strings.Contains(html, `aria-live="polite"`) {
		t.Error("连接状态缺少 aria-live=polite")
	}
	for _, want := range []string{
		"function navApplyGroups(",
		"function navGroupSet(",
		"wb2api.ui.nav",
		"if ($('navState').textContent !== navText) $('navState').textContent = navText;",
		"if (e.key !== '/'",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少壳层改造契约 %q", want)
		}
	}
}

// TestRouteHistoryAndHashTab 钉住路由改造（UI-09）：
// 导航点击走 pushState（浏览器后退可回），首屏/popstate 解析 hash，
// 日志页签写回 #logs?tab=xxx。
func TestRouteHistoryAndHashTab(t *testing.T) {
	_, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		"function historyPush(",
		"function parseHashRoute(",
		"function applyRoute(",
		"addEventListener('popstate'",
		"addEventListener('hashchange'",
		"go(a.dataset.view, { push: true })",
		// UI-15 合并用量/积分构成/余额趋势后，push 的 hash 由归一化的 h 拼出（可带 ?tab=）
		"const h = '#' + v + (v === 'usage' && opts.tab && opts.tab !== 'usage' ? '?tab=' + opts.tab : '');",
		"historyPush((location.search || '') + h)",
		"'#logs' + (b.dataset.ltab === 'events' ? '' : '?tab=' + b.dataset.ltab)",
		"applyRoute(location.hash || '#accounts', {})",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少路由契约 %q", want)
		}
	}
	// 兼容旧深链：go('events') 仍映射到 logs（事件页签）。
	if !strings.Contains(js, "if (v === 'events') {") {
		t.Error("app.js 丢了 #events 旧深链兼容")
	}
	// 首屏不再裸用 slice(1) 手工解析（那会吞掉 ?tab= 参数）。
	if strings.Contains(js, "const hash = (location.hash || '#accounts').slice(1);") {
		t.Error("首屏仍是旧的 slice(1) 解析，?tab= 参数会被吞")
	}
}

// TestMobileTouchTargets 钉住移动端触控修复（UI-10）：
// 紧凑按钮不许再用 height:auto 塌成 ~30px；必须有 ≥36px 视觉高度 + ::after 外扩命中区；
// 顶栏标题允许省略号；弹窗留安全区。
func TestMobileTouchTargets(t *testing.T) {
	html, _ := readPanelHTMLAndJS(t)
	m := regexp.MustCompile(`(?s)@media \(max-width: 760px\) \{(.*?)\n\}`)
	loc := m.FindStringIndex(html)
	if loc == nil {
		t.Fatal("找不到 ≤760px 媒体查询块")
	}
	block := html[loc[0]:loc[1]]
	if strings.Contains(block, "button.xs { height: auto; padding") {
		t.Error("移动端仍把 button.xs 压成 height:auto（≈30px），触控目标不足")
	}
	for _, want := range []string{
		"min-height: 36px",
		"button.xs::after",
		"inset: -4px",
		".topbar h2 { min-width: 0; overflow: hidden; text-overflow: ellipsis; }",
		"env(safe-area-inset-bottom)",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("移动端媒体查询缺少 %q", want)
		}
	}
}

// TestRouteParseBehavior node 行为测试：hash 解析（含 ?tab= 与 URL 编码）、
// 旧 #events 别名映射到 logs、未知视图回落 accounts，且 applyRoute 会先切日志页签再 go。
func TestRouteParseBehavior(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; route parse test skipped")
	}
	script := `const fs = require('fs'), vm = require('vm'), assert = require('assert');
const src = fs.readFileSync(process.argv[2], 'utf8');
const s = src.indexOf("let lastAppliedHash = '';");
const e = src.indexOf('function go(v) {', s);
assert.ok(s >= 0 && e > s, 'route block not found');
const calls = [];
const ctx = {
  String, Array, Object, decodeURIComponent, console,
  history: { pushState() {}, replaceState() {} },
  location: { href: '' },
  TITLES: { accounts: 'A', logs: 'L', config: 'C' },
  setLogTab: (tab, reload) => calls.push('tab:' + tab + ':' + reload),
  go: (v) => calls.push('go:' + v),
  historyPush: () => {}, historyReplace: () => {},
};
vm.createContext(ctx);
vm.runInContext(src.slice(s, e) + '\nthis.parseHashRoute=parseHashRoute;this.applyRoute=applyRoute;', ctx);
const r1 = ctx.parseHashRoute('#logs?tab=errors');
assert.strictEqual(r1.name, 'logs');
assert.strictEqual(r1.params.tab, 'errors');
const r2 = ctx.parseHashRoute('#accounts');
assert.strictEqual(r2.name, 'accounts');
assert.strictEqual(JSON.stringify(r2.params), '{}');
ctx.applyRoute('#logs?tab=errors', {});
assert.deepStrictEqual(calls, ['tab:errors:false', 'go:logs']);
calls.length = 0;
ctx.applyRoute('#events', {});
assert.deepStrictEqual(calls, ['tab:events:false', 'go:logs']);
calls.length = 0;
ctx.applyRoute('#nope', {});
assert.deepStrictEqual(calls, ['go:accounts']);
console.log('ROUTE OK');
`
	f, err := os.CreateTemp(t.TempDir(), "route-*.cjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(script); err != nil {
		t.Fatal(err)
	}
	f.Close()
	out, err := exec.Command(node, f.Name(), "app.js").CombinedOutput()
	if err != nil {
		t.Fatalf("route node test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ROUTE OK") {
		t.Fatalf("route behavior not ok:\n%s", out)
	}
}

// TestCommandPaletteContract 钉住命令面板（UI-18）：
// ⌘/Ctrl+K 打开、只用已加载数据（不新增 api 请求）、列表项可键盘 ↑↓/Enter、
// DOM 走弹窗基座（有 role=dialog 的 .dlg 与 aria-labelledby）。
func TestCommandPaletteContract(t *testing.T) {
	html, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		`id="cmdVeil"`, `id="cmdQ"`, `id="cmdList"`, `id="btnCmd"`,
		`aria-labelledby="cmdDlgTitle"`, `role="listbox"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少命令面板契约 %q", want)
		}
	}
	i := strings.Index(js, "/* ── 命令面板（UI-18）")
	if i < 0 {
		t.Fatal("app.js 找不到命令面板块")
	}
	block := js[i:]
	for _, want := range []string{
		"function openCommandPalette(",
		"function cmdBuildItems(",
		"String(e.key).toLowerCase() !== 'k'",
		"openVeil(veil)",
		"closeVeil('cmdVeil')",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("app.js 命令面板缺少 %q", want)
		}
	}
	if strings.Contains(block, "api(") {
		t.Error("命令面板块里出现了 api( 调用：它只能用已加载数据，不新增后端接口")
	}
}

// TestHelpShortcuts UI-18 余下：? 快捷键帮助弹窗（走弹窗基座，输入框里不抢键）。
func TestHelpShortcuts(t *testing.T) {
	html, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		`id="helpVeil"`, `id="helpDlgTitle"`, `id="btnHelp"`,
		`aria-labelledby="helpDlgTitle"`, `.dlg-help { width: min(460px, 100vw); }`,
		`.kbd-list { display: grid;`, `kbd { display: inline-block;`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	for _, want := range []string{
		"function openHelpDlg() {",
		"if (e.key !== '?' || e.ctrlKey || e.metaKey || e.altKey) return;",
		"t.isContentEditable",
		"openVeil('helpVeil')",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
}

// TestTaskCenterTabs UI-14：任务中心三分区（视频/3D · 实时 · 成长）用分段页签切换，
// 一次只显示一个面板块，选择记在本机偏好 tcTab。
func TestTaskCenterTabs(t *testing.T) {
	html, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		`id="tcTabs"`, `data-tc-tab="media"`, `data-tc-tab="live"`, `data-tc-tab="growth"`,
		`id="entryMediaTasksBox" data-tc-panel="media"`,
		`data-tc-panel="live" hidden`, `data-tc-panel="growth" hidden`,
		".tc-tabs { margin-bottom: 14px; }",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	for _, want := range []string{
		"function initTcTabs() {",
		"document.querySelectorAll('#view-taskscenter [data-tc-panel]')",
		"prefSet('tcTab', b.dataset.tcTab);",
		"const saved = prefGet('tcTab');",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
}

// TestTableRowArrowKeys UI-18 收尾：数据表行上的 ↑/↓ 在相邻行间移动焦点
// （同 data-a 优先，其次该行第一个可聚焦控件；输入框/下拉里不抢键）。
func TestTableRowArrowKeys(t *testing.T) {
	_, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		"function initTableRowKeys() {",
		"if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || t.isContentEditable) return;",
		"const tr = t.closest('table tbody tr');",
		"next.querySelector('button[data-a=\"' + act + '\"]')",
		"next.querySelector('button, input, select, a[href]')",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
}
