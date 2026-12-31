package scheduler

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

const responseProbeMaxTokens = 64

// ResponseProbeResult 面板「账号响应测试」的结果。
type ResponseProbeResult struct {
	OK      bool
	Limited bool
	ResetAt time.Time
	Detail  string
	Reply   string
	Elapsed time.Duration
}

func responseProbeBody(model, message string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "user", "content": message},
		},
		"stream":     true,
		"max_tokens": responseProbeMaxTokens,
	})
}

// ProbeResponse 指定 (账号, 模型) 发一条最小对话，返回是否拿到响应。
//
// 与 ProbeModel 能力探针分开：这里只发用户消息（默认 hi），不要求 tool_call，
// 也不改写账号池的冷却、熔断、权重、额度窗口与选号状态。仍然是一次真实计费请求。
func (s *Scheduler) ProbeResponse(ctx context.Context, uid, model, message string) (res ResponseProbeResult) {
	start := time.Now()
	defer func() { res.Elapsed = time.Since(start) }()
	if s.cfg.Pool == nil || s.cfg.Upstream == nil {
		res.Detail = "调度器未接入账号池或上游"
		return res
	}
	a := s.cfg.Pool.AuthFor(uid)
	if a == nil {
		res.Detail = "账号已不在池中"
		return res
	}
	message = strings.TrimSpace(message)
	if message == "" {
		message = "hi"
	}
	if r := []rune(message); len(r) > 500 {
		message = string(r[:500])
	}
	body, err := responseProbeBody(model, message)
	if err != nil {
		res.Detail = "构造请求失败: " + err.Error()
		return res
	}
	pctx, cancel := context.WithTimeout(ctx, windowProbeTimeout)
	defer cancel()
	rc, status, respBody, err := s.cfg.Upstream.ChatStreamContext(pctx, a, body, "",
		upstream.ChatMeta{AgentType: upstream.AgentTypeAuxiliary}, nil)
	var ue *upstream.Error
	if errors.As(err, &ue) && status == 0 {
		status = ue.Status
	}
	if err != nil && status < 400 {
		res.Detail = clip(err.Error())
		return res
	}
	if status >= 400 {
		if len(respBody) == 0 && ue != nil {
			respBody = []byte(ue.Msg)
		}
		reset, ok := upstream.ParseRateReset(string(respBody))
		res.Limited = status == 429 || ok
		res.ResetAt = reset
		res.Detail = "HTTP " + strconv.Itoa(status) + ": " + clip(string(respBody))
		return res
	}
	if rc == nil {
		res.OK = true
		return res
	}
	defer rc.Close()
	res.OK, res.Limited, res.ResetAt, res.Detail, res.Reply = scanResponseStream(rc)
	return res
}

// scanResponseStream 读响应流：遇到上游错误帧按限流/失败处理；遇到文本/思考/工具调用
// 或 finish_reason 即视为收到响应，返回首个片段。
func scanResponseStream(r io.Reader) (ok, limited bool, reset time.Time, detail, reply string) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 16<<10), 1<<20)
	for sc.Scan() {
		payload, isData := strings.CutPrefix(sc.Text(), "data:")
		if !isData {
			continue
		}
		payload = strings.TrimSpace(payload)
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(payload), &obj) != nil {
			continue
		}
		_, isErr := obj["error"]
		_, msg, embedded := upstream.StreamErrorFrame(obj)
		if isErr || embedded {
			if msg == "" {
				msg = payload
			}
			resetAt, isLimited := upstream.ParseRateReset(payload)
			return false, isLimited || upstream.IsModelRateLimit(payload), resetAt, clip(msg), ""
		}
		choices, _ := obj["choices"].([]any)
		for _, rawChoice := range choices {
			choice, _ := rawChoice.(map[string]any)
			delta, _ := choice["delta"].(map[string]any)
			if delta == nil {
				delta, _ = choice["message"].(map[string]any)
			}
			if delta != nil {
				text := ""
				if s, _ := delta["content"].(string); s != "" {
					text = s
				} else if s, _ := delta["reasoning_content"].(string); s != "" {
					text = s
				} else if s, _ := delta["reasoning"].(string); s != "" {
					text = s
				}
				if text != "" {
					return true, false, time.Time{}, "", clip(text)
				}
				if calls, _ := delta["tool_calls"].([]any); len(calls) > 0 {
					return true, false, time.Time{}, "", ""
				}
			}
			if fr, _ := choice["finish_reason"].(string); fr != "" {
				return true, false, time.Time{}, "", ""
			}
		}
	}
	if err := sc.Err(); err != nil {
		return false, false, time.Time{}, clip(err.Error()), ""
	}
	return false, false, time.Time{}, "流结束前没有有效响应", ""
}
