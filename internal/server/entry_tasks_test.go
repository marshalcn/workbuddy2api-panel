package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

func taskEntryLive() *livecfg.Holder {
	return livecfg.New(livecfg.Snapshot{
		APIKey: "sk-admin-123456",
		APIKeys: []entry.APIKey{
			{ID: "gl-a", Name: "国际 A", Key: "sk-global-aaaa1111", Realm: entry.RealmGlobal, Enabled: true},
			{ID: "gl-b", Name: "国际 B", Key: "sk-global-bbbb2222", Realm: entry.RealmGlobal, Enabled: true},
			{ID: "cn-c", Name: "国内 C", Key: "sk-cn-cccc3333", Realm: entry.RealmCN, Enabled: true},
		},
	})
}

func taskGet(t *testing.T, h *Handler, path, key string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func taskGetHeader(t *testing.T, h *Handler, path, key, realm string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("X-Realm", realm)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestEntryVideoTaskKeyVisibility(t *testing.T) {
	f := &videoFake{on: func(c videoCall) (int, string) {
		switch c.Path {
		case "/v2/videos/generations":
			return 200, `{"code":0,"msg":"OK","data":{"id":"task-a","status":"queued"}}`
		case "/v2/videos/tasks":
			return 200, `{"code":0,"msg":"OK","data":{"id":"task-a","status":"completed",` +
				`"data":[{"url":"https://cos.example/v.mp4"}],"usage":{"credit":1.5}}}`
		}
		return 404, `{"code":404,"msg":"not found"}`
	}}
	h := NewHandler(Config{
		Pool: imagePool(), Upstream: f.client(), GlobalEnabled: true,
		Live: taskEntryLive(),
	})

	rec := postMediaEntry(t, h, "/v1/videos/generations",
		`{"model":"minimax-video-h3","prompt":"a cat","wait":false}`, "sk-global-aaaa1111", "")
	if rec.Code != 200 {
		t.Fatalf("global key submit status=%d body=%s", rec.Code, rec.Body)
	}
	owner, ok := h.videoLedger.get("task-a")
	if !ok {
		t.Fatal("视频任务未进入台账")
	}
	if owner.Realm != "global" || owner.KeyID != "gl-a" || owner.KeyName != "国际 A" {
		t.Fatalf("任务归属字段错误：realm=%q key_id=%q key_name=%q", owner.Realm, owner.KeyID, owner.KeyName)
	}
	if strings.Contains(owner.KeyID+owner.KeyName, "sk-global") {
		t.Fatalf("台账不得保存密钥原文：%+v", owner)
	}

	// 同域不同密钥：按不存在处理，且不能向上游发起轮询/探测。
	before := f.count("/v2/videos/tasks")
	rec = taskGet(t, h, "/v1/videos/task-a", "sk-global-bbbb2222")
	if rec.Code != 404 {
		t.Fatalf("跨密钥查询应 404：%d %s", rec.Code, rec.Body)
	}
	if got := f.count("/v2/videos/tasks"); got != before {
		t.Fatalf("跨密钥拒绝不得打上游：before=%d after=%d", before, got)
	}
	// 跨域（cn 密钥）：同样不可见，且不泄露存在性。
	rec = taskGet(t, h, "/v1/videos/task-a", "sk-cn-cccc3333")
	if rec.Code != 404 {
		t.Fatalf("跨域查询应 404：%d %s", rec.Code, rec.Body)
	}
	if got := f.count("/v2/videos/tasks"); got != before {
		t.Fatalf("跨域拒绝不得打上游：before=%d after=%d", before, got)
	}
	// 同密钥同域：可查，回执为裸名。
	rec = taskGet(t, h, "/v1/videos/task-a", "sk-global-aaaa1111")
	if rec.Code != 200 {
		t.Fatalf("同密钥查询应 200：%d %s", rec.Code, rec.Body)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["model"] != "minimax-video-h3" {
		t.Fatalf("查询回执 model 应为裸名：%v", out["model"])
	}
	// 管理密钥：显式 intl 域可见任意入口密钥任务；默认 cn 仍保持既有跨域隔离。
	rec = taskGetHeader(t, h, "/v1/videos/task-a", "sk-admin-123456", "intl")
	if rec.Code != 200 {
		t.Fatalf("管理密钥 X-Realm intl 应可见全部入口任务：%d %s", rec.Code, rec.Body)
	}
	rec = taskGet(t, h, "/v1/videos/task-a", "sk-admin-123456")
	if rec.Code != 404 {
		t.Fatalf("默认 cn 管理密钥查 global 任务应 404（既有域隔离）：%d %s", rec.Code, rec.Body)
	}

	// 内容路径同一校验：无权密钥 404 且零上游轮询；同密钥可经 /content 进入下载路径。
	before = f.count("/v2/videos/tasks")
	rec = taskGet(t, h, "/v1/videos/task-a/content", "sk-global-bbbb2222")
	if rec.Code != 404 {
		t.Fatalf("跨密钥取内容应 404：%d %s", rec.Code, rec.Body)
	}
	if got := f.count("/v2/videos/tasks"); got != before {
		t.Fatalf("跨密钥取内容不得轮询上游：before=%d after=%d", before, got)
	}
	// POST /v1/videos/tasks 形态同一校验。
	rec = postMediaEntry(t, h, "/v1/videos/tasks", `{"task_id":"task-a"}`, "sk-global-bbbb2222", "")
	if rec.Code != 404 {
		t.Fatalf("跨密钥 POST 查询应 404：%d %s", rec.Code, rec.Body)
	}
	rec = postMediaEntry(t, h, "/v1/videos/tasks", `{"task_id":"task-a"}`, "sk-global-aaaa1111", "")
	if rec.Code != 200 {
		t.Fatalf("同密钥 POST 查询应 200：%d %s", rec.Code, rec.Body)
	}

	// 未知/重启前任务：入口密钥不探测、不收养，直接 404（只管理面可自愈处理）。
	before = f.count("/v2/videos/tasks")
	rec = taskGet(t, h, "/v1/videos/unknown-task", "sk-global-aaaa1111")
	if rec.Code != 404 {
		t.Fatalf("入口密钥查未知任务应 404：%d %s", rec.Code, rec.Body)
	}
	if got := f.count("/v2/videos/tasks"); got != before {
		t.Fatalf("入口密钥未知任务不得触发探测：before=%d after=%d", before, got)
	}

	// 旧记录缺密钥身份：管理面仍可安全处理（同域），入口密钥不可见。
	h.videoLedger.put("legacy-video", "c1", "cn", "minimax-video-h3")
	before = f.count("/v2/videos/tasks")
	rec = taskGet(t, h, "/v1/videos/legacy-video", "sk-cn-cccc3333")
	if rec.Code != 404 {
		t.Fatalf("入口密钥查旧无归属任务应 404：%d %s", rec.Code, rec.Body)
	}
	if got := f.count("/v2/videos/tasks"); got != before {
		t.Fatalf("无归属任务拒绝不得打上游：before=%d after=%d", before, got)
	}
	rec = taskGet(t, h, "/v1/videos/legacy-video", "sk-admin-123456")
	if rec.Code != 200 {
		t.Fatalf("管理密钥应可处理旧无归属任务：%d %s", rec.Code, rec.Body)
	}
}

func TestEntryThreeDTaskKeyVisibility(t *testing.T) {
	f := &videoFake{on: func(c videoCall) (int, string) {
		if c.Path == threeDProxyPathForTest {
			return 200, threeDSubmitReply("job-a")
		}
		return 404, `{"code":404,"msg":"not found"}`
	}}
	live := taskEntryLive()
	snap := live.Load()
	snap.ThreeDEnabled = true
	live.Store(snap)
	h := NewHandler(Config{
		Pool: imagePool(), Upstream: threeDFakeClient(f, map[string]string{"*": "tok"}),
		ThreeDEnabled: true, GlobalEnabled: true, Live: live,
	})

	rec := postMediaEntry(t, h, "/v1/3d/generations", `{"prompt":"a chair","wait":false}`, "sk-global-aaaa1111", "")
	if rec.Code != 200 {
		t.Fatalf("3D submit status=%d body=%s", rec.Code, rec.Body)
	}
	owner, ok := h.threeDLedger.get("job-a")
	if !ok {
		t.Fatal("3D 任务未进入台账")
	}
	if owner.Realm != "global" || owner.KeyID != "gl-a" || owner.KeyName != "国际 A" {
		t.Fatalf("3D 任务归属字段错误：realm=%q key_id=%q key_name=%q", owner.Realm, owner.KeyID, owner.KeyName)
	}
	if strings.Contains(owner.KeyID+owner.KeyName, "sk-global") {
		t.Fatalf("3D 台账不得保存密钥原文：%+v", owner)
	}

	before := f.count(threeDProxyPathForTest)
	rec = postMediaEntry(t, h, "/v1/3d/tasks", `{"job_id":"job-a"}`, "sk-global-bbbb2222", "")
	if rec.Code != 404 {
		t.Fatalf("跨密钥 3D 查询应 404：%d %s", rec.Code, rec.Body)
	}
	if got := f.count(threeDProxyPathForTest); got != before {
		t.Fatalf("跨密钥 3D 拒绝不得打上游：before=%d after=%d", before, got)
	}
	rec = postMediaEntry(t, h, "/v1/3d/tasks", `{"job_id":"job-a"}`, "sk-cn-cccc3333", "")
	if rec.Code != 404 {
		t.Fatalf("跨域 3D 查询应 404：%d %s", rec.Code, rec.Body)
	}
	if got := f.count(threeDProxyPathForTest); got != before {
		t.Fatalf("跨域 3D 拒绝不得打上游：before=%d after=%d", before, got)
	}
	rec = postMediaEntry(t, h, "/v1/3d/tasks", `{"job_id":"job-a"}`, "sk-global-aaaa1111", "")
	if rec.Code != 200 {
		t.Fatalf("同密钥 3D 查询应 200：%d %s", rec.Code, rec.Body)
	}
	rec = taskGet(t, h, "/v1/3d/job-a", "sk-global-aaaa1111")
	if rec.Code != 200 {
		t.Fatalf("同密钥 GET 3D 查询应 200：%d %s", rec.Code, rec.Body)
	}
	rec = postMediaEntry(t, h, "/v1/3d/tasks", `{"job_id":"job-a"}`, "sk-admin-123456", "intl")
	if rec.Code != 200 {
		t.Fatalf("管理密钥 X-Realm intl 应可见 3D 任务：%d %s", rec.Code, rec.Body)
	}
	rec = postMediaEntry(t, h, "/v1/3d/tasks", `{"job_id":"job-a"}`, "sk-admin-123456", "")
	if rec.Code != 404 {
		t.Fatalf("默认 cn 管理密钥查 global 3D 任务应 404（既有域隔离）：%d %s", rec.Code, rec.Body)
	}

	// 未知 3D 任务：入口密钥直接 404，不触发探测。
	before = f.count(threeDProxyPathForTest)
	rec = postMediaEntry(t, h, "/v1/3d/tasks", `{"job_id":"unknown-job"}`, "sk-global-aaaa1111", "")
	if rec.Code != 404 {
		t.Fatalf("入口密钥查未知 3D 任务应 404：%d %s", rec.Code, rec.Body)
	}
	if got := f.count(threeDProxyPathForTest); got != before {
		t.Fatalf("入口密钥未知 3D 任务不得触发探测：before=%d after=%d", before, got)
	}

	// 旧记录缺密钥身份：管理面可处理，入口密钥不可见。
	h.threeDLedger.put("legacy-3d", "c1", "cn", "3.1", upstream.ThreeDState{})
	before = f.count(threeDProxyPathForTest)
	rec = postMediaEntry(t, h, "/v1/3d/tasks", `{"job_id":"legacy-3d"}`, "sk-cn-cccc3333", "")
	if rec.Code != 404 {
		t.Fatalf("入口密钥查旧 3D 任务应 404：%d %s", rec.Code, rec.Body)
	}
	if got := f.count(threeDProxyPathForTest); got != before {
		t.Fatalf("无归属 3D 任务拒绝不得打上游：before=%d after=%d", before, got)
	}
	rec = postMediaEntry(t, h, "/v1/3d/tasks", `{"job_id":"legacy-3d"}`, "sk-admin-123456", "")
	if rec.Code != 200 {
		t.Fatalf("管理密钥应可处理旧 3D 任务：%d %s", rec.Code, rec.Body)
	}
}
