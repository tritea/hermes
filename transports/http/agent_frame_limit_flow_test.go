// 帧读上限的分档用例（票 43，spec 决策 50）：认证前 32 KiB 挡超大首帧
// （1009，日志写明上限），认证后放宽到 4 MiB——生产里 200KB 的
// messages.append 是常态，不能被当成攻击掐断整条连接。全部走真实 WS 端点。
package http_test

import (
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// TestAgentWS_AuthenticatedLargeAppendProcessed ①：认证后 200KB 的
// messages.append 正常落库，连接保持打开（后续帧照常得到回应）。
func TestAgentWS_AuthenticatedLargeAppendProcessed(t *testing.T) {
	k := testkit.New(t)
	_, plain, _, tokenID, userID := newAgentUser(t, k, "big-append@example.com")
	seedAgentSession(t, k, userID, "row-big-append", "sid-big-append")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	big := strings.Repeat("长", 70_000) // ≈200KB（UTF-8 三字节/字）
	// seq 2：whitelist.announce 已占 seq 1（watermark 推进到 1）。
	writeAgentFrame(t, ws, agentFrame{
		Type: "messages.append", Seq: 2, ClaudeSessionID: "row-big-append",
		Messages: []agentIncomingMsg{{Role: "assistant", ContentType: "text", Text: big}},
	})
	// 连接仍活着：紧跟着的一帧得到错误回应（未知帧类型，读循环可达）。
	writeAgentFrame(t, ws, agentFrame{Type: "probe.alive"})
	f, err := readAgentFrame(t, ws)
	require.NoError(t, err, "大帧之后连接必须保持打开")
	assert.Equal(t, "error", f.Type)
	assert.Equal(t, "probe.alive", f.Received)

	// 大帧确实被当作正常消息处理：消息行落库（text 列是记录级密文，长度
	// 与明文不同；行存在即证明整帧被解码并处理，而不是被读上限截断）。
	var row model.AgentMessage
	require.NoError(t, k.DB.Where("claude_session_id = ?", "row-big-append").First(&row).Error,
		"200KB 的消息应完整处理并落库")
	assert.NotEmpty(t, row.Text)
	assert.Equal(t, "assistant", row.Role)
}

// TestAgentWS_PreAuthOversizedFrameClosed1009 ②：认证前的 64KB 帧按 1009
// （消息过大）关闭连接，服务端日志写明是读上限。
func TestAgentWS_PreAuthOversizedFrameClosed1009(t *testing.T) {
	rec := testkit.NewLogRecorder()
	k := testkit.New(t, testkit.Options{Log: rec.Logger()})

	ws := dialAgentWS(t, k)
	// 首帧就超限：64KB 的 auth 帧。
	writeAgentFrame(t, ws, agentFrame{Type: "auth", Token: strings.Repeat("x", 64<<10), Proto: 1})
	_, code := readAgentUntilClose(t, ws)
	assert.Equal(t, websocket.StatusMessageTooBig, websocket.StatusCode(code),
		"认证前超限的帧应按 1009 关闭（got %d）", code)

	require.Eventually(t, func() bool {
		return strings.Contains(rec.Output(), "read limit") &&
			strings.Contains(rec.Output(), "32768")
	}, 2*time.Second, 10*time.Millisecond,
		"服务端日志应写明超限与上限，实际：%s", rec.Output())
}
