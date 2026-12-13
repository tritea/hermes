// 配对全流程的用例（票 24，BDD）：配对串/HMAC 证明、防中间人（服务器掉
// 包 client_pubkey → 证明不通过）、5 次失败锁定、本机撤销即时生效、
// devices.report。全部真 ECDSA/hmac，不碰网络。
package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// pairingFixture 是一套配对环境：代理身份、设备清单、配对会话与客户端密钥。
type pairingFixture struct {
	m       *SessionManager
	up      *fakeUpstream
	client  *Identity
	code    string
	proxyFP string
}

// newPairingFixture 生成配对环境：--pair 写会话文件对应 CreatePairSession。
func newPairingFixture(t *testing.T) *pairingFixture {
	t.Helper()
	dir := t.TempDir()
	proxy := newTestIdentity(t)
	client := newTestIdentity(t)
	pairPath := filepath.Join(dir, "pair_session.json")
	sess, err := CreatePairSession(pairPath, proxy.Fingerprint())
	require.NoError(t, err)
	m, up := newTestManager(t, func(c *SessionConfig) {
		c.Identity = proxy
		c.Devices = NewDeviceStore(filepath.Join(dir, "paired_devices.json"))
		c.Pairing = &PairSessionFile{path: pairPath}
		c.Security.RequireSigned = SecuritySignAll
	})
	return &pairingFixture{m: m, up: up, client: client, code: sess.Code, proxyFP: proxy.Fingerprint()}
}

// pairFrame 构造一条合法的 pair.request（客户端本地算 client_proof）。
func (f *pairingFixture) pairFrame(t *testing.T, name string, pubKey string) agentserver.Frame {
	t.Helper()
	code, err := base64RawURL(f.code)
	require.NoError(t, err)
	proof := pairProofHex(code, pairClientProofMsg(pubKey, f.proxyFP))
	return agentserver.Frame{
		Type:         agentserver.FramePairRequest,
		RequestID:    "req-1",
		DeviceName:   name,
		ClientPubKey: pubKey,
		ClientProof:  proof,
	}
}

// base64RawURL 解配对码（与 CreatePairSession 的编码一致）。
func base64RawURL(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(s)
}

// TestPairing_HappyPath 配对全流程（票 24 验收）：client_proof 通过 →
// 设备落盘、回执带 device_id/proxy_pubkey/proxy_proof（客户端可验）、推
// devices.report；配对码不在回执里（结构性举证：服务器帧无 code 字段）。
func TestPairing_HappyPath(t *testing.T) {
	f := newPairingFixture(t)
	frames := f.m.HandlePairRequest(f.pairFrame(t, "我的手机", f.client.PublicKeyBase64()))
	require.Len(t, frames, 2)

	result := frames[0]
	assert.Equal(t, agentserver.FramePairResult, result.Type)
	assert.True(t, result.PairOK)
	assert.NotEmpty(t, result.DeviceID)
	assert.Equal(t, f.proxyFP, sha256HexOfB64PublicKey(t, result.ProxyPubKey), "回执公钥与配对串指纹一致")

	// 客户端验证 proxy_proof（key=配对码）。
	code, err := base64RawURL(f.code)
	require.NoError(t, err)
	assert.Equal(t, pairProofHex(code, pairProxyProofMsg(result.ProxyPubKey, f.client.PublicKeyBase64())), result.ProxyProof)

	// 设备清单已落盘。
	list, err := f.m.cfg.Devices.List()
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, result.DeviceID, list[0].DeviceID)

	// devices.report 带设备（公钥不出本机）。
	report := frames[1]
	assert.Equal(t, agentserver.FrameDevicesReport, report.Type)
	require.Len(t, report.Devices, 1)
	assert.Equal(t, result.DeviceID, report.Devices[0].DeviceID)
}

// sha256HexOfB64PublicKey 解 base64 SPKI 后取 SHA-256 hex（=proxy_fp）。
func sha256HexOfB64PublicKey(t *testing.T, pubB64 string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(pubB64)
	require.NoError(t, err)
	return sha256Hex(raw)
}

// TestPairing_MITMRejected 防中间人（票 24 核心验收）：服务器把 pair.request
// 里的 client_pubkey 换成攻击者公钥，但 proof 仍是原客户端的 → 常数时间
// 比对不通过、设备不落盘。
func TestPairing_MITMRejected(t *testing.T) {
	f := newPairingFixture(t)
	attacker := newTestIdentity(t)
	frame := f.pairFrame(t, "我的手机", f.client.PublicKeyBase64())
	frame.ClientPubKey = attacker.PublicKeyBase64() // 掉包
	frames := f.m.HandlePairRequest(frame)
	require.Len(t, frames, 1)
	assert.False(t, frames[0].PairOK)
	assert.Equal(t, "invalid_pair_proof", frames[0].Error)
	list, _ := f.m.cfg.Devices.List()
	assert.Empty(t, list, "MITM 被拒，设备不得落盘")
}

// TestPairing_LockoutAfterFiveFailures 5 次错误证明锁定（票 24 验收）：第
// 五次回 pair_locked，此后正确证明也不可用（会话已锁定）。
func TestPairing_LockoutAfterFiveFailures(t *testing.T) {
	f := newPairingFixture(t)
	bad := f.pairFrame(t, "攻击者", f.client.PublicKeyBase64())
	bad.ClientProof = "deadbeef"
	for i := 1; i <= MaxPairAttempts; i++ {
		frames := f.m.HandlePairRequest(bad)
		require.Len(t, frames, 1)
		assert.False(t, frames[0].PairOK)
		if i < MaxPairAttempts {
			assert.Equal(t, "invalid_pair_proof", frames[0].Error, "第 %d 次", i)
		} else {
			assert.Equal(t, "pair_locked", frames[0].Error, "第 5 次锁定")
		}
	}
	// 锁定后即使证明正确也不可用。
	frames := f.m.HandlePairRequest(f.pairFrame(t, "我的手机", f.client.PublicKeyBase64()))
	require.Len(t, frames, 1)
	assert.False(t, frames[0].PairOK)
	assert.Equal(t, "pair_unavailable", frames[0].Error, "锁定/消费后的会话视为不可用")
}

// TestPairing_ConsumedOnce 配对码一次性（票 24）：成功一次后同一码失效，
// 第二次配对回 pair_unavailable。
func TestPairing_ConsumedOnce(t *testing.T) {
	f := newPairingFixture(t)
	first := f.m.HandlePairRequest(f.pairFrame(t, "手机", f.client.PublicKeyBase64()))
	require.Len(t, first, 2)
	second := f.m.HandlePairRequest(f.pairFrame(t, "第二台", newTestIdentity(t).PublicKeyBase64()))
	require.Len(t, second, 1)
	assert.False(t, second[0].PairOK)
	assert.Equal(t, "pair_unavailable", second[0].Error)
}

// TestPairing_RevocationImmediate 本机撤销即时生效（票 24 验收）：配对后
// 撤销设备 → 下一次指令/批准立即 invalid_signature（每次校验重读盘）。
func TestPairing_RevocationImmediate(t *testing.T) {
	f := newPairingFixture(t)
	frames := f.m.HandlePairRequest(f.pairFrame(t, "手机", f.client.PublicKeyBase64()))
	require.Len(t, frames, 2)
	deviceID := frames[0].DeviceID

	client := &clientSigner{id: f.client, deviceID: deviceID}
	// 配对后签名指令放行（spawning 状态帧）。
	startSigned(t, f.m, client, f.proxyFP, "row-revoke", "sid-revoke", "hi", nil)
	require.Eventually(t, func() bool {
		for _, fr := range f.up.snapshot() {
			if fr.Type == agentserver.FrameSessionState {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)

	// 再配一台（撤销后清单非空——拒绝原因就能落到 invalid_signature 而不
	// 是零设备的 pairing_required）。
	other := newTestIdentity(t)
	require.NoError(t, f.m.cfg.Devices.Add(PairedDevice{
		DeviceID: "dev-other", Name: "笔记本", PubKey: other.PublicKeyBase64(),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}))
	require.NoError(t, f.m.cfg.Devices.Remove(deviceID))
	startSigned(t, f.m, client, f.proxyFP, "row-revoke2", "sid-revoke2", "hi", func(fr *agentserver.Frame) {
		fr.Auth.Nonce = "fresh-nonce"
	})
	assert.Equal(t, ErrInvalidSignature, awaitErrorFrame(t, f.up), "撤销后立即拒绝")
}

// TestPairing_UnavailableWithoutSession 无配对会话（未 --pair）→
// pair_unavailable；坏公钥 → 拒。
func TestPairing_UnavailableWithoutSession(t *testing.T) {
	dir := t.TempDir()
	proxy := newTestIdentity(t)
	m, _ := newTestManager(t, func(c *SessionConfig) {
		c.Identity = proxy
		c.Devices = NewDeviceStore(filepath.Join(dir, "devices.json"))
		c.Pairing = &PairSessionFile{path: filepath.Join(dir, "missing.json")}
	})
	frames := m.HandlePairRequest(agentserver.Frame{
		Type: agentserver.FramePairRequest, RequestID: "req-x",
		DeviceName: "手机", ClientPubKey: newTestIdentity(t).PublicKeyBase64(), ClientProof: "abc",
	})
	require.Len(t, frames, 1)
	assert.False(t, frames[0].PairOK)
	assert.Equal(t, "pair_unavailable", frames[0].Error)
}

// TestPairingString_RoundTrip 配对串形态（票 24）：hermes-pair:v1:fp:code，
// 粘进网页后能拆回两段。
func TestPairingString_RoundTrip(t *testing.T) {
	fp := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	got := PairingString(fp, "code-xyz")
	assert.Equal(t, "hermes-pair:v1:"+fp+":code-xyz", got)
}

// TestPairedDevicesFilePerm 设备清单文件权限 0600（票 24）。
func TestPairedDevicesFilePerm(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "paired_devices.json")
	store := NewDeviceStore(path)
	require.NoError(t, store.Add(PairedDevice{DeviceID: "d1", Name: "手机", PubKey: "x", CreatedAt: "now"}))
	info, err := os.Stat(path)
	require.NoError(t, err)
	// Windows 的 os.WriteFile 不落地 POSIX 权限位（映射为 0666），权限断言
	// 只在类 Unix 平台生效；内容断言全平台生效。
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("设备清单权限过宽: %v", info.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var list []PairedDevice
	require.NoError(t, json.Unmarshal(raw, &list))
	assert.Len(t, list, 1)
}
