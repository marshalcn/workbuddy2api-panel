package panel

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestGatewayAdminRealmFrontendContract(t *testing.T) {
	htmlRaw, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(htmlRaw)
	for _, want := range []string{
		`<span class="lb">管理密钥</span>`,
		"只有轮换明文", "旧密钥", "管理面",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index.html 管理密钥字段说明缺少 %q", want)
		}
	}
	if strings.Contains(h, `<span class="lb">API 密钥</span>`) {
		t.Errorf("配置页管理密钥字段不应仍叫 API 密钥")
	}
	jsRaw, err := os.ReadFile("entry.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(jsRaw)
	for _, want := range []string{"changeGatewayKeyRealm", "data-key-realm-select", "管理密钥只影响推理"} {
		if !strings.Contains(js, want) {
			t.Errorf("entry.js 缺少管理密钥绑定域交互 %q", want)
		}
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `const fs = require('fs'), vm = require('vm'), assert = require('assert');
const src = fs.readFileSync(process.argv[2], 'utf8');
function makeEnv() {
  const els = {};
  const mk = id => ({
    id, value: '', checked: false, hidden: false, disabled: false, textContent: '', innerHTML: '', placeholder: '', type: 'password',
    style: {}, focus() {}, scrollIntoView() {},
    setAttribute() {}, classList: { contains: () => false, toggle() {}, add() {}, remove() {} },
  });
  const get = id => els[id] || (els[id] = mk(id));
  const store = Object.create(null);
  const calls = [];
  const toasts = [];
  let apiImpl = async () => ({});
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
    localStorage: { getItem: k => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = String(v); }, removeItem: k => { delete store[k]; } },
    location: { pathname: '/panel/', search: '', hash: '#config' },
    history: { replaceState() {} },
    navigator: { clipboard: { writeText: () => Promise.resolve() } },
    confirm: () => true,
    toast: (m, c) => toasts.push([m, c]),
    api: (path, opts) => { calls.push([path, (opts && opts.method) || 'GET', (opts && opts.body) || '']); return apiImpl(path, opts); },
    addEventListener() {},
  };
  root.window = root; root.globalThis = root;
  vm.createContext(root);
  vm.runInContext("'use strict';\n" + src, root, { filename: 'entry.js' });
  return { api: root.WB2AEntry, els, calls, toasts, setApi(fn) { apiImpl = fn; } };
}
function payload(realm, effectiveRealm, source) {
  return {
    ok: true,
    admin_key: {
      id: '__admin__', name: '管理密钥', is_admin: true, deletable: false, realm: realm,
      masked: 'sk-a******3456',
      verify: { ok: true, effective: true, effective_realm: effectiveRealm, realm_source: source, bound_realm: realm, reason: '' },
    },
    entry_keys: [], keys: [], deleted_keys: [],
  };
}
(async () => {
  const env = makeEnv();
  const api = env.api;
  env.setApi(async (p, o) => (o && o.method === 'PATCH') ? payload('global', 'global', 'key') : payload('cn', 'cn', 'key'));
  await api.refreshGatewayKeys(true);
  const html = env.els.entryKeysList.innerHTML;
  assert.ok(html.includes('data-key-realm-select'), '管理密钥行应有绑定域选择器：' + html);
  assert.ok(html.includes('data-key-realm-id="__admin__"'), '选择器应绑定管理密钥 id：' + html);
  assert.ok(/<option value="cn" selected>/.test(html), '当前绑定 cn 应选中：' + html);
  assert.ok(html.includes('实际落域 国内版 CN'), '管理密钥行应展示校验实际落域：' + html);

  assert.strictEqual(await api.changeGatewayKeyRealm('__admin__', 'global'), true);
  const patch = env.calls.filter(c => c[0] === 'gateway/keys/__admin__' && c[1] === 'PATCH').pop();
  assert.ok(patch, '应调用 PATCH gateway/keys/__admin__');
  assert.deepStrictEqual(JSON.parse(patch[2]), { realm: 'global' }, 'PATCH 只提交 realm');
  const html2 = env.els.entryKeysList.innerHTML;
  assert.ok(/<option value="global" selected>/.test(html2), '切换后应选中 global：' + html2);
  assert.ok(html2.includes('实际落域 国际版 Global'), '切换后应显示新实际落域：' + html2);

  assert.strictEqual(await api.changeGatewayKeyRealm('__admin__', ''), true);
  const clear = env.calls.filter(c => c[0] === 'gateway/keys/__admin__' && c[1] === 'PATCH').pop();
  assert.deepStrictEqual(JSON.parse(clear[2]), { realm: '' }, '清空绑定域应提交空 realm');
})().catch(e => { console.error(e); process.exit(1); });`
	f := t.TempDir() + string(os.PathSeparator) + "admin_realm.js"
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, f, "entry.js")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("管理密钥绑定域前端行为失败: %v\n%s", err, out)
	}
}
