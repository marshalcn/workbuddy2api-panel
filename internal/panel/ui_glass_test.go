package panel

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestGlassTokensBothThemes 钉住玻璃材质令牌的「两套主题各一份」约定。
//
// 为什么需要：var() 引用未定义变量浏览器静默回落（不报错），浅色主题如果漏了
// --glass-panel 就会继承深色的半透明黑底 —— 白底上直接糊成一块脏玻璃，Go 侧、
// CSS 语法检查都发现不了。css_vars_test 只查「全文件出现过一次」，这里查
// :root 与 [data-theme="light"] 各自完整。
func TestGlassTokensBothThemes(t *testing.T) {
	html := readPanelFile(t, "index.html")
	dark, ok := cssRule(html, ":root")
	if !ok {
		t.Fatal("index.html 里找不到 :root 规则块")
	}
	light, ok := cssRule(html, `[data-theme="light"]`)
	if !ok {
		t.Fatal(`index.html 里找不到 [data-theme="light"] 规则块`)
	}
	for _, name := range []string{
		"--glass-shell", "--glass-panel", "--glass-raise",
		"--glass-line", "--glass-hi",
		"--glass-blur", "--glass-blur-panel", "--glass-blur-float",
		"--mesh-1", "--mesh-2", "--grid-line",
		"--shadow-panel", "--shadow-float",
	} {
		if !strings.Contains(dark, name+":") {
			t.Errorf(":root 缺少 %s（深色主题下会静默回落）", name)
		}
		if !strings.Contains(light, name+":") {
			t.Errorf(`[data-theme="light"] 缺少 %s（浅色主题下会继承深色值）`, name)
		}
	}
}

// TestGlassBackdropFallback 钉住无 backdrop-filter 浏览器的回落实色块。
// 半透明底上直接压文字 = 不可读，必须退化回实色。
func TestGlassBackdropFallback(t *testing.T) {
	html := readPanelFile(t, "index.html")
	if !strings.Contains(html, "@supports not ((backdrop-filter: blur(1px))") {
		t.Error("index.html 缺少 @supports not (backdrop-filter) 回退块")
	}
	// 网格背景层必须存在且只有一层（body::before）。
	if !strings.Contains(html, "body::before {") {
		t.Error("index.html 缺少背景层 body::before（玻璃背后需要可透内容）")
	}
}

// TestZIndexScaleOrdered 钉住 z 轴刻度顺序，防回归到「.veil(60) 被移动端
// .nav(70) 盖住」那类真实遮挡（手机打开弹窗看不到弹窗）。
func TestZIndexScaleOrdered(t *testing.T) {
	html := readPanelFile(t, "index.html")
	dark, ok := cssRule(html, ":root")
	if !ok {
		t.Fatal("找不到 :root 块")
	}
	z := func(name string) int {
		m := regexp.MustCompile(regexp.QuoteMeta(name) + `:\s*(\d+)`).FindStringSubmatch(dark)
		if m == nil {
			t.Fatalf(":root 缺少 %s", name)
		}
		v, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("%s 值不是整数：%q", name, m[1])
		}
		return v
	}
	order := []string{"--z-savebar", "--z-topbar", "--z-scrim", "--z-drawer", "--z-overlay", "--z-tip", "--z-toast"}
	prev := -1
	prevName := ""
	for _, n := range order {
		v := z(n)
		if v <= prev {
			t.Errorf("%s(%d) 必须高于 %s(%d)：z 轴无序会让浮层被侧栏/遮罩盖住", n, v, prevName, prev)
		}
		prev, prevName = v, n
	}
	// 关键使用点：弹窗用 --z-overlay，移动端抽屉用 --z-drawer（两者不可同层）。
	for _, want := range []string{
		"z-index: var(--z-overlay)",
		"z-index: var(--z-drawer)",
		"z-index: var(--z-toast)",
		"z-index: var(--z-tip)",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 缺少 %q（z-index 未接到刻度令牌上）", want)
		}
	}
}

// TestInk3ContrastAA 钉住 --ink-3 在两套主题下对各自 --surface 的对比度 ≥ 4.5:1。
//
// 现场：--ink-3 原本 #64748b on #111827 只有 3.7:1，而所有 .note/.hint/表头/
// 时间戳都用它 —— 玻璃化后合成底色更亮，只会更糟。这个用例把「提亮」钉死，
// 防止下次改色板时又压回去。
func TestInk3ContrastAA(t *testing.T) {
	html := readPanelFile(t, "index.html")
	blocks := map[string]string{}
	for name, sel := range map[string]string{"dark": ":root", "light": `[data-theme="light"]`} {
		rule, ok := cssRule(html, sel)
		if !ok {
			t.Fatalf("找不到 %s 规则块", sel)
		}
		blocks[name] = rule
	}
	for name, rule := range blocks {
		ink := cssHexVar(t, rule, "--ink-3")
		surf := cssHexVar(t, rule, "--surface")
		ratio := contrastRatio(ink, surf)
		if ratio < 4.5 {
			t.Errorf("%s 主题 --ink-3 %s 对 --surface %s 对比度 %.2f:1，低于 WCAG AA 4.5:1", name, ink, surf, ratio)
		}
	}
}

func cssHexVar(t *testing.T, block, name string) string {
	t.Helper()
	m := regexp.MustCompile(regexp.QuoteMeta(name) + `:\s*(#[0-9a-fA-F]{6})`).FindStringSubmatch(block)
	if m == nil {
		t.Fatalf("%s 没有 hex 值（期望 #rrggbb）", name)
	}
	return m[1]
}

func contrastRatio(a, b string) float64 {
	la, lb := relLum(a), relLum(b)
	hi, lo := math.Max(la, lb), math.Min(la, lb)
	return (hi + 0.05) / (lo + 0.05)
}

func relLum(hex string) float64 {
	hex = strings.TrimPrefix(hex, "#")
	ch := make([]float64, 3)
	for i := 0; i < 3; i++ {
		v, err := strconv.ParseInt(hex[i*2:i*2+2], 16, 64)
		if err != nil {
			return 0
		}
		c := float64(v) / 255
		if c <= 0.03928 {
			c = c / 12.92
		} else {
			c = math.Pow((c+0.055)/1.055, 2.4)
		}
		ch[i] = c
	}
	return 0.2126*ch[0] + 0.7152*ch[1] + 0.0722*ch[2]
}
