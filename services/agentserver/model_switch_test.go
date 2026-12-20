// 模型切换的服务器侧用例（票 58）：同步等待 session.model_result、写行、
// 错误码映射、在途互斥、超时/离线/客户端断开清理。全部用内存假连接与
// 假仓储，不碰网络与数据库。
package agentserver_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// newSwitchHarness 在 remoteHarness 的基础上允许改配置（超时测试缝）。
func newSwitchHarness(t *testing.T, mutate func(*agentserver.Config)) *remoteHarness {
	t.Helper()
	repo := newFakeSessionRepo()
	repo.purposes[agentToken.ID] = model.APITokenPurposeAgent
	tok := agentToken
	tokens := &fakeTokens{byPlain: map[string]model.APIToken{}}
	store := &fakeStore{seqs: map[string]int64{}}
	feed := &fakeFeed{}
	cfg := agentserver.Config{
		Clock:          clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Tokens:         tokens,
		Store:          store,
		Feed:           feed,
		Tx:             &fakeTx{},
		Sessions:       repo,
		States:         &fakeStates{},
		AgentTokens:    &fakeAgentTokens{tok: &tok},
		SessionAdmin:   repo,
		AuthTimeout:    2 * time.Second,
		MaxUnauthPerIP: 2,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	svc := agentserver.New(cfg)
	return &remoteHarness{
		harness: &harness{svc: svc, conn: newFakeConn(), tokens: tokens, store: store, feed: feed},
		repo:    repo,
	}
}

// announceModels 上报白名单 + 清单（seq 1；后续代理帧从 seq 2 起）。
func (h *remoteHarness) announceModels(t *testing.T, models []agentserver.OfferedModel, efforts []string) {
	t.Helper()
	h.conn.push(agentserver.Frame{
		Type: agentserver.FrameWhitelistAnnounce, Seq: 1,
		Folders: []string{"C:/work/demo"},
		Models:  models, Efforts: efforts,
	})
	require.Eventually(t, func() bool {
		ann, ok := h.svc.Announced(agentToken.ID)
		return ok && len(ann.Models) == len(models)
	}, time.Second, 5*time.Millisecond, "清单应已登记")
}

// seedSwitchRow 播种一条代理托管会话行。
func (h *remoteHarness) seedSwitchRow(modelName, effort string) {
	h.repo.seed(model.ClaudeSession{
		ID: "row-1", UserID: agentToken.UserID, APITokenID: agentToken.ID,
		SessionKey: "sid-1", CWD: "C:/work/demo", Model: modelName, Effort: effort,
		State: model.ClaudeSessionStateIdle,
	}, model.APITokenPurposeAgent)
}

// awaitSetModelFrame 等服务器下发 session.set_model。
func awaitSetModelFrame(t *testing.T, h *remoteHarness) agentserver.Frame {
	t.Helper()
	var got agentserver.Frame
	require.Eventually(t, func() bool {
		for _, f := range h.conn.snapshot() {
			if f.Type == agentserver.FrameSessionSetModel {
				got = f
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond, "应下发 session.set_model")
	return got
}

type switchResult struct {
	row *model.ClaudeSession
	err error
}

// TestSwitchSessionModel_Success 全链路：下发带 request_id/取值/行的帧 →
// 代理回 model_result → 行两列更新 → 返回刷新后的行。
func TestSwitchSessionModel_Success(t *testing.T) {
	h := newSwitchHarness(t, nil)
	h.seedSwitchRow("sonnet", "low")
	h.connect(t)
	h.announceModels(t, []agentserver.OfferedModel{
		{ID: "default", Label: "默认"}, {ID: "sonnet", Label: "S"}, {ID: "opus", Label: "O"},
	}, []string{"low", "high"})

	done := make(chan switchResult, 1)
	go func() {
		row, err := h.svc.SwitchSessionModel(context.Background(), agentToken.UserID, "row-1",
			agentserver.ModelChoice{Model: "opus", Effort: "high"})
		done <- switchResult{row: row, err: err}
	}()
	sm := awaitSetModelFrame(t, h)
	assert.Equal(t, "row-1", sm.SessionRowID)
	assert.Equal(t, "opus", sm.Model)
	assert.Equal(t, "high", sm.Effort)
	assert.NotEmpty(t, sm.RequestID)

	h.conn.push(agentserver.Frame{
		Type: agentserver.FrameSessionModelResult, Seq: 2,
		RequestID: sm.RequestID, SessionRowID: "row-1", Model: "opus", Effort: "high",
	})
	res := <-done
	require.NoError(t, res.err)
	require.NotNil(t, res.row)
	assert.Equal(t, "opus", res.row.Model)
	assert.Equal(t, "high", res.row.Effort)

	stored, err := h.repo.GetOwnedSession(context.Background(), agentToken.UserID, "row-1")
	require.NoError(t, err)
	assert.Equal(t, "opus", stored.Model, "成功后行即新值")
	assert.Equal(t, "high", stored.Effort)
}

// TestSwitchSessionModel_AgentErrorFrames 代理拒绝帧的错误码映射（老代理
// unknown_frame 必须是“请先更新”，不是 internal）。
func TestSwitchSessionModel_AgentErrorFrames(t *testing.T) {
	cases := []struct {
		name       string
		agentError string
		wantStatus int
		wantCode   string
		wantMsg    string
	}{
		{"not allowed", agentserver.AgentRejectModelNotAllowed, 409, model.CodeConflict, "不能用"},
		{"old agent", "unknown_frame", 409, model.CodeConflict, "更新"},
		{"pairing", agentserver.AgentRejectPairingRequired, 403, model.CodeForbidden, "配对"},
		{"signature", agentserver.AgentRejectInvalidSignature, 403, model.CodeForbidden, "配对"},
		{"paused", agentserver.AgentRejectAgentPaused, 409, model.CodeConflict, "暂停"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newSwitchHarness(t, nil)
			h.seedSwitchRow("sonnet", "low")
			h.connect(t)
			h.announceModels(t, []agentserver.OfferedModel{{ID: "sonnet"}, {ID: "opus"}}, []string{"low"})

			done := make(chan switchResult, 1)
			go func() {
				row, err := h.svc.SwitchSessionModel(context.Background(), agentToken.UserID, "row-1",
					agentserver.ModelChoice{Model: "opus"})
				done <- switchResult{row: row, err: err}
			}()
			awaitSetModelFrame(t, h)
			h.conn.push(agentserver.Frame{
				Type: agentserver.FrameError, Seq: 2, Error: tc.agentError,
				Received: agentserver.FrameSessionSetModel, SessionRowID: "row-1",
			})
			res := <-done
			require.Error(t, res.err)
			assert.Equal(t, tc.wantStatus, statusOfErr(t, res.err))
			assert.Equal(t, tc.wantCode, codeOfErr(t, res.err))
			assert.Contains(t, res.err.Error(), tc.wantMsg)
			// 行不变。
			stored, err := h.repo.GetOwnedSession(context.Background(), agentToken.UserID, "row-1")
			require.NoError(t, err)
			assert.Equal(t, "sonnet", stored.Model)
		})
	}
}

// TestSwitchSessionModel_PrecheckAndSyntax 语法 400、清单外 409 且不下发帧、
// 属主 404、未上报 409。
func TestSwitchSessionModel_PrecheckAndSyntax(t *testing.T) {
	h := newSwitchHarness(t, nil)
	h.seedSwitchRow("sonnet", "")
	h.connect(t)
	h.announceModels(t, []agentserver.OfferedModel{{ID: "sonnet"}}, []string{"low"})

	_, err := h.svc.SwitchSessionModel(context.Background(), agentToken.UserID, "row-1",
		agentserver.ModelChoice{Model: "bad model"})
	assert.Equal(t, 400, statusOfErr(t, err))

	_, err = h.svc.SwitchSessionModel(context.Background(), agentToken.UserID, "row-1",
		agentserver.ModelChoice{Model: "opus"})
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Empty(t, setModelFrames(h.conn.snapshot()), "清单外不得下发帧")

	_, err = h.svc.SwitchSessionModel(context.Background(), agentToken.UserID, "ghost",
		agentserver.ModelChoice{Model: "sonnet"})
	assert.Equal(t, 404, statusOfErr(t, err))
}

func setModelFrames(frames []agentserver.Frame) []agentserver.Frame {
	var out []agentserver.Frame
	for _, f := range frames {
		if f.Type == agentserver.FrameSessionSetModel {
			out = append(out, f)
		}
	}
	return out
}

// TestSwitchSessionModel_InFlightConflict 同一行同时只允许一个在途切换。
func TestSwitchSessionModel_InFlightConflict(t *testing.T) {
	h := newSwitchHarness(t, nil)
	h.seedSwitchRow("sonnet", "")
	h.connect(t)
	h.announceModels(t, []agentserver.OfferedModel{{ID: "sonnet"}, {ID: "opus"}}, []string{"low"})

	done := make(chan switchResult, 1)
	go func() {
		row, err := h.svc.SwitchSessionModel(context.Background(), agentToken.UserID, "row-1",
			agentserver.ModelChoice{Model: "opus"})
		done <- switchResult{row: row, err: err}
	}()
	sm := awaitSetModelFrame(t, h)

	_, err := h.svc.SwitchSessionModel(context.Background(), agentToken.UserID, "row-1",
		agentserver.ModelChoice{Model: "sonnet"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Contains(t, err.Error(), "正在切换")

	h.conn.push(agentserver.Frame{
		Type: agentserver.FrameSessionModelResult, Seq: 2,
		RequestID: sm.RequestID, SessionRowID: "row-1", Model: "opus", Effort: "",
	})
	require.NoError(t, (<-done).err)
}

// TestSwitchSessionModel_Timeout 代理不回应：504 agent_offline，等待表项清理
// （后续请求还能发新帧）。
func TestSwitchSessionModel_Timeout(t *testing.T) {
	h := newSwitchHarness(t, func(c *agentserver.Config) { c.ModelSwitchTimeout = 40 * time.Millisecond })
	h.seedSwitchRow("sonnet", "")
	h.connect(t)
	h.announceModels(t, []agentserver.OfferedModel{{ID: "sonnet"}, {ID: "opus"}}, []string{"low"})

	start := time.Now()
	_, err := h.svc.SwitchSessionModel(context.Background(), agentToken.UserID, "row-1",
		agentserver.ModelChoice{Model: "opus"})
	require.Error(t, err)
	assert.Equal(t, 504, statusOfErr(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err))
	assert.Less(t, time.Since(start), time.Second, "按配置的短超时返回")
}

// TestSwitchSessionModel_OfflineFailsWaiter 连接下线：在途切换立即 409
// （不等超时）。
func TestSwitchSessionModel_OfflineFailsWaiter(t *testing.T) {
	h := newSwitchHarness(t, func(c *agentserver.Config) { c.ModelSwitchTimeout = 3 * time.Second })
	h.seedSwitchRow("sonnet", "")
	h.connect(t)
	h.announceModels(t, []agentserver.OfferedModel{{ID: "sonnet"}, {ID: "opus"}}, []string{"low"})

	done := make(chan switchResult, 1)
	go func() {
		row, err := h.svc.SwitchSessionModel(context.Background(), agentToken.UserID, "row-1",
			agentserver.ModelChoice{Model: "opus"})
		done <- switchResult{row: row, err: err}
	}()
	awaitSetModelFrame(t, h)
	h.conn.peerClosed()

	select {
	case res := <-done:
		require.Error(t, res.err)
		assert.Equal(t, 409, statusOfErr(t, res.err))
		assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, res.err))
	case <-time.After(2 * time.Second):
		t.Fatal("下线应让在途切换立即失败")
	}
}

// TestSwitchSessionModel_ClientCancel 客户端断开：返回 ctx 错误，等待表项
// 清理（迟到的应答丢弃不 panic）。
func TestSwitchSessionModel_ClientCancel(t *testing.T) {
	h := newSwitchHarness(t, func(c *agentserver.Config) { c.ModelSwitchTimeout = 3 * time.Second })
	h.seedSwitchRow("sonnet", "")
	h.connect(t)
	h.announceModels(t, []agentserver.OfferedModel{{ID: "sonnet"}, {ID: "opus"}}, []string{"low"})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan switchResult, 1)
	go func() {
		row, err := h.svc.SwitchSessionModel(ctx, agentToken.UserID, "row-1",
			agentserver.ModelChoice{Model: "opus"})
		done <- switchResult{row: row, err: err}
	}()
	sm := awaitSetModelFrame(t, h)
	cancel()
	select {
	case res := <-done:
		assert.ErrorIs(t, res.err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("ctx 取消应让等待返回")
	}
	// 迟到的应答：只记日志、水位照常推进。
	h.conn.push(agentserver.Frame{
		Type: agentserver.FrameSessionModelResult, Seq: 2,
		RequestID: sm.RequestID, SessionRowID: "row-1", Model: "opus",
	})
	time.Sleep(50 * time.Millisecond)
}

// TestSwitchSessionModel_RejectsViewOnlyRow 票 65 审查：只读跟随行不能切换
// 模型（否则可能触发自动续开起进程）——409 conflict，不发 session.set_model。
func TestSwitchSessionModel_RejectsViewOnlyRow(t *testing.T) {
	h := newSwitchHarness(t, nil)
	h.seedSwitchRow("sonnet", "low")
	h.repo.mu.Lock()
	row := h.repo.rows["row-1"]
	row.ViewOnly = true
	h.repo.rows["row-1"] = row
	h.repo.mu.Unlock()
	h.connect(t)
	h.announceModels(t, []agentserver.OfferedModel{{ID: "sonnet"}, {ID: "opus"}}, []string{"low"})

	_, err := h.svc.SwitchSessionModel(context.Background(), agentToken.UserID, "row-1",
		agentserver.ModelChoice{Model: "opus", Effort: "low"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Empty(t, setModelFrames(h.conn.snapshot()), "只读行不得下发 session.set_model")
}
