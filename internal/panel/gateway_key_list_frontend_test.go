package panel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGatewayUnifiedKeyListFrontend(t *testing.T) {
	htmlRaw, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(htmlRaw)
	for _, want := range []string{
		"对外 API Key", "领域术语", "入口密钥", `id="entryKeysBox"`,
		"管理密钥与对外 API Key", "不按域",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index.html 统一密钥列表契约缺少 %q", want)
		}
	}
	if idxBox, idxForm := strings.Index(h, `id="entryKeysBox"`), strings.Index(h, `id="cfgForm"`); idxBox < 0 || idxForm < 0 || idxBox > idxForm {
		t.Errorf("对外 API Key 管理区应位于「入口与访问」顶部、配置表单之前（box=%d form=%d）", idxBox, idxForm)
	}
	for _, banned := range []string{"国内管理密钥", "国外管理密钥", "国内版管理密钥", "国际版管理密钥"} {
		if strings.Contains(h, banned) {
			t.Errorf("index.html 不应出现分域管理密钥：%q", banned)
		}
	}
	jsRaw, err := os.ReadFile("entry.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(jsRaw)
	for _, want := range []string{"entryRealmSelectHTML", "对外 API Key", "data-key-realm-select"} {
		if !strings.Contains(js, want) {
			t.Errorf("entry.js 缺少统一列表/行内切域逻辑 %q", want)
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
  const mk = id => ({ id, value: '', checked: false, hidden: false, disabled: false, textContent: '', innerHTML: '', placeholder: '', type: 'password', style: {}, focus() {}, scrollIntoView() {}, setAttribute() {}, querySelectorAll: () => [], classList: { contains: () => false, toggle() {}, add() {}, remove() {} } });
  const get = id => els[id] || (els[id] = mk(id));
  const store = Object.create(null), calls = [], toasts = [];
  let apiImpl = async () => ({});
  const root = {
    console, JSON, Math, Date, Number, String, Boolean, Object, Array, Promise, Map, Set, RegExp, Error, TypeError, isNaN, parseInt, parseFloat, encodeURIComponent, decodeURIComponent, isFinite,
    document: { readyState: 'loading', addEventListener() {}, getElementById: id => get(id), createElement: () => mk('tmp'), body: { appendChild() {}, removeChild() {} }, execCommand: () => true, querySelectorAll: () => [] },
    localStorage: { getItem: k => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = String(v); }, removeItem: k => { delete store[k]; } },
    location: { pathname: '/panel/', search: '', hash: '#config' }, history: { replaceState() {} },
    navigator: { clipboard: { writeText: () => Promise.resolve() } }, confirm: () => true,
    toast: (m, c) => toasts.push([m, c]),
    api: (path, opts) => { calls.push([path, (opts && opts.method) || 'GET', (opts && opts.body) || '']); return apiImpl(path, opts); },
    addEventListener() {},
  };
  root.window = root; root.globalThis = root;
  vm.createContext(root);
  vm.runInContext("'use strict';\n" + src, root, { filename: 'entry.js' });
  return { api: root.WB2AEntry, root, els, calls, setApi(fn) { apiImpl = fn; } };
}
function payload(over) {
  return {
    ok: true,
    admin_key: { id: '__admin__', name: '管理密钥', is_admin: true, deletable: false, realm: 'global', masked: 'sk-a******3456',
      verify: { ok: true, effective: true, effective_realm: 'global', realm_source: 'key', bound_realm: 'global' } },
    entry_keys: [
      { id: 'k1', name: '国内业务', realm: 'cn', enabled: true, masked: 'sk-1******1111', models: [], accounts: [], max_concurrent: 0, daily_credit_limit: 0,
        verify: { ok: true, effective: true, effective_realm: 'cn', realm_source: 'key', bound_realm: 'cn' } },
      { id: 'k2', name: '国际业务', realm: 'global', enabled: true, masked: 'sk-2******2222', models: [], accounts: [], max_concurrent: 0, daily_credit_limit: 0,
        verify: { ok: true, effective: true, effective_realm: 'global', realm_source: 'key', bound_realm: 'global' } },
    ],
    keys: [], deleted_keys: [],
  };
}
(async () => {
  const env = makeEnv(), api = env.api;
  let current = payload();
  env.setApi(async (p, o) => {
    if (p === 'gateway/keys/k1' && o.method === 'PATCH') {
      const realm = JSON.parse(o.body).realm;
      current = payload();
      current.entry_keys[0].realm = realm;
      current.entry_keys[0].verify = { ok: true, effective: true, effective_realm: realm || 'cn', realm_source: realm ? 'key' : 'default', bound_realm: realm };
      return current;
    }
    return current;
  });
  await api.refreshGatewayKeys(true);
  // 当前域视图切换不影响统一列表：全部密钥与管理密钥始终在列表中。
  api.setCurrentRealm('cn');
  await api.refreshGatewayKeys(true);
  const html = env.els.entryKeysList.innerHTML;
  assert.ok(html.includes('管理密钥') && html.includes('国内业务') && html.includes('国际业务'), '统一列表应同时包含管理密钥与全部对外 API Key：' + html);
  assert.ok(!html.includes('国内管理密钥') && !html.includes('国外管理密钥'), '不应出现分域管理密钥标签');
  assert.ok(/<select[^>]*data-key-realm-id="k1"[^>]*>/.test(html), '每把对外 API Key 应有行内绑定域选择器：' + html);
  assert.ok(/<select[^>]*data-key-realm-select="1"[^>]*data-key-realm-id="k1"/.test(html) || /data-key-realm-id="k1"[^>]*data-key-realm-select="1"/.test(html), 'k1 行内选择器标记不对');
  assert.ok(/data-key-realm-id="k1"[\s\S]*?<option value="cn" selected>/.test(html), 'k1 当前域 cn 应选中：' + html);
  assert.ok(html.includes('显示明文') && html.includes('复制') && html.includes('校验') && html.includes('编辑') && html.includes('删除'), '既有密钥操作应保留');

  assert.strictEqual(await api.changeGatewayKeyRealm('k1', ''), true);
  const patch = env.calls.filter(c => c[0] === 'gateway/keys/k1' && c[1] === 'PATCH').pop();
  assert.ok(patch, '行内切域应调用单密钥 PATCH');
  assert.deepStrictEqual(JSON.parse(patch[2]), { realm: '' }, '行内切域只提交 realm');
  const html2 = env.els.entryKeysList.innerHTML;
  assert.ok(/data-key-realm-id="k1"[\s\S]*?<option value="" selected>/.test(html2), '切换后应选中跟随默认域：' + html2);
  assert.ok(html2.includes('国际业务') && html2.includes('管理密钥'), '切域不应影响其它密钥');
})().catch(e => { console.error(e); process.exit(1); });`
	f := filepath.Join(t.TempDir(), "unified_keys.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, f, "entry.js")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("统一密钥列表前端行为失败: %v\n%s", err, out)
	}
}
