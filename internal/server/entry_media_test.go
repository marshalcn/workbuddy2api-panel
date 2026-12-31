package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/entry"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
)

func mediaEntryLive(globalKey string) *livecfg.Holder {
	return livecfg.New(livecfg.Snapshot{
		APIKey: "sk-admin-123456",
		APIKeys: []entry.APIKey{
			{ID: "gl", Key: globalKey, Realm: entry.RealmGlobal, Enabled: true},
		},
	})
}

func postMediaEntry(t *testing.T, h *Handler, path, body, key, headerRealm string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if headerRealm != "" {
		req.Header.Set("X-Realm", headerRealm)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestEntryMediaImages 出图/编辑按入口域选号；默认模型跟随入口域；冲突/非法域/
// 跨域模型在触达上游前就 400。
func TestEntryMediaImages(t *testing.T) {
	f := &imageFake{status: 200, body: imageOK}
	h := NewHandler(Config{
		Pool: imagePool(), Upstream: f.client(), GlobalEnabled: true,
		Live: mediaEntryLive("sk-global-111111"),
	})

	// 绑定 global 的入口密钥 + 裸名 → 只走 global 账号池，上游收裸名。
	rec := postMediaEntry(t, h, "/v1/images/generations",
		`{"model":"hy-image-3.5","prompt":"a cat"}`, "sk-global-111111", "")
	if rec.Code != 200 {
		t.Fatalf("global key image status=%d body=%s", rec.Code, rec.Body)
	}
	if f.hosts[0] != "global.example" {
		t.Fatalf("global key 应打到 global 账号，host=%s", f.hosts[0])
	}
	var sent map[string]any
	_ = json.Unmarshal([]byte(f.bodies[0]), &sent)
	if sent["model"] != "hy-image-3.5" {
		t.Fatalf("上游 model 应为裸名 hy-image-3.5，got %v", sent["model"])
	}

	// 管理密钥 + X-Realm intl + 缺省模型 → 国际版缺省图像模型、global 账号。
	f.paths, f.hosts, f.bodies = nil, nil, nil
	rec = postMediaEntry(t, h, "/v1/images/generations", `{"prompt":"a cat"}`, "sk-admin-123456", "intl")
	if rec.Code != 200 {
		t.Fatalf("X-Realm intl default image status=%d body=%s", rec.Code, rec.Body)
	}
	if f.hosts[0] != "global.example" {
		t.Fatalf("X-Realm intl 应打到 global，host=%s", f.hosts[0])
	}
	_ = json.Unmarshal([]byte(f.bodies[0]), &sent)
	if sent["model"] != "hy-image-3.5" {
		t.Fatalf("intl 缺省图像模型应为 bare hy-image-3.5，got %v", sent["model"])
	}

	// X-Realm cn + 裸名 → cn 账号。
	f.paths, f.hosts, f.bodies = nil, nil, nil
	rec = postMediaEntry(t, h, "/v1/images/generations",
		`{"model":"hunyuan-image-alpha","prompt":"a cat"}`, "sk-admin-123456", "cn")
	if rec.Code != 200 || f.hosts[0] != "cn.example" {
		t.Fatalf("X-Realm cn 图像应走 cn 账号，status=%d host=%v body=%s", rec.Code, f.hosts, rec.Body)
	}

	// 图生图（edits）也遵守入口域。
	f.paths, f.hosts, f.bodies = nil, nil, nil
	rec = postMediaEntry(t, h, "/v1/images/edits",
		`{"model":"hy-image-3.5","prompt":"blue","image":"data:image/png;base64,AAAA"}`,
		"sk-admin-123456", "intl")
	if rec.Code != 200 || f.hosts[0] != "global.example" {
		t.Fatalf("X-Realm intl images/edits 应走 global：status=%d host=%v body=%s", rec.Code, f.hosts, rec.Body)
	}

	// 绑定 global 密钥忽略显式声明（含非法值）；未绑定密钥的显式冲突/非法域仍 400。
	f.paths, f.hosts, f.bodies = nil, nil, nil
	rec = postMediaEntry(t, h, "/v1/images/generations",
		`{"model":"hy-image-3.5","prompt":"a cat"}`, "sk-global-111111", "cn")
	if rec.Code != 200 || f.hosts[0] != "global.example" {
		t.Fatalf("绑定 global 密钥应忽略 X-Realm cn：status=%d host=%v body=%s", rec.Code, f.hosts, rec.Body)
	}
	f.paths, f.hosts, f.bodies = nil, nil, nil
	rec = postMediaEntry(t, h, "/v1/images/generations?realm=cn",
		`{"model":"hy-image-3.5","prompt":"a cat"}`, "sk-admin-123456", "intl")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_conflict" {
		t.Fatalf("未绑定密钥显式冲突应 400 entry_conflict：status=%d body=%s", rec.Code, rec.Body)
	}
	rec = postMediaEntry(t, h, "/v1/images/generations",
		`{"model":"hy-image-3.5","prompt":"a cat"}`, "sk-admin-123456", "moon")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "invalid_realm" {
		t.Fatalf("非法域应 400 invalid_realm：status=%d body=%s", rec.Code, rec.Body)
	}
	// 旧路径前缀移除：有效凭据 400 entry_path_removed。
	rec = postMediaEntry(t, h, "/intl/v1/images/generations",
		`{"model":"hy-image-3.5","prompt":"a cat"}`, "sk-admin-123456", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_path_removed" {
		t.Fatalf("旧路径应 400 entry_path_removed：status=%d body=%s", rec.Code, rec.Body)
	}
	// 旧模型名前缀彻底移除：任何 cn:/global: 前缀都 400 legacy_model_prefix_removed。
	rec = postMediaEntry(t, h, "/v1/images/generations",
		`{"model":"global:hy-image-3.5","prompt":"a cat"}`, "sk-admin-123456", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "legacy_model_prefix_removed" {
		t.Fatalf("旧模型前缀应 400 legacy_model_prefix_removed：status=%d body=%s", rec.Code, rec.Body)
	}
	rec = postMediaEntry(t, h, "/v1/images/generations",
		`{"model":"cn:hunyuan-image-alpha","prompt":"a cat"}`, "sk-global-111111", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "legacy_model_prefix_removed" {
		t.Fatalf("绑定密钥下旧模型前缀同样应拒：status=%d body=%s", rec.Code, rec.Body)
	}
	if len(f.paths) != 0 {
		t.Fatalf("被拒请求不得触达上游：%v", f.paths)
	}
}

// TestEntryMediaWatermarkEntryChecks 水印裁切挂同一入口包装器：冲突/非法域在本地拒绝。
func TestEntryMediaWatermarkEntryChecks(t *testing.T) {
	h := NewHandler(Config{
		Pool: imagePool(), Upstream: (&imageFake{status: 200, body: imageOK}).client(),
		Live: mediaEntryLive("sk-global-111111"),
	})
	rec := postMediaEntry(t, h, "/v1/images/strip-watermark?realm=cn", `{}`, "sk-admin-123456", "intl")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_conflict" {
		t.Fatalf("watermark 冲突应 400 entry_conflict：status=%d body=%s", rec.Code, rec.Body)
	}
	rec = postMediaEntry(t, h, "/v1/images/strip-watermark", `{}`, "sk-admin-123456", "moon")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "invalid_realm" {
		t.Fatalf("watermark 非法域应 400 invalid_realm：status=%d body=%s", rec.Code, rec.Body)
	}
	rec = postMediaEntry(t, h, "/intl/v1/images/strip-watermark", `{}`, "sk-admin-123456", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_path_removed" {
		t.Fatalf("watermark 旧路径应 400 entry_path_removed：status=%d body=%s", rec.Code, rec.Body)
	}
}

// TestEntryMediaVideos 视频提交按入口域选号，回执 model 为裸名；任务查询限同域。
func TestEntryMediaVideos(t *testing.T) {
	f := &videoFake{on: func(c videoCall) (int, string) {
		switch c.Path {
		case "/v2/videos/generations":
			return 200, `{"code":0,"data":{"id":"task-1","status":"queued"}}`
		case "/v2/videos/tasks":
			return 200, `{"code":0,"data":{"id":"task-1","status":"completed","video_url":"https://cos.example/v.mp4","usage":{"credit":57.14}}}`
		}
		return 404, `{"code":404,"msg":"not found"}`
	}}
	h := NewHandler(Config{
		Pool: imagePool(), Upstream: f.client(), GlobalEnabled: true,
		Live: mediaEntryLive("sk-global-111111"),
	})
	rec := postMediaEntry(t, h, "/v1/videos/generations",
		`{"model":"minimax-video-h3","prompt":"a cat","wait":false}`, "sk-global-111111", "")
	if rec.Code != 200 {
		t.Fatalf("global video submit status=%d body=%s", rec.Code, rec.Body)
	}
	calls := f.snapshot()
	if len(calls) == 0 || calls[0].Host != "global.example" {
		t.Fatalf("global 视频提交应走 global 账号，calls=%+v", calls)
	}
	var sent map[string]any
	_ = json.Unmarshal([]byte(calls[0].Body), &sent)
	if sent["model"] != "minimax-video-h3" {
		t.Fatalf("上游视频 model 应为裸名，got %v", sent["model"])
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["model"] != "minimax-video-h3" {
		t.Fatalf("视频回执 model 应为裸名，got %v", out["model"])
	}
	// global 密钥可查同域任务；默认 cn 管理密钥查同任务 404（不跨域泄露）。
	req := httptest.NewRequest(http.MethodGet, "/v1/videos/task-1", nil)
	req.Header.Set("Authorization", "Bearer sk-global-111111")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req)
	if rec2.Code != 200 {
		t.Fatalf("global 密钥查 global 任务应 200：%d %s", rec2.Code, rec2.Body)
	}
	_ = json.Unmarshal(rec2.Body.Bytes(), &out)
	if out["model"] != "minimax-video-h3" {
		t.Fatalf("视频查询回执 model 应为裸名，got %v", out["model"])
	}
	req = httptest.NewRequest(http.MethodGet, "/v1/videos/task-1", nil)
	req.Header.Set("Authorization", "Bearer sk-admin-123456")
	rec2 = httptest.NewRecorder()
	h.ServeHTTP(rec2, req)
	if rec2.Code != 404 {
		t.Fatalf("默认 cn 入口查 global 任务应 404：%d %s", rec2.Code, rec2.Body)
	}

	// X-Realm intl 等价；绑定密钥忽略显式声明；冲突在前置拒绝，零上游调用。
	f.calls = nil
	rec = postMediaEntry(t, h, "/v1/videos/generations",
		`{"model":"minimax-video-h3","prompt":"a cat","wait":false}`, "sk-admin-123456", "intl")
	if rec.Code != 200 {
		t.Fatalf("X-Realm intl video submit status=%d body=%s", rec.Code, rec.Body)
	}
	if got := f.snapshot(); len(got) == 0 || got[0].Host != "global.example" {
		t.Fatalf("X-Realm intl 视频应走 global：%+v", got)
	}
	f.calls = nil
	rec = postMediaEntry(t, h, "/v1/videos/generations",
		`{"model":"minimax-video-h3","prompt":"a cat","wait":false}`, "sk-global-111111", "cn")
	if rec.Code != 200 {
		t.Fatalf("绑定 global 密钥应忽略 X-Realm cn：%d %s", rec.Code, rec.Body)
	}
	if got := f.snapshot(); len(got) == 0 || got[0].Host != "global.example" {
		t.Fatalf("绑定 global 密钥应走 global：%+v", got)
	}
	f.calls = nil
	rec = postMediaEntry(t, h, "/v1/videos/generations?realm=cn",
		`{"model":"minimax-video-h3","prompt":"a cat","wait":false}`, "sk-admin-123456", "intl")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_conflict" {
		t.Fatalf("视频显式冲突应 400 entry_conflict：%d %s", rec.Code, rec.Body)
	}
	rec = postMediaEntry(t, h, "/intl/v1/videos/generations",
		`{"model":"minimax-video-h3","prompt":"a cat","wait":false}`, "sk-admin-123456", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_path_removed" {
		t.Fatalf("视频旧路径应 400 entry_path_removed：%d %s", rec.Code, rec.Body)
	}
	if len(f.snapshot()) != 0 {
		t.Fatalf("被拒请求不应打上游：%+v", f.snapshot())
	}

	// 旧模型前缀兼容已移除：任何前缀都 400 legacy_model_prefix_removed。
	rec = postMediaEntry(t, h, "/v1/videos/generations",
		`{"model":"global:minimax-video-h3","prompt":"a cat","wait":false}`, "sk-admin-123456", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "legacy_model_prefix_removed" {
		t.Fatalf("视频旧模型前缀应 400 legacy_model_prefix_removed：%d %s", rec.Code, rec.Body)
	}
}

// TestEntryMediaThreeD 3D 生成按入口域选号；任务查询只允许同域入口；旧前缀同规则。
func TestEntryMediaThreeD(t *testing.T) {
	f := &videoFake{on: func(c videoCall) (int, string) {
		if c.Path == threeDProxyPathForTest {
			return 200, threeDSubmitReply("job-entry-1")
		}
		return 404, `{"code":404,"msg":"not found"}`
	}}
	live := mediaEntryLive("sk-global-111111")
	snap := live.Load()
	snap.ThreeDEnabled = true
	live.Store(snap)
	h := NewHandler(Config{
		Pool:          imagePool(),
		Upstream:      threeDFakeClient(f, map[string]string{"*": "tok"}),
		GlobalEnabled: true,
		ThreeDEnabled: true,
		Live:          live,
	})
	rec := postMediaEntry(t, h, "/v1/3d/generations",
		`{"prompt":"a chair","wait":false}`, "sk-admin-123456", "intl")
	if rec.Code != 200 {
		t.Fatalf("X-Realm intl 3d submit status=%d body=%s", rec.Code, rec.Body)
	}
	calls := f.snapshot()
	if len(calls) == 0 || calls[0].Host != "global.example" {
		t.Fatalf("X-Realm intl 3d 应走 global 账号：%+v", calls)
	}
	if strings.Contains(calls[0].Body, "cn:") || strings.Contains(calls[0].Body, "global:") {
		t.Fatalf("3D 上游 body 不应带域前缀：%s", calls[0].Body)
	}
	// 同域（X-Realm global）查询任务成功；默认 cn 查询同任务 404。
	rec = postMediaEntry(t, h, "/v1/3d/tasks", `{"job_id":"job-entry-1"}`, "sk-admin-123456", "global")
	if rec.Code != 200 {
		t.Fatalf("X-Realm global 3d 查询应 200：%d %s", rec.Code, rec.Body)
	}
	rec = postMediaEntry(t, h, "/v1/3d/tasks", `{"job_id":"job-entry-1"}`, "sk-admin-123456", "")
	if rec.Code != 404 {
		t.Fatalf("默认 cn 入口查 global 3D 任务应 404：%d %s", rec.Code, rec.Body)
	}
	// 旧路径前缀移除 + 显式冲突零上游调用。
	f.calls = nil
	rec = postMediaEntry(t, h, "/intl/v1/3d/generations",
		`{"prompt":"a chair","wait":false}`, "sk-admin-123456", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_path_removed" {
		t.Fatalf("3D 旧路径应 400 entry_path_removed：%d %s", rec.Code, rec.Body)
	}
	rec = postMediaEntry(t, h, "/v1/3d/generations?realm=cn",
		`{"prompt":"a chair","wait":false}`, "sk-admin-123456", "intl")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "entry_conflict" {
		t.Fatalf("3D 显式冲突应 400 entry_conflict：%d %s", rec.Code, rec.Body)
	}
	// 旧模型前缀已移除：任何旧前缀都 400 legacy_model_prefix_removed。
	rec = postMediaEntry(t, h, "/v1/3d/generations",
		`{"model":"global:3.1","prompt":"a chair","wait":false}`, "sk-admin-123456", "")
	if rec.Code != 400 || openAIErrorCode(t, rec) != "legacy_model_prefix_removed" {
		t.Fatalf("3D 旧模型前缀应 400 legacy_model_prefix_removed：%d %s", rec.Code, rec.Body)
	}
	if len(f.snapshot()) != 0 {
		t.Fatalf("被拒请求不应打上游：%+v", f.snapshot())
	}
}
