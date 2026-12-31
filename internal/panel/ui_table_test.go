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
