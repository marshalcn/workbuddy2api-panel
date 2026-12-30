package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestMediaTasksKeyVisibility /v1/media/tasks 列表按调用者身份过滤：入口密钥只见
// 同密钥同域任务；管理密钥可见全部（含无归属旧任务）；响应不含密钥原文。
func TestMediaTasksKeyVisibility(t *testing.T) {
	f := &videoFake{on: func(c videoCall) (int, string) {
		switch c.Path {
		case "/v2/videos/generations":
			return 200, `{"code":0,"msg":"OK","data":{"id":"task-a","status":"queued"}}`
		case threeDProxyPathForTest:
			return 200, threeDSubmitReply("job-cn")
		}
		return 404, `{"code":404,"msg":"not found"}`
	}}
	live := taskEntryLive()
	snap := live.Load()
	snap.ThreeDEnabled = true
	live.Store(snap)
	h := NewHandler(Config{
		Pool: imagePool(), Upstream: threeDFakeClient(f, map[string]string{"*": "tok"}),
		GlobalEnabled: true, ThreeDEnabled: true, Live: live,
	})

	rec := postMediaEntry(t, h, "/v1/videos/generations",
		`{"model":"minimax-video-h3","prompt":"a cat","wait":false}`, "sk-global-aaaa1111", "")
	if rec.Code != 200 {
		t.Fatalf("global video submit status=%d body=%s", rec.Code, rec.Body)
	}
	rec = postMediaEntry(t, h, "/v1/3d/generations",
		`{"prompt":"a chair","wait":false}`, "sk-cn-cccc3333", "")
	if rec.Code != 200 {
		t.Fatalf("cn 3d submit status=%d body=%s", rec.Code, rec.Body)
	}

	type row struct {
		ID      string `json:"id"`
		Kind    string `json:"kind"`
		Realm   string `json:"realm"`
		KeyID   string `json:"key_id"`
		KeyName string `json:"key_name"`
		Status  string `json:"status"`
	}
	var out struct {
		Tasks []row `json:"tasks"`
		Stats struct {
			Total   int `json:"total"`
			Video   int `json:"video"`
			ThreeD  int `json:"three_d"`
			Pending int `json:"pending"`
		} `json:"stats"`
	}
	decode := func(raw []byte) {
		t.Helper()
		out.Tasks = nil
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("tasks 响应不是 JSON: %v (%s)", err, raw)
		}
	}

	// 管理密钥：可见两把密钥提交的全部任务，行含域与密钥身份（名称快照/live 当前名）。
	rec = taskGet(t, h, "/v1/media/tasks", "sk-admin-123456")
	if rec.Code != 200 {
		t.Fatalf("admin tasks status=%d body=%s", rec.Code, rec.Body)
	}
	decode(rec.Body.Bytes())
	if len(out.Tasks) != 2 || out.Stats.Total != 2 || out.Stats.Video != 1 || out.Stats.ThreeD != 1 {
		t.Fatalf("admin tasks = %+v stats=%+v", out.Tasks, out.Stats)
	}
	byID := map[string]row{}
	for _, r := range out.Tasks {
		byID[r.ID] = r
	}
	if r := byID["task-a"]; r.Kind != "video" || r.Realm != "global" || r.KeyID != "gl-a" || r.KeyName != "国际 A" {
		t.Fatalf("video 任务归属行不对: %+v", r)
	}
	if r := byID["job-cn"]; r.Kind != "3d" || r.Realm != "cn" || r.KeyID != "cn-c" || r.KeyName != "国内 C" {
		t.Fatalf("3d 任务归属行不对: %+v", r)
	}
	for _, secret := range []string{"sk-admin-123456", "sk-global-aaaa1111", "sk-global-bbbb2222", "sk-cn-cccc3333"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("任务列表不得包含密钥原文 %s: %s", secret, rec.Body)
		}
	}

	// 提交密钥本人：只看到自己的任务。
	rec = taskGet(t, h, "/v1/media/tasks", "sk-global-aaaa1111")
	decode(rec.Body.Bytes())
	if len(out.Tasks) != 1 || out.Tasks[0].ID != "task-a" || out.Tasks[0].KeyID != "gl-a" {
		t.Fatalf("同密钥 tasks = %+v，want 仅 task-a", out.Tasks)
	}
	// 同域不同密钥：不可见（不泄露存在性）。
	rec = taskGet(t, h, "/v1/media/tasks", "sk-global-bbbb2222")
	decode(rec.Body.Bytes())
	if len(out.Tasks) != 0 {
		t.Fatalf("跨密钥 tasks 应为空: %+v", out.Tasks)
	}
	// 跨域密钥同样不可见。
	rec = taskGet(t, h, "/v1/media/tasks", "sk-cn-cccc3333")
	decode(rec.Body.Bytes())
	if len(out.Tasks) != 1 || out.Tasks[0].ID != "job-cn" {
		t.Fatalf("cn 密钥只应看到自己提交的 job-cn: %+v", out.Tasks)
	}

	// 无归属旧任务：管理面可见（key_id 为空），入口密钥不可见。
	h.videoLedger.put("legacy-video", "c1", "cn", "minimax-video-h3")
	find := func(rows []mediaTaskRow, id string) *mediaTaskRow {
		for i := range rows {
			if rows[i].ID == id {
				return &rows[i]
			}
		}
		return nil
	}
	rec = taskGet(t, h, "/v1/media/tasks", "sk-admin-123456")
	decode2 := func(raw []byte) []mediaTaskRow {
		t.Helper()
		var full struct {
			Tasks []mediaTaskRow `json:"tasks"`
		}
		if err := json.Unmarshal(raw, &full); err != nil {
			t.Fatalf("tasks 响应不是 JSON: %v (%s)", err, raw)
		}
		return full.Tasks
	}
	tasks := decode2(rec.Body.Bytes())
	if len(tasks) != 3 || find(tasks, "legacy-video") == nil {
		t.Fatalf("admin 应看到无归属旧任务: %+v", tasks)
	}
	if r := find(tasks, "legacy-video"); r.KeyID != "" || r.KeyName != "" {
		t.Fatalf("旧任务不得伪造归属: %+v", r)
	}
	rec = taskGet(t, h, "/v1/media/tasks", "sk-cn-cccc3333")
	tasks = decode2(rec.Body.Bytes())
	for _, r := range tasks {
		if r.ID == "legacy-video" {
			t.Fatalf("入口密钥不应看到无归属旧任务: %+v", tasks)
		}
	}

	// limit 生效且倒序（最新在前）。
	rec = taskGet(t, h, "/v1/media/tasks?limit=1", "sk-admin-123456")
	decode(rec.Body.Bytes())
	if len(out.Tasks) != 1 {
		t.Fatalf("limit=1 应只返回 1 条: %+v", out.Tasks)
	}

	// 未鉴权拒绝。
	rec = taskGet(t, h, "/v1/media/tasks", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未鉴权 tasks 应 401：%d %s", rec.Code, rec.Body)
	}
}
