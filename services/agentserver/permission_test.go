// 权限转发的服务器侧用例（票 03，BDD）：permission.request 桥接进请求
// 审批域（属主、载荷、会话上下文）、决策帧映射（allow 回填原样 input /
// deny 附言 / 超时与空回应形态恒拒并附“审批超时” / deny_interrupt 带打断）、
// seq 幂等与非法帧拒绝、代理离线时决策排队与重连补投。全部用内存假依赖，
// 请求审批域的完整语义（wait_seconds/通知/决策 REST）在 transports 黑盒用例覆盖。
package agentserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services/agentserver"
	servicesrequests "git.podcode.net/podcode/hermes/services/requests"
)

// fakePerms 是请求审批域桥接的假实现：记录 AwaitInput，按剧本回 AwaitResult。
type fakePerms struct {
	mu    sync.Mutex
	calls []servicesrequests.AwaitInput
	reply func(in servicesrequests.AwaitInput) (servicesrequests.AwaitResult, error)
}

func (f *fakePerms) AwaitPermission(_ context.Context, in servicesrequests.AwaitInput) (servicesrequests.AwaitResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, in)
	reply := f.reply
	f.mu.Unlock()
	if reply == nil {
		return servicesrequests.AwaitResult{}, errors.New("no script")
	}
	return reply(in)
}

func (f *fakePerms) recorded() []servicesrequests.AwaitInput {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]servicesrequests.AwaitInput, len(f.calls))
	copy(out, f.calls)
	return out
}

// permHarness 在指令通道宿主上加权限桥接与会话行假仓储。
type permHarness struct {
	*harness
	sessions *fakeSessions
	states   *fakeStates
	perms    *fakePerms
}

func newPermHarness(t *testing.T, reply func(servicesrequests.AwaitInput) (servicesrequests.AwaitResult, error)) *permHarness {
	t.Helper()
	perms := &fakePerms{reply: reply}
	sessions := &fakeSessions{rows: map[string]model.ClaudeSession{}, purposes: map[string]string{}}
	states := &fakeStates{}
	tokens := &fakeTokens{byPlain: map[string]model.APIToken{}}
	store := &fakeStore{seqs: map[string]int64{}}
	feed := &fakeFeed{}
	svc := agentserver.New(agentserver.Config{
		Clock:          clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Tokens:         tokens,
		Store:          store,
		Feed:           feed,
		Tx:             &fakeTx{},
		Sessions:       sessions,
		States:         states,
		Permissions:    perms,
		AuthTimeout:    2 * time.Second,
		MaxUnauthPerIP: 2,
	})
	h := &permHarness{
		harness:  &harness{svc: svc, conn: newFakeConn(), tokens: tokens, store: store, feed: feed},
		sessions: sessions,
		states:   states,
		perms:    perms,
	}
	// 一行代理会话：行 row-1、claude 会话键 sess-key-1，Token 就是这条连接的代理 Token。
	h.sessions.seed("row-1", "sess-key-1", `C:/work/demo`, agentToken.ID, model.APITokenPurposeAgent)
	return h
}

// permRequestFrame 构造一条合法的权限请求帧。
func permRequestFrame(seq int64, input string) agentserver.Frame {
	return agentserver.Frame{
		Type:            agentserver.FramePermissionRequest,
		Seq:             seq,
		SessionRowID:    "row-1",
		ClaudeSessionID: "sess-key-1",
		ToolUseID:       "call_1",
		ToolName:        "Bash",
		ToolInput:       json.RawMessage(input),
	}
}

// approvedResult 构造“web 审批同意”的终态结果：正文是原样 input。
func approvedResult(in servicesrequests.AwaitInput) (servicesrequests.AwaitResult, error) {
	return servicesrequests.AwaitResult{
		Response:  model.AllowHookResponse(),
		Outcome:   model.HookOutcomeHeld,
		RequestID: "req-1",
		Request: &model.Request{
			ID: "req-1", Kind: model.RequestKindPermission,
			Status: model.RequestStatusApproved, Content: append([]byte(nil), in.Payload.ToolInput...),
		},
	}, nil
}

// 桥接：permission.request（属主校验通过）→ 请求审批域收到属主、Token、
// 会话行与工具载荷 → 终态 allow → 决策帧 allow 且 updatedInput 原样回填。
func TestPermissionRequest_BridgesAndRepliesAllow(t *testing.T) {
	h := newPermHarness(t, approvedResult)
	h.connect(t)

	h.conn.push(permRequestFrame(1, `{"command":"npm test","timeout":8000}`))

	require.Eventually(t, func() bool { return len(h.perms.recorded()) == 1 },
		2*time.Second, 5*time.Millisecond, "桥接必须收到 AwaitPermission 调用")
	in := h.perms.recorded()[0]
	assert.Equal(t, agentToken.UserID, in.UserID, "属主取自连接 Token")
	assert.Equal(t, agentToken.ID, in.APITokenID)
	assert.Equal(t, "row-1", in.ClaudeSessionID, "请求挂会话行（web 收件箱按行关联）")
	assert.Equal(t, "sess-key-1", in.Payload.SessionID, "载荷的会话键取行上的 claude 会话键")
	assert.Equal(t, "Bash", in.Payload.ToolName)
	assert.JSONEq(t, `{"command":"npm test","timeout":8000}`, string(in.Payload.ToolInput))

	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FramePermissionDecision, last.Type)
	assert.Equal(t, "row-1", last.SessionRowID)
	assert.Equal(t, "call_1", last.ToolUseID, "决策帧按 tool_use_id 关联回 control_response")
	assert.Equal(t, "allow", last.Decision)
	assert.JSONEq(t, `{"command":"npm test","timeout":8000}`, string(last.UpdatedInput),
		"allow 的 updatedInput 必须是请求里的原样 input")
}

// 票 28：请求域的 remember_tool 只随 allow 决策透传给代理；deny 形态即使
// 被错误置位也不下发（代理不该在拒绝上留下放行记忆）。
func TestPermissionRequest_RememberToolPassedThrough(t *testing.T) {
	h := newPermHarness(t, func(in servicesrequests.AwaitInput) (servicesrequests.AwaitResult, error) {
		res, err := approvedResult(in)
		res.RememberTool = true
		return res, err
	})
	h.connect(t)
	h.conn.push(permRequestFrame(1, `{"command":"echo hi"}`))

	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, "allow", last.Decision)
	assert.True(t, last.RememberTool, "allow 决策的“本对话内不再询问”必须透传到代理")

	// deny 形态：即使结果里带了标记也不下发。
	hd := newPermHarness(t, func(in servicesrequests.AwaitInput) (servicesrequests.AwaitResult, error) {
		res := servicesrequests.AwaitResult{
			Response:     model.DenyHookResponse("拒绝"),
			Outcome:      model.HookOutcomeHeld,
			RequestID:    "req-denied",
			Request:      &model.Request{ID: "req-denied", Status: model.RequestStatusDenied, DecisionMessage: []byte("拒绝")},
			RememberTool: true,
		}
		return res, nil
	})
	hd.connect(t)
	hd.conn.push(permRequestFrame(1, `{"command":"echo hi"}`))
	frames = hd.conn.awaitFrames(t, 2)
	last = frames[len(frames)-1]
	assert.Equal(t, "deny", last.Decision)
	assert.False(t, last.RememberTool, "deny 不携带 remember_tool")
}

// 超时/空回应形态恒拒（spec 3.7：远程权限超时恒为拒绝，协议必须回执）：
// expired 与 denied_timeout 都映射 deny；附言取决策附言，没配时回“审批超时”。
func TestPermissionRequest_TimeoutDeniesWithReceipt(t *testing.T) {
	cases := []struct {
		name    string
		status  string
		msg     string
		wantMsg string
	}{
		{name: "denied_timeout 未配附言", status: model.RequestStatusDeniedTimeout, msg: "", wantMsg: "审批超时"},
		{name: "denied_timeout 带预设附言", status: model.RequestStatusDeniedTimeout, msg: "自动拒绝：超时未处理", wantMsg: "自动拒绝：超时未处理"},
		{name: "expired 恒拒", status: model.RequestStatusExpired, msg: "", wantMsg: "审批超时"},
		{name: "abandoned 恒拒", status: model.RequestStatusAbandoned, msg: "", wantMsg: "审批超时"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newPermHarness(t, func(in servicesrequests.AwaitInput) (servicesrequests.AwaitResult, error) {
				return servicesrequests.AwaitResult{
					Response:  responseForStatus(tc.status, tc.msg),
					Outcome:   model.HookOutcomeHeld,
					RequestID: "req-2",
					Request:   &model.Request{ID: "req-2", Status: tc.status, DecisionMessage: []byte(tc.msg)},
				}, nil
			})
			h.connect(t)
			h.conn.push(permRequestFrame(1, `{"command":"sleep 8"}`))

			frames := h.conn.awaitFrames(t, 2)
			last := frames[len(frames)-1]
			assert.Equal(t, agentserver.FramePermissionDecision, last.Type)
			assert.Equal(t, "deny", last.Decision, "超时/过期路径必须给 deny 回执")
			assert.Equal(t, tc.wantMsg, last.Message)
			assert.False(t, last.Interrupt, "超时拒绝不打断会话（Claude 继续本轮绕行）")
			assert.Empty(t, last.UpdatedInput)
		})
	}
}

// responseForStatus 按请求行终态构造请求域的回应（对照 model.BuildResponseForRequest）。
func responseForStatus(status, msg string) model.HookResponse {
	req := model.Request{Status: status, DecisionMessage: []byte(msg)}
	resp, err := model.BuildResponseForRequest(req)
	if err != nil {
		return model.EmptyHookResponse()
	}
	return resp
}

// deny_interrupt：请求域的拒绝并停止映射 deny + interrupt 标记（代理据此
// 补发 interrupt 控制帧）。
func TestPermissionRequest_DenyInterruptCarriesInterrupt(t *testing.T) {
	h := newPermHarness(t, func(in servicesrequests.AwaitInput) (servicesrequests.AwaitResult, error) {
		return servicesrequests.AwaitResult{
			Response:  model.DenyInterruptHookResponse("太危险了"),
			Outcome:   model.HookOutcomeHeld,
			RequestID: "req-3",
			Request: &model.Request{ID: "req-3", Status: model.RequestStatusDeniedInterrupt,
				DecisionMessage: []byte("太危险了")},
		}, nil
	})
	h.connect(t)
	h.conn.push(permRequestFrame(1, `{"command":"rm -rf /"}`))

	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FramePermissionDecision, last.Type)
	assert.Equal(t, "deny", last.Decision)
	assert.Equal(t, "太危险了", last.Message)
	assert.True(t, last.Interrupt, "deny_interrupt 必须带 interrupt 标记")
}

// denied（web 明确拒绝）：deny 回执带决策附言。
func TestPermissionRequest_WebDenyRepliesDeny(t *testing.T) {
	h := newPermHarness(t, func(in servicesrequests.AwaitInput) (servicesrequests.AwaitResult, error) {
		return servicesrequests.AwaitResult{
			Response:  model.DenyHookResponse("先不要动这个文件"),
			Outcome:   model.HookOutcomeHeld,
			RequestID: "req-4",
			Request: &model.Request{ID: "req-4", Status: model.RequestStatusDenied,
				DecisionMessage: []byte("先不要动这个文件")},
		}, nil
	})
	h.connect(t)
	h.conn.push(permRequestFrame(1, `{"command":"git push --force"}`))

	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, "deny", last.Decision)
	assert.Equal(t, "先不要动这个文件", last.Message)
	assert.False(t, last.Interrupt)
}

// 非法帧与不属于自己的行：错误帧、不桥接；seq 幂等——重放与桥接失败
// 都不产生第二条请求。
func TestPermissionRequest_RejectsInvalidAndDuplicates(t *testing.T) {
	h := newPermHarness(t, approvedResult)
	h.connect(t)

	h.conn.push(agentserver.Frame{Type: agentserver.FramePermissionRequest, Seq: 1,
		SessionRowID: "row-1", ToolUseID: "call_1", ToolName: "Bash"}) // 缺 ToolInput
	h.conn.push(agentserver.Frame{Type: agentserver.FramePermissionRequest, Seq: 1,
		SessionRowID: "row-1", ToolName: "Bash",
		ToolInput: json.RawMessage(`{"command":"x"}`)}) // 缺 ToolUseID
	h.conn.push(agentserver.Frame{Type: agentserver.FramePermissionRequest, Seq: 1,
		SessionRowID: "row-404", ToolUseID: "call_1", ToolName: "Bash",
		ToolInput: json.RawMessage(`{"command":"x"}`)}) // 别人的行/不存在的行
	h.conn.push(agentserver.Frame{Type: agentserver.FramePermissionRequest, Seq: 1,
		SessionRowID: "row-1", ToolUseID: "call_1", ToolName: "Bash",
		ToolInput: json.RawMessage(`not-json`)}) // 正文不是 JSON 对象

	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, h.perms.recorded(), "非法帧不得桥接")
	// auth_ok + 4 条错误帧（三条 invalid_frame、一条 unknown_session）。
	frames := h.conn.awaitFrames(t, 5)
	require.Len(t, frames, 5)
	for _, f := range frames[1:] {
		assert.Equal(t, agentserver.FrameError, f.Type)
	}

	// 水位未推进：修正后的 seq=1 帧正常受理且只桥接一次（重放按幂等丢弃）。
	h.conn.push(permRequestFrame(1, `{"command":"npm test"}`))
	require.Eventually(t, func() bool { return len(h.perms.recorded()) == 1 }, 2*time.Second, 5*time.Millisecond)
	h.conn.push(permRequestFrame(1, `{"command":"npm test"}`))
	time.Sleep(50 * time.Millisecond)
	assert.Len(t, h.perms.recorded(), 1, "重放同一 seq 不得重复桥接")
}

// 断联兜底（spec 3.7：断联不提前拒绝，协议回执不能丢）：决策就绪时代理
// 已离线 → 决策帧排队；同 Token 重连登记后补投。
func TestPermissionRequest_OfflineDecisionQueuedUntilReconnect(t *testing.T) {
	gate := make(chan struct{})
	h := newPermHarness(t, func(in servicesrequests.AwaitInput) (servicesrequests.AwaitResult, error) {
		<-gate // 决策悬挂到测试放行（模拟等待窗口中的请求）
		return approvedResult(in)
	})
	h.connect(t)
	h.conn.push(permRequestFrame(1, `{"command":"npm test"}`))
	require.Eventually(t, func() bool { return len(h.perms.recorded()) == 1 }, 2*time.Second, 5*time.Millisecond)

	h.conn.peerClosed() // 代理断联（claude 继续在本机跑，等待窗口不中断）
	require.Eventually(t, func() bool { return !h.svc.Online(agentToken.ID) }, 2*time.Second, 5*time.Millisecond)

	close(gate) // 决策就绪：下发失败，进入按 Token 的补投队列
	time.Sleep(50 * time.Millisecond)

	// 重连：新连接登记后，排队的决策帧补投。
	h.tokens.byPlain["plain-ok"] = agentToken
	conn2 := newFakeConn()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.svc.HandleConnection(context.Background(), conn2, func() {})
	}()
	t.Cleanup(func() {
		conn2.peerClosed()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
	conn2.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: "plain-ok", Proto: 1})
	frames := conn2.awaitFrames(t, 2)
	require.Equal(t, agentserver.FrameAuthOK, frames[0].Type)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FramePermissionDecision, last.Type, "重连后必须补投决策回执")
	assert.Equal(t, "allow", last.Decision)
	assert.Equal(t, "call_1", last.ToolUseID)
	assert.JSONEq(t, `{"command":"npm test"}`, string(last.UpdatedInput))
}
