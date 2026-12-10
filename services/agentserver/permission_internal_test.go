// fillDecision 决策映射与超时回执构造的纯函数表驱动用例（票 03）：包内
// 白盒——映射是 allow/deny、updatedInput 原样回填与超时附言兜底的唯一
// 出处。表覆盖封闭终态 × 边界：原样回填（正文回退）、answered 的 merged
// 回填、空附言兜底“审批超时”、deny_interrupt 带打断、空回应形态与零值
// 输入恒拒（协议必须回执）。
package agentserver

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"git.podcode.net/podcode/hermes/model"
	servicesrequests "git.podcode.net/podcode/hermes/services/requests"
)

// 决策映射与超时回执构造的纯函数表驱动用例（票 03）：fillDecision 是
// allow/deny 映射、updatedInput 原样回填与超时附言兜底的唯一出处。
// 表覆盖封闭终态 × 边界：原样回填（正文回退）、answered 的 merged 回填、
// 空附言兜底“审批超时”、deny_interrupt 带打断、空回应形态与零值输入
// 恒拒（协议必须回执）。
func TestFillDecision_MappingTable(t *testing.T) {
	original := json.RawMessage(`{"command":"npm test"}`)
	cases := []struct {
		name             string
		result           func() servicesrequests.AwaitResult
		wantDecision     string
		wantMessage      string
		wantUpdatedInput string // "" 表示应为空
		wantInterrupt    bool
	}{
		{
			name: "approved：updatedInput 原样回填请求正文",
			result: func() servicesrequests.AwaitResult {
				return servicesrequests.AwaitResult{
					Response: model.AllowHookResponse(),
					Request:  &model.Request{Status: model.RequestStatusApproved, Content: append([]byte(nil), original...)},
				}
			},
			wantDecision:     "allow",
			wantUpdatedInput: `{"command":"npm test"}`,
		},
		{
			name: "answered：回填带 answers 的 merged 正文",
			result: func() servicesrequests.AwaitResult {
				return servicesrequests.AwaitResult{
					Response: model.AnsweredHookResponse([]byte(`{"questions":[],"answers":{"q":"a"}}`)),
					Request:  &model.Request{Status: model.RequestStatusAnswered, Content: original},
				}
			},
			wantDecision:     "allow",
			wantUpdatedInput: `{"questions":[],"answers":{"q":"a"}}`,
		},
		{
			name: "answered 无回填正文：回退请求正文（边界）",
			result: func() servicesrequests.AwaitResult {
				return servicesrequests.AwaitResult{
					Response: model.AnsweredHookResponse(nil),
					Request:  &model.Request{Status: model.RequestStatusAnswered, Content: original},
				}
			},
			wantDecision:     "allow",
			wantUpdatedInput: `{"command":"npm test"}`,
		},
		{
			name: "denied：附言照传",
			result: func() servicesrequests.AwaitResult {
				return servicesrequests.AwaitResult{
					Response: model.DenyHookResponse("先不要动"),
					Request:  &model.Request{Status: model.RequestStatusDenied},
				}
			},
			wantDecision: "deny",
			wantMessage:  "先不要动",
		},
		{
			name: "denied 空附言：兜底“审批超时”（边界）",
			result: func() servicesrequests.AwaitResult {
				return servicesrequests.AwaitResult{
					Response: model.DenyHookResponse(""),
					Request:  &model.Request{Status: model.RequestStatusDenied},
				}
			},
			wantDecision: "deny",
			wantMessage:  "审批超时",
		},
		{
			name: "denied_interrupt：deny 另带 interrupt",
			result: func() servicesrequests.AwaitResult {
				return servicesrequests.AwaitResult{
					Response: model.DenyInterruptHookResponse("太危险"),
					Request:  &model.Request{Status: model.RequestStatusDeniedInterrupt},
				}
			},
			wantDecision:  "deny",
			wantMessage:   "太危险",
			wantInterrupt: true,
		},
		{
			name: "denied_timeout：deny 带超时附言",
			result: func() servicesrequests.AwaitResult {
				return servicesrequests.AwaitResult{
					Response: model.DenyHookResponse("自动拒绝"),
					Request:  &model.Request{Status: model.RequestStatusDeniedTimeout},
				}
			},
			wantDecision: "deny",
			wantMessage:  "自动拒绝",
		},
		{
			name: "expired 空回应形态：恒拒“审批超时”",
			result: func() servicesrequests.AwaitResult {
				return servicesrequests.AwaitResult{
					Response: model.EmptyHookResponse(),
					Request:  &model.Request{Status: model.RequestStatusExpired},
				}
			},
			wantDecision: "deny",
			wantMessage:  "审批超时",
		},
		{
			name: "零值结果（空输入边界）：恒拒回执",
			result: func() servicesrequests.AwaitResult {
				return servicesrequests.AwaitResult{}
			},
			wantDecision: "deny",
			wantMessage:  "审批超时",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var frame Frame
			fillDecision(&frame, tc.result())
			assert.Equal(t, tc.wantDecision, frame.Decision)
			assert.Equal(t, tc.wantMessage, frame.Message)
			assert.Equal(t, tc.wantInterrupt, frame.Interrupt)
			if tc.wantUpdatedInput == "" {
				assert.Empty(t, frame.UpdatedInput)
			} else {
				assert.JSONEq(t, tc.wantUpdatedInput, string(frame.UpdatedInput),
					"updatedInput 必须与期望的正文逐字等价")
			}
		})
	}
}

// TestSendDecision_SurvivesReconnectInterleaving 是并发回归用例（票 03
// 后补）：sendDecision 的“判定离线 → 入队”与注册表上线回调的“取队 →
// 补投”若不同锁，会交错成“补投跑空之后才入队”，回执永远留在队里——
// claude 挂死在 can_use_tool 上。这里让两条路径并发起跑，断言每条回执
// 最终都送达、队列不残留。
func TestSendDecision_SurvivesReconnectInterleaving(t *testing.T) {
	svc := New(Config{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	const tokenID = "tok-reconnect-race"
	for i := 0; i < 300; i++ {
		delivered := make(chan Frame, 1)
		done := make(chan struct{})
		entry := &registryEntry{
			send: func(f Frame) bool {
				select {
				case delivered <- f:
				default:
				}
				return true
			},
			close: func() {},
			done:  done,
		}
		frame := Frame{Type: FramePermissionDecision, ToolUseID: fmt.Sprintf("call-%d", i)}

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); <-start; svc.sendDecision(tokenID, frame) }()
		go func() { defer wg.Done(); <-start; svc.registry.register(tokenID, entry) }()
		close(start)
		wg.Wait()

		select {
		case got := <-delivered:
			assert.Equal(t, frame.ToolUseID, got.ToolUseID)
		case <-time.After(time.Second):
			t.Fatalf("第 %d 轮：决策回执在断联重连的交错中丢失", i)
		}
		svc.registry.remove(tokenID, done)
		svc.pendingMu.Lock()
		assert.Empty(t, svc.pendingDecisions[tokenID], "送达后补投队列不应残留")
		svc.pendingMu.Unlock()
	}
}
