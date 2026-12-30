package panel

import (
	"encoding/json"
	"testing"
)

// TestPanelMediaTasksEndpoint /panel/api/media_tasks：注入回调时透传任务与统计；
// 未注入时返回空列表；limit 默认 50、上限 200；入口密钥被面板鉴权拒绝（401）。
func TestPanelMediaTasksEndpoint(t *testing.T) {
	const admin = "sk-admin-mediatasks-123"
	var gotLimit int
	p := New(Config{
		Version: "test", APIKey: admin,
		MediaTasks: func(limit int) map[string]any {
			gotLimit = limit
			return map[string]any{
				"tasks": []any{
					map[string]any{"id": "task-a", "kind": "video", "realm": "global", "key_id": "k1", "key_name": "Alice"},
				},
				"stats": map[string]any{"total": 1, "video": 1, "three_d": 0, "pending": 1},
			}
		},
	})
	code, out := panelJSONReq(t, p, admin, "GET", "/panel/api/media_tasks", "")
	if code != 200 {
		t.Fatalf("status=%d out=%+v", code, out)
	}
	if gotLimit != 50 {
		t.Fatalf("默认 limit=%d want 50", gotLimit)
	}
	tasks, _ := out["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("tasks=%+v", out["tasks"])
	}
	row := tasks[0].(map[string]any)
	if row["key_id"] != "k1" || row["key_name"] != "Alice" || row["realm"] != "global" {
		t.Fatalf("任务行归属字段不对: %+v", row)
	}

	if _, out := panelJSONReq(t, p, admin, "GET", "/panel/api/media_tasks?limit=999", ""); out == nil {
		t.Fatal("响应为空")
	}
	if gotLimit != 200 {
		t.Fatalf("limit 上限应 200，got %d", gotLimit)
	}
	code, out = panelJSONReq(t, p, admin, "GET", "/panel/api/media_tasks?limit=5", "")
	if code != 200 {
		t.Fatalf("limit=5 status=%d out=%+v", code, out)
	}
	if gotLimit != 5 {
		t.Fatalf("limit=5 应透传，got %d", gotLimit)
	}

	// 未注入回调 → 空列表（前端显示「还没有任务」而不是错误）。
	p2 := New(Config{Version: "test", APIKey: admin})
	code, out = panelJSONReq(t, p2, admin, "GET", "/panel/api/media_tasks", "")
	if code != 200 {
		t.Fatalf("未注入 status=%d", code)
	}
	var parsed struct {
		Tasks []any `json:"tasks"`
	}
	raw, _ := json.Marshal(out)
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("bad json: %v", err)
	}
	if len(parsed.Tasks) != 0 {
		t.Fatalf("未注入应返回空数组: %s", raw)
	}
	// 管理接口：入口密钥不可访问（面板鉴权）。
	p3 := newMediaTasksEntryKeyPanel(t, admin)
	if code, _ := panelJSONReq(t, p3, "sk-entry-visitor-999", "GET", "/panel/api/media_tasks", ""); code != 401 {
		t.Fatalf("入口密钥访问面板任务列表应 401，got %d", code)
	}
	if code, _ := panelJSONReq(t, p3, "", "GET", "/panel/api/media_tasks", ""); code != 401 {
		t.Fatalf("未鉴权访问面板任务列表应 401，got %d", code)
	}
}

func newMediaTasksEntryKeyPanel(t *testing.T, admin string) *Panel {
	t.Helper()
	return New(Config{Version: "test", APIKey: admin})
}
