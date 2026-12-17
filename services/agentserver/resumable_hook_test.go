// 可续开列表剔除 hook 会话（票 47，spec 决策 53）：代理列出的 *.jsonl 里
// 有终端里跑的 Claude Code（hook 上报）写下的 transcript；它们不属于“远程
// 对话”，服务端拿到报告后按 hook 用途的会话行剔除，total 相应下调（分页
// 容错，见 ResumableSessions 的注释）。
package agentserver_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// seedOwnedRow 在假仓储里播种一条带会话键与 Token 用途的会话行。
func (h *remoteHarness) seedOwnedRow(sessionKey, purpose string) {
	h.repo.seed(model.ClaudeSession{
		ID:          "row-" + sessionKey,
		UserID:      agentToken.UserID,
		APITokenID:  "tok-" + purpose,
		SessionKey:  sessionKey,
		State:       model.ClaudeSessionStateRunning,
		FirstSeenAt: time.Now(),
		CreatedAt:   time.Now(),
	}, purpose)
}

// queryResumable 发起一次可续开查询并应答报告，返回结果与 total。
func (h *remoteHarness) queryResumable(t *testing.T, offset int, report map[string]any) ([]agentserver.ResumableResult, int) {
	t.Helper()
	type outcome struct {
		items []agentserver.ResumableResult
		total int
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		items, total, err := h.svc.ResumableSessions(context.Background(), agentToken.UserID,
			agentToken.PublicID, `C:/work/demo`, offset, 50, true)
		done <- outcome{items: items, total: total, err: err}
	}()
	// 服务端下发的查询帧：取 request_id。
	frames := h.conn.awaitFrames(t, 2) // 1 = auth_ok，2 = resumable.query
	var query agentserver.Frame
	for _, f := range frames {
		if f.Type == agentserver.FrameResumableQuery {
			query = f
		}
	}
	require.NotEmpty(t, query.RequestID, "应下发 resumable.query")

	reportFrame := agentserver.Frame{Type: agentserver.FrameResumableReport, Seq: 2, RequestID: query.RequestID}
	reportFrame.Resumables = resumablesOf(report["resumables"])
	reportFrame.Total = report["total"].(int)
	h.conn.push(reportFrame)

	select {
	case out := <-done:
		require.NoError(t, out.err)
		return out.items, out.total
	case <-time.After(3 * time.Second):
		t.Fatal("可续开查询未返回")
		return nil, 0
	}
}

func resumablesOf(v any) []agentserver.ResumableSession {
	if v == nil {
		return nil
	}
	return v.([]agentserver.ResumableSession)
}

// TestResumableSessions_DropsHookOwnedSessions ①③：hook 用途的会话键被剔除
// 且 total 下调；其余条目保持原顺序、分页无重复。
func TestResumableSessions_DropsHookOwnedSessions(t *testing.T) {
	h := newRemoteHarness(t)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.seedOwnedRow("hook-sid", model.APITokenPurposeHooks)

	items, total := h.queryResumable(t, 0, map[string]any{
		"total": 3,
		"resumables": []agentserver.ResumableSession{
			{SessionID: "hook-sid", Folder: `C:/work/demo`},
			{SessionID: "agent-sid", Folder: `C:/work/demo`},
			{SessionID: "ghost-sid", Folder: `C:/work/demo`},
		},
	})
	require.Len(t, items, 2, "hook 会话应从聊天候选中剔除")
	assert.Equal(t, "agent-sid", items[0].SessionID, "其余条目保持原顺序")
	assert.Equal(t, "ghost-sid", items[1].SessionID)
	assert.Equal(t, 2, total, "total 按本页剔除条数下调")
}

// TestResumableSessions_KeepsAgentAndUnowned ②：代理托管（interactive=false）
// 与无人认领（interactive=true）的条目照常返回，interactive 语义不变。
func TestResumableSessions_KeepsAgentAndUnowned(t *testing.T) {
	h := newRemoteHarness(t)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.seedOwnedRow("agent-sid", model.APITokenPurposeAgent)

	items, total := h.queryResumable(t, 0, map[string]any{
		"total": 2,
		"resumables": []agentserver.ResumableSession{
			{SessionID: "agent-sid"}, {SessionID: "ghost-sid"},
		},
	})
	require.Len(t, items, 2)
	assert.False(t, items[0].Interactive, "代理托管可原地续开")
	assert.True(t, items[1].Interactive, "无人认领按终端交互会话")
	assert.Equal(t, 2, total)
}

// TestResumableSessions_HookFilterStableAcrossPages ③：翻页只过滤本页命中的
// hook 条目——后续页原样返回、无重复。
func TestResumableSessions_HookFilterStableAcrossPages(t *testing.T) {
	h := newRemoteHarness(t)
	h.connect(t)
	h.announce(t, `C:/work/demo`)
	h.seedOwnedRow("hook-page2", model.APITokenPurposeHooks)

	// 第二页：[a, hook-page2, b]，Total 仍是扫描总数 5；剔除一条后 total=4。
	items, total := h.queryResumable(t, 2, map[string]any{
		"total": 5,
		"resumables": []agentserver.ResumableSession{
			{SessionID: "page2-a"}, {SessionID: "hook-page2"}, {SessionID: "page2-b"},
		},
	})
	require.Len(t, items, 2)
	assert.Equal(t, []string{"page2-a", "page2-b"},
		[]string{items[0].SessionID, items[1].SessionID}, "顺序不变、无重复")
	assert.Equal(t, 4, total, "total 只按本页剔除数下调（best-effort）")
}

// TestResumableSessions_OfflineStillRejected ④：校验链不变——离线代理 409。
func TestResumableSessions_OfflineStillRejected(t *testing.T) {
	h := newRemoteHarness(t)
	_, _, err := h.svc.ResumableSessions(context.Background(), agentToken.UserID,
		agentToken.PublicID, `C:/work/demo`, 0, 50, true)
	require.Error(t, err)
	assert.Equal(t, http.StatusConflict, errStatusCode(t, err))
	assert.Equal(t, model.CodeAgentOffline, codeOfErr(t, err))
}

// errStatusCode 取服务错误的 HTTP 状态码。
func errStatusCode(t *testing.T, err error) int {
	t.Helper()
	var e *services.Error
	require.ErrorAs(t, err, &e)
	return e.Status
}
