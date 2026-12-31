package panel

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
	"github.com/misakano7545/workbuddy2api-panel/internal/scheduler"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

// TestAccountResponseTestEndpoint 账号响应测试：发最小对话（默认 hi）、返回响应片段，
// 且旁路诊断不改账号池状态。
func TestAccountResponseTestEndpoint(t *testing.T) {
	useRealmForTest(t)
	var gotBody atomic.Value
	limited := atomic.Bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody.Store(string(b))
		if limited.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"too many requests"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi there\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	up := &upstream.Client{HTTP: srv.Client(), ChatBaseCN: srv.URL, BillingBaseCN: srv.URL, WebBaseCN: srv.URL}
	p := pool.New("")
	p.Add(testRealmAuth(t, "cn-1", "cn"))
	sch := scheduler.New(scheduler.Config{Pool: p, Upstream: up})
	pn := New(Config{Pool: p, Upstream: up, Scheduler: sch})

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		pn.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/panel/api/accounts/cn-1/response_test", strings.NewReader(body)))
		return rec
	}

	if rec := post(`not-json`); rec.Code != http.StatusBadRequest {
		t.Fatalf("非法 JSON status=%d want 400", rec.Code)
	}
	if rec := post(`{"model":""}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("缺 model status=%d want 400", rec.Code)
	}
	if rec := post(`{"model":"m"}`); rec.Code != http.StatusOK {
		t.Fatalf("正常测试 status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK        bool   `json:"ok"`
		Limited   bool   `json:"limited"`
		Bare      string `json:"bare"`
		Message   string `json:"message"`
		Reply     string `json:"reply"`
		ElapsedMs int64  `json:"elapsed_ms"`
	}
	if err := json.Unmarshal(post(`{"model":"cn:deepseek-v4.1-flash","message":"hi"}`).Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Limited || resp.Bare != "deepseek-v4.1-flash" || resp.Message != "hi" || resp.Reply != "hi there" {
		t.Fatalf("resp=%+v", resp)
	}
	body, _ := gotBody.Load().(string)
	if !strings.Contains(body, `"model":"deepseek-v4.1-flash"`) || !strings.Contains(body, `"content":"hi"`) {
		t.Fatalf("上游请求体应发裸模型名与 hi，实际: %s", body)
	}

	// 不传 message → 默认 hi
	gotBody.Store("")
	rec := post(`{"model":"deepseek-v4.1-flash"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("默认消息 status=%d body=%s", rec.Code, rec.Body.String())
	}
	body, _ = gotBody.Load().(string)
	if !strings.Contains(body, `"content":"hi"`) {
		t.Fatalf("未传 message 应默认发 hi，实际: %s", body)
	}

	// 上游 429：返回 limited 且不改池状态
	limited.Store(true)
	resp = struct {
		OK        bool   `json:"ok"`
		Limited   bool   `json:"limited"`
		Bare      string `json:"bare"`
		Message   string `json:"message"`
		Reply     string `json:"reply"`
		ElapsedMs int64  `json:"elapsed_ms"`
	}{}
	rec = post(`{"model":"deepseek-v4.1-flash"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("429 测试 status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.OK || !resp.Limited {
		t.Fatalf("429 应返回 ok=false limited=true: %+v", resp)
	}
	if st, ok := p.Status("cn-1"); !ok || st.Cooling || st.CoolRemaining != 0 {
		t.Fatalf("响应测试不得改写账号池状态: %+v", st)
	}

	// 无调度器 / 未知账号
	noSched := New(Config{Pool: p, Upstream: up})
	rec = httptest.NewRecorder()
	noSched.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/panel/api/accounts/cn-1/response_test", strings.NewReader(`{"model":"m"}`)))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("无调度器 status=%d want 501", rec.Code)
	}
	rec = httptest.NewRecorder()
	pn.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/panel/api/accounts/nobody/response_test", strings.NewReader(`{"model":"m"}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("未知账号 status=%d want 404", rec.Code)
	}
}
