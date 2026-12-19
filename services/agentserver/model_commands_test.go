// 模型/推理强度在指令通道与远程入口的接线（票 58）：announce 登记与离线
// 快照、start/resume/send 帧带行上取值、message.send 的取值不一致 409、
// 新建/接管时落行与预检。全部用内存假依赖。
package agentserver_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// TestAnnounce_ModelsAndOfflineSnapshot 清单随 announce 登记；离线降级为
// 快照（决策 44），返回副本不可改写登记值。
func TestAnnounce_ModelsAndOfflineSnapshot(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)
	h.conn.push(agentserver.Frame{
		Type: agentserver.FrameWhitelistAnnounce, Seq: 1,
		Folders:       []string{"C:/work/demo"},
		Models:        []agentserver.OfferedModel{{ID: "default", Label: "默认"}, {ID: "sonnet", Label: "S"}},
		Efforts:       []string{"low", "high"},
		DefaultModel:  "sonnet",
		DefaultEffort: "high",
	})
	require.Eventually(t, func() bool {
		ann, ok := h.svc.Announced(agentToken.ID)
		return ok && len(ann.Models) == 2
	}, time.Second, 5*time.Millisecond)

	ann, _ := h.svc.Announced(agentToken.ID)
	assert.Equal(t, "sonnet", ann.DefaultModel)
	assert.Equal(t, "high", ann.DefaultEffort)
	assert.Equal(t, []string{"low", "high"}, ann.Efforts)

	// 副本不可改写登记值。
	ann.Models[0].ID = "mutated"
	again, _ := h.svc.Announced(agentToken.ID)
	assert.Equal(t, "default", again.Models[0].ID)

	// 下线：门禁读法失效，快照保留清单（ticket 36 决策 44）。先等连接登记
	// 真正走到离线（Announced=false）——LastAnnounced 在线时也为真，等它
	// 会在 markOffline 之前就返回（与 commands_test.go 的同类竞态）。
	h.conn.peerClosed()
	require.Eventually(t, func() bool {
		_, online := h.svc.Announced(agentToken.ID)
		return !online
	}, 2*time.Second, 5*time.Millisecond, "下线后在线门禁读法应失效")
	last, ok := h.svc.LastAnnounced(agentToken.ID)
	require.True(t, ok)
	assert.Len(t, last.Models, 2, "离线快照保留最后上报的清单")
	assert.Equal(t, "sonnet", last.DefaultModel)
	assert.Equal(t, "high", last.DefaultEffort)
}

// TestSendMessage_FrameCarriesExactRequest 帧严格照请求原样透传：请求没带
// model/effort → 帧里没有这两个字段（即使行上有值）；请求带 → 原样进帧。
// 请求值与行值不一致仍 → 409 conflict。
func TestSendMessage_FrameCarriesExactRequest(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)
	h.sessions.mu.Lock()
	row := h.sessions.rows["row-1"]
	row.Model, row.Effort = "sonnet", "high"
	h.sessions.rows["row-1"] = row
	h.sessions.mu.Unlock()

	// 请求不带：帧不带（行上的值不参与帧构造）。
	require.NoError(t, h.svc.SendMessage(context.Background(), agentToken.UserID, "row-1", "hi",
		agentserver.ModelChoice{}))
	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Empty(t, last.Model, "服务器不得替客户端补值")
	assert.Empty(t, last.Effort)

	// 请求带：原样进帧。
	require.NoError(t, h.svc.SendMessage(context.Background(), agentToken.UserID, "row-1", "hi",
		agentserver.ModelChoice{Model: "sonnet", Effort: "high"}))
	require.Eventually(t, func() bool {
		frames := h.conn.snapshot()
		last := frames[len(frames)-1]
		return last.Type == agentserver.FrameMessageSend && last.Model == "sonnet" && last.Effort == "high"
	}, 2*time.Second, 5*time.Millisecond)

	err := h.svc.SendMessage(context.Background(), agentToken.UserID, "row-1", "hi",
		agentserver.ModelChoice{Model: "opus"})
	require.Error(t, err)
	assert.Equal(t, 409, statusOfErr(t, err))
	assert.Equal(t, model.CodeConflict, codeOfErr(t, err))
	assert.Contains(t, err.Error(), "重新发送")
}

// TestCreateSession_ModelChoicePersistsAndFrame 新建时取值落行并进
// session.start 帧；清单外 409 且不落行；老代理无清单提示更新。
func TestCreateSession_ModelChoicePersistsAndFrame(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		h := newSwitchHarness(t, nil)
		h.connect(t)
		h.announceModels(t, []agentserver.OfferedModel{{ID: "default"}, {ID: "sonnet"}}, []string{"low", "high"})

		rowID, err := h.svc.CreateSession(context.Background(), agentToken.UserID, agentToken.PublicID,
			"C:/work/demo", "第一条", agentserver.ModelChoice{Model: "sonnet", Effort: "high"})
		require.NoError(t, err)
		row, err := h.repo.GetOwnedSession(context.Background(), agentToken.UserID, rowID)
		require.NoError(t, err)
		assert.Equal(t, "sonnet", row.Model)
		assert.Equal(t, "high", row.Effort)

		require.Eventually(t, func() bool {
			for _, f := range h.conn.snapshot() {
				if f.Type == agentserver.FrameSessionStart {
					assert.Equal(t, "sonnet", f.Model)
					assert.Equal(t, "high", f.Effort)
					return true
				}
			}
			return false
		}, 2*time.Second, 5*time.Millisecond, "应下发 session.start")
	})

	t.Run("outside list rejected without row", func(t *testing.T) {
		h := newSwitchHarness(t, nil)
		h.connect(t)
		h.announceModels(t, []agentserver.OfferedModel{{ID: "sonnet"}}, []string{"low"})

		_, err := h.svc.CreateSession(context.Background(), agentToken.UserID, agentToken.PublicID,
			"C:/work/demo", "第一条", agentserver.ModelChoice{Model: "opus"})
		require.Error(t, err)
		assert.Equal(t, 409, statusOfErr(t, err))
		assert.Empty(t, h.repo.createdRows(), "拒绝发生在落行前")
	})

	t.Run("old agent without manifest", func(t *testing.T) {
		h := newSwitchHarness(t, nil)
		h.connect(t)
		h.announce(t, "C:/work/demo") // 老代理：只有白名单，没有清单

		_, err := h.svc.CreateSession(context.Background(), agentToken.UserID, agentToken.PublicID,
			"C:/work/demo", "第一条", agentserver.ModelChoice{Model: "sonnet"})
		require.Error(t, err)
		assert.Equal(t, 409, statusOfErr(t, err))
		assert.Contains(t, err.Error(), "更新")
	})
}

// TestTakeover_ModelChoiceUpdatesRow 接管既有行时请求带取值 → 先更新行，
// resume 帧带新值。
func TestTakeover_ModelChoiceUpdatesRow(t *testing.T) {
	h := newSwitchHarness(t, nil)
	h.repo.seed(model.ClaudeSession{
		ID: "row-t", UserID: agentToken.UserID, APITokenID: agentToken.ID,
		SessionKey: "sid-t", CWD: "C:/work/demo", Model: "sonnet", Effort: "low",
		State: model.ClaudeSessionStateIdle,
	}, model.APITokenPurposeAgent)
	h.connect(t)
	h.announceModels(t, []agentserver.OfferedModel{{ID: "sonnet"}, {ID: "opus"}}, []string{"low", "high"})

	rowID, err := h.svc.ResumeRemoteSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		"sid-t", "", agentserver.ResumeModeTakeover, agentserver.ModelChoice{Model: "opus", Effort: "high"})
	require.NoError(t, err)
	assert.Equal(t, "row-t", rowID)

	row, err := h.repo.GetOwnedSession(context.Background(), agentToken.UserID, "row-t")
	require.NoError(t, err)
	assert.Equal(t, "opus", row.Model)
	assert.Equal(t, "high", row.Effort)

	require.Eventually(t, func() bool {
		for _, f := range h.conn.snapshot() {
			if f.Type == agentserver.FrameSessionResume {
				assert.Equal(t, "opus", f.Model)
				assert.Equal(t, "high", f.Effort)
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond, "应下发 session.resume")
}

// TestTakeover_EmptyChoiceDoesNotUseRowValues 续开请求不带取值：帧里也不
// 出现 model/effort（行上的旧值只做展示，不参与帧构造——客户端签名的是
// 请求里的值）。
func TestTakeover_EmptyChoiceDoesNotUseRowValues(t *testing.T) {
	h := newSwitchHarness(t, nil)
	h.repo.seed(model.ClaudeSession{
		ID: "row-t2", UserID: agentToken.UserID, APITokenID: agentToken.ID,
		SessionKey: "sid-t2", CWD: "C:/work/demo", Model: "sonnet", Effort: "low",
		State: model.ClaudeSessionStateIdle,
	}, model.APITokenPurposeAgent)
	h.connect(t)
	h.announceModels(t, []agentserver.OfferedModel{{ID: "sonnet"}, {ID: "opus"}}, []string{"low", "high"})

	_, err := h.svc.ResumeRemoteSession(context.Background(), agentToken.UserID, agentToken.PublicID,
		"sid-t2", "", agentserver.ResumeModeTakeover, agentserver.ModelChoice{})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		for _, f := range h.conn.snapshot() {
			if f.Type == agentserver.FrameSessionResume {
				assert.Empty(t, f.Model, "服务器不得用行值补帧")
				assert.Empty(t, f.Effort)
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond, "应下发 session.resume")

	// 行上的旧值保留（展示用），不变。
	row, err := h.repo.GetOwnedSession(context.Background(), agentToken.UserID, "row-t2")
	require.NoError(t, err)
	assert.Equal(t, "sonnet", row.Model)
	assert.Equal(t, "low", row.Effort)
}
