// 设备配对端点的黑盒用例（票 24）：POST /agent/proxies/{id}/pair 经 WS
// 转发 pair.request、等代理回 pair.result；GET .../devices 只读展示
// devices.report。服务器只做信封——配对请求帧里没有配对码字段（结构性
// 举证：agentFrame 里根本没有 code 可读）。
package http_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

// awaitPairRequestFrame 读到一条 pair.request（跳过其他帧）。
func awaitPairRequestFrame(t *testing.T, ws *websocket.Conn) agentFrame {
	t.Helper()
	for i := 0; i < 8; i++ {
		f, err := readAgentFrameWithin(t, ws, 2*time.Second)
		require.NoError(t, err, "等待 pair.request 超时")
		if f.Type == "pair.request" {
			return f
		}
	}
	t.Fatal("未收到 pair.request")
	return agentFrame{}
}

// TestAgentPair_HappyPath 配对成功（票 24 验收）：请求经 WS 到代理、回执
// 原样返回；配对帧里没有 code（AgentFrame 结构无该字段，结构上排除）。
func TestAgentPair_HappyPath(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "pair@example.com")
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	done := make(chan rawResult, 1)
	go func() {
		done <- doRawJSON(k, http.MethodPost, "/api/v1/agent/proxies/"+publicID+"/pair", access, map[string]any{
			"device_name":   "我的手机",
			"client_pubkey": "client-pub-b64",
			"client_proof":  "client-proof-hex",
		})
	}()
	req := awaitPairRequestFrame(t, ws)
	assert.Equal(t, "我的手机", req.DeviceName)
	assert.Equal(t, "client-pub-b64", req.ClientPubKey)
	assert.NotEmpty(t, req.RequestID)

	// 代理回执（seq=2：announce 已占 1）。代理发的是“服务器真实帧”形态。
	writeAgentFrame(t, ws, agentFrame{
		Type: "pair.result", Seq: 2, RequestID: req.RequestID,
		PairOK: true, DeviceID: "dev-1", ProxyPubKey: "proxy-pub", ProxyProof: "proxy-proof",
	})
	res := <-done
	require.Equal(t, http.StatusOK, res.status, "body: %s", string(res.body))
	env := decodeEnvelope(t, res)
	var out struct {
		DeviceID    string `json:"device_id"`
		ProxyPubKey string `json:"proxy_pubkey"`
		ProxyProof  string `json:"proxy_proof"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &out))
	assert.Equal(t, "dev-1", out.DeviceID)
	assert.Equal(t, "proxy-pub", out.ProxyPubKey)
	assert.Equal(t, "proxy-proof", out.ProxyProof)
}

// TestAgentPair_ShapeValidation 形状校验（票 24）：缺 client_pubkey → 400。
func TestAgentPair_ShapeValidation(t *testing.T) {
	k := testkit.New(t)
	access, _, publicID, _, _ := newAgentUser(t, k, "pair-shape@example.com")
	st, _ := k.DoJSON(http.MethodPost, "/api/v1/agent/proxies/"+publicID+"/pair", access, map[string]any{
		"device_name": "手机",
	})
	assert.Equal(t, http.StatusBadRequest, st)
}

// TestAgentPair_UnknownProxy 归属 404（票 24）。
func TestAgentPair_UnknownProxy(t *testing.T) {
	k := testkit.New(t)
	access, _, _, _, _ := newAgentUser(t, k, "pair-404@example.com")
	st, _ := k.DoJSON(http.MethodPost, "/api/v1/agent/proxies/nonexistent/pair", access, map[string]any{
		"device_name": "手机", "client_pubkey": "x", "client_proof": "y",
	})
	assert.Equal(t, http.StatusNotFound, st)
}

// TestAgentDevices_Report 已配对设备清单（票 24）：devices.report 之后
// GET /agent/proxies/{id}/devices 返回只读视图。
func TestAgentDevices_Report(t *testing.T) {
	k := testkit.New(t)
	access, plain, publicID, tokenID, _ := newAgentUser(t, k, "pair-devices@example.com")
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)
	writeAgentFrame(t, ws, whitelistAnnounceOf(1))
	waitAnnounced(t, k, tokenID)

	writeAgentFrame(t, ws, agentFrame{
		Type: "devices.report", Seq: 2,
		Devices: []agentPairedDev{{DeviceID: "dev-1", Name: "手机", CreatedAt: "2026-01-01T00:00:00Z"}},
	})
	require.Eventually(t, func() bool {
		st, env := k.DoJSON(http.MethodGet, "/api/v1/agent/proxies/"+publicID+"/devices", access, nil)
		if st != http.StatusOK {
			return false
		}
		var rows []agentPairedDev
		return json.Unmarshal(env.Data, &rows) == nil && len(rows) == 1
	}, 2*time.Second, 10*time.Millisecond)
}

// TestAgentPermission_ChallengeAndApprovalPassthrough 票 24 透传（端到端）：
// 代理帧上的挑战随请求详情带出（agent_challenge），决策体里的 approval 原样
// 进 permission.decision 帧（服务器只验形状，不验签）。
func TestAgentPermission_ChallengeAndApprovalPassthrough(t *testing.T) {
	k := testkit.New(t)
	access, plain, _, tokenID, userID := newAgentUser(t, k, "perm-challenge@example.com")
	rowID := "row-perm-challenge"
	seedAgentTokenSession(t, k, userID, rowID, "claude-challenge", tokenID)
	ws := dialAgentWS(t, k)
	authenticate(t, ws, plain)

	writeAgentFrame(t, ws, agentFrame{Type: "permission.request", Seq: 1,
		SessionRowID: rowID, ClaudeSessionID: "claude-challenge",
		ToolUseID: "call-ch", ToolName: "Bash",
		ToolInput: json.RawMessage(`{"command":"echo hi"}`),
		Risk:      "yellow",
		Nonce:     "nonce-1", ExpiresAt: 1731500000, ProxyFP: "fp-1", ProxySig: "sig-1",
	})
	requestID := pendingPermissionID(t, k, access, rowID)

	// 详情带出 agent_challenge（网页验签用）。
	st, env := k.DoJSON(http.MethodGet, "/api/v1/requests/"+requestID, access, nil)
	require.Equal(t, http.StatusOK, st)
	var detail struct {
		AgentChallenge *struct {
			ProxyFP   string `json:"proxy_fp"`
			Nonce     string `json:"nonce"`
			ExpiresAt int64  `json:"expires_at"`
			ProxySig  string `json:"proxy_sig"`
		} `json:"agent_challenge"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &detail))
	require.NotNil(t, detail.AgentChallenge)
	assert.Equal(t, "fp-1", detail.AgentChallenge.ProxyFP)
	assert.Equal(t, "nonce-1", detail.AgentChallenge.Nonce)

	// 决策体带 approval → permission.decision 帧原样透传。
	st, _ = k.DoJSON(http.MethodPost, "/api/v1/requests/"+requestID+"/decision", access, map[string]any{
		"type": "allow",
		"approval": map[string]any{
			"device_id": "dev-1", "nonce": "nonce-1", "expires_at": 1731500000, "sig": "sig-1",
		},
	})
	require.Equal(t, http.StatusOK, st)
	f := readDecision(t, ws)
	assert.Equal(t, "allow", f.Decision)
	require.NotNil(t, f.Approval)
	assert.Equal(t, "dev-1", f.Approval.DeviceID)
	assert.Equal(t, "sig-1", f.Approval.Sig)
}
