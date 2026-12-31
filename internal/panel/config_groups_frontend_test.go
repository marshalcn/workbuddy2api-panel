package panel

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestConfigGroupsStaticContract 钉住配置页业务分组结构：
// 6 个业务分组页签、每组配置面板、入口密钥独立于表单、共享配置提示与拆分后的关键语义文案。
func TestConfigGroupsStaticContract(t *testing.T) {
	raw, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(raw)
	for _, want := range []string{
		`id="cfgGroupTabs"`,
		`data-cfg-group="entry"`, `data-cfg-group="pool"`, `data-cfg-group="model"`,
		`data-cfg-group="upstream"`, `data-cfg-group="maintenance"`, `data-cfg-group="security"`,
		`data-cfg-panel="entry"`, `data-cfg-panel="pool"`, `data-cfg-panel="model"`,
		`data-cfg-panel="upstream"`, `data-cfg-panel="maintenance"`, `data-cfg-panel="security"`,
		`id="cfgSharedHint"`, "本组均为共享配置",
		"入口与访问", "账号池与调度", "模型与对话", "上游与出站", "面板与维护", "安全与诊断",
		"并发与熔断", "出站节流", "冷却与降权", "积分策略",
		"出站模型映射", "内部口径映射", "-sg", "不会自动改道到付费变体",
		"提示词与上下文裁剪", "会话粘性与缓存统计", "脱敏与指纹", "实验端点",
		"面板行为", "日志归档说明", "IP 黑名单",
		`id="btnCfgSave" form="cfgForm"`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index.html 缺少配置分组契约 %q", want)
		}
	}

	// 入口密钥仍在配置表单之外（独立表单/保存逻辑），但归入入口与访问分组。
	formStart := strings.Index(h, `<form id="cfgForm">`)
	formEnd := strings.Index(h[formStart:], "</form>")
	if formStart < 0 || formEnd < 0 {
		t.Fatal("index.html 找不到 cfgForm")
	}
	formEnd += formStart
	if strings.Contains(h[formStart:formEnd], `id="entryKeysBox"`) {
		t.Fatal("entryKeysBox 不得嵌套进 cfgForm")
	}
	if !strings.Contains(h, `class="box entry-keys-box cfg-panel" id="entryKeysBox" data-cfg-panel="entry"`) {
		t.Fatal("entryKeysBox 应按入口与访问分组面板展示")
	}

	// 关键字段落在对应业务分组面板中（按面板起止位置做粗粒度归属检查）。
	// 入口与访问顶部还有独立的 entryKeysBox（也在 entry 分组），字段归属只在 cfgForm 内找。
	formHTML := h[formStart:formEnd]
	panelOf := func(group, field string) bool {
		start := strings.Index(formHTML, `data-cfg-panel="`+group+`"`)
		if start < 0 {
			return false
		}
		next := strings.Index(formHTML[start+1:], `data-cfg-panel="`)
		end := len(formHTML)
		if next >= 0 {
			end = start + 1 + next
		}
		return strings.Contains(formHTML[start:end], `name="`+field+`"`)
	}
	checks := map[string][]string{
		"entry":       {"listen", "api_key", "cn_chat_base", "gateway_realm_fallback_enabled"},
		"pool":        {"max_in_flight", "min_dispatch_interval", "soft_rate", "credit_floor", "checkin_enabled", "quota_scan_enabled"},
		"model":       {"models_hidden", "models_allowed", "models_aliases", "models_merge_aliases_in_usage", "session_sticky_enabled", "ttl", "thinking_enabled", "prompt_mode"},
		"upstream":    {"timeout_seconds", "user_agent", "device_token_file", "redact_enabled", "embeddings_enabled"},
		"maintenance": {"package_detail_limit", "poll_interval_sec", "update_auto_enabled"},
		"security":    {"request_client_info", "request_archive_context", "ip_blacklist"},
	}
	for group, fields := range checks {
		for _, field := range fields {
			if !panelOf(group, field) {
				t.Errorf("字段 %q 不在 %q 分组面板中", field, group)
			}
		}
	}

	// 低频高级项默认折叠（不得带 open 属性）。
	for _, want := range []string{
		`<details class="box cfg-subbox" id="cfgDeviceTokenBox">`,
		`<details class="box cfg-subbox" id="cfgExperimentalBox">`,
		`<details class="cfg-adv" id="cfgBareRealmBox">`,
		`<details class="cfg-adv" id="cfgCacheAdvBox">`,
		`<details class="cfg-adv" id="cfgScheduleAdvBox">`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index.html 缺少默认折叠块 %q", want)
		}
	}
}

// TestConfigGroupsFrontendBehavior 通过前端 JS 的公开行为验证业务分组页签：
// 默认入口组、切换组、共享配置提示、分域筛选与业务分组互不影响。
func TestConfigGroupsFrontendBehavior(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; config group behavior test skipped")
	}
	script := `const fs = require('fs'), vm = require('vm'), assert = require('assert');
const src = fs.readFileSync(process.argv[2], 'utf8');
const s = src.indexOf("let cfgGroup = 'entry';");
const e = src.indexOf("$('cfgForm').onsubmit =", s);
assert.ok(s >= 0 && e > s, 'cfg group block not found');

const mkEl = (attrs, dataset) => ({
  hidden: false, style: {}, dataset: dataset || {}, attrs: attrs || {},
  on: false, aria: {},
  getAttribute(k) { return this.attrs[k] == null ? null : this.attrs[k]; },
  closest(sel) { return this._closest && this._closest[sel] ? this._closest[sel] : null; },
  classList: {
    toggle(cls, v) { if (cls === 'on') this.el.on = !!v; },
    el: null,
  },
  setAttribute(k, v) { this.aria[k] = v; },
});
const mkButton = (attrs, dataset) => {
  const el = mkEl(attrs, dataset);
  el.classList.el = el;
  return el;
};

const panels = ['entry', 'pool', 'model', 'upstream', 'maintenance', 'security'].map(g => {
  const el = mkEl({ 'data-cfg-panel': g });
  if (g !== 'entry') el.hidden = true;
  return el;
});
const entryPanel = panels[0], poolPanel = panels[1];
const realmFieldCN = mkButton({ 'data-realm': 'cn' });
const realmFieldGlobal = mkButton({ 'data-realm': 'global' });
realmFieldCN._closest = { '[data-cfg-panel]': entryPanel };
realmFieldGlobal._closest = { '[data-cfg-panel]': entryPanel };
const realmFields = [realmFieldCN, realmFieldGlobal];

const groupTabs = ['entry', 'pool', 'model', 'upstream', 'maintenance', 'security'].map(g => mkButton({}, { cfgGroup: g }));
groupTabs[0].on = true;
const realmTabs = ['all', 'cn', 'global'].map(r => mkButton({ 'data-realm': r }, { realm: r }));
realmTabs[0].on = true;

const groupTabsHost = {
  querySelectorAll(sel) { return sel === 'button[data-cfg-group]' ? groupTabs : []; },
  addEventListener(type, fn) { this._click = fn; },
};
const realmTabsHost = {
  querySelectorAll(sel) { return sel === 'button[data-realm]' ? realmTabs : []; },
  addEventListener(type, fn) { this._click = fn; },
};
const sharedHint = { hidden: true, style: {} };
const hosts = { cfgGroupTabs: groupTabsHost, cfgRealmTabs: realmTabsHost, cfgSharedHint: sharedHint };
const ctx = {
  String, Array, Object, console,
  cfgRealmFilter: 'all',
  $: id => hosts[id] || null,
  document: {
    querySelectorAll(sel) {
      if (sel === '#view-config [data-cfg-panel]') return panels;
      if (sel === '#cfgForm [data-realm]') return realmFields;
      return [];
    },
  },
  window: {},
};
vm.createContext(ctx);
vm.runInContext(src.slice(s, e) + '\nthis.getGroup=()=>cfgGroup;this.applyGroup=applyCfgGroupFilter;this.applyRealm=applyCfgRealmFilter;', ctx);

const visiblePanels = () => panels.filter(p => !p.hidden).map(p => p.attrs['data-cfg-panel']);
assert.deepStrictEqual(visiblePanels(), ['entry'], '默认只显示入口与访问');
assert.equal(ctx.getGroup(), 'entry');
assert.equal(sharedHint.hidden, true, '入口组含分域字段，不显示共享配置提示');
assert.ok(groupTabs[0].on && !groupTabs[1].on, '默认高亮入口与访问');

ctx.applyGroup();
ctx.applyGroup();
// 切到账号池与调度：面板切换、共享提示出现、页签高亮更新。
const poolBtn = groupTabs[1];
groupTabsHost._click({ target: { closest: () => poolBtn } });
assert.deepStrictEqual(visiblePanels(), ['pool']);
assert.equal(ctx.getGroup(), 'pool');
assert.equal(sharedHint.hidden, false, '无分域字段的组应显示共享配置提示');
assert.ok(!groupTabs[0].on && groupTabs[1].on);

// 分域筛选仍然全局过滤字段，且不隐藏业务分组页签或当前分组面板。
realmTabsHost._click({ target: { closest: () => realmTabs[2] } });
assert.equal(ctx.cfgRealmFilter, 'global');
assert.equal(realmFieldCN.style.display, 'none');
assert.equal(realmFieldGlobal.style.display, '');
assert.equal(poolPanel.hidden, false, '分域筛选不得隐藏当前业务面板');
assert.ok(groupTabs.every(b => !b.hidden), '业务分组页签不得被分域筛选隐藏');
assert.ok(groupTabs[1].on);

// 切回入口组并选国内版：面板恢复，入口组有分域字段，不显示共享提示。
ctx.applyGroup();
const entryBtn = groupTabs[0];
groupTabsHost._click({ target: { closest: () => entryBtn } });
assert.equal(sharedHint.hidden, true);
assert.equal(entryPanel.hidden, false);
assert.equal(poolPanel.hidden, true);
realmTabsHost._click({ target: { closest: () => realmTabs[1] } });
assert.equal(realmFieldCN.style.display, '');
assert.equal(realmFieldGlobal.style.display, 'none');
assert.equal(entryPanel.hidden, false);
assert.ok(!groupTabs.some(b => b.hidden), '业务分组页签仍应可见');
console.log('CFG GROUP BEHAVIOR OK');
`
	f, err := os.CreateTemp(t.TempDir(), "cfg-group-*.cjs")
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
		t.Fatalf("config group behavior test failed: %v\n%s", err, out)
	}
}
