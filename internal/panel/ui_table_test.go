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
	for _, id := range []string{"evCtxVeil", "accTestVeil"} {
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
