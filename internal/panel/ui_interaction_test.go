package panel

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestNoNativeConfirmOrAlert 钉住「不再使用浏览器原生 confirm/alert」。
//
// 原生弹窗不可样式化、移动端风格割裂、承载不了后果说明，也不能被样式/键盘统一
// 管理。所有确认走 confirmDlg/alertDlg（基座见 app.js 的 confirmDlg）。
func TestNoNativeConfirmOrAlert(t *testing.T) {
	raw, err := os.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`\bconfirm\s*\(`),
		regexp.MustCompile(`\balert\s*\(`),
	} {
		if m := re.FindStringIndex(js); m != nil {
			line := strings.Count(js[:m[0]], "\n") + 1
			t.Errorf("app.js 仍在使用原生 %s（第 %d 行）：改用 confirmDlg / alertDlg", re.String(), line)
		}
	}
	if !strings.Contains(js, "function confirmDlg(") || !strings.Contains(js, "function alertDlg(") {
		t.Error("app.js 缺少 confirmDlg / alertDlg 基座")
	}
}

// TestVeilDialogsHaveSemantics 钉住每个 .veil 弹窗的 dialog 语义。
//
// 读屏/键盘用户需要 role="dialog" + aria-modal + aria-labelledby（指向弹窗内可见
// 标题的 id，且该 id 必须真的存在——写错 id 等于没有名字）。
func TestVeilDialogsHaveSemantics(t *testing.T) {
	raw, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	veilRe := regexp.MustCompile(`<div class="veil" id="([a-zA-Z0-9]+)"`)
	dlgRe := regexp.MustCompile(`<div class="dlg[^"]*"([^>]*)>`)
	loc := veilRe.FindAllStringSubmatchIndex(html, -1)
	if len(loc) < 10 {
		t.Fatalf("找到的 .veil 弹窗只有 %d 个，异常", len(loc))
	}
	for i, m := range loc {
		id := html[m[2]:m[3]]
		start := m[1]
		end := len(html)
		if i+1 < len(loc) {
			end = loc[i+1][0]
		}
		block := html[start:end]
		dm := dlgRe.FindStringSubmatch(block)
		if dm == nil {
			t.Errorf("%s 弹窗里找不到 .dlg", id)
			continue
		}
		attrs := dm[1]
		if !strings.Contains(attrs, `role="dialog"`) {
			t.Errorf("%s 的 .dlg 缺少 role=\"dialog\"", id)
		}
		if !strings.Contains(attrs, `aria-modal="true"`) {
			t.Errorf("%s 的 .dlg 缺少 aria-modal=\"true\"", id)
		}
		lm := regexp.MustCompile(`aria-labelledby="([^"]+)"`).FindStringSubmatch(attrs)
		if lm == nil {
			t.Errorf("%s 的 .dlg 缺少 aria-labelledby", id)
			continue
		}
		if !strings.Contains(html, `id="`+lm[1]+`"`) {
			t.Errorf("%s 的 aria-labelledby=%q 指向不存在的 id", id, lm[1])
		}
	}
}

// TestVeilBaseIsSingleEntry 钉住弹窗开关只有 openVeil / closeVeil 这一处入口。
//
// 10 个弹窗此前各写各的 classList.add/remove('on')，导致行为不一致（只有 1 个
// 支持点遮罩关闭、都没 Esc/焦点陷阱）。这里要求 app.js 里只剩基座自己那两处。
func TestVeilBaseIsSingleEntry(t *testing.T) {
	raw, err := os.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	if n := strings.Count(js, ".classList.add('on')"); n != 1 {
		t.Errorf("app.js 里仍有 %d 处 .classList.add('on')，弹窗开关必须只走 openVeil", n)
	}
	if n := strings.Count(js, ".classList.remove('on')"); n != 1 {
		t.Errorf("app.js 里仍有 %d 处 .classList.remove('on')，弹窗开关必须只走 closeVeil", n)
	}
	for _, want := range []string{
		"function openVeil(",
		"function closeVeil(",
		"function topVeil(",
		"data-static",
		"data-lock",
		"aria-modal",
		"role', 'dialog'",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 弹窗基座缺少 %q", want)
		}
	}
}

// TestToastQueueContract 钉住 toast 队列的关键约定：上限、错误不自动消失、
// 可挂动作（撤销/重试）、无障碍角色。
func TestToastQueueContract(t *testing.T) {
	raw, err := os.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	for _, want := range []string{
		"const TOAST_MAX = 4;",
		"opts.sticky || kind === 'err'",
		"opts.action",
		"setAttribute('role', kind === 'err' ? 'alert' : 'status')",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("toast 队列缺少约定 %q", want)
		}
	}
}
