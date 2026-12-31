package panel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGatewayKeyCreationFrontend(t *testing.T) {
	htmlRaw, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(htmlRaw)
	for _, want := range []string{
		`id="entryKeyManualSecretAdv"`, "高级：手工指定密钥", "默认留空", "后端", "明文仅显示一次",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index.html 新建密钥契约缺少 %q", want)
		}
	}
	// 手工密钥必须折叠在默认不展开的 details 中。
	if !strings.Contains(h, `<details class="cfg-adv" id="entryKeyManualSecretAdv">`) {
		t.Errorf("手工指定密钥应折叠为默认关闭的 details")
	}
	jsRaw, err := os.ReadFile("entry.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(jsRaw)
	for _, want := range []string{
		"createdPlaintexts", "entryKeyCreatedNotice", "rememberCreatedPlaintext",
		"data-created-copy", "entryKeyCreatedDismiss", "plaintexts",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("entry.js 缺少一次性明文展示逻辑 %q", want)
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
    id, value: '', checked: false, hidden: false, disabled: false, open: false, textContent: '', innerHTML: '', placeholder: '', type: 'password',
    style: {}, focus() {}, scrollIntoView() {}, setAttribute() {}, querySelectorAll: () => [],
    classList: { contains: () => false, toggle() {}, add() {}, remove() {} },
  });
  const get = id => els[id] || (els[id] = mk(id));
  const store = Object.create(null), calls = [], toasts = [], copied = [];
  let apiImpl = async () => ({});
  const root = {
    console, JSON, Math, Date, Number, String, Boolean, Object, Array, Promise, Map, Set, RegExp, Error, TypeError, isNaN, parseInt, parseFloat, encodeURIComponent, decodeURIComponent, isFinite,
    document: { readyState: 'loading', addEventListener() {}, getElementById: id => get(id), createElement: () => mk('tmp'), body: { appendChild() {}, removeChild() {} }, execCommand: () => true, querySelectorAll: () => [] },
    localStorage: { getItem: k => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = String(v); }, removeItem: k => { delete store[k]; } },
    location: { pathname: '/panel/', search: '', hash: '#config' }, history: { replaceState() {} },
    navigator: { clipboard: { writeText: t => { copied.push(t); return Promise.resolve(); } } }, confirm: () => true,
    toast: (m, c) => toasts.push([m, c]),
    api: (path, opts) => { calls.push([path, (opts && opts.method) || 'GET', (opts && opts.body) || '']); return apiImpl(path, opts); },
    addEventListener() {},
  };
  root.window = root; root.globalThis = root;
  vm.createContext(root);
  vm.runInContext("'use strict';\n" + src, root, { filename: 'entry.js' });
  return { api: root.WB2AEntry, root, els, get, store, calls, toasts, copied, setApi(fn) { apiImpl = fn; } };
}
const basePayload = (over) => Object.assign({
  ok: true,
  admin_key: { id: '__admin__', name: '管理密钥', is_admin: true, deletable: false, realm: '', masked: 'sk-a******3456',
    verify: { ok: true, effective: true, effective_realm: 'cn', realm_source: 'default', bound_realm: '' } },
  entry_keys: [], keys: [], deleted_keys: [],
}, over || {});
(async () => {
  const env = makeEnv(), api = env.api;
  const newSecret = 'sk-' + '1'.repeat(48);
  let postBody = null, manualBody = null, bulkBody = null, patched = null;
  let current = basePayload();
  env.setApi(async (p, o) => {
    o = o || {};
    if (p === 'gateway/keys' && o.method === 'POST') {
      if (String(o.body).includes('推荐')) {
        bulkBody = JSON.parse(o.body);
        current = basePayload({ entry_keys: [
          { id: 'k-rec-cn', name: '推荐·国内版 CN', realm: 'cn', enabled: true, masked: 'sk-r******4444', models: [], accounts: [], max_concurrent: 0, daily_credit_limit: 0 },
          { id: 'k-rec-gl', name: '推荐·国际版 Global', realm: 'global', enabled: true, masked: 'sk-r******5555', models: [], accounts: [], max_concurrent: 0, daily_credit_limit: 0 },
        ] });
        const resp = Object.assign({}, current, { plaintexts: { 'k-rec-cn': 'sk-' + 'a'.repeat(48), 'k-rec-gl': 'sk-' + 'b'.repeat(48) } });
        return resp;
      }
      if (String(o.body).includes('手工密钥')) {
        manualBody = JSON.parse(o.body);
        current = basePayload({ entry_keys: [{ id: 'k-manual', name: '手工密钥', realm: 'cn', enabled: true, masked: 'sk-m******6666', models: [], accounts: [], max_concurrent: 0, daily_credit_limit: 0 }] });
        return Object.assign({}, current, { key: current.entry_keys[0], plaintext: manualBody.key });
      }
      postBody = JSON.parse(o.body);
      current = basePayload({ entry_keys: [{ id: 'k-new', name: '新随机', realm: 'global', enabled: true, masked: 'sk-n******3333', models: [], accounts: [], max_concurrent: 0, daily_credit_limit: 0 }] });
      return Object.assign({}, current, { key: current.entry_keys[0], plaintext: newSecret });
    }
    if (p === 'gateway/keys/k-rec-cn' && o.method === 'PATCH') {
      patched = JSON.parse(o.body);
      current = basePayload({ entry_keys: [
        { id: 'k-rec-cn', name: '推荐·国内版 CN', realm: patched.realm, enabled: true, masked: 'sk-r******4444', models: [], accounts: [], max_concurrent: 0, daily_credit_limit: 0 },
        { id: 'k-rec-gl', name: '推荐·国际版 Global', realm: 'global', enabled: true, masked: 'sk-r******5555', models: [], accounts: [], max_concurrent: 0, daily_credit_limit: 0 },
      ] });
      return current;
    }
    if (p.endsWith('/verify') && o.method === 'POST') {
      const id = p.split('/')[2];
      return { ok: true, id: id, effective: true, effective_realm: current.entry_keys.some(k => k.id === id && k.realm === 'cn') ? 'cn' : 'global', realm_source: 'key', bound_realm: 'cn', reason: '' };
    }
    if (p === 'gateway/keys') return current;
    return basePayload();
  });

  // 1) 默认新建：手工密钥折叠且折叠重置；不提交 key；保存后一次性展示后端明文并可复制、关闭。
  env.els.entryKeyManualSecretAdv = { open: true };
  api.openEntryKeyForm(null);
  assert.strictEqual(env.els.entryKeyManualSecretAdv.open, false, '新建时手工密钥高级项应默认折叠');
  env.els.entryKeyName.value = '新随机';
  env.els.entryKeySecret.value = '';
  env.els.entryKeyRealm.value = 'global';
  env.els.entryKeyEnabled.checked = true;
  assert.strictEqual(await api.saveEntryKeyForm(), true);
  assert.ok(postBody && !('key' in postBody), '默认新建不应提交 key 字段：' + JSON.stringify(postBody));
  let html = env.els.entryKeysList.innerHTML;
  assert.ok(html.includes('entryKeyCreatedNotice') && html.includes(newSecret), '保存后应一次性展示后端明文：' + html);
  assert.ok(html.includes('data-created-copy="k-new"'), '一次性明文应提供复制按钮');
  assert.ok(!JSON.stringify(env.store).includes(newSecret), '一次性明文不得写入 localStorage');
  assert.strictEqual(await api.copyCreatedPlaintext('k-new'), true);
  assert.strictEqual(env.copied[env.copied.length - 1], newSecret, '复制一次性明文应写入剪贴板');
  api.dismissCreatedPlaintexts();
  html = env.els.entryKeysList.innerHTML;
  assert.ok(!html.includes(newSecret) && !html.includes('entryKeyCreatedNotice'), '关闭提示后明文应从页面移除：' + html);

  // 2) 高级手工指定仍可用。
  api.openEntryKeyForm(null);
  env.els.entryKeyName.value = '手工密钥';
  env.els.entryKeySecret.value = 'sk-manual-advanced-123456';
  env.els.entryKeyRealm.value = 'cn';
  assert.strictEqual(await api.saveEntryKeyForm(), true);
  assert.strictEqual(manualBody.key, 'sk-manual-advanced-123456', '手工指定应提交 key');
  assert.ok(env.els.entryKeysList.innerHTML.includes('sk-manual-advanced-123456'), '手工创建也应展示一次明文');
  api.dismissCreatedPlaintexts();

  // 3) 推荐生成：后端随机两把，不提交 key；一次性展示两把明文；之后各自可切域。
  const ids = await api.createRecommendedEntryKeys();
  assert.strictEqual(JSON.stringify(ids), JSON.stringify(['k-rec-cn', 'k-rec-gl']));
  assert.ok(bulkBody && bulkBody.keys.length === 2 && !('key' in bulkBody.keys[0]) && !('key' in bulkBody.keys[1]), '推荐生成不提交 key，由后端随机');
  html = env.els.entryKeysList.innerHTML;
  assert.ok(html.includes('sk-' + 'a'.repeat(48)) && html.includes('sk-' + 'b'.repeat(48)), '推荐生成应展示两把一次性明文：' + html);
  assert.ok(!JSON.stringify(env.store).includes('sk-' + 'a'.repeat(48)), '推荐明文不得进 localStorage');
  assert.strictEqual(await api.changeGatewayKeyRealm('k-rec-cn', 'global'), true);
  assert.deepStrictEqual(patched, { realm: 'global' }, '推荐生成的两把之后可各自切换绑定域');
  html = env.els.entryKeysList.innerHTML;
  assert.ok(html.includes('推荐·国内版 CN') && html.includes('推荐·国际版 Global'), '切域不应让密钥从统一列表消失');

  // 4) 手动刷新列表清除一次性明文提示，列表默认仍脱敏。
  await api.refreshGatewayKeys(true);
  html = env.els.entryKeysList.innerHTML;
  assert.ok(!html.includes('sk-' + 'a'.repeat(48)) && !html.includes('entryKeyCreatedNotice'), '刷新后不应再次展示一次性明文');
})().catch(e => { console.error(e); process.exit(1); });`
	f := filepath.Join(t.TempDir(), "key_creation.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, f, "entry.js")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("新建密钥一次性明文前端行为失败: %v\n%s", err, out)
	}
}
