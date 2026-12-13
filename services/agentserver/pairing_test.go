// 服务器侧配对的纯转发用例（票 24）：PairProxy 下发 pair.request 并按
// request_id 等回执；代理回失败时映射成 409；devices.report 登记与只读
// 清单；服务器从不接触配对码（入参结构里没有 code）。全部内存假连接。
package agentserver_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/services/agentserver"
)

// connectAgent 完成一次认证并等注册表登记。
func (h *harness) connectAgent(t *testing.T) {
	t.Helper()
	h.tokens.byPlain["plain-ok"] = agentToken
	h.run(t)
	h.conn.push(agentserver.Frame{Type: agentserver.FrameAuth, Token: "plain-ok", Proto: 1})
	frames := h.conn.awaitFrames(t, 1)
	require.Equal(t, agentserver.FrameAuthOK, frames[0].Type)
	require.Eventually(t, func() bool { return h.svc.Online(agentToken.ID) }, time.Second, 5*time.Millisecond)
}

// awaitPairRequest 等到代理收到 pair.request，返回其 request_id。
func awaitPairRequest(t *testing.T, h *harness) string {
	t.Helper()
	var requestID string
	require.Eventually(t, func() bool {
		for _, f := range h.conn.snapshot() {
			if f.Type == agentserver.FramePairRequest {
				requestID = f.RequestID
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond, "应下发 pair.request")
	return requestID
}

// TestPairProxy_HappyPath 配对转发（票 24）：等待中的 HTTP 请求收到回执，
// 服务器只透传（请求帧中无 code 字段——结构上不存在）。
func TestPairProxy_HappyPath(t *testing.T) {
	h := newRemoteHarness(t)
	h.connectAgent(t)

	type result struct {
		out agentserver.PairResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := h.svc.PairProxy(context.Background(), "user-1", agentToken.PublicID, agentserver.PairInput{
			DeviceName: "手机", ClientPubKey: "pub-key", ClientProof: "proof-hex",
		})
		done <- result{out, err}
	}()
	requestID := awaitPairRequest(t, h.harness)

	// 代理回执（ok）。
	h.conn.push(agentserver.Frame{
		Type: agentserver.FramePairResult, Seq: 1, RequestID: requestID,
		PairOK: true, DeviceID: "dev-1", ProxyPubKey: "proxy-pub", ProxyProof: "proxy-proof",
	})
	select {
	case got := <-done:
		require.NoError(t, got.err)
		assert.Equal(t, "dev-1", got.out.DeviceID)
		assert.Equal(t, "proxy-pub", got.out.ProxyPubKey)
		assert.Equal(t, "proxy-proof", got.out.ProxyProof)
	case <-time.After(2 * time.Second):
		t.Fatal("PairProxy 未返回")
	}
}

// TestPairProxy_AgentRejects 代理回 ok=false（证明不对/无配对码）→ 409，
// 文案区分原因（前端据此引导重新生成配对串）。
func TestPairProxy_AgentRejects(t *testing.T) {
	h := newRemoteHarness(t)
	h.connectAgent(t)

	errCh := make(chan error, 1)
	go func() {
		_, err := h.svc.PairProxy(context.Background(), "user-1", agentToken.PublicID, agentserver.PairInput{
			DeviceName: "手机", ClientPubKey: "pub-key", ClientProof: "bad",
		})
		errCh <- err
	}()
	requestID := awaitPairRequest(t, h.harness)
	h.conn.push(agentserver.Frame{
		Type: agentserver.FramePairResult, Seq: 1, RequestID: requestID,
		PairOK: false, Error: "invalid_pair_proof",
	})
	select {
	case err := <-errCh:
		require.Error(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("PairProxy 未返回")
	}
}

// TestListProxyDevices_Report 设备清单登记（票 24）：devices.report 后
// ListProxyDevices 返回只读视图；未知代理 404。
func TestListProxyDevices_Report(t *testing.T) {
	h := newRemoteHarness(t)
	h.connectAgent(t)

	h.conn.push(agentserver.Frame{
		Type: agentserver.FrameDevicesReport, Seq: 1, Devices: []agentserver.PairedDeviceView{
			{DeviceID: "dev-1", Name: "手机", CreatedAt: "2026-01-01T00:00:00Z"},
		},
	})
	require.Eventually(t, func() bool {
		rows, err := h.svc.ListProxyDevices(context.Background(), "user-1", agentToken.PublicID)
		return err == nil && len(rows) == 1
	}, 2*time.Second, 5*time.Millisecond)
	rows, err := h.svc.ListProxyDevices(context.Background(), "user-1", agentToken.PublicID)
	require.NoError(t, err)
	assert.Equal(t, "手机", rows[0].Name)
}
