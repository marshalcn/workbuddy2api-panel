package panel

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestAccountResponseFrontendStaticContract(t *testing.T) {
	htmlRaw, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(htmlRaw)
	for _, want := range []string{
		`id="accTestVeil"`, `id="accTestWho"`, `id="accTestModel"`, `id="accTestModelManual"`,
		`id="accTestMessage"`, `value="hi"`, `id="accTestResult"`,
		`id="btnAccTestClose"`, `id="btnAccTestRun"`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index.html 缺少账号响应测试契约 %q", want)
		}
	}
	jsRaw, err := os.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(jsRaw)
	for _, want := range []string{
		`data-a="test"`, "测试连接", "账号响应测试", "response_test",
		"openAccTest", "runAccTest", "last_model", "accTestMessage",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少账号响应测试契约 %q", want)
		}
	}
}

// TestAccountResponseTestFrontendBehavior 验证弹窗选模型默认值（优先 last_model、过滤出图模型）
// 与发送默认 hi、展示回复片段的行为。
func TestAccountResponseTestFrontendBehavior(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; account response frontend test skipped")
	}
	script := `const fs = require('fs'), vm = require('vm'), assert = require('assert');
const src = fs.readFileSync(process.argv[2], 'utf8');
const s = src.indexOf("let accTestUID = '';");
const e = src.indexOf("$('accBody').addEventListener", s);
assert.ok(s >= 0 && e > s, 'account response block not found');

const els = {};
const mkEl = id => ({ id, value: '', textContent: '', hidden: true, innerHTML: '', disabled: false,
  style: {}, className: '', classList: { on: false, add(c) { if (c === 'on') this.on = true; }, remove(c) { if (c === 'on') this.on = false; } },
  setAttribute() {}, removeAttribute() {}, querySelector: () => null,
  addEventListener(type, fn) { this._click = fn; } });
const ids = ['accTestVeil','accTestWho','accTestModel','accTestModelManual','accTestMessage','accTestModelHint','accTestResult','btnAccTestRun','btnAccTestClose'];
ids.forEach(id => els[id] = mkEl(id));
els['accTestMessage'].value = 'hi';

const calls = [];
let response = { ok: true, bare: 'glm-5.2', elapsed_ms: 120, reply: 'hello', detail: '' };
const ctx = {
  String, Array, Object, Number, Math, JSON, encodeURIComponent, console, Promise,
  lastAccountsList: [{ uid: 'u1', nickname: '甲', realm: 'global', token_usage: { last_model: 'glm-5.2' } }],
  accountOf: () => null,
  remarkText: (uid, name) => name,
  esc: x => String(x == null ? '' : x),
  mdNormalizeModel: m => Object.assign({}, m),
  fmtLocalDateTime: x => x,
  toast: (msg, sev) => { calls.push('toast:' + sev + ':' + msg); },
  openVeil: v => v && v.classList.add('on'), closeVeil: v => v && v.classList.remove('on'),
  $: id => els[id] || (els[id] = mkEl(id)),
  api: async (path, opts) => {
    calls.push(path);
    if (path.startsWith('models')) {
      return { models: [
        { id: 'old-model', name: 'Old' },
        { id: 'glm-5.2', name: 'GLM 5.2' },
        { id: 'img-x', name: 'Img', image_generation: true },
      ] };
    }
    if (path.includes('/response_test')) {
      calls.push('body:' + opts.body);
      return response;
    }
    throw new Error('unexpected api ' + path);
  },
};
vm.createContext(ctx);
vm.runInContext(src.slice(s, e) + '\nthis.openAccTest=openAccTest;this.runAccTest=runAccTest;this.closeAccTest=closeAccTest;', ctx);

(async () => {
  await ctx.openAccTest('u1');
  assert.equal(els.accTestVeil.classList.on, true, '应打开弹窗');
  assert.ok(calls.indexOf('models?realm=global') >= 0, '应按账号域拉模型目录');
  assert.ok(!els.accTestModel.innerHTML.includes('img-x'), '出图模型应被过滤');
  assert.equal(els.accTestModel.value, 'glm-5.2', '默认选中 last_model');
  assert.equal(els.accTestMessage.value, 'hi', '默认消息应为 hi');
  assert.equal(els.btnAccTestRun.disabled, false);

  await ctx.runAccTest();
  const bodyCall = calls.find(c => c.startsWith('body:'));
  assert.ok(bodyCall, '应发出响应测试请求');
  assert.deepStrictEqual(JSON.parse(bodyCall.slice(5)), { model: 'glm-5.2', message: 'hi' });
  assert.ok(els.accTestResult.innerHTML.includes('响应正常'), '应展示成功状态');
  assert.ok(els.accTestResult.innerHTML.includes('hello'), '应展示回复片段');
  assert.equal(els.accTestResult.hidden, false);

  // 手动输入模型优先于下拉
  els.accTestModelManual.value = 'manual-model';
  els.accTestMessage.value = '';
  calls.length = 0;
  await ctx.runAccTest();
  const manualBody = JSON.parse(calls.find(c => c.startsWith('body:')).slice(5));
  assert.equal(manualBody.model, 'manual-model');
  assert.equal(manualBody.message, 'hi', '消息留空仍默认 hi');
  ctx.closeAccTest();
  assert.equal(els.accTestVeil.classList.on, false, '关闭弹窗');
  console.log('ACCOUNT RESPONSE FRONTEND OK');
})().catch(e => { console.error(e && e.stack || e); process.exit(1); });
`
	f, err := os.CreateTemp(t.TempDir(), "acc-response-*.cjs")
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
		t.Fatalf("account response frontend test failed: %v\n%s", err, out)
	}
}
