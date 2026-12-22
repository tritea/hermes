// 统一发话（票 73）的服务器侧用例：按对话的“谁在驱动”选路、每路只用对应
// 那份签名信封、另一份不进帧；local_session_id 绑定、在途互斥、缺网页行、
// 错误码映射与老代理回退。全部用内存假依赖，不碰网络与数据库。
package agentserver_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// fakeConversations 是 ConversationReader 的假实现：按请求行 ID 取预置的对话
// 读取模型（与 services/sessions.Service.ConversationOf 同形）。
type fakeConversations struct {
	mu    sync.Mutex
	byRow map[string]*model.ConversationView
	err   error
}

func newFakeConversations() *fakeConversations {
	return &fakeConversations{byRow: map[string]*model.ConversationView{}}
}

func (f *fakeConversations) put(rowID string, conv *model.ConversationView) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byRow[rowID] = conv
}

func (f *fakeConversations) ConversationOf(_ context.Context, userID, rowID string) (*model.ConversationView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	conv, ok := f.byRow[rowID]
	if !ok || userID != agentToken.UserID || conv == nil {
		return nil, services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
	}
	return conv, nil
}

// sayHarness 在插话宿主上补对话读取假实现。
type sayHarness struct {
	*interjectHarness
	conversations *fakeConversations
}

func newSayHarness(t *testing.T) *sayHarness {
	t.Helper()
	repo := newFakeSessionRepo()
	repo.purposes[agentToken.ID] = model.APITokenPurposeAgent
	tok := agentToken
	tokens := &fakeTokens{byPlain: map[string]model.APIToken{}}
	store := &fakeStore{seqs: map[string]int64{}}
	feed := &fakeFeed{}
	ins := &fakeInstructions{}
	aud := &fakeAudit{}
	convs := newFakeConversations()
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
		Conversations:    convs,
	})
	return &sayHarness{
		interjectHarness: &interjectHarness{
			remoteHarness: &remoteHarness{
				harness: &harness{svc: svc, conn: newFakeConn(), tokens: tokens, store: store, feed: feed},
				repo:    repo,
			},
			instructions: ins,
			audit:        aud,
		},
		conversations: convs,
	}
}

// sayConv 拼一份对话读取模型；agentID 为空传 ""，online 由用例给。
func sayConv(webID, localID, state, agentID string, online bool) *model.ConversationView {
	return &model.ConversationView{
		ID:             webID,
		SessionKey:     "sess-say",
		CWD:            `C:/work/demo`,
		ProjectName:    "demo",
		AgentID:        agentID,
		WebSessionID:   webID,
		LocalSessionID: localID,
		Driver:         model.DriverView{State: state, AgentOnline: online},
	}
}

// seedSayWebRow 播种一条代理用途的网页行。
func seedSayWebRow(h *sayHarness, id, sessionKey, cwd, state string) model.ClaudeSession {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	row := model.ClaudeSession{
		ID: id, UserID: agentToken.UserID, APITokenID: agentToken.ID,
		SessionKey: sessionKey, CWD: cwd, ProjectName: "demo",
		State: state, FirstSeenAt: now, CreatedAt: now,
	}
	h.repo.seed(row, model.APITokenPurposeAgent)
	return row
}

// sayAuth 构造一份形状完整的签名信封（服务器只验形状）。
func sayAuth(deviceID string) *agentserver.CommandAuth {
	return &agentserver.CommandAuth{DeviceID: deviceID, TS: 1, Nonce: "n-" + deviceID, Sig: "s-" + deviceID}
}

// sayOutcome 是一次 Say 调用的结果（goroutine 里不能 require）。
type sayOutcome struct {
	res *agentserver.SayResult
	err error
}

// sayCall 在后台发起一次统一发话，返回取结果的通道。
func sayCall(h *sayHarness, in agentserver.SayInput) <-chan sayOutcome {
	out := make(chan sayOutcome, 1)
	go func() {
		res, err := h.svc.Say(context.Background(), agentToken.UserID, in)
		out <- sayOutcome{res: res, err: err}
	}()
	return out
}

// saySync 同步发起一次统一发话（网页路径与错误路径不等待代理应答）。
func saySync(h *sayHarness, in agentserver.SayInput) (*agentserver.SayResult, error) {
	return h.svc.Say(context.Background(), agentToken.UserID, in)
}

// sayFramesOf 取快照里指定类型的帧。
func sayFramesOf(h *sayHarness, typ string) []agentserver.Frame {
	out := []agentserver.Frame{}
	for _, f := range h.conn.snapshot() {
		if f.Type == typ {
			out = append(out, f)
		}
	}
	return out
}

// awaitSayFrame 等到代理连接上出现指定类型的帧并返回最后一帧。
func awaitSayFrame(t *testing.T, h *sayHarness, typ string) agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		return len(sayFramesOf(h, typ)) > 0
	}, 2*time.Second, 5*time.Millisecond, "应下发 %s 帧", typ)
	frames := sayFramesOf(h, typ)
	return frames[len(frames)-1]
}

// TestSay_WebRunningDirectUsesSendAuth 网页行在线在跑 → message.send 直写
// 网页行：帧的 Auth 是 send_auth，interject_auth 不进帧；route=web_direct，
// 回应不带 instruction。
func TestSay_WebRunningDirectUsesSendAuth(t *testing.T) {
	h := newSayHarness(t)
	web := seedSayWebRow(h, "web-running", "sess-say", `C:/work/demo`, model.ClaudeSessionStateRunning)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(web.ID, sayConv(web.ID, "local-other", model.ConversationDriverWebRunning, agentToken.PublicID, true))

	sendAuth := sayAuth("dev-send")
	interjectAuth := sayAuth("dev-interject")
	res, err := saySync(h, agentserver.SayInput{
		SessionID: web.ID, Text: "  帮我看日志  ",
		SendAuth: sendAuth, InterjectAuth: interjectAuth,
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, model.SayRouteWebDirect, res.Route)
	assert.Nil(t, res.Instruction)

	frame := awaitSayFrame(t, h, agentserver.FrameMessageSend)
	assert.Equal(t, web.ID, frame.SessionRowID, "帧挂网页行")
	assert.Equal(t, "sess-say", frame.ClaudeSessionID)
	assert.Equal(t, `C:/work/demo`, frame.Cwd)
	assert.Equal(t, "帮我看日志", frame.Text, "正文首尾已 trim")
	assert.Equal(t, sendAuth, frame.Auth, "网页路径只用 send_auth")
	assert.NotEqual(t, interjectAuth, frame.Auth, "interject_auth 不进帧")
	assert.Empty(t, sayFramesOf(h, agentserver.FrameInstructionInterject), "网页路径不发插话帧")
	assert.Zero(t, h.audit.count(), "网页路径不写服务器审计")
}

// TestSay_NoneAutoResumeUsesSendAuth 都没在跑 + 有网页行 → message.send
// （代理无存活进程时自动续开）：route=web_resume，同样只用 send_auth。
func TestSay_NoneAutoResumeUsesSendAuth(t *testing.T) {
	h := newSayHarness(t)
	web := seedSayWebRow(h, "web-idle", "sess-say", `C:/work/demo`, model.ClaudeSessionStateIdle)
	web.Model = "sonnet"
	web.Effort = "high"
	h.repo.seed(web, model.APITokenPurposeAgent)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(web.ID, sayConv(web.ID, "", model.ConversationDriverNone, agentToken.PublicID, true))

	sendAuth := sayAuth("dev-send")
	interjectAuth := sayAuth("dev-interject")
	res, err := saySync(h, agentserver.SayInput{
		SessionID: web.ID, Text: "接着跑", Model: "sonnet", Effort: "high",
		SendAuth: sendAuth, InterjectAuth: interjectAuth,
	})
	require.NoError(t, err)
	assert.Equal(t, model.SayRouteWebResume, res.Route)
	assert.Nil(t, res.Instruction)

	frame := awaitSayFrame(t, h, agentserver.FrameMessageSend)
	assert.Equal(t, web.ID, frame.SessionRowID)
	assert.Equal(t, "接着跑", frame.Text)
	assert.Equal(t, "sonnet", frame.Model)
	assert.Equal(t, "high", frame.Effort)
	assert.Equal(t, sendAuth, frame.Auth, "网页续开只用 send_auth")
	assert.NotEqual(t, interjectAuth, frame.Auth)
	assert.Empty(t, sayFramesOf(h, agentserver.FrameInstructionInterject))
}

// TestSay_LocalRunningInboxRoute 电脑在跑且代理回 delivered_via=inbox →
// route=inbox，指令已送达形态，审计记录 delivered_via=inbox；帧只用
// interject_auth（send_auth 不进帧），且显式 local_session_id 相等。
func TestSay_LocalRunningInboxRoute(t *testing.T) {
	h := newSayHarness(t)
	local := seedInterjectLocalRow(h.interjectHarness, "local-say-inbox", "sess-say-inbox", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(local.ID, sayConv("", local.ID, model.ConversationDriverLocalRunning, agentToken.PublicID, true))

	sendAuth := sayAuth("dev-send")
	interjectAuth := sayAuth("dev-interject")
	// 页面行与规范行可以是任一成员行；这里传本机行，显式带 local_session_id。
	out := sayCall(h, agentserver.SayInput{
		SessionID: local.ID, Text: "  马上继续  ", LocalSessionID: local.ID,
		SendAuth: sendAuth, InterjectAuth: interjectAuth,
	})
	frame := awaitSayFrame(t, h, agentserver.FrameInstructionInterject)
	assert.Equal(t, local.ID, frame.SessionRowID, "插话帧挂本机行")
	assert.Equal(t, "sess-say-inbox", frame.ClaudeSessionID)
	assert.Equal(t, "马上继续", frame.Text)
	assert.False(t, frame.HookOnly, "电脑在跑（非值守挂起）：hook_only=false")
	assert.Equal(t, interjectAuth, frame.Auth, "指令路径只用 interject_auth")
	assert.NotEqual(t, sendAuth, frame.Auth, "send_auth 不进插话帧")
	assert.Empty(t, sayFramesOf(h, agentserver.FrameMessageSend), "指令路径不发 message.send")

	replyResultWith(t, h.interjectHarness, 2, local.ID, "inbox", "")
	got := <-out
	require.NoError(t, got.err)
	require.NotNil(t, got.res)
	assert.Equal(t, model.SayRouteInbox, got.res.Route)
	require.NotNil(t, got.res.Instruction)
	assert.Equal(t, model.InstructionStatusDelivered, got.res.Instruction.Status)
	assert.Equal(t, model.InstructionDeliveredViaInbox, got.res.Instruction.DeliveredVia)

	assert.Equal(t, 1, h.instructions.deliveredCount(), "已送达建行")
	assert.Equal(t, 0, h.instructions.callCount(), "不建排队指令")
	assert.Equal(t, local.ID, h.instructions.lastDelivered().sessionID, "指令挂本机行")
	require.Equal(t, 1, h.audit.count(), "审计一条 instruction.created")
	entry := h.audit.last()
	assert.Equal(t, model.AuditInstructionCreated, entry.Action)
	assert.Equal(t, local.ID, entry.TargetID)
	assert.Equal(t, "interject", entry.Meta["via"])
	assert.Equal(t, "inbox", entry.Meta["delivered_via"])
}

// TestSay_LocalRunningFallbackQueued 电脑在跑但代理回退（回执不带
// delivered_via）→ route=queued，指令排队 on_stop；不带 local_session_id 时
// 服务器用 ConversationOf 解析出的本机行。
func TestSay_LocalRunningFallbackQueued(t *testing.T) {
	h := newSayHarness(t)
	local := seedInterjectLocalRow(h.interjectHarness, "local-say-queued", "sess-say-queued", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(local.ID, sayConv("", local.ID, model.ConversationDriverLocalRunning, agentToken.PublicID, true))

	interjectAuth := sayAuth("dev-interject")
	out := sayCall(h, agentserver.SayInput{
		SessionID: local.ID, Text: "排队做", InterjectAuth: interjectAuth,
	})
	frame := awaitSayFrame(t, h, agentserver.FrameInstructionInterject)
	assert.Equal(t, local.ID, frame.SessionRowID)
	assert.Equal(t, interjectAuth, frame.Auth)
	replyResultWith(t, h.interjectHarness, 2, local.ID, "", "no_inbox")

	got := <-out
	require.NoError(t, got.err)
	assert.Equal(t, model.SayRouteQueued, got.res.Route)
	require.NotNil(t, got.res.Instruction)
	assert.Equal(t, model.InstructionStatusQueued, got.res.Instruction.Status)
	assert.True(t, got.res.Instruction.OnStop)
	assert.False(t, got.res.Instruction.OnPrompt)
	assert.Equal(t, 1, h.instructions.callCount())
	assert.Equal(t, 0, h.instructions.deliveredCount())
	assert.Equal(t, local.ID, h.instructions.lastCall().sessionID)
	require.Equal(t, 1, h.audit.count())
	assert.Equal(t, "no_inbox", h.audit.last().Meta["fallback_reason"])
}

// TestSay_LocalWaitingHookOnlyQueued 值守挂起中：帧带 hook_only=true（沿用
// FollowupUntil 判定），route=queued；若代理意外回了 delivered_via=inbox
// 仍按返回指令给 route=inbox。两种情况帧的 Auth 都是 interject_auth。
func TestSay_LocalWaitingHookOnlyQueued(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name         string
		deliveredVia string
		fallback     string
		wantRoute    string
		wantStatus   string
	}{
		{name: "hook_only 回退排队", deliveredVia: "", fallback: "hook_only",
			wantRoute: model.SayRouteQueued, wantStatus: model.InstructionStatusQueued},
		{name: "意外 inbox 仍按指令给 inbox", deliveredVia: "inbox", fallback: "",
			wantRoute: model.SayRouteInbox, wantStatus: model.InstructionStatusDelivered},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newSayHarness(t)
			held := seedHoldLocalRow(h.interjectHarness, "local-say-hold", "sess-say-hold", now.Add(10*time.Minute))
			h.connect(t)
			h.announce(t, `C:/work/demo`)
			h.conversations.put(held.ID, sayConv("", held.ID, model.ConversationDriverLocalWaiting, agentToken.PublicID, true))

			interjectAuth := sayAuth("dev-interject")
			out := sayCall(h, agentserver.SayInput{
				SessionID: held.ID, Text: "挂起中的话", LocalSessionID: held.ID,
				InterjectAuth: interjectAuth,
			})
			frame := awaitSayFrame(t, h, agentserver.FrameInstructionInterject)
			assert.True(t, frame.HookOnly, "值守挂起中：帧带 hook_only=true")
			assert.Equal(t, held.ID, frame.SessionRowID)
			assert.Equal(t, interjectAuth, frame.Auth, "挂起中帧的签名仍是 interject_auth")
			replyResultWith(t, h.interjectHarness, 2, held.ID, tc.deliveredVia, tc.fallback)

			got := <-out
			require.NoError(t, got.err)
			assert.Equal(t, tc.wantRoute, got.res.Route)
			require.NotNil(t, got.res.Instruction)
			assert.Equal(t, tc.wantStatus, got.res.Instruction.Status)
		})
	}
}

// TestSay_LocalRunningWithoutLocalRowFallsToWebResume 没有本机行（只由 60 秒
// 内 local_window 推断的 local_running）→ 走 web_resume：向网页行发
// message.send、用 send_auth，不发插话帧。
func TestSay_LocalRunningWithoutLocalRowFallsToWebResume(t *testing.T) {
	h := newSayHarness(t)
	web := seedSayWebRow(h, "web-inferred", "sess-say", `C:/work/demo`, model.ClaudeSessionStateIdle)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(web.ID, sayConv(web.ID, "", model.ConversationDriverLocalRunning, agentToken.PublicID, true))

	sendAuth := sayAuth("dev-send")
	interjectAuth := sayAuth("dev-interject")
	res, err := saySync(h, agentserver.SayInput{
		SessionID: web.ID, Text: "网页接着跑",
		SendAuth: sendAuth, InterjectAuth: interjectAuth,
	})
	require.NoError(t, err)
	assert.Equal(t, model.SayRouteWebResume, res.Route)
	assert.Nil(t, res.Instruction)

	frame := awaitSayFrame(t, h, agentserver.FrameMessageSend)
	assert.Equal(t, web.ID, frame.SessionRowID)
	assert.Equal(t, sendAuth, frame.Auth, "网页续开只用 send_auth")
	assert.NotEqual(t, interjectAuth, frame.Auth)
	assert.Empty(t, sayFramesOf(h, agentserver.FrameInstructionInterject))
}

// TestSay_NoAgent409 没有覆盖目录的助手（agent_id 为空）：409 conflict，
// 文案同前端 chatConversation.noAgent；不发帧。
func TestSay_NoAgent409(t *testing.T) {
	h := newSayHarness(t)
	web := seedSayWebRow(h, "web-noagent", "sess-say", `C:/work/demo`, model.ClaudeSessionStateIdle)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(web.ID, sayConv(web.ID, "", model.ConversationDriverNone, "", false))

	_, err := saySync(h, agentserver.SayInput{SessionID: web.ID, Text: "hi"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Contains(t, err.Error(), "远程助手的允许范围", "文案同 chatConversation.noAgent")
	assert.Empty(t, sayFramesOf(h, agentserver.FrameMessageSend))
	assert.Empty(t, sayFramesOf(h, agentserver.FrameInstructionInterject))
}

// TestSay_AgentOffline409 代理离线：409 agent_offline，不发帧、不入队。
func TestSay_AgentOffline409(t *testing.T) {
	h := newSayHarness(t)
	web := seedSayWebRow(h, "web-offline", "sess-say", `C:/work/demo`, model.ClaudeSessionStateIdle)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(web.ID, sayConv(web.ID, "", model.ConversationDriverNone, agentToken.PublicID, false))

	_, err := saySync(h, agentserver.SayInput{SessionID: web.ID, Text: "hi"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err))
	assert.Empty(t, sayFramesOf(h, agentserver.FrameMessageSend))
	assert.Empty(t, sayFramesOf(h, agentserver.FrameInstructionInterject))
}

// TestSay_EmptyText400 正文为空/全空白/超 9000 字符：400 validation_failed；
// 校验先于对话读取（未知行也回 400）。
func TestSay_EmptyText400(t *testing.T) {
	h := newSayHarness(t)
	for _, text := range []string{"", "   ", strings.Repeat("字", 9001)} {
		_, err := saySync(h, agentserver.SayInput{SessionID: "missing-row", Text: text})
		require.Error(t, err)
		assert.Equal(t, 400, statusOfErr(t, err))
		assert.Equal(t, model.CodeValidationFailed, codeOfErr(t, err))
	}
}

// TestSay_BadAuthShape400 任意一份提供的签名信封缺字段：400
// validation_failed（字段名 auth.*）；即使那一份在所选路线上不进帧也验形状。
func TestSay_BadAuthShape400(t *testing.T) {
	h := newSayHarness(t)
	web := seedSayWebRow(h, "web-badauth", "sess-say", `C:/work/demo`, model.ClaudeSessionStateRunning)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(web.ID, sayConv(web.ID, "", model.ConversationDriverWebRunning, agentToken.PublicID, true))

	badAuths := []*agentserver.CommandAuth{
		{DeviceID: "dev", TS: 1, Nonce: "n"},           // 缺 sig
		{DeviceID: "", TS: 1, Nonce: "n", Sig: "s"},    // 缺 device_id
		{DeviceID: "dev", TS: 0, Nonce: "n", Sig: "s"}, // ts 非正
		{DeviceID: "dev", TS: 1, Nonce: "", Sig: "s"},  // 缺 nonce
	}
	valid := sayAuth("dev-valid")
	for i, bad := range badAuths {
		// send_auth 坏：网页路径直接 400。
		_, err := saySync(h, agentserver.SayInput{SessionID: web.ID, Text: "hi", SendAuth: bad})
		require.Error(t, err, "send_auth 第 %d 种坏形状", i)
		assert.Equal(t, 400, statusOfErr(t, err))
		assert.Equal(t, model.CodeValidationFailed, codeOfErr(t, err))
		assert.Contains(t, err.Error(), "请求参数不合法")

		// interject_auth 坏：网页路径不进帧，但仍验形状 → 400。
		_, err = saySync(h, agentserver.SayInput{SessionID: web.ID, Text: "hi", SendAuth: valid, InterjectAuth: bad})
		require.Error(t, err, "interject_auth 第 %d 种坏形状", i)
		assert.Equal(t, 400, statusOfErr(t, err))
		assert.Equal(t, model.CodeValidationFailed, codeOfErr(t, err))
	}
	var e *services.Error
	_, err := saySync(h, agentserver.SayInput{SessionID: web.ID, Text: "hi",
		SendAuth: &agentserver.CommandAuth{DeviceID: "dev", TS: 1, Nonce: "n"}})
	require.ErrorAs(t, err, &e)
	require.NotEmpty(t, e.Details)
	assert.Equal(t, "auth.sig", e.Details[0].Field, "沿用 auth.* 字段名")
	assert.Empty(t, sayFramesOf(h, agentserver.FrameMessageSend), "校验失败不发帧")
}

// TestSay_LocalSessionIDMismatch409 选到指令路径时请求带的 local_session_id
// 与对话解析出的本机行不等：409 conflict（请重新发送），不发帧、不入队。
func TestSay_LocalSessionIDMismatch409(t *testing.T) {
	h := newSayHarness(t)
	local := seedInterjectLocalRow(h.interjectHarness, "local-say-current", "sess-say-mismatch", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(local.ID, sayConv("", local.ID, model.ConversationDriverLocalRunning, agentToken.PublicID, true))

	_, err := saySync(h, agentserver.SayInput{
		SessionID: local.ID, Text: "hi", LocalSessionID: "local-say-stale",
		InterjectAuth: sayAuth("dev-interject"),
	})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Contains(t, err.Error(), "刚更新过")
	assert.Empty(t, sayFramesOf(h, agentserver.FrameInstructionInterject))
	assert.Zero(t, h.instructions.callCount())
	assert.Zero(t, h.audit.count())
}

// TestSay_WebRouteNeedsWebRow409 需要网页行的路径却没有网页行：409 conflict，
// 不发帧。覆盖 none / web_running / local_running（无本机行）三种分支。
func TestSay_WebRouteNeedsWebRow409(t *testing.T) {
	cases := []struct {
		name  string
		state string
	}{
		{name: "none 无网页行", state: model.ConversationDriverNone},
		{name: "web_running 无网页行", state: model.ConversationDriverWebRunning},
		{name: "local_running 无本机行也无网页行", state: model.ConversationDriverLocalRunning},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newSayHarness(t)
			h.connect(t)
			h.announce(t, `C:/work/demo`)
			h.conversations.put("row-1", sayConv("", "", tc.state, agentToken.PublicID, true))

			_, err := saySync(h, agentserver.SayInput{SessionID: "row-1", Text: "hi", SendAuth: sayAuth("dev-send")})
			require.Error(t, err)
			assert.Equal(t, 409, statusOfErr(t, err))
			assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
			assert.Empty(t, sayFramesOf(h, agentserver.FrameMessageSend))
			assert.Empty(t, sayFramesOf(h, agentserver.FrameInstructionInterject))
		})
	}
}

// TestSay_InFlightInstruction409 指令路径沿用同本机行的在途互斥：第二条
// 409 conflict（文案同 interjectInFlightMsg），第一条仍可走通。
func TestSay_InFlightInstruction409(t *testing.T) {
	h := newSayHarness(t)
	local := seedInterjectLocalRow(h.interjectHarness, "local-say-busy", "sess-say-busy", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(local.ID, sayConv("", local.ID, model.ConversationDriverLocalRunning, agentToken.PublicID, true))

	first := sayCall(h, agentserver.SayInput{SessionID: local.ID, Text: "第一条", LocalSessionID: local.ID})
	awaitSayFrame(t, h, agentserver.FrameInstructionInterject)

	_, err := saySync(h, agentserver.SayInput{SessionID: local.ID, Text: "第二条", LocalSessionID: local.ID})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Contains(t, err.Error(), "在途")
	assert.Equal(t, 1, len(sayFramesOf(h, agentserver.FrameInstructionInterject)), "在途互斥不发第二帧")

	replyResultWith(t, h.interjectHarness, 2, local.ID, "inbox", "")
	got := <-first
	require.NoError(t, got.err)
	assert.Equal(t, model.SayRouteInbox, got.res.Route)
	assert.Equal(t, 1, h.instructions.deliveredCount())
}

// TestSay_ModelMismatch409 网页路径请求带 model/effort 与网页行当前值不一致
// （沿用 SendMessage 的 409 预检）：409 conflict，不发帧。
func TestSay_ModelMismatch409(t *testing.T) {
	h := newSayHarness(t)
	web := seedSayWebRow(h, "web-model", "sess-say", `C:/work/demo`, model.ClaudeSessionStateIdle)
	web.Model = "sonnet"
	web.Effort = "high"
	h.repo.seed(web, model.APITokenPurposeAgent)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(web.ID, sayConv(web.ID, "", model.ConversationDriverNone, agentToken.PublicID, true))

	for _, in := range []agentserver.SayInput{
		{SessionID: web.ID, Text: "hi", Model: "opus"},
		{SessionID: web.ID, Text: "hi", Effort: "low"},
	} {
		_, err := saySync(h, in)
		require.Error(t, err)
		assert.Equal(t, 409, statusOfErr(t, err))
		assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
		assert.Contains(t, err.Error(), "模型刚切换过")
	}
	assert.Empty(t, sayFramesOf(h, agentserver.FrameMessageSend), "预检失败不发帧")
}

// TestSay_GateReject 指令路径代理回错误帧：按既有 InterjectRejectError 映射
// （403 forbidden / 409 conflict / 429 rate_limited），不入队、不写服务器审计。
func TestSay_GateReject(t *testing.T) {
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
		{"代理节流", agentserver.AgentRejectRateLimited, 429, model.CodeRateLimited},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newSayHarness(t)
			local := seedInterjectLocalRow(h.interjectHarness, "local-say-gate", "sess-say-gate", `C:/work/demo`)
			h.connect(t)
			h.announce(t, `C:/work/demo`)
			h.conversations.put(local.ID, sayConv("", local.ID, model.ConversationDriverLocalRunning, agentToken.PublicID, true))

			out := sayCall(h, agentserver.SayInput{SessionID: local.ID, Text: "hi", InterjectAuth: sayAuth("dev-interject")})
			awaitSayFrame(t, h, agentserver.FrameInstructionInterject)
			replyError(t, h.interjectHarness, local.ID, tc.code)
			got := <-out
			require.Error(t, got.err)
			assert.Nil(t, got.res)
			assert.Equal(t, tc.wantStatus, statusOfErr(t, got.err))
			assert.Equal(t, tc.wantCode, codeOfErr(t, got.err))
			assert.Zero(t, h.instructions.callCount(), "未通过电脑验证不入队")
			assert.Zero(t, h.audit.count(), "未通过电脑验证不写审计")
		})
	}
}

// TestSay_Timeout504 代理在线但不回应：504 agent_offline（文案同插话），
// 不入队、不审计。
func TestSay_Timeout504(t *testing.T) {
	h := newSayHarness(t)
	local := seedInterjectLocalRow(h.interjectHarness, "local-say-timeout", "sess-say-timeout", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(local.ID, sayConv("", local.ID, model.ConversationDriverLocalRunning, agentToken.PublicID, true))

	out := <-sayCall(h, agentserver.SayInput{SessionID: local.ID, Text: "hi"})
	require.Error(t, out.err)
	assert.Equal(t, 504, statusOfErr(t, out.err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, out.err))
	assert.Contains(t, out.err.Error(), "电脑没有回应")
	assert.Zero(t, h.instructions.callCount())
	assert.Zero(t, h.audit.count())
}

// TestSay_OldAgentFallbackQueued 老代理的 instruction.result 不带
// delivered_via → 服务器按空处理建排队指令，route=queued。
func TestSay_OldAgentFallbackQueued(t *testing.T) {
	h := newSayHarness(t)
	local := seedInterjectLocalRow(h.interjectHarness, "local-say-old", "sess-say-old", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(local.ID, sayConv("", local.ID, model.ConversationDriverLocalRunning, agentToken.PublicID, true))

	out := sayCall(h, agentserver.SayInput{SessionID: local.ID, Text: "老代理照旧排队"})
	awaitSayFrame(t, h, agentserver.FrameInstructionInterject)
	// replyResult 不带 delivered_via（老代理线上的指令回执形态）。
	replyResult(t, h.interjectHarness, local.ID)

	got := <-out
	require.NoError(t, got.err)
	assert.Equal(t, model.SayRouteQueued, got.res.Route)
	require.NotNil(t, got.res.Instruction)
	assert.Equal(t, model.InstructionStatusQueued, got.res.Instruction.Status)
	assert.True(t, got.res.Instruction.OnStop)
	assert.Equal(t, 1, h.instructions.callCount(), "老代理回退排队建行")
	assert.Equal(t, 0, h.instructions.deliveredCount())
}

// TestSay_ConversationNotFound404 ConversationOf 的 404 透传（不泄露存在性）。
func TestSay_ConversationNotFound404(t *testing.T) {
	h := newSayHarness(t)
	_, err := saySync(h, agentserver.SayInput{SessionID: "no-such-row", Text: "hi"})
	require.Error(t, err)
	assert.Equal(t, 404, statusOfErr(t, err))
	assert.Equal(t, model.CodeNotFound, codeOfErr(t, err))
}

// TestSay_BadModelSyntax400 model/effort 语法错：400 validation_failed，
// 先于对话读取（未知行也回 400）。
func TestSay_BadModelSyntax400(t *testing.T) {
	h := newSayHarness(t)
	_, err := saySync(h, agentserver.SayInput{SessionID: "missing-row", Text: "hi", Model: "bad model!"})
	require.Error(t, err)
	assert.Equal(t, 400, statusOfErr(t, err))
	assert.Equal(t, model.CodeValidationFailed, codeOfErr(t, err))

	_, err = saySync(h, agentserver.SayInput{SessionID: "missing-row", Text: "hi", Effort: "extreme"})
	require.Error(t, err)
	assert.Equal(t, 400, statusOfErr(t, err))
	assert.Equal(t, model.CodeValidationFailed, codeOfErr(t, err))
}

// TestSay_MissingConversationsInternal 最小装配（没有 ConversationReader）：
// 校验通过后报 500 internal，不发帧。
func TestSay_MissingConversationsInternal(t *testing.T) {
	h := newHarness(t)
	_, err := h.svc.Say(context.Background(), agentToken.UserID, agentserver.SayInput{
		SessionID: "row-1", Text: "hi",
	})
	require.Error(t, err)
	assert.Equal(t, 500, statusOfErr(t, err))
	assert.Equal(t, model.CodeInternal, codeOfErr(t, err))
}

// TestSay_SharesInFlightMutexWithInterject 统一发话与旧插话接口在同一本机行
// 上共用 pendingInterjects 互斥：Say 的指令在途时直接调 Interject 返回在途
// 409；Say 仍可正常收到应答走通。
func TestSay_SharesInFlightMutexWithInterject(t *testing.T) {
	h := newSayHarness(t)
	local := seedInterjectLocalRow(h.interjectHarness, "local-say-shared", "sess-say-shared", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(local.ID, sayConv("", local.ID, model.ConversationDriverLocalRunning, agentToken.PublicID, true))

	out := sayCall(h, agentserver.SayInput{SessionID: local.ID, Text: "统一发话在途", LocalSessionID: local.ID})
	awaitSayFrame(t, h, agentserver.FrameInstructionInterject)

	// 旧插话接口直接打同一本机行：被共用互斥挡下（409 在途）。
	instruction, err := h.svc.Interject(context.Background(), agentToken.UserID, agentserver.InterjectInput{
		SessionID: local.ID, AgentID: agentToken.PublicID, Text: "旧插话接口",
	})
	require.Error(t, err)
	assert.Nil(t, instruction)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Contains(t, err.Error(), "在途")
	assert.Equal(t, 1, len(sayFramesOf(h, agentserver.FrameInstructionInterject)), "互斥拒绝不发第二帧")

	replyResultWith(t, h.interjectHarness, 2, local.ID, "inbox", "")
	got := <-out
	require.NoError(t, got.err)
	assert.Equal(t, model.SayRouteInbox, got.res.Route)
	assert.Equal(t, 1, h.instructions.deliveredCount())
}

// TestSay_UnknownDriverStateFallsToWebResume 未知 driver.state（防御）走默认
// 分支 web_resume：向网页行发 message.send、用 send_auth，不发插话帧。
func TestSay_UnknownDriverStateFallsToWebResume(t *testing.T) {
	h := newSayHarness(t)
	web := seedSayWebRow(h, "web-unknown-state", "sess-say", `C:/work/demo`, model.ClaudeSessionStateIdle)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(web.ID, sayConv(web.ID, "", "some_future_state", agentToken.PublicID, true))

	sendAuth := sayAuth("dev-send")
	interjectAuth := sayAuth("dev-interject")
	res, err := saySync(h, agentserver.SayInput{
		SessionID: web.ID, Text: "未知状态按网页续开",
		SendAuth: sendAuth, InterjectAuth: interjectAuth,
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, model.SayRouteWebResume, res.Route)
	assert.Nil(t, res.Instruction)

	frame := awaitSayFrame(t, h, agentserver.FrameMessageSend)
	assert.Equal(t, web.ID, frame.SessionRowID)
	assert.Equal(t, "未知状态按网页续开", frame.Text)
	assert.Equal(t, sendAuth, frame.Auth, "网页续开只用 send_auth")
	assert.NotEqual(t, interjectAuth, frame.Auth)
	assert.Empty(t, sayFramesOf(h, agentserver.FrameInstructionInterject))
}

// TestSay_InstructionPathBadSendAuth400 指令路径下形状不全的 send_auth
// （即使该路线不进帧）也返回 400 validation_failed，不发帧、不入队。
func TestSay_InstructionPathBadSendAuth400(t *testing.T) {
	h := newSayHarness(t)
	local := seedInterjectLocalRow(h.interjectHarness, "local-say-badsend", "sess-say-badsend", `C:/work/demo`)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.conversations.put(local.ID, sayConv("", local.ID, model.ConversationDriverLocalRunning, agentToken.PublicID, true))

	_, err := saySync(h, agentserver.SayInput{
		SessionID: local.ID, Text: "hi", LocalSessionID: local.ID,
		SendAuth:      &agentserver.CommandAuth{DeviceID: "dev-send", TS: 1},
		InterjectAuth: sayAuth("dev-interject"),
	})
	require.Error(t, err)
	assert.Equal(t, 400, statusOfErr(t, err))
	assert.Equal(t, model.CodeValidationFailed, codeOfErr(t, err))
	assert.Empty(t, sayFramesOf(h, agentserver.FrameInstructionInterject), "校验失败不发帧")
	assert.Empty(t, sayFramesOf(h, agentserver.FrameMessageSend))
	assert.Zero(t, h.instructions.callCount())
	assert.Zero(t, h.audit.count())
}
