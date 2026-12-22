// 插话（票 67）的服务器侧用例：往返验签通过才入队；指令只落本机行；门禁
// 拒绝（未配对、签名无效、急停、模式关闭、老代理、超时）都不入队、不写审
// 计；在途互斥与下线清理。全部用内存假依赖，不碰网络与数据库。
package agentserver_test

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// instructionCall 记录一次指令入队调用。
type instructionCall struct {
	userID    string
	sessionID string
	body      string
	via       string
	onStop    bool
	onPrompt  bool
}

// fakeInstructions 是指令入队的记录型假实现（InstructionCreator）：calls 记
// 排队建行（票 67 的 CreateWithDelivery），delivered 记已送达建行（票 69 的
// CreateDeliveredViaInbox）。
type fakeInstructions struct {
	mu        sync.Mutex
	calls     []instructionCall
	delivered []instructionCall
	seq       int
}

func (f *fakeInstructions) CreateWithDelivery(_ context.Context, userID, sessionID, body, via string, onStop, onPrompt bool) (*model.Instruction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	f.calls = append(f.calls, instructionCall{
		userID: userID, sessionID: sessionID, body: body, via: via,
		onStop: onStop, onPrompt: onPrompt,
	})
	return &model.Instruction{
		ID: "ins-" + strconv.Itoa(f.seq), UserID: userID,
		ClaudeSessionID: sessionID, Body: []byte(body),
		Status: model.InstructionStatusQueued, CreatedVia: via,
		OnStop: onStop, OnPrompt: onPrompt,
	}, nil
}

// CreateDeliveredViaInbox（票 69）：记录一次已送达建行并返回 delivered 形态
// 的指令（status=delivered、delivered_via=inbox）。
func (f *fakeInstructions) CreateDeliveredViaInbox(_ context.Context, userID, sessionID, body string) (*model.Instruction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	f.delivered = append(f.delivered, instructionCall{
		userID: userID, sessionID: sessionID, body: body,
		via: model.InstructionViaWeb, onStop: true,
	})
	return &model.Instruction{
		ID: "ins-" + strconv.Itoa(f.seq), UserID: userID,
		ClaudeSessionID: sessionID, Body: []byte(body),
		Status: model.InstructionStatusDelivered, CreatedVia: model.InstructionViaWeb,
		OnStop: true, OnPrompt: false,
		DeliveredVia: model.InstructionDeliveredViaInbox,
	}, nil
}

func (f *fakeInstructions) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeInstructions) lastCall() instructionCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

// deliveredCount 与 lastDelivered 取已送达建行的记录。
func (f *fakeInstructions) deliveredCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.delivered)
}

func (f *fakeInstructions) lastDelivered() instructionCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.delivered[len(f.delivered)-1]
}

// fakeAudit 是审计写入的记录型假实现（AuditWriter）。
type fakeAudit struct {
	mu      sync.Mutex
	entries []model.AuditEntry
}

func (f *fakeAudit) Create(_ context.Context, entry *model.AuditEntry) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries = append(f.entries, *entry)
	return nil
}

func (f *fakeAudit) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.entries)
}

func (f *fakeAudit) last() model.AuditEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.entries[len(f.entries)-1]
}

// interjectHarness 在 remoteHarness 的依赖上补指令入队与审计假实现。
type interjectHarness struct {
	*remoteHarness
	instructions *fakeInstructions
	audit        *fakeAudit
}

func newInterjectHarness(t *testing.T) *interjectHarness {
	t.Helper()
	repo := newFakeSessionRepo()
	repo.purposes[agentToken.ID] = model.APITokenPurposeAgent
	tok := agentToken
	tokens := &fakeTokens{byPlain: map[string]model.APIToken{}}
	store := &fakeStore{seqs: map[string]int64{}}
	feed := &fakeFeed{}
	ins := &fakeInstructions{}
	aud := &fakeAudit{}
	svc := agentserver.New(agentserver.Config{
		Clock:            clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Tokens:           tokens,
		Store:            store,
		Feed:             feed,
		Tx:               &fakeTx{},
		Sessions:         repo,
		States:           &fakeStates{},
		AgentTokens:      &fakeAgentTokens{tok: &tok},
		SessionAdmin:     repo,
		AuthTimeout:      2 * time.Second,
		MaxUnauthPerIP:   2,
		Instructions:     ins,
		Audit:            aud,
		InterjectTimeout: 300 * time.Millisecond,
	})
	h := &interjectHarness{
		remoteHarness: &remoteHarness{
			harness: &harness{svc: svc, conn: newFakeConn(), tokens: tokens, store: store, feed: feed},
			repo:    repo,
		},
		instructions: ins,
		audit:        aud,
	}
	return h
}

// seedInterjectLocalRow 播种一条本机行（hooks 用途）。
func seedInterjectLocalRow(h *interjectHarness, id, sessionKey, cwd string) model.ClaudeSession {
	row := model.ClaudeSession{
		ID: id, UserID: agentToken.UserID, APITokenID: "tok-hooks",
		SessionKey: sessionKey, CWD: cwd, ProjectName: "demo",
		State: model.ClaudeSessionStateRunning,
	}
	h.repo.seed(row, model.APITokenPurposeHooks)
	return row
}

// seedFollowRow 播种一条只读跟随行（agent 用途、view_only=true）。
func seedFollowRow(h *interjectHarness, id, sessionKey string) model.ClaudeSession {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	row := model.ClaudeSession{
		ID: id, UserID: agentToken.UserID, APITokenID: agentToken.ID,
		SessionKey: sessionKey, CWD: `C:/work/demo`, State: model.ClaudeSessionStateEnded,
		ViewOnly: true, FirstSeenAt: now, CreatedAt: now,
	}
	h.repo.seed(row, model.APITokenPurposeAgent)
	return row
}

// seedHoldLocalRow 播种一条值守挂起中的本机行：followup_until 晚于当前时刻
// （假时钟 2026-01-01，until 由用例给）。票 69：挂起中帧带 hook_only=true。
func seedHoldLocalRow(h *interjectHarness, id, sessionKey string, until time.Time) model.ClaudeSession {
	row := model.ClaudeSession{
		ID: id, UserID: agentToken.UserID, APITokenID: "tok-hooks",
		SessionKey: sessionKey, CWD: `C:/work/demo`, ProjectName: "demo",
		State: model.ClaudeSessionStateRunning, FollowupUntil: &until,
	}
	h.repo.seed(row, model.APITokenPurposeHooks)
	return row
}

// interjectCall 在后台发起一次插话，返回取结果的通道。
func interjectCall(h *interjectHarness, sessionID, text string, auth *agentserver.CommandAuth) <-chan interjectOutcome {
	out := make(chan interjectOutcome, 1)
	go func() {
		instruction, err := h.svc.Interject(context.Background(), agentToken.UserID,
			agentserver.InterjectInput{SessionID: sessionID, AgentID: agentToken.PublicID, Text: text, Auth: auth})
		out <- interjectOutcome{instruction: instruction, err: err}
	}()
	return out
}

// interjectOutcome 是一次插话调用的结果（goroutine 里不能 require）。
type interjectOutcome struct {
	instruction *model.Instruction
	err         error
}

// interjectFramesOf 取快照里的 instruction.interject 帧。
func interjectFramesOf(h *interjectHarness) []agentserver.Frame {
	out := []agentserver.Frame{}
	for _, f := range h.conn.snapshot() {
		if f.Type == agentserver.FrameInstructionInterject {
			out = append(out, f)
		}
	}
	return out
}

// awaitInterjectFrame 等到代理连接上出现 instruction.interject 帧。
func awaitInterjectFrame(t *testing.T, h *interjectHarness) agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, f := range h.conn.snapshot() {
			if f.Type == agentserver.FrameInstructionInterject {
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond, "应下发 instruction.interject 帧")
	for _, f := range h.conn.snapshot() {
		if f.Type == agentserver.FrameInstructionInterject {
			return f
		}
	}
	return agentserver.Frame{}
}

// replyResult 以合法 seq 回一帧 instruction.result（announce 占 seq 1），
// 带上最近一次下发的插话帧的 request_id（同一行重试时快照里有多帧，取最后
// 一帧——那才是当前这一条的请求编号）。
func replyResult(t *testing.T, h *interjectHarness, rowID string) {
	t.Helper()
	frames := interjectFramesOf(h)
	require.NotEmpty(t, frames, "应已下发 instruction.interject")
	h.conn.push(agentserver.Frame{
		Type: agentserver.FrameInstructionResult, Seq: 2, SessionRowID: rowID,
		RequestID: frames[len(frames)-1].RequestID,
	})
}

// TestInterject_StaleResultIgnored 应答必须对得上本次请求：同一行上一条
// 已超时的请求，其迟到的 instruction.result 不能被当成本条请求的应答——
// 否则本条的话会在电脑那边的验证结果还没回来时就被入队。request_id 对不
// 上的应答丢弃，本条继续等自己的应答。
func TestInterject_StaleResultIgnored(t *testing.T) {
	h := newInterjectHarness(t)
	local := seedInterjectLocalRow(h, "local-stale", "sess-stale", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	out := interjectCall(h, local.ID, "本条", nil)
	frame := awaitInterjectFrame(t, h)
	require.NotEmpty(t, frame.RequestID, "下发的插话帧带 request_id")

	// 迟到的旧应答：行与代理都对得上，只是请求编号不是这一条的。
	h.conn.push(agentserver.Frame{
		Type: agentserver.FrameInstructionResult, Seq: 2, SessionRowID: local.ID,
		RequestID: "stale-request-id",
	})
	select {
	case got := <-out:
		t.Fatalf("旧应答不应结束本条请求，实际收到 %+v", got)
	case <-time.After(150 * time.Millisecond):
	}
	assert.Zero(t, h.instructions.callCount(), "旧应答不入队")

	// 本条自己的应答到达后才入队。
	h.conn.push(agentserver.Frame{
		Type: agentserver.FrameInstructionResult, Seq: 3, SessionRowID: local.ID,
		RequestID: frame.RequestID,
	})
	got := <-out
	require.NoError(t, got.err)
	require.NotNil(t, got.instruction)
	assert.Equal(t, 1, h.instructions.callCount())
}

// replyError 以合法 seq 回一帧错误（announce 占 seq 1）。
func replyError(t *testing.T, h *interjectHarness, rowID, code string) {
	t.Helper()
	h.conn.push(agentserver.Frame{
		Type: agentserver.FrameError, Seq: 2, Error: code,
		Received: agentserver.FrameInstructionInterject, SessionRowID: rowID,
	})
}

// replyResultWith 以指定 seq 回一帧 instruction.result，带送达途径与退回原因
// （票 69 的新字段；空串按 omitempty 不上线，即老代理的应答形态）。seq 由用
// 例给（announce 占 1，应答从 2 起，被丢弃的应答也占号）。
func replyResultWith(t *testing.T, h *interjectHarness, seq int64, rowID, deliveredVia, fallbackReason string) {
	t.Helper()
	frames := interjectFramesOf(h)
	require.NotEmpty(t, frames, "应已下发 instruction.interject")
	h.conn.push(agentserver.Frame{
		Type: agentserver.FrameInstructionResult, Seq: seq, SessionRowID: rowID,
		RequestID:      frames[len(frames)-1].RequestID,
		DeliveredVia:   deliveredVia,
		FallbackReason: fallbackReason,
	})
}

// TestInterject_FromHookRowCreatesOnStopInstruction 本机行页面插话成功：
// 帧字段齐全（本机行 ID、会话键、trim 后正文、签名信封透传、来源 IP），应答
// 后指令落在本机行（on_stop=true、on_prompt=false、via=web），审计一条
// instruction.created 且不含正文。
func TestInterject_FromHookRowCreatesOnStopInstruction(t *testing.T) {
	h := newInterjectHarness(t)
	local := seedInterjectLocalRow(h, "local-inter-1", "sess-inter-1", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	auth := &agentserver.CommandAuth{DeviceID: "dev-1", TS: 1, Nonce: "n-1", Sig: "s-1"}

	done := interjectCall(h, local.ID, "  帮我把测试跑绿  ", auth)
	frame := awaitInterjectFrame(t, h)
	assert.Equal(t, agentserver.FrameInstructionInterject, frame.Type)
	assert.Equal(t, local.ID, frame.SessionRowID, "帧挂本机行")
	assert.Equal(t, "sess-inter-1", frame.ClaudeSessionID, "帧带会话键（审计对照）")
	assert.Equal(t, "帮我把测试跑绿", frame.Text, "正文首尾已 trim")
	assert.Equal(t, auth, frame.Auth, "签名信封原样透传")
	assert.NotEmpty(t, frame.RequestID)
	replyResult(t, h, local.ID)

	out := <-done
	require.NoError(t, out.err)
	require.NotNil(t, out.instruction)
	call := h.instructions.lastCall()
	assert.Equal(t, agentToken.UserID, call.userID)
	assert.Equal(t, local.ID, call.sessionID, "指令落在本机行")
	assert.Equal(t, "帮我把测试跑绿", call.body)
	assert.Equal(t, model.InstructionViaWeb, call.via)
	assert.True(t, call.onStop, "插话固定下一轮结束送达")
	assert.False(t, call.onPrompt)
	assert.Equal(t, 1, h.instructions.callCount())

	require.Equal(t, 1, h.audit.count())
	entry := h.audit.last()
	assert.Equal(t, model.AuditInstructionCreated, entry.Action)
	assert.Equal(t, model.AuditTargetClaudeSession, entry.TargetType)
	assert.Equal(t, local.ID, entry.TargetID)
	assert.Equal(t, "interject", entry.Meta["via"])
	assert.Equal(t, agentToken.PublicID, entry.Meta["agent_id"])
	assert.Equal(t, local.ID, entry.Meta["session_row_id"])
	raw, err := json.Marshal(entry)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "帮我把测试跑绿", "正文不进审计")
}

// —— §3.3 语义一：指令只落本机行 ——

// TestInterject_FromFollowRowResolvesLocalRow 跟随行页面插话：按会话键找到
// 本机行，帧与指令都挂本机行（不是跟随行）。
func TestInterject_FromFollowRowResolvesLocalRow(t *testing.T) {
	h := newInterjectHarness(t)
	follow := seedFollowRow(h, "row-follow-inter", "sess-follow-inter")
	local := seedInterjectLocalRow(h, "local-follow-target", "sess-follow-inter", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	done := interjectCall(h, follow.ID, "接着做", nil)
	frame := awaitInterjectFrame(t, h)
	assert.Equal(t, local.ID, frame.SessionRowID, "帧挂解析出的本机行")
	assert.NotEqual(t, follow.ID, frame.SessionRowID)
	replyResult(t, h, local.ID)

	out := <-done
	require.NoError(t, out.err)
	require.Eventually(t, func() bool { return h.instructions.callCount() == 1 }, time.Second, 5*time.Millisecond)
	call := h.instructions.lastCall()
	assert.Equal(t, local.ID, call.sessionID, "CreateWithDelivery 收到的是本机行 ID")
	assert.NotEqual(t, follow.ID, call.sessionID, "指令不落在跟随行")
	assert.Equal(t, 1, h.audit.count())
	assert.Equal(t, local.ID, h.audit.last().TargetID)
}

// —— §3.3 语义二：没有通过电脑上的验证不入队 ——

// TestInterject_RejectsTakenOverRow 在驱动中的已接管代理行（view_only=false、
// running/waiting）：409 conflict（直接发消息即可），不发帧、不入队、不审计；
// 未知行 404。
func TestInterject_RejectsTakenOverRow(t *testing.T) {
	h := newInterjectHarness(t)
	h.repo.seed(model.ClaudeSession{
		ID: "row-taken", UserID: agentToken.UserID, APITokenID: agentToken.ID,
		SessionKey: "sess-taken", CWD: `C:/work/demo`, State: model.ClaudeSessionStateRunning,
	}, model.APITokenPurposeAgent)
	seedInterjectLocalRow(h, "local-taken-target", "sess-taken", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	instruction, err := h.svc.Interject(context.Background(), agentToken.UserID,
		agentserver.InterjectInput{SessionID: "row-taken", AgentID: agentToken.PublicID, Text: "hi"})
	require.Error(t, err)
	assert.Nil(t, instruction)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Contains(t, err.Error(), "直接发消息")
	assert.Zero(t, h.instructions.callCount())
	assert.Zero(t, h.audit.count())
	assert.Empty(t, interjectFramesOf(h), "拒绝路径不发帧")

	instruction, err = h.svc.Interject(context.Background(), agentToken.UserID,
		agentserver.InterjectInput{SessionID: "missing-row", AgentID: agentToken.PublicID, Text: "hi"})
	require.Error(t, err)
	assert.Equal(t, 404, statusOfErr(t, err))
	assert.Zero(t, h.instructions.callCount())
}

// TestInterject_TakenOverRowNotDrivingResolvesLocalRow 票 68 审查第 13 条：
// 已接管行（view_only=false）没在驱动（idle/ended）且同键有本机主行时，
// 插话解析到本机主行并正常入队（帧也挂本机行）；没有本机主行时 409 没装 hook。
func TestInterject_TakenOverRowNotDrivingResolvesLocalRow(t *testing.T) {
	cases := []struct {
		name    string
		state   string
		endedAt bool
	}{
		{name: "idle 接管行", state: model.ClaudeSessionStateIdle},
		{name: "ended 接管行", state: model.ClaudeSessionStateEnded, endedAt: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newInterjectHarness(t)
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			row := model.ClaudeSession{
				ID: "row-taken-idle", UserID: agentToken.UserID, APITokenID: agentToken.ID,
				SessionKey: "sess-taken-idle", CWD: `C:/work/demo`, State: tc.state,
				FirstSeenAt: now, CreatedAt: now,
			}
			if tc.endedAt {
				row.EndedAt = &now
			}
			h.repo.seed(row, model.APITokenPurposeAgent)
			// 子代理行更新也不应被选中：主行才是插话挂靠点。
			sub := model.ClaudeSession{
				ID: "sub-newer", UserID: agentToken.UserID, APITokenID: "tok-hooks",
				SessionKey: "sess-taken-idle", AgentID: "agent-sub", CWD: `C:/work/demo`,
				State: model.ClaudeSessionStateRunning, LastEventAt: &now, CreatedAt: now,
			}
			h.repo.seed(sub, model.APITokenPurposeHooks)
			local := seedInterjectLocalRow(h, "local-taken-idle", "sess-taken-idle", `C:/work/demo`)
			h.connect(t)
			h.announce(t, `C:/work/demo`)

			done := interjectCall(h, row.ID, "电脑上继续", nil)
			frame := awaitInterjectFrame(t, h)
			assert.Equal(t, local.ID, frame.SessionRowID, "插话帧挂本机主行")
			replyResult(t, h, local.ID)
			out := <-done
			require.NoError(t, out.err)
			require.Eventually(t, func() bool { return h.instructions.callCount() == 1 }, time.Second, 5*time.Millisecond)
			assert.Equal(t, local.ID, h.instructions.lastCall().sessionID)
			assert.Equal(t, 1, h.audit.count())
			assert.Equal(t, local.ID, h.audit.last().TargetID)
		})
	}

	t.Run("没在驱动且没有本机主行", func(t *testing.T) {
		h := newInterjectHarness(t)
		h.repo.seed(model.ClaudeSession{
			ID: "row-taken-nohook", UserID: agentToken.UserID, APITokenID: agentToken.ID,
			SessionKey: "sess-taken-nohook", CWD: `C:/work/demo`, State: model.ClaudeSessionStateIdle,
		}, model.APITokenPurposeAgent)
		h.connect(t)
		h.announce(t, `C:/work/demo`)
		_, err := h.svc.Interject(context.Background(), agentToken.UserID,
			agentserver.InterjectInput{SessionID: "row-taken-nohook", AgentID: agentToken.PublicID, Text: "hi"})
		require.Error(t, err)
		assert.Equal(t, 409, statusOfErr(t, err))
		assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
		assert.Contains(t, err.Error(), "hook")
		assert.Zero(t, h.instructions.callCount())
	})
}

// TestInterject_NoHookRow409 只读跟随行同键没有本机行：409 conflict，不入队。
func TestInterject_NoHookRow409(t *testing.T) {
	h := newInterjectHarness(t)
	follow := seedFollowRow(h, "row-follow-nohook", "sess-no-hook-key")
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	_, err := h.svc.Interject(context.Background(), agentToken.UserID,
		agentserver.InterjectInput{SessionID: follow.ID, AgentID: agentToken.PublicID, Text: "hi"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Contains(t, err.Error(), "hook")
	assert.Zero(t, h.instructions.callCount())
	assert.Zero(t, h.audit.count())
	assert.Empty(t, interjectFramesOf(h))
}

// TestInterject_AgentOffline409 代理离线：409 agent_offline，不入队不发帧。
func TestInterject_AgentOffline409(t *testing.T) {
	h := newInterjectHarness(t)
	local := seedInterjectLocalRow(h, "local-offline", "sess-offline", `C:/work/demo`)

	_, err := h.svc.Interject(context.Background(), agentToken.UserID,
		agentserver.InterjectInput{SessionID: local.ID, AgentID: agentToken.PublicID, Text: "hi"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err))
	assert.Zero(t, h.instructions.callCount())
	assert.Zero(t, h.audit.count())
}

// TestInterject_FolderNotAllowed409 目录不在允许的文件夹：409 agent_offline，
// 不发帧不入队。
func TestInterject_FolderNotAllowed409(t *testing.T) {
	h := newInterjectHarness(t)
	local := seedInterjectLocalRow(h, "local-outside", "sess-outside", `C:/elsewhere`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	_, err := h.svc.Interject(context.Background(), agentToken.UserID,
		agentserver.InterjectInput{SessionID: local.ID, AgentID: agentToken.PublicID, Text: "hi"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err))
	assert.Zero(t, h.instructions.callCount())
	assert.Empty(t, interjectFramesOf(h))
}

// TestInterject_EmptyText400 正文为空或全空白：400 validation_failed。
func TestInterject_EmptyText400(t *testing.T) {
	h := newInterjectHarness(t)
	local := seedInterjectLocalRow(h, "local-empty", "sess-empty", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	for _, text := range []string{"", "   "} {
		_, err := h.svc.Interject(context.Background(), agentToken.UserID,
			agentserver.InterjectInput{SessionID: local.ID, AgentID: agentToken.PublicID, Text: text})
		require.Error(t, err)
		assert.Equal(t, 400, statusOfErr(t, err))
		assert.Equal(t, model.CodeValidationFailed, codeOfErr(t, err))
	}
	assert.Zero(t, h.instructions.callCount())
}

// TestInterject_BadAuthShape400 签名信封形状不完整：400 validation_failed。
func TestInterject_BadAuthShape400(t *testing.T) {
	h := newInterjectHarness(t)
	local := seedInterjectLocalRow(h, "local-badauth", "sess-badauth", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	_, err := h.svc.Interject(context.Background(), agentToken.UserID,
		agentserver.InterjectInput{SessionID: local.ID, AgentID: agentToken.PublicID, Text: "hi",
			Auth: &agentserver.CommandAuth{DeviceID: "dev-1", TS: 1}})
	require.Error(t, err)
	assert.Equal(t, 400, statusOfErr(t, err))
	assert.Equal(t, model.CodeValidationFailed, codeOfErr(t, err))
	assert.Zero(t, h.instructions.callCount())
}

// gateRejectionCases 是入口门拒绝的表驱动用例：代理回错误帧，服务器映射成
// 对应 HTTP 错误，且不入队、不审计（§3.3 语义二）。
func TestInterject_GateRejectionsNeverEnqueue(t *testing.T) {
	cases := []struct {
		name       string
		code       string
		wantStatus int
		wantCode   string
	}{
		{"未配对", agentserver.AgentRejectPairingRequired, 403, model.CodeForbidden},
		{"签名无效", agentserver.AgentRejectInvalidSignature, 403, model.CodeForbidden},
		{"急停", agentserver.AgentRejectAgentPaused, 409, model.CodeConflict},
		{"模式关闭", agentserver.AgentRejectModeOff, 409, model.CodeConflict},
		{"老代理不认识帧", "unknown_frame", 409, model.CodeConflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newInterjectHarness(t)
			local := seedInterjectLocalRow(h, "local-gate", "sess-gate", `C:/work/demo`)
			h.connect(t)
			h.announce(t, `C:/work/demo`)

			done := interjectCall(h, local.ID, "hi", nil)
			awaitInterjectFrame(t, h)
			replyError(t, h, local.ID, tc.code)
			out := <-done
			require.Error(t, out.err)
			assert.Nil(t, out.instruction)
			assert.Equal(t, tc.wantStatus, statusOfErr(t, out.err))
			assert.Equal(t, tc.wantCode, codeOfErr(t, out.err))
			assert.Zero(t, h.instructions.callCount(), "未通过电脑的验证不入队")
			assert.Zero(t, h.audit.count(), "未通过电脑的验证不写服务器审计")
		})
	}
	// 老代理的 unknown_frame 文案必须是"请先更新……再插话"。
	assert.Contains(t, agentserver.InterjectRejectError("unknown_frame").Error(), "再插话")
}

// TestInterject_Timeout504 代理在线但不回应：504 agent_offline，不入队不审
// 计；等待表项已清理（同一行可再次发起）。
func TestInterject_Timeout504(t *testing.T) {
	h := newInterjectHarness(t)
	local := seedInterjectLocalRow(h, "local-timeout", "sess-timeout", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	out := <-interjectCall(h, local.ID, "hi", nil)
	require.Error(t, out.err)
	assert.Nil(t, out.instruction)
	assert.Equal(t, 504, statusOfErr(t, out.err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, out.err))
	assert.Contains(t, out.err.Error(), "电脑没有回应")
	assert.Zero(t, h.instructions.callCount())
	assert.Zero(t, h.audit.count())

	// 超时后表项已清理：下一轮可以再发起并走通。
	done := interjectCall(h, local.ID, "再试一次", nil)
	require.Eventually(t, func() bool {
		return len(interjectFramesOf(h)) == 2
	}, 2*time.Second, 5*time.Millisecond, "应下发第二帧 instruction.interject")
	replyResult(t, h, local.ID)
	out = <-done
	require.NoError(t, out.err)
	assert.Equal(t, 1, h.instructions.callCount())
}

// TestInterject_InFlightMutex409 同一行同时只允许一条插话在途：第二条
// 409 conflict；第一条不受影响、仍可走通。
func TestInterject_InFlightMutex409(t *testing.T) {
	h := newInterjectHarness(t)
	local := seedInterjectLocalRow(h, "local-busy", "sess-busy", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	first := interjectCall(h, local.ID, "第一条", nil)
	awaitInterjectFrame(t, h)

	_, err := h.svc.Interject(context.Background(), agentToken.UserID,
		agentserver.InterjectInput{SessionID: local.ID, AgentID: agentToken.PublicID, Text: "第二条"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Contains(t, err.Error(), "在途")
	assert.Zero(t, h.instructions.callCount())

	replyResult(t, h, local.ID)
	out := <-first
	require.NoError(t, out.err)
	assert.Equal(t, 1, h.instructions.callCount())
}

// TestInterject_OfflineFailsInFlight 在途插话的代理下线：立即 409
// agent_offline（不等超时），不入队。
func TestInterject_OfflineFailsInFlight(t *testing.T) {
	h := newInterjectHarness(t)
	local := seedInterjectLocalRow(h, "local-drop", "sess-drop", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	done := interjectCall(h, local.ID, "hi", nil)
	awaitInterjectFrame(t, h)
	h.conn.peerClosed()
	require.Eventually(t, func() bool { return !h.svc.Online(agentToken.ID) }, 2*time.Second, 5*time.Millisecond)

	out := <-done
	require.Error(t, out.err)
	assert.Equal(t, 409, statusOfErr(t, out.err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, out.err))
	assert.Zero(t, h.instructions.callCount())
	assert.Zero(t, h.audit.count())
}

// TestInterject_MinimalAssemblyInternal 最小装配（没有 Instructions/Audit）：
// 往返通过后报 internal，不落指令。
func TestInterject_MinimalAssemblyInternal(t *testing.T) {
	h := &interjectHarness{remoteHarness: newRemoteHarness(t), instructions: &fakeInstructions{}, audit: &fakeAudit{}}
	row := model.ClaudeSession{
		ID: "local-min", UserID: agentToken.UserID, APITokenID: "tok-hooks",
		SessionKey: "sess-min", CWD: `C:/work/demo`,
		State: model.ClaudeSessionStateRunning,
	}
	h.repo.seed(row, model.APITokenPurposeHooks)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	done := interjectCall(h, row.ID, "hi", nil)
	awaitInterjectFrame(t, h)
	replyResult(t, h, row.ID)
	out := <-done
	require.Error(t, out.err)
	assert.Equal(t, 500, statusOfErr(t, out.err))
	assert.Equal(t, model.CodeInternal, codeOfErr(t, out.err))
	assert.Zero(t, h.instructions.callCount())
}

// TestInterject_DeletedHookToken409 已删除的 hooks 接入码留下的本机行（Token
// 行查不到 → 用途为空串）：与详情的 enabled=false 一致，插话接口也回 409
// conflict，不发帧、不入队、不审计（票 67 审查）。
// TestInterject_RevokedHookToken409 票 68 收尾审查：撤销 hooks 接入码后，
// 插话接口按 409"没装 hook"处理（TokenPurposeByID 过滤 revoked → 空串 →
// default 分支）。
func TestInterject_RevokedHookToken409(t *testing.T) {
	h := newInterjectHarness(t)
	// 播种本机行，但把 hooks 接入码的用途置空（模拟真实仓储对已撤销
	// TokenPurposeByID 返回空串——过滤逻辑在仓储用例里钉住）。
	row := model.ClaudeSession{
		ID: "local-revoked-token", UserID: agentToken.UserID, APITokenID: "tok-hooks-revoked",
		SessionKey: "sess-revoked-token", CWD: `C:/work/demo`, ProjectName: "demo",
		State: model.ClaudeSessionStateRunning,
	}
	h.repo.seed(row, "")
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	_, err := h.svc.Interject(context.Background(), agentToken.UserID,
		agentserver.InterjectInput{SessionID: row.ID, AgentID: agentToken.PublicID, Text: "hi"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Contains(t, err.Error(), "hook")
	assert.Zero(t, h.instructions.callCount())
	assert.Zero(t, h.audit.count())
	assert.Empty(t, interjectFramesOf(h))
}

// TestInterject_RevokedHookTokenFollowRow409 票 71 端到端重验：页面行是
// 跟随行（view_only=true）时，撤销 hooks 接入码后插话接口按 409“没装
// Hermes 的 hook”处理（ListHookRowsBySessionKey 只回有效接入码的本机行）。
func TestInterject_RevokedHookTokenFollowRow409(t *testing.T) {
	h := newInterjectHarness(t)
	follow := seedFollowRow(h, "row-follow-revoked-token", "sess-follow-revoked-token")
	local := model.ClaudeSession{
		ID: "local-follow-revoked-hook", UserID: agentToken.UserID, APITokenID: "tok-hooks-revoked",
		SessionKey: "sess-follow-revoked-token", CWD: `C:/work/demo`, ProjectName: "demo",
		State: model.ClaudeSessionStateRunning,
	}
	h.repo.seed(local, model.APITokenPurposeHooks)
	h.repo.revoked["tok-hooks-revoked"] = true
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	_, err := h.svc.Interject(context.Background(), agentToken.UserID,
		agentserver.InterjectInput{SessionID: follow.ID, AgentID: agentToken.PublicID, Text: "hi"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Contains(t, err.Error(), "hook")
	assert.Zero(t, h.instructions.callCount())
	assert.Zero(t, h.audit.count())
	assert.Empty(t, interjectFramesOf(h), "拒绝路径不发帧")
}

func TestInterject_DeletedHookToken409(t *testing.T) {
	h := newInterjectHarness(t)
	local := model.ClaudeSession{
		ID: "local-deleted-token", UserID: agentToken.UserID, APITokenID: "tok-deleted",
		SessionKey: "sess-deleted-token", CWD: `C:/work/demo`, ProjectName: "demo",
		State: model.ClaudeSessionStateRunning,
	}
	h.repo.seed(local, model.APITokenPurposeHooks)
	h.repo.purposes["tok-deleted"] = "" // Token 行已删除：用途按仓储原样返回空串
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	instruction, err := h.svc.Interject(context.Background(), agentToken.UserID,
		agentserver.InterjectInput{SessionID: local.ID, AgentID: agentToken.PublicID, Text: "hi"})
	require.Error(t, err)
	assert.Nil(t, instruction)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Contains(t, err.Error(), "hook", "文案与详情的不可插话一致（没有可用的本机 hook）")
	assert.NotContains(t, err.Error(), "直接发消息", "不是已接管的远程对话")
	assert.Zero(t, h.instructions.callCount(), "不入队")
	assert.Zero(t, h.audit.count(), "不写审计")
	assert.Empty(t, interjectFramesOf(h), "不发帧")
}

// TestInterject_InboxResultCreatesDelivered 票 69 的立即送达：代理应答带
// delivered_via=inbox 时走新的已送达建行（CreateWithDelivery 零调用），返回
// 的指令就是已送达形态；审计 Meta 记 delivered_via=inbox。对不上编号的
// inbox 应答照样丢弃（三元匹配零改动）。
func TestInterject_InboxResultCreatesDelivered(t *testing.T) {
	h := newInterjectHarness(t)
	local := seedInterjectLocalRow(h, "local-inbox", "sess-inbox", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	done := interjectCall(h, local.ID, "马上继续", nil)
	awaitInterjectFrame(t, h)

	// 对不上编号的 inbox 应答：丢弃，不建已送达指令（请求编号机制零改动）。
	h.conn.push(agentserver.Frame{
		Type: agentserver.FrameInstructionResult, Seq: 2, SessionRowID: local.ID,
		RequestID: "stale-inbox-id", DeliveredVia: "inbox",
	})
	select {
	case got := <-done:
		t.Fatalf("错配的 inbox 应答不应结束本条请求，实际收到 %+v", got)
	case <-time.After(150 * time.Millisecond):
	}
	assert.Equal(t, 0, h.instructions.deliveredCount(), "错配的 inbox 应答不建行")
	assert.Equal(t, 0, h.instructions.callCount())

	replyResultWith(t, h, 3, local.ID, "inbox", "")
	out := <-done
	require.NoError(t, out.err)
	require.NotNil(t, out.instruction)
	assert.Equal(t, model.InstructionStatusDelivered, out.instruction.Status, "201 直接是已送达形态")
	assert.Equal(t, model.InstructionDeliveredViaInbox, out.instruction.DeliveredVia)

	require.Eventually(t, func() bool { return h.instructions.deliveredCount() == 1 }, time.Second, 5*time.Millisecond)
	call := h.instructions.lastDelivered()
	assert.Equal(t, agentToken.UserID, call.userID)
	assert.Equal(t, local.ID, call.sessionID, "已送达指令仍挂本机行")
	assert.Equal(t, "马上继续", call.body)
	assert.Equal(t, 0, h.instructions.callCount(), "排队建行（CreateWithDelivery）零调用")

	require.Equal(t, 1, h.audit.count())
	entry := h.audit.last()
	assert.Equal(t, "inbox", entry.Meta["delivered_via"])
	_, hasReason := entry.Meta["fallback_reason"]
	assert.False(t, hasReason, "成功路径不带退回原因")
}

// TestInterject_UnknownDeliveredViaFallsBack 未知 delivered_via（非空、非
// inbox）：按空处理，照票 67 排队建行，行为与老代理一致。
func TestInterject_UnknownDeliveredViaFallsBack(t *testing.T) {
	h := newInterjectHarness(t)
	local := seedInterjectLocalRow(h, "local-unknownvia", "sess-unknownvia", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	done := interjectCall(h, local.ID, "照旧排队", nil)
	awaitInterjectFrame(t, h)
	replyResultWith(t, h, 2, local.ID, "hook", "")

	out := <-done
	require.NoError(t, out.err)
	require.NotNil(t, out.instruction)
	assert.Equal(t, model.InstructionStatusQueued, out.instruction.Status)
	assert.Equal(t, 1, h.instructions.callCount(), "未知取值按空处理：照票 67 照旧排队")
	assert.Equal(t, 0, h.instructions.deliveredCount())
}

// TestInterject_HookOnlyDuringHold 票 69 的 hook_only 计算：本机行值守挂起
// 中（followup_until 晚于当前时刻）帧带 hook_only=true，代理只走 hook 通道；
// 到期后缺省假。挂起中的回退（代理回空 delivered_via + hook_only 原因）照
// 票 67 建排队指令。
func TestInterject_HookOnlyDuringHold(t *testing.T) {
	h := newInterjectHarness(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	held := seedHoldLocalRow(h, "local-hold", "sess-hold", now.Add(10*time.Minute))
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	done := interjectCall(h, held.ID, "挂起中的留话", nil)
	frame := awaitInterjectFrame(t, h)
	assert.True(t, frame.HookOnly, "值守挂起中：帧带 hook_only=true")
	replyResultWith(t, h, 2, held.ID, "", "hook_only")
	out := <-done
	require.NoError(t, out.err)
	require.NotNil(t, out.instruction)
	assert.Equal(t, model.InstructionStatusQueued, out.instruction.Status, "hook_only 的回退照票 67 排队")
	assert.Equal(t, 1, h.instructions.callCount())
	assert.Equal(t, 0, h.instructions.deliveredCount())
	assert.Equal(t, "hook_only", h.audit.last().Meta["fallback_reason"])

	// followup_until 已到期：hook_only 缺省假，回空应答照旧排队。第二次交换
	// 的应答用 seq 3；帧取快照里最新的一帧（awaitInterjectFrame 返回第一帧）。
	expired := seedHoldLocalRow(h, "local-hold-expired", "sess-hold-expired", now.Add(-time.Minute))
	done = interjectCall(h, expired.ID, "挂起已过", nil)
	require.Eventually(t, func() bool { return len(interjectFramesOf(h)) == 2 }, 2*time.Second, 5*time.Millisecond)
	frame = interjectFramesOf(h)[1]
	assert.False(t, frame.HookOnly, "followup_until 已到期：hook_only 缺省假")
	replyResultWith(t, h, 3, expired.ID, "", "")
	out = <-done
	require.NoError(t, out.err)
	assert.Equal(t, model.InstructionStatusQueued, out.instruction.Status)
}

// TestInterject_FallbackReasonInAuditMeta 代理给了退回原因时原样进审计 Meta
// （服务器不校验、不解释语义）；成功路径不带这个键。
func TestInterject_FallbackReasonInAuditMeta(t *testing.T) {
	h := newInterjectHarness(t)
	local := seedInterjectLocalRow(h, "local-reason", "sess-reason", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	done := interjectCall(h, local.ID, "退回排队", nil)
	awaitInterjectFrame(t, h)
	replyResultWith(t, h, 2, local.ID, "", "no_inbox")

	out := <-done
	require.NoError(t, out.err)
	require.Equal(t, 1, h.audit.count())
	entry := h.audit.last()
	assert.Equal(t, "no_inbox", entry.Meta["fallback_reason"], "退回原因原样进审计 Meta")
	_, hasVia := entry.Meta["delivered_via"]
	assert.False(t, hasVia, "退回路径不带 delivered_via 键")
	assert.Equal(t, 1, h.instructions.callCount())
}
