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

// TestLiveFeedbackSkeletonAndFailure UI-19 余下两项：
// 冷加载 ≥300ms 才铺账号表骨架（快请求不闪）；轮询连续失败 3 次提示一次并标「连接中断」，
// 恢复时再报一次、计数清零。
func TestLiveFeedbackSkeletonAndFailure(t *testing.T) {
	_, js := readPanelHTMLAndJS(t)
	for _, want := range []string{
		"function initAccSkeleton() {",
		"<span class=\"sk sk-row\"></span>",
		"}, 300);",
		"if (overviewSig) return;",
		"let ovFailStreak = 0;",
		"if (ovFailStreak >= 3) toast('与面板的连接已恢复', 'ok');",
		"if (ovFailStreak === 3) {",
		"toast('与面板的连接中断，正在重试…', 'err');",
		"const ns = $('navState');",
		"const usPrevKpi = (typeof $('usStats').querySelectorAll === 'function')",
		"$('usStats').querySelectorAll('.kpi .v')",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
}
