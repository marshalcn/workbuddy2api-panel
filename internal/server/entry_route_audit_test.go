package server

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestEntryRouteCoverageAudit 审计 handler.go 里每一条网关路由都挂在入口认证包装器
// （withAuth / withAnthropicAuth / withDualAuth / withAdminAuth）上，避免主分支新增
// 端点时绕过入口域解析与多密钥鉴权；仅健康检查、面板与管理面按设计例外。
// 新增路由若裸挂在 h.mux.HandleFunc 上，本测试会直接失败。
func TestEntryRouteCoverageAudit(t *testing.T) {
	raw, err := os.ReadFile("handler.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	routeRe := regexp.MustCompile(`h\.mux\.HandleFunc\("([A-Z]+) ([^"]+)",\s*`)
	matches := routeRe.FindAllStringSubmatchIndex(src, -1)
	if len(matches) == 0 {
		t.Fatal("未解析到任何 h.mux.HandleFunc 路由")
	}
	allowedUnwrapped := []string{"GET /healthz", "GET /healthz/auth", "GET /healthz/proxy"}
	sawMediaTasks := false
	for _, m := range matches {
		method := src[m[2]:m[3]]
		path := src[m[4]:m[5]]
		route := method + " " + path
		if path == "/v1/media/tasks" {
			sawMediaTasks = true
		}
		tail := src[m[1]:]
		if len(tail) > 260 {
			tail = tail[:260]
		}
		ok := false
		for _, wrap := range []string{"h.withAuth(", "h.withAnthropicAuth(", "h.withDualAuth(", "h.withAdminAuth(", "panelAt("} {
			if strings.HasPrefix(strings.TrimSpace(tail), wrap) || strings.Contains(tail[:min(len(tail), 120)], wrap) {
				ok = true
				break
			}
		}
		if strings.HasPrefix(strings.TrimSpace(tail), "h.healthz") {
			ok = true
		}
		if !ok {
			for _, except := range allowedUnwrapped {
				if route == except {
					ok = true
					break
				}
			}
		}
		if !ok {
			t.Errorf("路由 %s 未挂入口认证包装器: %s", route, strings.SplitN(strings.TrimSpace(tail), "\n", 2)[0])
		}
	}
	if !sawMediaTasks {
		t.Fatal("路由审计未发现 GET /v1/media/tasks，解析可能失效")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
