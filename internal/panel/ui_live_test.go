package panel

import (
	"strings"
	"testing"
)

// TestLiveFeedbackContracts UI-19（数字跳变高亮部分）：
// 账号表行带 data-uid（比对锚点）、重画后只给数值真变了的单元格加 .flash-up/.flash-down、
// 减动效偏好下关掉动画；连接状态行沿用 aria-live 且只在文案变化时写（UI-08）。
func TestLiveFeedbackContracts(t *testing.T) {
	html, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		"@keyframes flash-up",
		"@keyframes flash-down",
		".flash-up { animation: flash-up 900ms ease-out; }",
		".flash-down { animation: flash-down 900ms ease-out; }",
		"@media (prefers-reduced-motion: reduce) { .flash-up, .flash-down { animation: none; } }",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	for _, want := range []string{
		`data-uid="' + esc(s.uid) + '" title="uid:`,
		"const accPrev = {};",
		"tr.querySelectorAll", // 不应出现：行遍历要走 tbody 的 querySelectorAll
	} {
		if want == "tr.querySelectorAll" {
			if strings.Contains(js, want) {
				t.Errorf("app.js 不应出现 %q", want)
			}
			continue
		}
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
	for _, want := range []string{
		"td.classList.add(b > a ? 'flash-up' : 'flash-down');",
		"tb.querySelectorAll('tr[data-uid]')",
		"if (accSel.size && lastAccountsList.length)",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
	if strings.Contains(js, "anyFrozen") {
		t.Error("UI-11 之后 anyFrozen（with-probe 遗留）应已删除")
	}
}
