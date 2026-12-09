// 代理通道 WS 端点的黑盒用例（票 01，ADR-0013）：首帧认证矩阵、
// 同 IP 未认证上限、Token 互斥与未知帧容错。
package http_test

import (
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

const goodTokenShape = "hermes_AAAAAAAAAAAA_BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"

// 认证成功：auth_ok 带 token 的 public_id，连接进注册表，
// 注册表的 Send 通道能把服务器帧送到这条连接。
func TestAgentWS_AuthOKAndSendChannel(t *testing.T) {
	k := testkit.New(t)
	_, plain, publicID, tokenID, _ := newAgentUser(t, k, "agent-owner@example.com")

	ws := dialAgentWS(t, k)
	ok := authenticate(t, ws, plain)
	assert.Equal(t, publicID, ok.AgentID, "agent_id 是 token 的 public_id")
	assert.True(t, k.Agents.Online(tokenID), "认证通过后进注册表")

	require.True(t, k.Agents.Send(tokenID, frameOf("ping")))
	f, err := readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "ping", f.Type)
}

// 错误凭证：auth_error 之后按策略违规（1008）断开；连接不进注册表。
func TestAgentWS_BadTokenGetsAuthErrorThenClose1008(t *testing.T) {
	k := testkit.New(t)
	_, _, _, tokenID, _ := newAgentUser(t, k, "agent-owner2@example.com")

	ws := dialAgentWS(t, k)
	writeAgentFrame(t, ws, agentFrame{Type: "auth", Token: goodTokenShape, Proto: 1})
	frames, code := readAgentUntilClose(t, ws)
	require.NotEmpty(t, frames)
	assert.Equal(t, "auth_error", frames[0].Type)
	assert.Equal(t, 1008, code, "应按策略违规关闭")
	assert.False(t, k.Agents.Online(tokenID))
}

// 互斥用例：hook 用途 token 不得连代理通道（auth_error + 1008）。
func TestAgentWS_HooksTokenRejected(t *testing.T) {
	k := testkit.New(t)
	_, _, _, tokenID, _ := newAgentUser(t, k, "agent-owner3@example.com")
	hooksToken := k.CreateAPIToken("本机")

	ws := dialAgentWS(t, k)
	writeAgentFrame(t, ws, agentFrame{Type: "auth", Token: hooksToken, Proto: 1})
	frames, code := readAgentUntilClose(t, ws)
	require.NotEmpty(t, frames)
	assert.Equal(t, "auth_error", frames[0].Type)
	assert.Equal(t, 1008, code)
	assert.False(t, k.Agents.Online(tokenID))
}

// 认证前的帧一律丢弃：ping 不产生任何回应帧，认证照常通过；auth_ok 之后
// 的下一帧必须是服务器主动下发的帧（有丢弃就没有排队给它的回应）。
// WHY 不用“读超时”断言无回应：coder/websocket 取消一次读会关闭整条连接，
// 探测“没有帧”只能靠帧流顺序。
func TestAgentWS_DiscardsFramesBeforeAuth(t *testing.T) {
	k := testkit.New(t)
	_, plain, _, tokenID, _ := newAgentUser(t, k, "agent-owner4@example.com")

	ws := dialAgentWS(t, k)
	writeAgentFrame(t, ws, agentFrame{Type: "ping"})
	authenticate(t, ws, plain)
	require.True(t, k.Agents.Send(tokenID, frameOf("ping")))
	f, err := readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "ping", f.Type, "认证前的 ping 不得产生任何回应帧")
}

// 认证超时：AuthTimeout 内没有合法 auth 帧就断开（1008）。
func TestAgentWS_AuthTimeoutClosesConnection(t *testing.T) {
	cfg := testkit.NewTestConfig(t)
	cfg.Agent.AuthTimeout = 300 * time.Millisecond
	k := testkit.New(t, testkit.Options{Cfg: cfg})
	_, _, _, _, _ = newAgentUser(t, k, "agent-owner5@example.com")

	ws := dialAgentWS(t, k)
	frames, code := readAgentUntilClose(t, ws)
	assert.Equal(t, 1008, code, "超时应按策略违规断开")
	_ = frames
}

// 同 IP 未认证并发连接上限：第 6 条连不上（上限 5）。
func TestAgentWS_LimitsUnauthPerIP(t *testing.T) {
	k := testkit.New(t)
	_, _, _, _, _ = newAgentUser(t, k, "agent-owner6@example.com")

	held := make([]*websocket.Conn, 0, 5)
	t.Cleanup(func() {
		for _, ws := range held {
			_ = ws.CloseNow()
		}
	})
	for i := 0; i < 5; i++ {
		conn := dialAgentWS(t, k)
		held = append(held, conn)
	}
	err := dialAgentWSErr(t, k)
	require.Error(t, err, "超过同 IP 上限的连接应被拒绝")
}

// 未知帧：回错误帧，连接不断，且仍能收到服务器下发的帧。
func TestAgentWS_UnknownFrameGetsErrorAndKeepsConnection(t *testing.T) {
	k := testkit.New(t)
	_, plain, _, tokenID, _ := newAgentUser(t, k, "agent-owner7@example.com")

	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, agentFrame{Type: "wat"})
	f, err := readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "error", f.Type)
	assert.Equal(t, "unknown_frame", f.Error)
	assert.Equal(t, "wat", f.Received)
	require.True(t, k.Agents.Send(tokenID, frameOf("ping")))
	f, err = readAgentFrame(t, ws)
	require.NoError(t, err)
	assert.Equal(t, "ping", f.Type)
}
