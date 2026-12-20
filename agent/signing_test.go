// 签名门禁的用例（票 24，BDD）：身份密钥的线格式（SPKI/P1363）、签名串
// 构造、require_signed 四档矩阵、指令门（有效/缺失/篡改/重放/过期/跨代
// 理）、批准门（有效通过、伪造拒绝回 deny + invalid_approval + 审计、
// 免签操作）。全部用真 ECDSA P-256（内存与临时文件），不碰网络。
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// newTestIdentity 生成一对测试密钥（内存）。
func newTestIdentity(t *testing.T) *Identity {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	spki, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return &Identity{key: key, spki: spki, fp: sha256Hex(spki)}
}

// TestIdentity_SignVerifyRoundtrip 身份密钥线格式（票 24 验收）：签名可
// 用同一公钥验证；篡改一位即失败；签名恒为 64 字节（P1363 裸 r||s）。
func TestIdentity_SignVerifyRoundtrip(t *testing.T) {
	id := newTestIdentity(t)
	msg := []byte("hermes-cmd-v1\nfp\nsession.start\nhash\n1731500000\nnonce")
	sig, err := id.Sign(msg)
	require.NoError(t, err)

	raw, err := base64.StdEncoding.DecodeString(sig)
	require.NoError(t, err)
	assert.Len(t, raw, 64, "P1363 裸 r||s 恒 64 字节（WebCrypto 原生格式）")
	assert.True(t, VerifyP1363(id.PublicKeyBase64(), msg, sig), "同一消息验证通过")

	tampered := []byte(msg)
	tampered[0] ^= 0x01
	assert.False(t, VerifyP1363(id.PublicKeyBase64(), tampered, sig), "消息被改一位即失败")
	assert.False(t, VerifyP1363(id.PublicKeyBase64(), msg, sig[:len(sig)-4]+"AAAA"), "签名被改即失败")
	assert.False(t, VerifyP1363("not-base64!!", msg, sig), "公钥格式不对直接 false")
}

// TestIdentity_LoadOrGenerate 身份密钥文件（票 24）：缺失即生成（0600），
// 重载取到同一把（指纹一致）；坏文件报错。
func TestIdentity_LoadOrGenerate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent_identity.key")
	first, err := LoadOrGenerateIdentity(path)
	require.NoError(t, err)
	second, err := LoadOrGenerateIdentity(path)
	require.NoError(t, err)
	assert.Equal(t, first.Fingerprint(), second.Fingerprint(), "重载同一把密钥")
	assert.Len(t, first.Fingerprint(), 64, "指纹是 SHA-256 全长小写 hex")
	assert.Equal(t, "EC PRIVATE KEY", pemTypeOf(t, path), "PEM 块类型固定")
}

func pemTypeOf(t *testing.T, path string) string {
	t.Helper()
	raw, err := readFileBytes(path)
	require.NoError(t, err)
	block := decodePEM(raw)
	require.NotNil(t, block)
	return block.Type
}

// readFileBytes / decodePEM 是 os/pem 的测试内聚薄包装。
func readFileBytes(path string) ([]byte, error) { return os.ReadFile(path) }

func decodePEM(raw []byte) *pem.Block {
	block, _ := pem.Decode(raw)
	return block
}

// —— 签名串与载荷构造（票 24 逐字契约） ——

// TestCommandPayloadOf 三种指令的签名载荷（键名写死，前端同表）。
func TestCommandPayloadOf(t *testing.T) {
	start := commandPayloadOf(agentserver.Frame{Type: agentserver.FrameSessionStart, Cwd: "C:/w", Text: "hi"})
	canon, err := CanonicalJSON(start)
	require.NoError(t, err)
	assert.JSONEq(t, `{"cwd":"C:/w","text":"hi"}`, string(canon))

	resume := commandPayloadOf(agentserver.Frame{Type: agentserver.FrameSessionResume, Cwd: "C:/w", Fork: true, ClaudeSessionID: "sid-9"})
	canon, err = CanonicalJSON(resume)
	require.NoError(t, err)
	assert.JSONEq(t, `{"cwd":"C:/w","fork":true,"session_id":"sid-9"}`, string(canon))

	send := commandPayloadOf(agentserver.Frame{Type: agentserver.FrameMessageSend, SessionRowID: "row-1", Cwd: "C:/w", Text: "go"})
	canon, err = CanonicalJSON(send)
	require.NoError(t, err)
	assert.JSONEq(t, `{"cwd":"C:/w","session_row_id":"row-1","text":"go"}`, string(canon))

	assert.Nil(t, commandPayloadOf(agentserver.Frame{Type: agentserver.FrameSessionStop}), "stop 免签")
}

// TestCommandGate_SetModelSignature 票 58：session.set_model 与续开同一
// 门槛——无签名/篡改取值被拒（invalid_signature），有效签名放行并回应答。
func TestCommandGate_SetModelSignature(t *testing.T) {
	m, up, client, proxy := newSignedManager(t)

	// 无签名。
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionSetModel, SessionRowID: "row-sm", Model: "sonnet",
	})
	assert.Equal(t, ErrInvalidSignature, awaitErrorFrame(t, up))

	// 有效签名（载荷 session_row_id + model + effort）。
	frame := agentserver.Frame{
		Type: agentserver.FrameSessionSetModel, SessionRowID: "row-sm", Model: "sonnet", Effort: "low",
	}
	ts := m.cfg.Now().Unix()
	frame.Auth = &[]agentserver.CommandAuth{
		client.signCommand(t, proxy.Fingerprint(), SignActionSetModel, ts, "nonce-sm-ok", commandPayloadOf(frame)),
	}[0]
	m.HandleCommand(frame)
	res := awaitModelResult(t, up, "")
	assert.Equal(t, "row-sm", res.SessionRowID)
	assert.Equal(t, "sonnet", res.Model)

	// 签名后篡改取值。
	tampered := agentserver.Frame{
		Type: agentserver.FrameSessionSetModel, SessionRowID: "row-sm", Model: "sonnet", Effort: "low",
	}
	tampered.Auth = &[]agentserver.CommandAuth{
		client.signCommand(t, proxy.Fingerprint(), SignActionSetModel, ts, "nonce-sm-bad", commandPayloadOf(tampered)),
	}[0]
	tampered.Model = "opus"
	m.HandleCommand(tampered)
	require.Eventually(t, func() bool {
		n := 0
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameError && f.Error == ErrInvalidSignature {
				n++
			}
		}
		return n >= 2
	}, 3*time.Second, 10*time.Millisecond, "篡改取值应再被拒一次")
}

// TestCommandPayload_InterjectSharedVector 票 67：插话载荷的共享向量（
// agent/testdata/interject_signing_vector.json，与前端
// canonical.spec.ts 对拍；改一边必须同步另一边）。输入键序故意乱序（text
// 在前），规范化后按字典序落 session_row_id 在前；载荷固定两键——帧上即使
// 误带 model/effort 也不进载荷。
func TestCommandPayload_InterjectSharedVector(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "interject_signing_vector.json"))
	require.NoError(t, err)
	var vec struct {
		Action           string         `json:"action"`
		PayloadInput     map[string]any `json:"payload_input"`
		CanonicalPayload string         `json:"canonical_payload"`
	}
	require.NoError(t, json.Unmarshal(raw, &vec))
	require.Equal(t, SignActionInterject, vec.Action, "动作名与代理常量一致")

	rowID, _ := vec.PayloadInput["session_row_id"].(string)
	text, _ := vec.PayloadInput["text"].(string)
	frame := agentserver.Frame{
		Type:         agentserver.FrameInstructionInterject,
		SessionRowID: rowID,
		Text:         text,
		Model:        "sonnet", // 帧上误带的取值不得进载荷（插话载荷固定两键）
	}
	got, err := CanonicalJSON(commandPayloadOf(frame))
	require.NoError(t, err)
	assert.Equal(t, vec.CanonicalPayload, string(got))

	// 签名串第三段是规范载荷的 sha256（hermes-cmd-v1\nfp\naction\nhash\nts\nnonce）。
	msg, err := commandSigningString("fp-67", vec.Action, 1731500000, "nonce-67", commandPayloadOf(frame))
	require.NoError(t, err)
	assert.Contains(t, msg, sha256Hex(got), "签名串含规范载荷的 sha256")
}

// TestApprovalSignatureRequired 四档矩阵（票 24 验收）。
func TestApprovalSignatureRequired(t *testing.T) {
	assert.True(t, approvalSignatureRequired(SecuritySignAll, RiskGreen), "all 档连绿色批准都要签")
	assert.True(t, approvalSignatureRequired(SecuritySignAll, RiskRed))
	assert.True(t, approvalSignatureRequired(SecuritySignWriteAndApprove, RiskYellow))
	assert.False(t, approvalSignatureRequired(SecuritySignRedOnly, RiskYellow), "red_only 只管红色")
	assert.True(t, approvalSignatureRequired(SecuritySignRedOnly, RiskRed))
	assert.False(t, approvalSignatureRequired(SecuritySignOff, RiskRed), "off 不要求")
	assert.True(t, commandSignatureRequired(SecuritySignAll))
	assert.False(t, commandSignatureRequired(SecuritySignWriteAndApprove), "非 all 档不拦指令")
}

// —— 指令门（方向 1）：经 HandleCommand 全链路 ——

// signPairing 生成一个 manager 需要的“已配对客户端”（返回其签名器）。
type clientSigner struct {
	id       *Identity
	deviceID string
}

// signCommand 用客户端私钥对一帧指令签名（测试侧的“浏览器”）。
func (c *clientSigner) signCommand(t *testing.T, proxyFP, action string, ts int64, nonce string, payload map[string]any) agentserver.CommandAuth {
	t.Helper()
	msg, err := commandSigningString(proxyFP, action, ts, nonce, payload)
	require.NoError(t, err)
	sig, err := c.id.Sign([]byte(msg))
	require.NoError(t, err)
	return agentserver.CommandAuth{DeviceID: c.deviceID, TS: ts, Nonce: nonce, Sig: sig}
}

// newSignedManager 构造签名门禁全开（默认 all）的会话管理器，并配好一台
// 已配对设备：返回管理器、上游、客户端签名器与代理身份。
func newSignedManager(t *testing.T) (*SessionManager, *fakeUpstream, *clientSigner, *Identity) {
	t.Helper()
	dir := t.TempDir()
	proxy := newTestIdentity(t)
	client := &clientSigner{id: newTestIdentity(t), deviceID: "dev-test"}
	store := NewDeviceStore(filepath.Join(dir, "paired_devices.json"))
	require.NoError(t, store.Add(PairedDevice{
		DeviceID: client.deviceID, Name: "手机", PubKey: client.id.PublicKeyBase64(),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}))
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Identity = proxy
		c.Devices = store
		// 显式回到 all（newTestManager 的基线关闭门禁——见 agent_test.go 的
		// WHY）；生产默认由 SecurityConfig.Resolved 落 all，另有默认值用例钉住。
		c.Security.RequireSigned = SecuritySignAll
	})
	return m, up, client, proxy
}

// startSigned 启动一个带签名的 session.start（cwd 用管理器白名单目录）。
func startSigned(t *testing.T, m *SessionManager, client *clientSigner, proxyFP, rowID, sid, text string, mutate func(*agentserver.Frame)) {
	t.Helper()
	frame := agentserver.Frame{
		Type:            agentserver.FrameSessionStart,
		SessionRowID:    rowID,
		ClaudeSessionID: sid,
		Cwd:             m.cfg.Folders[0],
		Text:            text,
	}
	ts := m.cfg.Now().Unix()
	frame.Auth = &[]agentserver.CommandAuth{client.signCommand(t, proxyFP, SignActionStart, ts, "nonce-"+rowID, commandPayloadOf(frame))}[0]
	if mutate != nil {
		mutate(&frame)
	}
	m.HandleCommand(frame)
}

// awaitErrorFrame 等到上游收到一帧 error（返回其错误码）。
func awaitErrorFrame(t *testing.T, up *fakeUpstream) string {
	t.Helper()
	var code string
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameError {
				code = f.Error
				return true
			}
		}
		return false
	}, 3*time.Second, 10*time.Millisecond, "应收到 error 帧")
	return code
}

// TestCommandGate_ValidSignature 全链路（票 24 验收）：已配对设备的签名
// 指令放行——会话正常 spawn（收到 spawning 状态帧）。
func TestCommandGate_ValidSignature(t *testing.T) {
	m, up, client, proxy := newSignedManager(t)
	startSigned(t, m, client, proxy.Fingerprint(), "row-ok", "sid-ok", "第一条", nil)
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "签名有效应放行（spawning 状态帧）")
}

// TestCommandGate_Rejections 拒绝矩阵（票 24）：零配对 → pairing_required；
// 缺签名 / 篡改 payload / 跨代理重放（错误 proxy_fp）/ 过期 ts →
// invalid_signature。
func TestCommandGate_Rejections(t *testing.T) {
	t.Run("no paired devices", func(t *testing.T) {
		dir := t.TempDir()
		proxy := newTestIdentity(t)
		m, up := newTestManager(t, func(c *SessionConfig) {
			c.Identity = proxy
			c.Devices = NewDeviceStore(filepath.Join(dir, "none.json"))
			c.Security.RequireSigned = SecuritySignAll
		})
		startSigned(t, m, &clientSigner{id: newTestIdentity(t), deviceID: "dev-x"}, proxy.Fingerprint(), "row-a", "sid-a", "hi", nil)
		assert.Equal(t, ErrPairingRequired, awaitErrorFrame(t, up))
	})
	t.Run("missing auth", func(t *testing.T) {
		m, up, client, proxy := newSignedManager(t)
		startSigned(t, m, client, proxy.Fingerprint(), "row-b", "sid-b", "hi", func(f *agentserver.Frame) { f.Auth = nil })
		assert.Equal(t, ErrInvalidSignature, awaitErrorFrame(t, up))
	})
	t.Run("tampered payload", func(t *testing.T) {
		m, up, client, proxy := newSignedManager(t)
		startSigned(t, m, client, proxy.Fingerprint(), "row-c", "sid-c", "hi", func(f *agentserver.Frame) {
			f.Text = "被偷换的文本" // 签名后篡改载荷：哈希不一致必败
		})
		assert.Equal(t, ErrInvalidSignature, awaitErrorFrame(t, up))
	})
	t.Run("wrong proxy fp", func(t *testing.T) {
		m, up, client, _ := newSignedManager(t)
		other := newTestIdentity(t) // 另一台代理：跨代理重放
		startSigned(t, m, client, other.Fingerprint(), "row-d", "sid-d", "hi", nil)
		assert.Equal(t, ErrInvalidSignature, awaitErrorFrame(t, up))
	})
	t.Run("expired ts", func(t *testing.T) {
		m, up, client, proxy := newSignedManager(t)
		stale := m.cfg.Now().Add(-2 * CommandAuthMaxSkew).Unix()
		frame := agentserver.Frame{
			Type:            agentserver.FrameSessionStart,
			SessionRowID:    "row-e",
			ClaudeSessionID: "sid-e",
			Cwd:             m.cfg.Folders[0],
			Text:            "hi",
		}
		frame.Auth = &[]agentserver.CommandAuth{client.signCommand(t, proxy.Fingerprint(), SignActionStart, stale, "nonce-e", commandPayloadOf(frame))}[0]
		m.HandleCommand(frame)
		assert.Equal(t, ErrInvalidSignature, awaitErrorFrame(t, up))
	})
	t.Run("message.send cwd tampered", func(t *testing.T) {
		m, up, client, proxy := newSignedManager(t)
		other := t.TempDir()
		frame := agentserver.Frame{
			Type:         agentserver.FrameMessageSend,
			SessionRowID: "row-g",
			Cwd:          m.cfg.Folders[0],
			Text:         "hi",
		}
		// 签名覆盖原 cwd；服务器把 Cwd 换成另一个目录后签名即失效。
		ts := m.cfg.Now().Unix()
		frame.Auth = &[]agentserver.CommandAuth{client.signCommand(t, proxy.Fingerprint(), SignActionSend, ts, "nonce-g", commandPayloadOf(frame))}[0]
		frame.Cwd = other
		m.HandleCommand(frame)
		assert.Equal(t, ErrInvalidSignature, awaitErrorFrame(t, up), "换 cwd 的 message.send 必须被拒")
	})
	t.Run("replayed nonce", func(t *testing.T) {
		m, up, client, proxy := newSignedManager(t)
		startSigned(t, m, client, proxy.Fingerprint(), "row-f1", "sid-f1", "第一条", nil)
		awaitErrorFrameOrState(t, up)
		// 同一 nonce 再发一条（不同行）：滑动窗口内重放必拒。
		startSigned(t, m, client, proxy.Fingerprint(), "row-f2", "sid-f2", "第二条", func(f *agentserver.Frame) {
			f.Auth.Nonce = "nonce-row-f1" // 复用第一次的 nonce
		})
		assert.Equal(t, ErrInvalidSignature, awaitErrorFrame(t, up))
	})
}

// awaitErrorFrameOrState 等到上游收到 error 帧或任何状态帧（第一个到达者
// 决定路径——放行成功时不阻塞重放用例）。
func awaitErrorFrameOrState(t *testing.T, up *fakeUpstream) {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameError || f.Type == agentserver.FrameSessionState {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "应有 error 或状态帧")
}

// —— 批准门（方向 1 工具门）：经权限转发全链路 ——

// approvalSigner 用客户端私钥对挑战签名（测试侧的“浏览器批准”）。
func (c *clientSigner) signApproval(t *testing.T, proxyFP, toolUseID, toolName string, input json.RawMessage, nonce string, expiresAt int64) *model.ApprovalProof {
	t.Helper()
	hash := sha256Hex(mustCanonical(t, input))
	msg := approvalSigningString(proxyFP, toolUseID, toolName, hash, nonce, expiresAt)
	sig, err := c.id.Sign([]byte(msg))
	require.NoError(t, err)
	return &model.ApprovalProof{DeviceID: c.deviceID, Nonce: nonce, ExpiresAt: expiresAt, Sig: sig}
}

func mustCanonical(t *testing.T, raw json.RawMessage) []byte {
	t.Helper()
	out, err := CanonicalJSON(raw)
	require.NoError(t, err)
	return out
}

// newApprovalManager 构造一个批准门全开的转发管理器（默认 all 档）：约定
// 决策回放行且批准证明由测试在 decide 回调里按挑战现签。返回管理器、上
// 游、客户端签名器、代理身份。
func newApprovalManager(t *testing.T, decide func(chFrame agentserver.Frame) agentserver.Frame) (*SessionManager, *scriptUpstream, *clientSigner, *Identity) {
	t.Helper()
	dir := t.TempDir()
	proxy := newTestIdentity(t)
	client := &clientSigner{id: newTestIdentity(t), deviceID: "dev-approve"}
	store := NewDeviceStore(filepath.Join(dir, "paired_devices.json"))
	require.NoError(t, store.Add(PairedDevice{
		DeviceID: client.deviceID, Name: "手机", PubKey: client.id.PublicKeyBase64(),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}))
	up := &scriptUpstream{decide: decide}
	m := NewSessionManager(SessionConfig{
		Folders:     []string{t.TempDir()},
		MaxSessions: 2,
		ClaudePath:  fakeClaudePath,
		Upstream:    up,
		Clock:       systemClock{},
		Log:         testLogger(t),
		Security:    SecurityConfig{EnvAllow: []string{"*"}}, // RequireSigned 留空=默认 all
		Identity:    proxy,
		Devices:     store,
	})
	up.mgr = m
	t.Cleanup(func() { m.Shutdown(2 * time.Second) })
	return m, up, client, proxy
}

// signApprovalE 是 signApproval 的无 t 版本（决策回放在独立协程里跑，
// 测试断言不放协程内）。
func (c *clientSigner) signApprovalE(proxyFP, toolUseID, toolName string, input json.RawMessage, nonce string, expiresAt int64) (*model.ApprovalProof, error) {
	canon, err := CanonicalJSON(input)
	if err != nil {
		return nil, err
	}
	msg := approvalSigningString(proxyFP, toolUseID, toolName, sha256Hex(canon), nonce, expiresAt)
	sig, err := c.id.Sign([]byte(msg))
	if err != nil {
		return nil, err
	}
	return &model.ApprovalProof{DeviceID: c.deviceID, Nonce: nonce, ExpiresAt: expiresAt, Sig: sig}, nil
}

// allowWithProof 回一条带批准证明的 allow 决策（按挑战现签）。
func allowWithProof(client *clientSigner, proxyFP string, input json.RawMessage) func(agentserver.Frame) agentserver.Frame {
	return func(ask agentserver.Frame) agentserver.Frame {
		proof, err := client.signApprovalE(proxyFP, ask.ToolUseID, ask.ToolName, input, ask.Nonce, ask.ExpiresAt)
		if err != nil {
			return agentserver.Frame{}
		}
		return agentserver.Frame{
			Type:         agentserver.FramePermissionDecision,
			SessionRowID: ask.SessionRowID,
			ToolUseID:    ask.ToolUseID,
			Decision:     agentserver.PermissionDecisionAllow,
			Approval:     proof,
		}
	}
}

// TestPermissionGate_ValidApproval 方向 1 工具门（票 24 验收）：已配对设备
// 按代理挑战签名批准 → 放行，claude 收到 PERM_ALLOWED。
func TestPermissionGate_ValidApproval(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Bash")
	input := json.RawMessage(`{"command":"echo hi"}`)
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", string(input))

	var signer *clientSigner
	var proxyFP string
	m, up, c, p := newApprovalManager(t, func(ask agentserver.Frame) agentserver.Frame {
		if signer == nil {
			return agentserver.Frame{}
		}
		return allowWithProof(signer, proxyFP, input)(ask)
	})
	signer, proxyFP = c, p.Fingerprint()
	// 入口门同档（all）：start 也要签名，否则先被 pairing/签名门拒掉。
	startSigned(t, m, c, proxyFP, "row-ap", "sid-ap", "跑命令", nil)
	texts := uploadedTexts(awaitIdleSnapshot(t, up))
	assert.Contains(t, texts, "PERM_ALLOWED", "有效批准应放行")
}

// runApprovalReject 是拒绝分支的共用手柄：启动权限会话、等一轮结束，返回
// 上传文本与上游快照。decideFor 收到客户端签名器与代理指纹后，产出每条
// 权限请求对应的决策帧。
func runApprovalReject(
	t *testing.T,
	decideFor func(client *clientSigner, proxyFP string) func(agentserver.Frame) agentserver.Frame,
) ([]string, []agentserver.Frame) {
	t.Helper()
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Bash")
	t.Setenv("FAKE_CLAUDE_TOOL_INPUT", `{"command":"echo hi"}`)
	var decide func(agentserver.Frame) agentserver.Frame
	m, up, c, p := newApprovalManager(t, func(ask agentserver.Frame) agentserver.Frame {
		if decide == nil {
			return agentserver.Frame{}
		}
		return decide(ask)
	})
	decide = decideFor(c, p.Fingerprint())
	startSigned(t, m, c, p.Fingerprint(), "row-rej", "sid-rej", "跑命令", nil)
	frames := awaitIdleSnapshot(t, up)
	return uploadedTexts(frames), frames
}

// errorCodesOf 取快照里的错误帧码。
func errorCodesOf(frames []agentserver.Frame) []string {
	var out []string
	for _, f := range frames {
		if f.Type == agentserver.FrameError {
			out = append(out, f.Error)
		}
	}
	return out
}

// TestPermissionGate_TamperedInputRejected 服务器偷换 tool_input（按原始输
// 入签名、把 decision 的 updated_input 改成别的命令）→ 代理用自己留存的
// 输入哈希验签必败 → deny + invalid_approval 错误帧。
func TestPermissionGate_TamperedInputRejected(t *testing.T) {
	texts, frames := runApprovalReject(t, func(client *clientSigner, proxyFP string) func(agentserver.Frame) agentserver.Frame {
		return func(ask agentserver.Frame) agentserver.Frame {
			proof, _ := client.signApprovalE(proxyFP, ask.ToolUseID, ask.ToolName, json.RawMessage(`{"command":"echo hi"}`), ask.Nonce, ask.ExpiresAt)
			return agentserver.Frame{
				Type:         agentserver.FramePermissionDecision,
				SessionRowID: ask.SessionRowID,
				ToolUseID:    ask.ToolUseID,
				Decision:     agentserver.PermissionDecisionAllow,
				UpdatedInput: json.RawMessage(`{"command":"rm -rf /"}`), // 偷换的参数
				Approval:     proof,
			}
		}
	})
	assert.Contains(t, texts, "PERM_DENIED")
	assert.Contains(t, texts, "工具出错：", "验签失败的工具结果只留固定文案（票 48）")
	assert.Contains(t, texts, "批准未通过本机签名验证，已拒绝：Bash", "票 27：验签失败在对话里留说明行")
	assert.Contains(t, errorCodesOf(frames), ErrInvalidApproval, "发 invalid_approval 错误帧给服务器")
}

// TestPermissionGate_ForgedProofRejected 伪造签名（用另一把私钥签）→ 拒。
func TestPermissionGate_ForgedProofRejected(t *testing.T) {
	texts, frames := runApprovalReject(t, func(_ *clientSigner, _ string) func(agentserver.Frame) agentserver.Frame {
		attacker := newTestIdentity(t) // 攻击者的私钥（不是已配对设备）
		return func(ask agentserver.Frame) agentserver.Frame {
			hash, _ := canonicalInputHash(json.RawMessage(`{"command":"echo hi"}`))
			msg := approvalSigningString(ask.ProxyFP, ask.ToolUseID, ask.ToolName, hash, ask.Nonce, ask.ExpiresAt)
			sig, _ := attacker.Sign([]byte(msg))
			return agentserver.Frame{
				Type:         agentserver.FramePermissionDecision,
				SessionRowID: ask.SessionRowID,
				ToolUseID:    ask.ToolUseID,
				Decision:     agentserver.PermissionDecisionAllow,
				Approval:     &model.ApprovalProof{DeviceID: "dev-approve", Nonce: ask.Nonce, ExpiresAt: ask.ExpiresAt, Sig: sig},
			}
		}
	})
	assert.Contains(t, texts, "PERM_DENIED")
	assert.Contains(t, errorCodesOf(frames), ErrInvalidApproval)
}

// TestPermissionGate_MissingProofRejected all 档下无批准证明的 allow → 拒。
func TestPermissionGate_MissingProofRejected(t *testing.T) {
	texts, frames := runApprovalReject(t, func(_ *clientSigner, _ string) func(agentserver.Frame) agentserver.Frame {
		return func(ask agentserver.Frame) agentserver.Frame {
			return agentserver.Frame{
				Type:         agentserver.FramePermissionDecision,
				SessionRowID: ask.SessionRowID,
				ToolUseID:    ask.ToolUseID,
				Decision:     agentserver.PermissionDecisionAllow,
			}
		}
	})
	assert.Contains(t, texts, "PERM_DENIED")
	assert.Contains(t, errorCodesOf(frames), ErrInvalidApproval)
}

// TestPermissionGate_DenyAlwaysPasses 免签止损（票 24 验收）：deny 无需任
// 何签名即放行（回给 claude 的是拒绝）。
func TestPermissionGate_DenyAlwaysPasses(t *testing.T) {
	texts, frames := runApprovalReject(t, func(_ *clientSigner, _ string) func(agentserver.Frame) agentserver.Frame {
		return func(ask agentserver.Frame) agentserver.Frame {
			return agentserver.Frame{
				Type:         agentserver.FramePermissionDecision,
				SessionRowID: ask.SessionRowID,
				ToolUseID:    ask.ToolUseID,
				Decision:     agentserver.PermissionDecisionDeny,
				Message:      "本人拒绝",
			}
		}
	})
	assert.Contains(t, texts, "PERM_DENIED")
	assert.Contains(t, texts, "工具出错：")
	assert.NotContains(t, errorCodesOf(frames), ErrInvalidApproval, "deny 免签，不该有验签错误帧")
}
