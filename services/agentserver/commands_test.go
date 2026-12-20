// 指令通道的业务处理用例（票 02）：session.start/resume/stop/message.send
// 的服务器侧校验（属主、source=agent、白名单在启动上报里、代理在线）与
// 转发；whitelist.announce 的登记与下线快照保留（票 36）；session.state 的
// 行状态更新；出站帧的服务器 seq 盖章。全部用内存假依赖，不碰网络与数据库。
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

// fakeSessions 是会话行读取的假实现：测试播种行与 Token 用途。
type fakeSessions struct {
	mu       sync.Mutex
	rows     map[string]model.ClaudeSession // 按行 ID
	purposes map[string]string              // 按 Token 行 ID 存用途
}

func (f *fakeSessions) seed(rowID, sessionKey, cwd, tokenID, purpose string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[rowID] = model.ClaudeSession{
		ID:         rowID,
		UserID:     agentToken.UserID,
		APITokenID: tokenID,
		SessionKey: sessionKey,
		CWD:        cwd,
	}
	f.purposes[tokenID] = purpose
}

func (f *fakeSessions) GetOwnedSession(_ context.Context, userID, rowID string) (*model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[rowID]
	if !ok || row.UserID != userID {
		return nil, model.ErrNotFound
	}
	return &row, nil
}

func (f *fakeSessions) TokenPurposeByID(_ context.Context, _ string, tokenID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.purposes[tokenID]
	if !ok {
		return model.APITokenPurposeHooks, nil
	}
	return p, nil
}

// stateCall 记录一次行状态更新。
type stateCall struct {
	userID     string
	rowID      string
	sessionKey string
	state      string
	endedAt    *time.Time
}

// fakeStates 是行状态写入的假实现。
type fakeStates struct {
	mu    sync.Mutex
	calls []stateCall
	ended []string // EndActiveSessionsByToken 收到的 tokenID
	// activeByToken 预置“该 Token 名下未结束的行”（票 35 离线结束用例
	// 播种）：EndActiveSessionsByToken 返回这些行并清空（与真仓储的幂等
	// 语义一致——结束后再调返回空）。
	activeByToken map[string][]model.ClaudeSession
}

func (f *fakeStates) UpdateAgentSessionState(_ context.Context, userID, rowID, sessionKey, state string, endedAt *time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, stateCall{userID: userID, rowID: rowID, sessionKey: sessionKey, state: state, endedAt: endedAt})
	return nil
}

func (f *fakeStates) EndActiveSessionsByToken(_ context.Context, tokenID string, _ time.Time) ([]model.ClaudeSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended = append(f.ended, tokenID)
	rows := f.activeByToken[tokenID]
	delete(f.activeByToken, tokenID)
	out := make([]model.ClaudeSession, len(rows))
	copy(out, rows)
	return out, nil
}

// UpdateAgentSessionStateFromViewOnly 票 65 审查：合并更新假实现（记录为一次
// 状态更新；普通用例里只读行为由白盒用例覆盖）。
func (f *fakeStates) UpdateAgentSessionStateFromViewOnly(_ context.Context, userID, rowID, sessionKey, state string, endedAt *time.Time, _ *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, stateCall{userID: userID, rowID: rowID, sessionKey: sessionKey, state: state, endedAt: endedAt})
	return nil
}

// ClearViewOnly 票 65：去掉只读跟随标记（本假实现只记录调用，不保存标题）。
func (f *fakeStates) ClearViewOnly(_ context.Context, _, _ string, _ *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return nil
}

func (f *fakeStates) snapshot() []stateCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]stateCall, len(f.calls))
	copy(out, f.calls)
	return out
}

// commandHarness 在既有宿主上补指令通道的依赖：会话行假仓储、状态假写入。
type commandHarness struct {
	*harness
	sessions *fakeSessions
	states   *fakeStates
}

func newCommandHarness(t *testing.T) *commandHarness {
	t.Helper()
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
		AuthTimeout:    2 * time.Second,
		MaxUnauthPerIP: 2,
	})
	h := &commandHarness{
		harness:  &harness{svc: svc, conn: newFakeConn(), tokens: tokens, store: store, feed: feed},
		sessions: sessions,
		states:   states,
	}
	// 一行代理会话：行 row-1、claude 会话键 sess-key-1、目录在白名单内、
	// Token 就是这条连接的代理 Token。
	h.sessions.seed("row-1", "sess-key-1", `C:/work/demo`, agentToken.ID, model.APITokenPurposeAgent)
	return h
}

// announce 经连接上报白名单（与生产代理同一帧路径）。
func (h *commandHarness) announce(t *testing.T, folders ...string) {
	t.Helper()
	h.conn.push(agentserver.Frame{Type: agentserver.FrameWhitelistAnnounce, Seq: 1,
		Folders: folders, ClaudeVersion: "2.1.91"})
	require.Eventually(t, func() bool {
		_, ok := h.svc.Announced(agentToken.ID)
		return ok
	}, time.Second, 5*time.Millisecond, "白名单上报应已登记")
}

func statusOfErr(t *testing.T, err error) int {
	t.Helper()
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	return e.Status
}

func codeOfErr(t *testing.T, err error) string {
	t.Helper()
	require.Error(t, err)
	var e *services.Error
	require.ErrorAs(t, err, &e)
	return e.Code
}

// message.send：属主、source=agent、代理在线 → 按 claude 会话键转发，
// 帧带目标行 ID 与文本。
func TestSendMessage_ForwardsToOnlineAgent(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)

	require.NoError(t, h.svc.SendMessage(context.Background(), agentToken.UserID, "row-1", "帮我看看日志", agentserver.ModelChoice{}))
	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FrameMessageSend, last.Type)
	assert.Equal(t, "sess-key-1", last.ClaudeSessionID, "代理按 claude 会话键定位本地会话")
	assert.Equal(t, "row-1", last.SessionRowID, "行 ID 让代理把上传帧挂回同一行")
	assert.Equal(t, "帮我看看日志", last.Text)
	// 票 10 场景 C：帧恒带会话行的工作目录——代理对无存活进程的行据此
	// 原地 --resume（自动续开），白名单由代理按本地权威二次校验。
	assert.Equal(t, `C:/work/demo`, last.Cwd, "自动续开需要行上的权威 cwd")
}

// 空文本与超长文本：校验失败，不下发。
func TestSendMessage_RejectsInvalidText(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)

	err := h.svc.SendMessage(context.Background(), agentToken.UserID, "row-1", "   ", agentserver.ModelChoice{})
	require.Error(t, err)
	assert.Equal(t, 400, statusOfErr(t, err))
	assert.Equal(t, model.CodeValidationFailed, codeOfErr(t, err))

	long := strings.Repeat("字", 9001)
	err = h.svc.SendMessage(context.Background(), agentToken.UserID, "row-1", long, agentserver.ModelChoice{})
	require.Error(t, err)
	assert.Equal(t, 400, statusOfErr(t, err))
}

// 别人的会话与不存在的会话：一律 404（不泄露存在性）。
func TestSendMessage_UnknownOrForeignSessionIs404(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)

	err := h.svc.SendMessage(context.Background(), "user-other", "row-1", "hi", agentserver.ModelChoice{})
	require.Error(t, err)
	assert.Equal(t, 404, statusOfErr(t, err))

	err = h.svc.SendMessage(context.Background(), agentToken.UserID, "row-missing", "hi", agentserver.ModelChoice{})
	require.Error(t, err)
	assert.Equal(t, 404, statusOfErr(t, err))
}

// hook 会话与代理离线：409 agent_offline（api 契约的统一冲突分支）。
func TestSendMessage_HookSourceOrOfflineGives409(t *testing.T) {
	h := newCommandHarness(t)
	h.sessions.seed("row-hook", "hook-sess", `C:/work/demo`, "tok-hooks", model.APITokenPurposeHooks)
	h.sessions.seed("row-agent-off", "agent-off-sess", `C:/work/demo`, "tok-agent-off", model.APITokenPurposeAgent)
	h.connect(t) // 只有 tok-1 在线

	err := h.svc.SendMessage(context.Background(), agentToken.UserID, "row-hook", "hi", agentserver.ModelChoice{})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err))

	err = h.svc.SendMessage(context.Background(), agentToken.UserID, "row-agent-off", "hi", agentserver.ModelChoice{})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err))
}

// session.start：目录必须在已上报的白名单里，否则拒绝且不转发。
func TestStartSession_RejectsCwdOutsideWhitelist(t *testing.T) {
	h := newCommandHarness(t)
	h.sessions.seed("row-out", "out-sess", `C:/elsewhere`, agentToken.ID, model.APITokenPurposeAgent)
	h.connect(t)

	// 未上报白名单：拒绝。
	err := h.svc.StartSession(context.Background(), agentToken.UserID, "row-1", "开头一条", agentserver.ModelChoice{})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err), "白名单未上报视同代理未就绪")

	// 上报白名单后，目录外的行仍拒绝。
	h.announce(t, `C:/work/demo`)
	err = h.svc.StartSession(context.Background(), agentToken.UserID, "row-out", "开头一条", agentserver.ModelChoice{})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))

	// 目录内：转发 start 帧，带目录、首条消息与目标行 ID。
	require.NoError(t, h.svc.StartSession(context.Background(), agentToken.UserID, "row-1", "开头一条", agentserver.ModelChoice{}))
	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FrameSessionStart, last.Type)
	assert.Equal(t, `C:/work/demo`, last.Cwd)
	assert.Equal(t, "开头一条", last.Text)
	assert.Equal(t, "row-1", last.SessionRowID)
	assert.Equal(t, "sess-key-1", last.ClaudeSessionID, "服务器预分配的 claude 会话 ID（--session-id 用）")
}

// session.resume：原地续开转发 resume 帧不带 fork；分叉续开带 fork 并指向
// 目标行；源行允许是 hook 会话（终端会话分叉续开，ADR-0014）。
func TestResumeSession_ForwardsResumeAndFork(t *testing.T) {
	h := newCommandHarness(t)
	h.sessions.seed("row-term", "term-sess", `C:/work/demo`, "tok-hooks", model.APITokenPurposeHooks)
	h.connect(t)
	h.announce(t, `C:/work/demo`)

	// 原地续开：source == target。
	require.NoError(t, h.svc.ResumeSession(context.Background(), agentToken.UserID, "row-1", "row-1", false, agentserver.ModelChoice{}))
	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FrameSessionResume, last.Type)
	assert.Equal(t, "sess-key-1", last.ClaudeSessionID)
	assert.Equal(t, "row-1", last.SessionRowID)
	assert.False(t, last.Fork)

	// 分叉续开：终端会话行分叉到代理托管的新行。
	require.NoError(t, h.svc.ResumeSession(context.Background(), agentToken.UserID, "row-term", "row-1", true, agentserver.ModelChoice{}))
	frames = h.conn.awaitFrames(t, 3)
	last = frames[len(frames)-1]
	assert.Equal(t, agentserver.FrameSessionResume, last.Type)
	assert.Equal(t, "term-sess", last.ClaudeSessionID, "分叉从终端会话的 transcript 出发")
	assert.Equal(t, "row-1", last.SessionRowID, "分叉出的新会话 ID 落到目标行")
	assert.True(t, last.Fork)
}

// session.stop：属主校验后转发。
func TestStopSession_Forwards(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)

	require.NoError(t, h.svc.StopSession(context.Background(), agentToken.UserID, "row-1"))
	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FrameSessionStop, last.Type)
	assert.Equal(t, "sess-key-1", last.ClaudeSessionID)
	assert.Equal(t, "row-1", last.SessionRowID)
}

// whitelist.announce：登记白名单与版本；连接下线后门禁读法（Announced）
// 失效（“离线即失效”语义不变），快照读法（LastAnnounced，票 36）保留最后
// 上报——fp 是机器身份的稳定属性，下线清掉会把网页签名态打回未配对，重启
// 代理后窗口期的第一条消息裸发、被 require_signed=all 拒绝（票 36 问题链）。
func TestWhitelistAnnounce_RecordedAndKeptOffline(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)
	h.announce(t, `C:/work/demo`, `C:/work/other`)

	got, ok := h.svc.Announced(agentToken.ID)
	require.True(t, ok)
	assert.Equal(t, []string{`C:/work/demo`, `C:/work/other`}, got.Folders)
	assert.Equal(t, "2.1.91", got.ClaudeVersion)

	h.conn.peerClosed()
	require.Eventually(t, func() bool {
		_, ok := h.svc.Announced(agentToken.ID)
		return !ok
	}, time.Second, 5*time.Millisecond, "连接下线后白名单门禁失效（语义不变）")

	// 票 36：下线不清登记——最后上报跨断线保留，快照/签名态据此继续工作。
	last, ok := h.svc.LastAnnounced(agentToken.ID)
	require.True(t, ok, "下线后快照读法应保留最后上报（票 36）")
	assert.Equal(t, []string{`C:/work/demo`, `C:/work/other`}, last.Folders)
	assert.Equal(t, "2.1.91", last.ClaudeVersion)
}

// 票 36：指纹与签名档位跨断线保留；重连上报原地覆盖为新值。门禁读法在
// 离线期间保持失效，重连上报后恢复。
func TestWhitelistAnnounce_FingerprintKeptOfflineAndOverwrittenOnReconnect(t *testing.T) {
	h := newReconnectHarness(t)

	// 第一条连接：认证并上报带指纹/档位的白名单（新连接水位从 1 重新计数）。
	h.start(t, h.conn1)
	h.conn1.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: "plain-ok", Proto: 1})
	h.conn1.awaitFrames(t, 1)
	require.Eventually(t, func() bool { return h.svc.Online(agentToken.ID) }, time.Second, 5*time.Millisecond)
	h.conn1.push(agentserver.Frame{Type: agentserver.FrameWhitelistAnnounce, Seq: 1,
		Folders:       []string{`C:/work/demo`},
		ClaudeVersion: "2.1.91", ProxyFP: "fp-machine-a", RequireSigned: "all", Paused: true})
	require.Eventually(t, func() bool {
		got, ok := h.svc.LastAnnounced(agentToken.ID)
		return ok && got.ProxyFP == "fp-machine-a"
	}, time.Second, 5*time.Millisecond, "白名单上报应已登记")

	// 下线：门禁读法失效（语义不变），快照保留最后已知 fp/require_signed/paused。
	// 门禁直接轮询 Announced：Online 翻假与离线钩子（markOffline）之间隔着
	// 注册表的锁间隙，盯着 Online 的断言之后紧跟读 Announced 可能读到 offline
	// 尚未置真（潜伏竞态，票 36 评审指出）——同一等待条件收口成一个 Eventually。
	h.conn1.peerClosed()
	require.Eventually(t, func() bool {
		_, ok := h.svc.Announced(agentToken.ID)
		return !ok
	}, time.Second, 5*time.Millisecond, "连接下线后白名单门禁失效（语义不变）")
	last, ok := h.svc.LastAnnounced(agentToken.ID)
	require.True(t, ok, "离线后快照读法保留")
	assert.Equal(t, "fp-machine-a", last.ProxyFP)
	assert.Equal(t, "all", last.RequireSigned)
	assert.True(t, last.Paused)

	// 重连上报新值：原地覆盖（handleAnnounce 语义不变）。
	h.start(t, h.conn2)
	h.conn2.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: "plain-ok", Proto: 1})
	h.conn2.awaitFrames(t, 1)
	require.Eventually(t, func() bool { return h.svc.Online(agentToken.ID) }, time.Second, 5*time.Millisecond)
	h.conn2.push(agentserver.Frame{Type: agentserver.FrameWhitelistAnnounce, Seq: 1,
		Folders:       []string{`C:/work/demo`},
		ClaudeVersion: "2.1.91", ProxyFP: "fp-machine-b", RequireSigned: "write_and_approve", Paused: false})
	require.Eventually(t, func() bool {
		got, ok := h.svc.LastAnnounced(agentToken.ID)
		return ok && got.ProxyFP == "fp-machine-b"
	}, time.Second, 5*time.Millisecond, "重连上报应覆盖快照")
	last, ok = h.svc.LastAnnounced(agentToken.ID)
	require.True(t, ok)
	assert.Equal(t, "write_and_approve", last.RequireSigned)
	assert.False(t, last.Paused)
	got, ok := h.svc.Announced(agentToken.ID)
	require.True(t, ok, "重连上报后门禁读法恢复")
	assert.Equal(t, "fp-machine-b", got.ProxyFP)
}

// 票 36：从未上报过的 Token 没有快照——LastAnnounced 返回未上报（探活类
// 代理不得凭空出现指纹）。
func TestLastAnnounced_NeverReportedTokenIsFalse(t *testing.T) {
	h := newCommandHarness(t)
	_, ok := h.svc.LastAnnounced("tok-never-reported")
	assert.False(t, ok)
}

// session.state：入站状态帧更新属主会话行——spawning/running 映射 running、
// idle 照存、exited/error 映射 ended 并记结束时间点；claude 会话键一并刷新
// （分叉续开后的新 ID 落到目标行）。
func TestSessionStateUpdatesRow(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)

	h.conn.push(agentserver.Frame{Type: agentserver.FrameSessionState, Seq: 1,
		SessionRowID: "row-1", ClaudeSessionID: "sess-key-1", State: "running"})
	require.Eventually(t, func() bool { return len(h.states.snapshot()) == 1 }, time.Second, 5*time.Millisecond)
	call := h.states.snapshot()[0]
	assert.Equal(t, agentToken.UserID, call.userID)
	assert.Equal(t, "row-1", call.rowID)
	assert.Equal(t, "sess-key-1", call.sessionKey)
	assert.Equal(t, model.ClaudeSessionStateRunning, call.state)
	assert.Nil(t, call.endedAt)

	h.conn.push(agentserver.Frame{Type: agentserver.FrameSessionState, Seq: 2,
		SessionRowID: "row-1", ClaudeSessionID: "sess-key-1", State: "exited"})
	require.Eventually(t, func() bool { return len(h.states.snapshot()) == 2 }, time.Second, 5*time.Millisecond)
	call = h.states.snapshot()[1]
	assert.Equal(t, model.ClaudeSessionStateEnded, call.state)
	require.NotNil(t, call.endedAt, "exited 要记结束时间点（web 可 resume 的依据）")

	// 未知状态不改行（封闭词汇外的上报忽略）。
	before := len(h.states.snapshot())
	h.conn.push(agentserver.Frame{Type: agentserver.FrameSessionState, Seq: 3,
		SessionRowID: "row-1", ClaudeSessionID: "sess-key-1", State: "wat"})
	time.Sleep(50 * time.Millisecond)
	assert.Len(t, h.states.snapshot(), before)
}

// 出站帧全部带服务器 seq：同一连接内从 auth_ok 起连续递增，代理据此做
// 入站指令幂等（票 02）。
func TestOutboundFramesCarryServerSeq(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)
	frames := h.conn.awaitFrames(t, 1)
	require.Equal(t, int64(1), frames[0].Seq, "auth_ok 是本连接的第 1 帧")

	require.True(t, h.svc.Send(agentToken.ID, agentserver.Frame{Type: agentserver.FramePing}))
	require.True(t, h.svc.Send(agentToken.ID, agentserver.Frame{Type: agentserver.FramePing}))
	frames = h.conn.awaitFrames(t, 3)
	assert.Equal(t, int64(2), frames[1].Seq)
	assert.Equal(t, int64(3), frames[2].Seq)
}

// 代理上报 error 帧：静默处理（代理对服务器指令回错误是常态路径，不应
// 反手再回一个 unknown_frame 造成帧乒乓）。
func TestInboundErrorFrameIsSilent(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)

	h.conn.push(agentserver.Frame{Type: agentserver.FrameError, Error: "unknown_session"})
	time.Sleep(50 * time.Millisecond)
	assert.Len(t, h.conn.snapshot(), 1, "error 帧不应产生回应帧")
}

// TestSendMessage_AllowsViewOnlyRow 票 68 §2.4：放开对只读跟随行的发话拦截
// （“在网页上继续”就是往这种行发第一条消息）；帧照旧带 Cwd 与行 ID，代理
// 侧自动续开并受 60 秒守卫保护。
func TestSendMessage_AllowsViewOnlyRow(t *testing.T) {
	h := newCommandHarness(t)
	h.sessions.mu.Lock()
	row := h.sessions.rows["row-1"]
	row.ViewOnly = true
	h.sessions.rows["row-1"] = row
	h.sessions.mu.Unlock()
	h.connect(t)

	err := h.svc.SendMessage(context.Background(), agentToken.UserID, "row-1", "接着聊", agentserver.ModelChoice{})
	require.NoError(t, err, "只读跟随行可以发话")

	var sent *agentserver.Frame
	require.Eventually(t, func() bool {
		for _, f := range h.conn.snapshot() {
			if f.Type == agentserver.FrameMessageSend {
				cp := f
				sent = &cp
				return true
			}
		}
		return false
	}, time.Second, 5*time.Millisecond, "应下发 message.send 帧")
	assert.Equal(t, "row-1", sent.SessionRowID, "帧指向只读跟随行")
	assert.Equal(t, "sess-key-1", sent.ClaudeSessionID)
	assert.Equal(t, `C:/work/demo`, sent.Cwd, "帧带行上的目录（代理按它定位 transcript 与续开）")
	assert.Equal(t, "接着聊", sent.Text)
}
