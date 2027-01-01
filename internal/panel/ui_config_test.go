package panel

import (
	"os"
	"regexp"
	"os/exec"
	"strings"
	"testing"
)

// TestConfigPagePolish UI-13：页内锚点目录 + 未保存指示（静态契约）。
func TestConfigPagePolish(t *testing.T) {
	html, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		`id="cfgToc"`, `id="cfgDirtyNote"`, `aria-label="本组配置小节"`,
		".cfg-toc { display: flex;", ".cfg-toc[hidden] { display: none; }",
		".dirty-badge { display: inline-flex;",
		"#btnCfgSave.is-clean { opacity: .72; }",
		".fld.dirty > .lb::after, .switch.dirty > .lb::after {",
		".cfg-sub-hd { margin: 14px 0 8px;",
		"<h4 class=\"cfg-sub-hd\">主动额度扫描</h4>",
		"#view-config .box { scroll-margin-top: 72px; }",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	// #view-config 内不允许再有内联 style（UI-13 验收项）
	seg := html[strings.Index(html, `<section class="view" id="view-config"`):strings.Index(html, `<section class="view" id="view-logs"`)]
	if strings.Contains(seg, `style="`) {
		t.Errorf("#view-config 内仍有内联 style：%s", regexp.MustCompile(`style="[^"]*"`).FindAllString(seg, -1))
	}
	if !strings.Contains(seg, `<details class="entry-key-hint"><summary>`) {
		t.Error("入口密钥长说明应折叠为 details.entry-key-hint")
	}
	for _, want := range []string{
		"function cfgMarkClean() {",
		"function cfgMarkDirty(name) {",
		"function cfgRebuildToc() {",
		"addEventListener('beforeunload'",
		"if (typeof cfgMarkClean === 'function') cfgMarkClean();",
		"if (typeof cfgRebuildToc === 'function') cfgRebuildToc();",
		"'[data-cfg-panel]'",
		"w.classList.toggle('dirty', on)",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
}

// TestConfigDirtyBehavior node 行为：改字段 → 徽标出现；禁用/隐藏字段不计；
// cfgMarkClean（loadConfig 回填后调用）清空并让保存按钮回到未强调态。
func TestConfigDirtyBehavior(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `const fs = require('fs'), vm = require('vm'), assert = require('assert');
const src = fs.readFileSync(process.argv[2], 'utf8');
const s = src.indexOf('const cfgDirtyFields = new Set();');
const e = src.indexOf('/* 页内锚点目录：');
assert.ok(s >= 0 && e > s, 'cfg dirty block not found');
const listeners = {};
const mkCls = () => { const set = new Set(); return { toggle: (c, v) => v ? set.add(c) : set.delete(c), has: c => set.has(c) }; };
const badge = { hidden: true, textContent: '' };
const btnSave = { classList: mkCls() };
const btnReload = {};
const form = { addEventListener: (t, fn) => { listeners[t] = fn; } };
const els = { cfgDirtyNote: badge, btnCfgSave: btnSave, btnCfgReload: btnReload, cfgForm: form };
const ctx = {
  Set, String,
  $: id => els[id] || null,
  addEventListener: (t, fn) => { listeners['win:' + t] = fn; },
};
vm.createContext(ctx);
vm.runInContext(src.slice(s, e) + '\nthis.markClean=cfgMarkClean;this.count=cfgDirtyCount;', ctx);
assert.strictEqual(badge.hidden, true, '初始未修改：徽标应隐藏');
assert.strictEqual(btnSave.classList.has('is-clean'), true, '初始未修改：保存按钮应为次色');
// 改一个字段 → 出现未保存
listeners.input({ target: { name: 'api_key', type: 'text' } });
assert.strictEqual(badge.hidden, false);
assert.strictEqual(badge.textContent, '有 1 项未保存');
assert.strictEqual(btnSave.classList.has('is-clean'), false);
// 同一字段再改不重复计数
listeners.change({ target: { name: 'api_key', type: 'text' } });
assert.strictEqual(ctx.count(), 1);
// 禁用 / 隐藏 / 无名字段不计
listeners.input({ target: { name: 'managed_field', type: 'text', disabled: true } });
listeners.change({ target: { name: 'x', type: 'hidden' } });
listeners.input({ target: { type: 'text' } });
assert.strictEqual(ctx.count(), 1, '禁用/隐藏/无名输入不该计入未保存');
// 只读字段不计
listeners.input({ target: { name: 'ro_field', type: 'text', readOnly: true } });
assert.strictEqual(ctx.count(), 1);
// 再改一个 → 2 项
listeners.input({ target: { name: 'proxy_url', type: 'text' } });
assert.strictEqual(badge.textContent, '有 2 项未保存');
// 回填（loadConfig）→ 清空
ctx.markClean();
assert.strictEqual(badge.hidden, true);
assert.strictEqual(badge.textContent, '');
assert.strictEqual(btnSave.classList.has('is-clean'), true);
assert.strictEqual(ctx.count(), 0);
// beforeunload：dirty 时阻止离开
ctx.markClean();
listeners.input({ target: { name: 'api_key', type: 'text' } });
const ev = { prevented: false, preventDefault() { this.prevented = true; }, returnValue: undefined };
listeners['win:beforeunload'](ev);
assert.strictEqual(ev.prevented, true, '未保存时离开应触发 beforeunload 提示');
ctx.markClean();
const ev2 = { prevented: false, preventDefault() { this.prevented = true; } };
listeners['win:beforeunload'](ev2);
assert.strictEqual(ev2.prevented, false, '无改动时不该拦离开');
console.log('cfg dirty behavior passed');`
	path := t.TempDir() + "/cfg-dirty.cjs"
	if err := os.WriteFile(path, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, path, "app.js").CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

// TestConfigPanelsAtMostSixBoxes UI-13 验收：每个分组页签的面板内 .box ≤ 6 个。
// 目前只有 pool 组超了（7 个），靠把「主动额度扫描」与「风控连坐暂停」合成一块解决。
func TestConfigPanelsAtMostSixBoxes(t *testing.T) {
	html, _ := readPanelHTMLAndJS(t)
	a := strings.Index(html, `<form id="cfgForm">`)
	b := a + strings.Index(html[a:], `</form>`)
	if a < 0 || b < 0 {
		t.Fatal("找不到 cfgForm")
	}
	seg := html[a:b]
	re := regexp.MustCompile(`<div class="cfg-panel" data-cfg-panel="([a-z]+)"`)
	locs := re.FindAllStringSubmatchIndex(seg, -1)
	for i, loc := range locs {
		name := seg[loc[2]:loc[3]]
		end := len(seg)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		panel := seg[loc[0]:end]
		if n := strings.Count(panel, `<div class="box`); n > 6 {
			t.Errorf("配置组 %s 有 %d 个 .box（上限 6）", name, n)
		}
	}
	// 合并后的块里两个小节都在、可交互控件的 id 未丢
	for _, want := range []string{
		`<h4 class="cfg-sub-hd">风控连坐暂停</h4>`,
		`id="btnRestrictRelease"`, `id="restrictNote"`,
		`name="quota_scan_enabled"`, `name="quota_scan_interval_minutes"`,
	} {
		if !strings.Contains(seg, want) {
			t.Errorf("cfgForm 缺少 %q", want)
		}
	}
}
