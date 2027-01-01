package panel

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// TestAccountsActsSlots 账号池操作列（UI-11 重构后）：每行只留 1 个主操作 + 「⋯」更多，
// 其余动作（签到/余额/任务/测试连接/探活/禁用/备注/移除）收在行内 .acts-menu 模板里。
// 为什么还要数：菜单是克隆弹出的，模板缺项就再也点不到；「探活」仍必须是冻结态专属，
// 健康行里不该出现（否则用户会去点一个只会报错的按钮）。
func TestAccountsActsSlots(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; accounts slots test skipped")
	}
	script := `const fs = require('fs'), vm = require('vm');
const src = fs.readFileSync(process.argv[2], 'utf8');
const s = src.indexOf('function renderAccounts(list) {');
const e = src.indexOf('// renderModelLocks');
if (s < 0 || e < 0) throw new Error('renderAccounts block not found');

// 只测操作列槽位，其余渲染依赖全部打桩。
const stubs = {
  document: { activeElement: null },
  lastAccountsList: [], accRealmFilter: 'all',
  accGroupFilter: '', lastVisibleAccounts: [], syncGroupFilter: () => {}, syncStateFilter: () => {}, ACC_STATES: [], accStateFilter: '',
  accSel: new Set(), syncAccSelBar: () => {},
  esc: x => String(x == null ? '' : x),
  remarkName: (uid, name) => name,
  rateLimitRowsHtml: () => '',
  disabledKind: () => null, disabledAge: () => '',
  wCell: () => '<td></td>',
  inFlightCell: s => '<td>' + (s.in_flight || 0) + '</td>',
  ago: () => '刚刚', dur: () => '1m',
  formatTokenCount: () => '0', formatLatency: () => '-', formatRate: () => '-',
  accountProxyHTML: () => '',
  els: {},
};
const el = k => (stubs.els[k] = stubs.els[k] || { textContent: '', value: '', innerHTML: '', querySelectorAll: () => [] });
Object.assign(stubs, { $: el, setHTML: (node, html) => { node.innerHTML = html; } });
vm.createContext(stubs);
vm.runInContext('let lastAccountsList = []; let accRealmFilter = "all";\n' + src.slice(s, e) +
  '\nthis.render = renderAccounts;', stubs);

const acct = (uid, extra) => Object.assign({
  uid, nickname: uid, realm: 'cn', credits: 100, credits_total: 200,
  success_count: 1, err_total: 0, in_flight: 0,
}, extra || {});

// 每行的操作列：.acts-main 里的主操作 + ⋯，.acts-menu 模板里的其余动作
function cells(html) {
  const out = [];
  const re = /<td class="acts">([\s\S]*?)<\/td><\/tr>/g;
  let m;
  while ((m = re.exec(html))) {
    const seg = m[1];
    const mainM = /<div class="acts-main">([\s\S]*?)<\/div>/.exec(seg);
    const menuM = /<div class="acts-menu"([^>]*)>([\s\S]*?)<\/div>/.exec(seg);
    const main = mainM ? mainM[1] : '';
    const menu = menuM ? menuM[2] : '';
    out.push({
      mainBtns: (main.match(/<button/g) || []).length,
      mainActions: (main.match(/data-a="[a-z_]+"/g) || []).map(x => x.slice(8, -1)),
      more: main.indexOf('data-more=') >= 0,
      menuN: (menu.match(/<button/g) || []).length,
      menuActions: (menu.match(/data-a="[a-z_]+"/g) || []).map(x => x.slice(8, -1)),
      probe: seg.indexOf('data-a="probe_ban"') >= 0,
      hidden: !!(menuM && menuM[1].indexOf(' hidden') >= 0),
    });
  }
  return out;
}

const out = {};
// 三个健康账号：不该有探活
stubs.render([acct('u1'), acct('u2'), acct('u3')]);
out.healthy = cells(el('accBody').innerHTML);
// 一个健康 + 一个禁用 + 一个冷却中的普通账号
stubs.render([acct('u1'), acct('u2', { disabled: true }), acct('u3', { cool_remaining_sec: 60 })]);
out.frozen = cells(el('accBody').innerHTML);
process.stdout.write(JSON.stringify(out));`

	f, err := os.CreateTemp(t.TempDir(), "accslots-*.cjs")
	if err != nil {
		t.Fatalf("temp file: %v", err)
	}
	if _, err := f.WriteString(script); err != nil {
		t.Fatalf("write script: %v", err)
	}
	f.Close()

	out, err := exec.Command(node, f.Name(), "app.js").CombinedOutput()
	if err != nil {
		t.Fatalf("node failed: %v\n%s", err, out)
	}
	type row struct {
		MainBtns    int      `json:"mainBtns"`
		MainActions []string `json:"mainActions"`
		More        bool     `json:"more"`
		MenuN       int      `json:"menuN"`
		MenuActions []string `json:"menuActions"`
		Probe       bool     `json:"probe"`
		Hidden      bool     `json:"hidden"`
	}
	var got struct {
		Healthy []row `json:"healthy"`
		Frozen  []row `json:"frozen"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("bad json: %v\n%s", err, out)
	}

	has := func(xs []string, want string) bool {
		for _, x := range xs {
			if x == want {
				return true
			}
		}
		return false
	}
	// 健康行：主操作是「暂停选号」+ ⋯，菜单里是其余 7 个动作，模板 hidden
	healthyMenu := []string{"checkin", "balance", "tasks", "test", "disable", "remark", "remove"}
	if len(got.Healthy) != 3 {
		t.Fatalf("健康池应渲染 3 行，实际 %d", len(got.Healthy))
	}
	for i, r := range got.Healthy {
		if r.MainBtns != 2 || !r.More {
			t.Errorf("健康行操作列应为「主操作 + ⋯」两个按钮（第 %d 行：%d 个，more=%v）", i+1, r.MainBtns, r.More)
		}
		if len(r.MainActions) != 1 || r.MainActions[0] != "pause" {
			t.Errorf("健康行主操作应为 pause（第 %d 行：%v）", i+1, r.MainActions)
		}
		if !r.Hidden {
			t.Errorf("菜单模板必须默认 hidden（第 %d 行），否则每行都摊着 7 个按钮", i+1)
		}
		if r.Probe {
			t.Errorf("健康账号不该出现探活按钮（第 %d 行）", i+1)
		}
		if r.MenuN != len(healthyMenu) {
			t.Errorf("健康行菜单应有 %d 项，第 %d 行实际 %d（%v）", len(healthyMenu), i+1, r.MenuN, r.MenuActions)
		}
		for _, a := range healthyMenu {
			if !has(r.MenuActions, a) {
				t.Errorf("健康行菜单缺少 %q（第 %d 行）", a, i+1)
			}
		}
	}

	// 冻结行：主操作是「解冻」，菜单里带「探活」；禁用的号不再给「禁用」
	if len(got.Frozen) != 3 {
		t.Fatalf("含冻结账号的池应渲染 3 行，实际 %d", len(got.Frozen))
	}
	for i, r := range got.Frozen {
		if r.Probe != (i > 0) {
			t.Errorf("探活只能是冻结态专属（第 %d 行 probe=%v）", i+1, r.Probe)
		}
		if i == 0 {
			if len(r.MainActions) != 1 || r.MainActions[0] != "pause" {
				t.Errorf("健康行主操作应为 pause，实际 %v", r.MainActions)
			}
			continue
		}
		if len(r.MainActions) != 1 || r.MainActions[0] != "revive" {
			t.Errorf("冻结行主操作应为 revive（第 %d 行：%v）", i+1, r.MainActions)
		}
	}
	if has(got.Frozen[1].MenuActions, "disable") {
		t.Error("已禁用账号的菜单里不该再出现「禁用」")
	}
	if !has(got.Frozen[2].MenuActions, "disable") {
		t.Error("冷却中的账号仍应能在菜单里「禁用」")
	}
}

// TestActsMainLayoutCSS 操作列的新布局契约（取代旧的 .acts-inner 固定 8/9 槽 grid）：
// 主操作 + ⋯ 并排，菜单模板隐藏、弹出层（克隆到 body 的 .acts-menu）fixed 定位。
func TestActsMainLayoutCSS(t *testing.T) {
	raw, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	html := string(raw)
	for _, want := range []string{
		".acts-main { display: flex;",
		".acts-more { width: 26px;",
		".acts-menu { position: fixed; z-index: var(--z-overlay);",
		".acts-menu[hidden] { display: none; }",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少操作列样式 %q", want)
		}
	}
	if regexp.MustCompile(`\.acts-inner`).MatchString(html) {
		t.Error("旧的 .acts-inner 固定槽位规则应已移除")
	}
	// 「更多 ▾」通用菜单 + 账号池卡片头里的两个主操作
	for _, want := range []string{
		".more { position: relative;",
		".more[open] > .more-menu { display: flex; }",
		`id="accMore"`,
		`id="btnAdd"`,
		`id="btnCheckinAll"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	// 账号池卡片排到首屏：网关入口卡与到期提醒挪到账号池之后
	iAcc := strings.Index(html, "<h3>账号池</h3>")
	iEntry := strings.Index(html, `id="entryGatewayBox"`)
	iExp := strings.Index(html, `<details class="box exp-box">`)
	if iAcc < 0 || iEntry < 0 || iExp < 0 {
		t.Fatal("账号池/网关入口/到期提醒 三块之一不见了")
	}
	if !(iAcc < iEntry && iAcc < iExp) {
		t.Errorf("账号池应排在网关入口与到期提醒之前（acc=%d entry=%d exp=%d）", iAcc, iEntry, iExp)
	}
}

// TestAccountsLayoutPolish UI-11 收尾项：
// 批量条改底部悬浮玻璃胶囊（不遮挡最后一行）、网关入口与模型锁池默认折叠、
// 分组筛选持久化、危险批量动作带 danger 强确认、弹出菜单支持键盘 ↑↓。
func TestAccountsLayoutPolish(t *testing.T) {
	html, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		"position: fixed; left: 50%; bottom: 18px; transform: translateX(-50%)",
		"border-radius: var(--r-pill)",
		"var(--glow-accent)",
		"#view-accounts:has(.sel-bar:not([hidden])) .sel-bar + .tbl-wrap { padding-bottom: 64px; }",
		`<details class="box entry-gateway-box" id="entryGatewayBox">`,
		`<details class="box">`,
		`<h3>模型锁池`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	// 网关入口卡必须默认折叠（不带 open 属性）
	for _, bad := range []string{
		`<details class="box entry-gateway-box" id="entryGatewayBox" open`,
	} {
		if strings.Contains(html, bad) {
			t.Errorf("网关入口卡不应默认展开：%s", bad)
		}
	}
	for _, want := range []string{
		"let accGroupFilter = prefGet('accGroup');",
		"prefSet('accGroup', accGroupFilter);",
		"async function runSelBatch(actKey, targets, question, danger) {",
		"danger: !!danger,",
		"确认？', true);",
		"ev.key !== 'ArrowDown' && ev.key !== 'ArrowUp'",
		"t.closest('summary button, summary a')",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
}

// TestAccountsRowLevelDiff UI-11 第 6 条：账号表行数不变时只替换内容真变了的行
// （oldRows/newRows 等长且都带 data-uid → 逐行 outerHTML 对比 + replaceWith），
// 不再每 5s 整表重建；行数变了（筛选/增减账号）才回退整表替换。
func TestAccountsRowLevelDiff(t *testing.T) {
	_, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		"const accRowsHtml = filtered.map(s => {",
		"const tmp = document.createElement('tbody');",
		"or.replaceWith(nr);",
		"oldRows.every(r => r.hasAttribute && r.hasAttribute('data-uid'))",
		"lastHTML.set(tb, accJoined);",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
}
