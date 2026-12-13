// 配对（票 24，security-design §5 B 层）：防中间人的双向配对全在本机完成
// ——代理在电脑上打印配对串（含 proxy_fp 与一次性配对码），网页本地算
// client_proof（配对码绝不上传服务器），服务器纯转发。本文件收口三件事：
// 已配对设备清单（paired_devices.json，0600，撤销即时生效）、一次性配对
// 会话（pair_session.json，0600，5 分钟 TTL、5 次失败锁定）、pair.request
// 的处理。HMAC 证明与验证用 hmac.Equal 常数时间比较。
package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"os"
	"path/filepath"
	"sync"
	"time"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// 配对常量（票 24，只增不改）。
const (
	// PairSessionTTL 是一次性配对码的有效窗口；MaxPairAttempts 是失败
	// 尝试上限（到点锁定/作废）。
	PairSessionTTL  = 5 * time.Minute
	MaxPairAttempts = 5
	// pairFilePerm / pairDirPerm 是配对相关本机文件的权限（只属主）。
	pairFilePerm = 0o600
	pairDirPerm  = 0o700
	// pairingPrefix 是控制台展示的配对串前缀（含版本，只增不改）。
	pairingPrefix = "hermes-pair:v1:"
	// HMAC 标签（票 24 规范逐字）：client_proof = HMAC(key=code,
	// "pair-client:" + client_pubkey + ":" + proxy_fp)。
	pairClientLabel = "pair-client:"
	// proxy_proof = HMAC(key=code, "pair-proxy:" + proxy_pubkey + ":" +
	// client_pubkey)。
	pairProxyLabel = "pair-proxy:"
)

// PairedDevice 是 paired_devices.json 里的一台已配对设备。
type PairedDevice struct {
	DeviceID   string `json:"device_id"`
	Name       string `json:"name"`
	PubKey     string `json:"pubkey"`
	CreatedAt  string `json:"created_at"`
	LastUsedAt string `json:"last_used_at,omitempty"`
}

// DeviceStore 是已配对设备的本机清单：每次读都从盘重读——本机撤销
// （--revoke-device）不需要重启代理即时生效（票 24 验收）。
type DeviceStore struct {
	mu   sync.Mutex
	path string
}

// NewDeviceStore 构造设备清单存取器。
func NewDeviceStore(path string) *DeviceStore { return &DeviceStore{path: path} }

// List 读全量清单（文件缺失视为空清单）。
func (s *DeviceStore) List() ([]PairedDevice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return readDevices(s.path)
}

// readDevices 从盘读清单；文件不存在返回空切片（首次配对前的合法状态）。
func readDevices(path string) ([]PairedDevice, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []PairedDevice{}, nil
		}
		return nil, fmt.Errorf("failed to read paired devices %s: %w", path, err)
	}
	var out []PairedDevice
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("failed to parse paired devices %s: %w", path, err)
	}
	return out, nil
}

// writeDevices 原子写清单（0600）：先写临时文件再 rename，避免半行 JSON。
func writeDevices(path string, list []PairedDevice) error {
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal devices: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, pairDirPerm); err != nil {
			return fmt.Errorf("failed to create devices file dir: %w", err)
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, pairFilePerm); err != nil {
		return fmt.Errorf("failed to write devices tmp file: %w", err)
	}
	return os.Rename(tmp, path)
}

// Add 登记一台新设备（已存在同 device_id 时报错——id 是随机 UUID）。
func (s *DeviceStore) Add(dev PairedDevice) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := readDevices(s.path)
	if err != nil {
		return err
	}
	for _, row := range list {
		if row.DeviceID == dev.DeviceID {
			return fmt.Errorf("device %s already paired", dev.DeviceID)
		}
	}
	list = append(list, dev)
	return writeDevices(s.path, list)
}

// FindByName 用设备名找已配对设备（重配对去重判定用，找不到返回 false）。
func (s *DeviceStore) FindByName(name string) (PairedDevice, bool) {
	list, err := s.List()
	if err != nil {
		return PairedDevice{}, false
	}
	for _, row := range list {
		if row.Name == name {
			return row, true
		}
	}
	return PairedDevice{}, false
}

// Remove 按设备 ID 撤销一台设备（不存在也是幂等成功——撤销即生效）。
func (s *DeviceStore) Remove(deviceID string) error {
	list, err := s.List()
	if err != nil {
		return err
	}
	var kept []PairedDevice
	for _, row := range list {
		if row.DeviceID != deviceID {
			kept = append(kept, row)
		}
	}
	return writeDevices(s.path, kept)
}

// TouchLastUsed 刷新一台设备的最近使用时刻（尽力而为：失败只记日志）。
func (s *DeviceStore) TouchLastUsed(deviceID string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := readDevices(s.path)
	if err != nil {
		return
	}
	changed := false
	var kept []PairedDevice
	for _, row := range list {
		if row.DeviceID == deviceID {
			row.LastUsedAt = now.UTC().Format(time.RFC3339)
			changed = true
		}
		kept = append(kept, row)
	}
	if changed {
		_ = writeDevices(s.path, kept)
	}
}

// viewsOf 折成 devices.report 的只读视图（公钥不出本机文件——展示不
// 需要，暴露面最小化）。
func viewsOf(list []PairedDevice) []agentserver.PairedDeviceView {
	out := make([]agentserver.PairedDeviceView, 0, len(list))
	for _, row := range list {
		out = append(out, agentserver.PairedDeviceView{
			DeviceID:   row.DeviceID,
			Name:       row.Name,
			CreatedAt:  row.CreatedAt,
			LastUsedAt: row.LastUsedAt,
		})
	}
	return out
}

// —— 一次性配对会话（pair_session.json，0600） ——

// PairSessionFile 是一次性配对会话的本机文件：--pair 写入（电脑上展示配
// 对串），运行中的代理在 pair.request 到达时读取并消费。跨进程的传递全
// 走文件——运行中的代理不需要任何 IPC。
type PairSessionFile struct {
	mu   sync.Mutex
	path string
}

// PairSession 是配对会话的盘上形态。
type PairSession struct {
	Code      string    `json:"code"`
	ProxyFP   string    `json:"proxy_fp"`
	ExpiresAt time.Time `json:"expires_at"`
	Attempts  int       `json:"attempts"`
	Locked    bool      `json:"locked"`
}

// CreatePairSession 生成一次配对会话（128-bit code 的 base64url、5 分钟
// TTL）并写入文件（0600，原子替换），返回会话供控制台打印配对串。
func CreatePairSession(path, proxyFP string) (*PairSession, error) {
	raw := make([]byte, 16)
	if _, err := randRead(raw); err != nil {
		return nil, fmt.Errorf("failed to generate pairing code: %w", err)
	}
	code := base64.RawURLEncoding.EncodeToString(raw)
	sess := PairSession{
		Code:      code,
		ProxyFP:   proxyFP,
		ExpiresAt: time.Now().Add(PairSessionTTL),
	}
	return &sess, writePairSession(path, sess)
}

// writePairSession 原子写配对会话（0600）。
func writePairSession(path string, sess PairSession) error {
	raw, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal pair session: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, pairDirPerm); err != nil {
			return fmt.Errorf("failed to create pair session dir: %w", err)
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, pairFilePerm); err != nil {
		return fmt.Errorf("failed to write pair session: %w", err)
	}
	return os.Rename(tmp, path)
}

// randRead 是 crypto/rand.Read 的别名缝（测试可换）。
var randRead = rand.Read

// loadPairSession 读配对会话；文件缺失/解析失败返回 false。
func (p *PairSessionFile) load() (PairSession, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	raw, err := os.ReadFile(p.path)
	if err != nil {
		return PairSession{}, false
	}
	var sess PairSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		return PairSession{}, false
	}
	return sess, true
}

// active 取当前有效（存在、未过期、未锁定）的配对会话。
func (p *PairSessionFile) active() (PairSession, bool) {
	sess, ok := p.load()
	if !ok {
		return PairSession{}, false
	}
	if sess.Locked || time.Now().After(sess.ExpiresAt) {
		return PairSession{}, false
	}
	return sess, true
}

// Consume 配对成功后烧掉会话（写入 locked 标记而非删文件——审计排障可
// 看到“用过且已锁定”）；文件缺失幂等成功。
func (p *PairSessionFile) Consume() {
	sess, ok := p.load()
	if !ok {
		return
	}
	sess.Locked = true
	_ = writePairSession(p.path, sess)
}

// FailAttempt 记一次失败尝试；达到上限锁定会话。返回锁定后的状态。
func (p *PairSessionFile) FailAttempt() PairSession {
	sess, ok := p.load()
	if !ok {
		return PairSession{}
	}
	sess.Attempts++
	if sess.Attempts >= MaxPairAttempts {
		sess.Locked = true
	}
	_ = writePairSession(p.path, sess)
	return sess
}

// —— HMAC 证明（票 24 规范逐字；hmac.Equal 常数时间比较） ——

// pairProofHex 计算 HMAC-SHA256(key=code, msg) 的 hex。
func pairProofHex(code []byte, msg string) string {
	mac := hmac.New(sha256.New, code)
	mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil))
}

// pairClientProof 是客户端证明的消息段（key=配对码）。
func pairClientProofMsg(clientPubKey, proxyFP string) string {
	return pairClientLabel + clientPubKey + ":" + proxyFP
}

// pairProxyProofMsg 是代理证明的消息段（key=配对码）。
func pairProxyProofMsg(proxyPubKey, clientPubKey string) string {
	return pairProxyLabel + proxyPubKey + ":" + clientPubKey
}

// PairingString 拼控制台展示的配对串（客户端 parsePairingString 解析）。
func PairingString(proxyFP, code string) string {
	return pairingPrefix + proxyFP + ":" + code
}

// —— pair.request 的处理（运行中的代理侧） ——

// HandlePairRequest 处理服务器转发的 pair.request（票 24）：读有效配对
// 会话 → 常数时间验 client_proof（hmac.Equal，原始字节比较）→ 写设备
// 清单 → 消费配对会话 → 回 pair.result（ok）并推 devices.report。全部
// 失败分支都回 pair.result{ok:false, error}；返回需要发出的帧序列。
func (m *SessionManager) HandlePairRequest(frame agentserver.Frame) []agentserver.Frame {
	if m.cfg.Identity == nil || m.cfg.Devices == nil || m.cfg.Pairing == nil {
		return []agentserver.Frame{pairResultFail(frame.RequestID, "pair_unavailable")}
	}
	sess, ok := m.cfg.Pairing.active()
	if !ok {
		m.cfg.Audit.Record(AuditEntry{Action: "pair.request", Reason: "pair_unavailable"})
		return []agentserver.Frame{pairResultFail(frame.RequestID, "pair_unavailable")}
	}
	code, err := base64.RawURLEncoding.DecodeString(sess.Code)
	if err != nil {
		return []agentserver.Frame{pairResultFail(frame.RequestID, "pair_unavailable")}
	}
	if frame.ClientPubKey == "" || frame.ClientProof == "" {
		return []agentserver.Frame{pairResultFail(frame.RequestID, "invalid_pair_proof")}
	}
	want := pairProofHex(code, pairClientProofMsg(frame.ClientPubKey, sess.ProxyFP))
	got, decodeErr := hex.DecodeString(frame.ClientProof)
	// WHY 解字节比较：hex 字符串比较会让 hmac.Equal 拿到变长输入；解码成
	// 固定 32 字节原始 MAC 再常数时间比较，解码失败按不匹配处理。
	if decodeErr != nil || !hmac.Equal(got, decodeBytesOfHex(want)) {
		sess := m.cfg.Pairing.FailAttempt()
		reason := "invalid_pair_proof"
		if sess.Locked {
			reason = "pair_locked"
		}
		m.cfg.Audit.Record(AuditEntry{Action: "pair.request", Reason: reason})
		return []agentserver.Frame{pairResultFail(frame.RequestID, reason)}
	}
	if !ValidP256PublicKey(frame.ClientPubKey) {
		return []agentserver.Frame{pairResultFail(frame.RequestID, "invalid_pair_proof")}
	}
	deviceID := "dev-" + newDeviceToken()
	if err := m.cfg.Devices.Add(PairedDevice{
		DeviceID:  deviceID,
		Name:      frame.DeviceName,
		PubKey:    frame.ClientPubKey,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		return []agentserver.Frame{pairResultFail(frame.RequestID, "pair_unavailable")}
	}
	proxyPub := m.cfg.Identity.PublicKeyBase64()
	proxyProof := pairProofHex(code, pairProxyProofMsg(proxyPub, frame.ClientPubKey))
	m.cfg.Pairing.Consume()
	m.cfg.Audit.Record(AuditEntry{Action: "pair.succeeded", Detail: frame.DeviceName})
	devices, _ := m.cfg.Devices.List()
	result := agentserver.Frame{
		Type:        agentserver.FramePairResult,
		RequestID:   frame.RequestID,
		PairOK:      true,
		DeviceID:    deviceID,
		ProxyPubKey: proxyPub,
		ProxyProof:  proxyProof,
	}
	report := agentserver.Frame{
		Type:    agentserver.FrameDevicesReport,
		Devices: viewsOf(devices),
	}
	return []agentserver.Frame{result, report}
}

// decodeBytesOfHex 解内部生成的 hex（调用方保证合法时使用）。
func decodeBytesOfHex(hexStr string) []byte {
	raw, err := hex.DecodeString(hexStr)
	if err != nil {
		return nil
	}
	return raw
}

// pairResultFail 构造 pair.result{ok:false, error} 帧。
func pairResultFail(requestID, reason string) agentserver.Frame {
	return agentserver.Frame{
		Type:      agentserver.FramePairResult,
		RequestID: requestID,
		Error:     reason,
	}
}

// newDeviceToken 生成设备 ID 的随机段（UUID 不可用时退回随机 hex）。
func newDeviceToken() string {
	id, err := uuid.NewRandom()
	if err != nil {
		raw := make([]byte, 12)
		_, _ = rand.Read(raw)
		return hex.EncodeToString(raw)
	}
	return id.String()
}
