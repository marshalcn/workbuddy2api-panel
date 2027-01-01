package panel

import (
	"regexp"
	"strings"
	"testing"
)

// TestLogsToolbarNoImportant 钉住事件筛选栏不再用 !important 强改全局控件规则。
//
// 现场：.events-filter-bar / .events-filter-group 曾用 10 个 !important 盖全局
// input/select 规则。这些选择器的优先级本来就更高，!important 只是让后续改样式
// 必须跟着堆 !important（越改越难）。
func TestLogsToolbarNoImportant(t *testing.T) {
	html, _ := readPanelHTMLAndJS(t)
	for _, sel := range []string{
		".events-filter-bar",
		".ev-search",
		".events-filter-group",
		".events-filter-group select",
	} {
		body, ok := cssRuleBody(html, sel)
		if !ok {
			t.Errorf("找不到规则 %q", sel)
			continue
		}
		if strings.Contains(body, "!important") {
			t.Errorf("%s 规则里仍有 !important：%s", sel, body)
		}
	}
	// control_size_test 钉住的 28px / 6px 必须还在（去掉 !important 时别把声明也删了）。
	body, _ := cssRuleBody(html, ".events-filter-group select")
	if !strings.Contains(body, "height: 28px") || !strings.Contains(body, "border-radius: 6px") {
		t.Errorf(".events-filter-group select 丢了 28px/6px 统一尺子：%s", body)
	}
}

// TestEventTableColumnWidthsInCSS 钉住事件表的列宽已从 inline style 挪进 CSS，
// 且 15 列一列不缺（nth-child 与表头列序一一对应，漏一列就少一条 min-width）。
func TestEventTableColumnWidthsInCSS(t *testing.T) {
	html, _ := readPanelHTMLAndJS(t)
	i := strings.Index(html, `id="view-logs"`)
	if i < 0 {
		t.Fatal("找不到 #view-logs")
	}
	seg := html[i:]
	if j := strings.Index(seg, `<div class="veil" id="confirmVeil"`); j > 0 {
		seg = seg[:j]
	}
	if strings.Contains(seg, `<th style="`) {
		t.Error("#view-logs 的 <th> 仍带 inline style（应改由 CSS nth-child 控制列宽）")
	}
	for n := 1; n <= 15; n++ {
		needle := ".event-table thead th:nth-child(" + itoa(n) + ") { min-width:"
		if !strings.Contains(html, needle) {
			t.Errorf("CSS 缺少第 %d 列宽度：%s", n, needle)
		}
	}
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

// TestTableDensityAndWidthTiers 钉住 UI-16 的密度与宽度口径：
// 账号表行高 40px（td padding 8px）、横滚容器限制过度滚动、表最小宽度归四档。
func TestTableDensityAndWidthTiers(t *testing.T) {
	html, _ := readPanelHTMLAndJS(t)
	body, ok := cssRuleBody(html, ".acc td")
	if !ok || !strings.Contains(body, "padding: 8px 12px") {
		t.Errorf(".acc td 行密度应为 padding: 8px 12px（行高 40px），得到：%q", body)
	}
	wrap, ok := cssRuleBody(html, ".tbl-wrap")
	if !ok || !strings.Contains(wrap, "overscroll-behavior-x: contain") {
		t.Errorf(".tbl-wrap 缺少 overscroll-behavior-x: contain：%q", wrap)
	}
	// 表级 min-width 只允许四档（th:nth-child 的列宽与 .dt-* 档位类不算）。
	re := regexp.MustCompile(`(?m)^\s*(\.(?:acc(?:\.[a-z]+)?|errsum|event-table|proxy-table|entry-keys-table|entry-media-tasks-table|event-key-summary-table))\s*\{[^}]*min-width:\s*(\d+)px`)
	for _, m := range re.FindAllStringSubmatch(html, -1) {
		if m[2] != "640" && m[2] != "960" && m[2] != "1280" && m[2] != "1480" {
			t.Errorf("%s 的 min-width=%spx 不在四档（640/960/1280/1480）内", m[1], m[2])
		}
	}
}

// TestStyleDebtCleanup 钉住 UI-20 的三处样式债务已清：
// 1) .uschart 规则块只剩一份（曾整块重复 20+ 条，无法判断哪份生效）；
// 2) .pk-legend 不再同名冲突（卡片图例改名 .pk-card-legend，.pk-legend 留给按钮组容器）；
// 3) #8899aa 硬编码收进 --chart-hit 令牌（两套主题各一份）。
func TestStyleDebtCleanup(t *testing.T) {
	html, js := readPanelHTMLAndJS(t)
	if n := strings.Count(html, ".uschart {"); n != 1 {
		t.Errorf(".uschart 规则块出现 %d 次（应只剩 1 份）", n)
	}
	if strings.Contains(html, ".pk-legend span") || strings.Contains(html, ".pk-legend i {") {
		t.Error(".pk-legend 仍带着卡片图例的子规则（会误伤按钮组容器）：应已改名 .pk-card-legend")
	}
	if !strings.Contains(html, ".pk-card-legend {") {
		t.Error("缺少 .pk-card-legend 规则")
	}
	if !strings.Contains(js, `class="pk-card-legend"`) {
		t.Error("app.js 的卡片图例未改名为 pk-card-legend")
	}
	if !strings.Contains(js, `class="pk-legend"`) {
		t.Error("app.js 的按钮组容器 .pk-legend 被误改（它应保留原名）")
	}
	dark, _ := cssRule(html, ":root")
	light, _ := cssRule(html, `[data-theme="light"]`)
	for name, block := range map[string]string{"dark": dark, "light": light} {
		if !strings.Contains(block, "--chart-hit:") {
			t.Errorf("%s 主题缺少 --chart-hit", name)
		}
	}
	// 令牌定义之外不得再出现裸 #8899aa。
	defs := strings.Count(html, "--chart-hit: color-mix(in srgb, var(--accent) 45%, #8899aa);")
	total := strings.Count(html, "#8899aa")
	if total != defs {
		t.Errorf("#8899aa 出现 %d 次，但 --chart-hit 定义只有 %d 处：仍有硬编码未收进令牌", total, defs)
	}
}

// TestDrawerVariant 钉住 UI-17 的抽屉变体：请求上下文与账号响应测试改右侧抽屉，
// 但必须保留 .dlg 类（弹窗基座的 role/aria/焦点管理与既有契约都挂在 .dlg 上）。
func TestDrawerVariant(t *testing.T) {
	html, _ := readPanelHTMLAndJS(t)
	for _, id := range []string{"evCtxVeil", "accTestVeil", "taskVeil", "proxyEditorVeil"} {
		i := strings.Index(html, `id="`+id+`"`)
		if i < 0 {
			t.Fatalf("找不到 %s", id)
		}
		seg := html[i-60 : i+400]
		if !strings.Contains(seg, "veil-drawer") {
			t.Errorf("%s 未挂 veil-drawer 类（否则仍居中弹出）", id)
		}
		if !strings.Contains(seg, `class="dlg drawer"`) {
			t.Errorf("%s 的弹窗容器应为 class=\"dlg drawer\"（保留 .dlg 契约）", id)
		}
	}
	// 备注编辑器也走抽屉（UI-17）
	if !strings.Contains(html, `<div class="veil veil-drawer" id="remarkVeil">`) {
		t.Error("#remarkVeil 应改为右侧抽屉（veil-drawer）")
	}
	// 弹窗宽度不再写在内联 style 里（挪成 ID 规则并带 100vw 兜底）
	if regexp.MustCompile(`class="dlg[^"]*"[^>]*style="width`).MatchString(html) {
		t.Error("还有 .dlg 用内联 style 写宽度")
	}
	for _, want := range []string{
		"#taskVeil .dlg { width: min(940px, 100vw); }",
		"#keyVeil .dlg { width: min(420px, 100vw); }",
		"#remarkVeil .dlg { width: min(760px, 100vw); }",
		"#mrlVeil .dlg { width: min(720px, 100vw); }",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少弹窗宽度规则 %q", want)
		}
	}
	for _, want := range []string{
		".veil.veil-drawer.on {",
		".dlg.drawer {",
		"@keyframes drawer-in",
		"prefers-reduced-motion: reduce) { .dlg.drawer { animation: none; } }",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少抽屉样式 %q", want)
		}
	}
}

// TestStickyTableHeader UI-16 的 sticky 表头方案：
// .box 用 overflow:clip（不再是滚动容器）→ 表格放得下时 JS 给包裹层加 .fit 放开 overflow →
// thead 才能贴到视口顶（偏移 --topbar-h）；放不下时仍保留横滚。
func TestStickyTableHeader(t *testing.T) {
	html, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		"margin-bottom: 18px; overflow: hidden; overflow: clip; }",
		".tbl-wrap.fit, .dt-wrap.fit { overflow: visible; }",
		".tbl-wrap.fit > table > thead th, .dt-wrap.fit > table > thead th {",
		"position: sticky; top: var(--topbar-h, 54px); z-index: 2;",
		"--topbar-h: 54px;",
		".dt th { position: sticky; top: var(--topbar-h, 54px); z-index: 2;",
		":root { --topbar-h: 0px; }",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	if n := strings.Count(html, "--topbar-h: 54px;"); n < 2 {
		t.Errorf("--topbar-h 需在 :root 与浅色主题各定义一份，实际 %d 处", n)
	}
	// 旧的 top: 0 sticky 规则会贴到顶栏底下被挡住，必须全部跟随 --topbar-h
	if regexp.MustCompile(`thead th \{[^}]*position: sticky; top: 0;`).MatchString(html) {
		t.Error("还有 sticky 表头写死 top: 0（会被顶栏盖住）")
	}
	for _, want := range []string{
		"function syncTblWrapFit() {",
		"w.classList.toggle('fit', fit)",
		"document.querySelectorAll('.tbl-wrap, .dt-wrap')",
		"setInterval(syncTblWrapFit, 1500)",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
}

// TestEventFilterLayering UI-12 收尾：
// 事件筛选栏第一行只放主筛选项（搜索/密钥/模型/状态 + 刷新），低频项
// （来源/推理/时间范围/展示条数/清除）收进「更多筛选 ▾」；系统日志手滚暂停跟随。
func TestEventFilterLayering(t *testing.T) {
	html, js := readPanelHTMLAndJS(t)
	seg := html[strings.Index(html, `<div class="events-filter-bar toolbar">`):]
	seg = seg[:strings.Index(seg, `<div class="event-tbl-wrap">`)]
	for _, want := range []string{
		`id="reqQ"`, `id="eventFilterKey"`, `id="eventFilterModel"`, `id="eventFilterStatus"`,
		`<details class="more" id="eventMoreFilters">`, `<div class="more-menu ev-more">`,
		`id="btnEventRefresh"`, `.events-filter-bar .more-menu { min-width: 250px; }`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	// 「更多筛选」里的项必须在 details 内、且刷新按钮在 details 外（保持为唯一 primary）
	iMore := strings.Index(seg, `id="eventMoreFilters"`)
	for _, id := range []string{"eventFilterAccount", "eventFilterEffort", "reqRange", "eventFilterLimit", "btnEventClearFilters"} {
		k := strings.Index(seg, `id="`+id+`"`)
		if k < iMore {
			t.Errorf("%s 应放进「更多筛选」弹出层里", id)
		}
	}
	if strings.Count(seg, `class="xs primary"`) != 1 {
		t.Errorf("事件筛选栏应只有一个 primary 按钮（刷新），实际 %d 个", strings.Count(seg, `class="xs primary"`))
	}
	for _, want := range []string{
		"let logScrolledUp = false;",
		"function syncLogPinBtn() {",
		"'开（已暂停）'",
		"logBoxEl.addEventListener('scroll'",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
}

// TestNoInlineStylesInMarkup UI-14/UI-20 收尾：index.html 的元素上不再有内联 style=。
// 全部归到 CSS 类（工具类 w-340/mt-*/mb-*/minw-*/fs-12/c-contents 等或 ID 规则）。
func TestNoInlineStylesInMarkup(t *testing.T) {
	html, _ := readPanelHTMLAndJS(t)
	re := regexp.MustCompile(`<[a-zA-Z][^>]*\sstyle="[^"]*"`)
	if hits := re.FindAllString(html, -1); len(hits) > 0 {
		for _, h := range hits {
			if len(h) > 120 {
				h = h[:120] + "…"
			}
			t.Errorf("index.html 仍有内联 style：%s", h)
		}
	}
	// 工具类得在样式表里真定义过
	for _, want := range []string{
		".row-inline {", ".mb-12 {", ".mb-8 {", ".minw-210 {", ".minw-280 {",
		".minw-190 {", ".w-100 {", ".fs-12 {", ".c-contents {", ".pt-10 {",
		".cur-default {", ".pad-scroll {", ".ta-mono {", ".w-340 {",
		".add-proxy-select {", "#btnAdd svg {",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少工具类 %q", want)
		}
	}
}

// TestHorizontalScrollHintsAndLogExport UI-16 横滚边缘暗示 + UI-12 导出菜单：
// 横滚容器按 scrollLeft 挂 .can-l/.can-r（内阴影提示还能往哪滚），滚动时即时更新；
// 运行日志导出区间与按钮收进「导出 ▾」菜单（#logExportDays/#btnLogExport 保留 id）。
func TestHorizontalScrollHintsAndLogExport(t *testing.T) {
	html, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		".tbl-wrap.can-r, .dt-wrap.can-r { box-shadow: inset -18px 0 16px -16px rgba(0, 0, 0, .30); }",
		".tbl-wrap.can-l, .dt-wrap.can-l { box-shadow: inset 18px 0 16px -16px rgba(0, 0, 0, .30); }",
		".tbl-wrap.can-l.can-r, .dt-wrap.can-l.can-r {",
		`<details class="more" id="logExportMore">`,
		`<div class="more-menu log-export-menu">`,
		`id="logExportDays"`, `id="btnLogExport"`,
		".log-export-menu select, .log-export-menu button { width: 100%; }",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	// 导出区间/按钮要在菜单里（#logExportMore 之后出现）
	iMore := strings.Index(html, `id="logExportMore"`)
	for _, id := range []string{"logExportDays", "btnLogExport"} {
		if k := strings.Index(html, `id="`+id+`"`); k < iMore {
			t.Errorf("%s 应放进导出菜单里", id)
		}
	}
	for _, want := range []string{
		"const canL = !fit && w.scrollLeft > 1;",
		"const canR = !fit && w.scrollLeft + w.clientWidth < w.scrollWidth - 1;",
		"w.classList.toggle('can-l', canL);",
		"document.addEventListener('scroll', ev => {",
		"if (t.classList.contains('tbl-wrap') || t.classList.contains('dt-wrap')) syncTblWrapFit();",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
}

// TestProxyFoldMerge UI-14：代理池的折叠区收敛到 2 个（批量添加 + 健康与绑定设置），
// 域默认出口与自动测活合进后者的 sub-section；字段 id 全部保留。
func TestProxyFoldMerge(t *testing.T) {
	html, _ := readPanelHTMLAndJS(t)
	a := strings.Index(html, `<section class="view" id="view-proxies"`)
	b := strings.Index(html, `<section class="view" id="view-taskscenter"`)
	seg := html[a:b]
	if n := strings.Count(seg, "<details"); n != 2 {
		t.Errorf("代理页折叠区应为 2 个，实际 %d 个", n)
	}
	for _, want := range []string{
		`id="proxyImportPanel"`, `id="proxyHealthSettings"`,
		`<h4 class="proxy-sub-hd">分区默认出口</h4>`, `<h4 class="proxy-sub-hd">自动测活</h4>`,
		`id="proxyRealmCn"`, `id="proxyRealmGlobal"`, `id="proxyHealthURL"`,
		`id="proxyHealthSave"`, `id="proxyEditor"`, `id="proxyEditorVeil"`,
		".proxy-sub-hd { margin: 12px 0 8px;",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	if strings.Contains(seg, `id="proxyRealmPanel"`) || strings.Contains(seg, `id="proxyHealthPanel"`) {
		t.Error("旧的 proxyRealmPanel / proxyHealthPanel 折叠应已合并")
	}
}

// TestSecondaryPagePolish UI-14 收尾：模型页「最大输出」说明折叠成 details
// （页头只留一句短提示），接入页顶部加三步视觉引导。
func TestSecondaryPagePolish(t *testing.T) {
	html, _ := readPanelHTMLAndJS(t)
	for _, want := range []string{
		`<h3>模型能力 <span class="hint">上游返回的最大输出仅供参考</span></h3>`,
		`<details class="md-cap-adv" id="mdCapAdv">`,
		`<summary>关于「最大输出」列的准确性（点击展开）</summary>`,
		`.md-cap-adv { padding: 10px 18px;`,
		`<ol class="steps" aria-label="接入步骤">`,
		`<li class="on"><span class="n">1</span>选客户端与网关地址</li>`,
		`<li><span class="n">2</span>生成配置片段</li>`,
		`<li><span class="n">3</span>复制到本机配置</li>`,
		`.steps li.on .n { background: var(--accent);`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
}

// TestUsageTabsMerged UI-15 合并：用量 / 积分构成 / 余额趋势合成一个视图，
// 顶部一条页签条（data-us-tab）控制三个子面板；旧视图 section 与导航项已删，
// 旧深链 #packages / #balhist 由路由映射成 #usage?tab=...。
func TestUsageTabsMerged(t *testing.T) {
	html, js := readPanelHTMLAndJS(t)
	if strings.Contains(html, `id="view-packages"`) || strings.Contains(html, `id="view-balhist"`) {
		t.Error("独立的 #view-packages / #view-balhist 视图应已并入 #view-usage")
	}
	if strings.Contains(html, `data-view="packages"`) || strings.Contains(html, `data-view="balhist"`) {
		t.Error("导航里不应再有 packages / balhist 两项")
	}
	a := strings.Index(html, `<section class="view" id="view-usage"`)
	if a < 0 {
		t.Fatal("找不到 view-usage")
	}
	seg := html[a : a+1200]
	if !strings.Contains(seg, `id="usCrossTabs"`) {
		t.Error("view-usage 缺少子页签条 #usCrossTabs")
	}
	for _, v := range []string{"usage", "packages", "balhist"} {
		if !strings.Contains(seg, `data-us-tab="`+v+`"`) {
			t.Errorf("页签条缺少 data-us-tab=%s", v)
		}
		if !strings.Contains(html, `data-us-tab-panel="`+v+`"`) {
			t.Errorf("缺少子面板 data-us-tab-panel=%s", v)
		}
	}
	// 三个子面板都在 view-usage 里（用唯一的 id 锚点确认归属：pkExpiry 与 bhChart 在 usage 之后、modelrules 之前）
	iUsage := strings.Index(html, `<section class="view" id="view-usage"`)
	iEnd := strings.Index(html[iUsage:], `</section>`) + iUsage
	sec := html[iUsage:iEnd]
	for _, want := range []string{`id="pkExpiry"`, `id="bhChart"`, `id="usStats"`} {
		if !strings.Contains(sec, want) {
			t.Errorf("合并后的 #view-usage 里缺少 %q", want)
		}
	}
	for _, want := range []string{
		"function setUsageTab(tab, push) {",
		"document.querySelectorAll('#view-usage .us-tab-panel')",
		"if (v === 'packages' || v === 'balhist') { r.params.tab = v; v = 'usage'; }",
		"if (v === 'packages' || v === 'balhist') { opts.tab = v; v = 'usage'; }",
		"if (tab === 'packages') loadPackages();",
		".us-tab-panel[hidden] { display: none; }",
	} {
		where := js
		if strings.HasPrefix(want, ".us-tab-panel") {
			where = html
		}
		if !strings.Contains(where, want) {
			t.Errorf("缺少 %q", want)
		}
	}
	if strings.Contains(js, `data-view="packages"`) {
		t.Error("不该还有指向 packages 的导航接线")
	}
	// TITLES 不再登记 packages / balhist
	if strings.Contains(js, "packages: '积分构成'") || strings.Contains(js, "balhist: '余额趋势'") {
		t.Error("TITLES 里不该再有 packages / balhist")
	}
}
