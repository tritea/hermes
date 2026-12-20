// 签名门禁（票 24，security-design §5 B 层）：方向 1（客户端→代理）的指令
// 与 allow 决策都要已配对设备私钥签名，`require_signed` 四档矩阵控制“谁要
// 签”：all=全部指令+全部批准（默认，全拦截 A 档）；write_and_approve=全部
// 批准、未配对可发只读聊天；red_only=仅红色批准；off=不要求（本机测试/
// 显式降级）。免签安全操作：permission.decision(deny)、session.interrupt、
// session.stop 永远不拦（随时能止损）。签名串构造与校验收口在本文件，与
// frontend/src/security/signing.ts 逐字节对齐（票 24 的互通契约）。
package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// 签名串前缀与时间常量（票 24，只增不改）。
const (
	// SignPrefixCommand / SignPrefixApprove / SignPrefixPermReq 是三类签名
	// 串的首段前缀（票据规范逐字写死，双端一致）。
	SignPrefixCommand = "hermes-cmd-v1"
	SignPrefixApprove = "hermes-approve-v1"
	SignPrefixPermReq = "hermes-permreq-v1"

	// CommandAuthMaxSkew 是指令签名时间戳的容差（|now - ts| ≤ 60s）。
	CommandAuthMaxSkew = 60 * time.Second
	// CommandNonceWindow 是指令 nonce 的滑动去重窗口（120s，防重放）。
	CommandNonceWindow = 120 * time.Second
	// ApprovalTTL 是权限批准挑战的有效窗口（expires_at = now + 120s）。
	ApprovalTTL = 120 * time.Second
)

// 命令动作封闭词汇（签名串的 action 段，与帧型一一对应）。
const (
	SignActionStart    = "session.start"
	SignActionResume   = "session.resume"
	SignActionSend     = "message.send"
	SignActionSetModel = "session.set_model" // 票 58：切换模型/推理强度
	// SignActionInterject 是插话（票 67，ADR-0018）：载荷 {"session_row_id",
	// "text"}，与发消息同一道门。
	SignActionInterject = "instruction.interject"
)

// commandPayloadOf 折一帧指令的签名载荷（票 24，形态写死；键名与
// frontend/src/security/commandPayload.ts 同表）：
//
//	session.start    {"cwd", "text"[, "model"][, "effort"]}
//	session.resume   {"cwd", "fork", "session_id"[, "model"][, "effort"]}
//	message.send     {"cwd", "session_row_id", "text"[, "model"][, "effort"]}
//	session.set_model {"session_row_id"[, "model"][, "effort"]}
//	instruction.interject {"session_row_id", "text"}
//
// WHY message.send 也绑 cwd：代理对无存活进程的行按服务器的 Cwd 自动续开，
// 不绑 cwd 时被攻陷的服务器可以把续开指到另一个（仍白名单内的）目录而不
// 破坏签名——签名载荷必须覆盖代理实际拿来 spawn 的目录。
//
// 票 58：model/effort 只在非空时带键——老客户端签出的字节与今天完全一致
// （共享向量 canonical_test.go 与前端 canonical.spec.ts 对拍）。WHY 绑进
// 载荷：message.send 的自动续开与 session.set_model 都会让代理按帧里的取值
// spawn/重启，不绑就是被攻陷的服务器换模型的口子。
//
// 票 67：插话载荷固定两键（text 是服务器收到的原文），不吃下面的
// model/effort 尾巴——插话不起进程，帧上没有模型取值，前端也按固定键构造
// （键序 session_row_id、text；共享向量 agent/testdata/interject_signing_vector.json）。
//
// 返回 nil 表示该帧型不在签名范围（stop/interrupt 免签，直接放行）。
func commandPayloadOf(frame agentserver.Frame) map[string]any {
	var payload map[string]any
	switch frame.Type {
	case agentserver.FrameSessionStart:
		payload = map[string]any{"cwd": frame.Cwd, "text": frame.Text}
	case agentserver.FrameSessionResume:
		payload = map[string]any{"cwd": frame.Cwd, "fork": frame.Fork, "session_id": frame.ClaudeSessionID}
	case agentserver.FrameMessageSend:
		payload = map[string]any{"cwd": frame.Cwd, "session_row_id": frame.SessionRowID, "text": frame.Text}
	case agentserver.FrameSessionSetModel:
		payload = map[string]any{"session_row_id": frame.SessionRowID}
	case agentserver.FrameInstructionInterject:
		return map[string]any{"session_row_id": frame.SessionRowID, "text": frame.Text}
	default:
		return nil
	}
	if frame.Model != "" {
		payload["model"] = frame.Model
	}
	if frame.Effort != "" {
		payload["effort"] = frame.Effort
	}
	return payload
}

// —— 签名串构造（票 24，逐字节契约） ——

// commandSigningString 构造指令签名串（票 24 规范逐字）：
//
//	"hermes-cmd-v1\n" + proxy_fp + "\n" + action + "\n" +
//	sha256(canonical_json(payload)) + "\n" + ts + "\n" + nonce
func commandSigningString(proxyFP, action string, ts int64, nonce string, payload any) (string, error) {
	canon, err := CanonicalJSON(payload)
	if err != nil {
		return "", err
	}
	return SignPrefixCommand + "\n" + proxyFP + "\n" + action + "\n" +
		sha256Hex(canon) + "\n" + strconv.FormatInt(ts, 10) + "\n" + nonce, nil
}

// approvalSigningString 构造批准签名串（票 24 规范逐字）：
//
//	"hermes-approve-v1\n" + proxy_fp + "\n" + tool_use_id + "\n" +
//	tool_name + "\n" + sha256(canonical_json(tool_input)) + "\n" +
//	nonce + "\n" + expires_at
func approvalSigningString(proxyFP, toolUseID, toolName, inputHash, nonce string, expiresAt int64) string {
	return SignPrefixApprove + "\n" + proxyFP + "\n" + toolUseID + "\n" + toolName + "\n" +
		inputHash + "\n" + nonce + "\n" + strconv.FormatInt(expiresAt, 10)
}

// permReqSigningString 构造 permission.request 的签名串（票 24 规范逐字）：
// "hermes-permreq-v1\n" + tool_use_id + "\n" + session_row_id + "\n" +
// tool_name + "\n" + sha256(canonical_json(tool_input)) + "\n" + risk +
// "\n" + nonce + "\n" + expires_at
func permReqSigningString(toolUseID, sessionRowID, toolName, inputHash, risk, nonce string, expiresAt int64) string {
	return SignPrefixPermReq + "\n" + toolUseID + "\n" + sessionRowID + "\n" + toolName + "\n" +
		inputHash + "\n" + risk + "\n" + nonce + "\n" + strconv.FormatInt(expiresAt, 10)
}

// newNonce128 生成 128-bit 随机 nonce 的 hex 串（配对码与权限挑战共用）。
func newNonce128() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("failed to read random bytes: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

// —— 门禁判定（票 24）：require_signed 四档矩阵 ——

// ErrPairingRequired / ErrInvalidSignature / ErrInvalidApproval 是票 24 的
// 错误码封闭词汇（api.md 代理通道，只增不改）。
const (
	ErrPairingRequired  = "pairing_required"
	ErrInvalidSignature = "invalid_signature"
	ErrInvalidApproval  = "invalid_approval"
)

// approvalSignatureRequired 报告一次 allow 决策是否需要已配对设备签名
// （票 24 四档矩阵，risk 是代理本机判定的分级）。
func approvalSignatureRequired(mode, risk string) bool {
	switch mode {
	case SecuritySignAll, SecuritySignWriteAndApprove:
		return true
	case SecuritySignRedOnly:
		return risk == RiskRed
	default:
		return false
	}
}

// commandSignatureRequired 报告一帧指令是否需要签名（票 24：入口门只在
// all 档启用；write_and_approve/red_only/off 不拦指令）。
func commandSignatureRequired(mode string) bool {
	return mode == SecuritySignAll
}

// cmdChallenge 是一次 permission.request 的待验挑战（票 24）：relay 在发
// 帧时生成，决策回来时按它逐项比对（nonce 单次有效、expires_at 必须与
// 发出时一致、输入哈希用代理自己留存的——服务器偷换参数在此暴露）。
type cmdChallenge struct {
	nonce     string
	expiresAt int64 // unix 秒
	proxyFP   string
	proxySig  string
}

// verifyCommandAuth 校验方向 1（客户端→代理）的指令签名（票 24 入口门）。
// 返回空串=放行；非空=错误码（pairing_required / invalid_signature）。
// 设备清单每次从盘重读——本机撤销（--revoke-device）无需重启即时生效。
func (m *SessionManager) verifyCommandAuth(frame agentserver.Frame) string {
	sec := m.cfg.Security
	if !commandSignatureRequired(sec.RequireSigned) {
		return ""
	}
	if m.cfg.Identity == nil || m.cfg.Devices == nil {
		return ErrPairingRequired // 最小装配（测试/无身份）：按未配对待，拒绝
	}
	devices, err := m.cfg.Devices.List()
	if err != nil {
		m.cfg.Log.Warn("failed to read paired devices", "err", err)
		return ErrInvalidSignature
	}
	if len(devices) == 0 {
		return ErrPairingRequired
	}
	auth := frame.Auth
	if auth == nil || auth.DeviceID == "" || auth.Nonce == "" || auth.Sig == "" || auth.TS == 0 {
		return ErrInvalidSignature
	}
	var pub string
	found := false
	for _, dev := range devices {
		if dev.DeviceID == auth.DeviceID {
			pub = dev.PubKey
			found = true
			break
		}
	}
	if !found {
		return ErrInvalidSignature
	}
	now := m.cfg.Now()
	if skew := now.Unix() - auth.TS; skew > int64(CommandAuthMaxSkew/time.Second) || skew < -int64(CommandAuthMaxSkew/time.Second) {
		m.cfg.Audit.Record(AuditEntry{Action: auditActionOf(frame.Type), Reason: ErrInvalidSignature, Detail: "ts_skew"})
		return ErrInvalidSignature
	}
	if m.nonceSeen(auth.DeviceID, auth.Nonce, now) {
		m.cfg.Audit.Record(AuditEntry{Action: auditActionOf(frame.Type), Reason: ErrInvalidSignature, Detail: "nonce_replay"})
		return ErrInvalidSignature
	}
	msg, err := commandSigningString(m.cfg.Identity.Fingerprint(), auditActionOf(frame.Type), auth.TS, auth.Nonce, commandPayloadOf(frame))
	if err != nil {
		return ErrInvalidSignature
	}
	if !VerifyP1363(pub, []byte(msg), auth.Sig) {
		m.cfg.Audit.Record(AuditEntry{Action: auditActionOf(frame.Type), Reason: ErrInvalidSignature, Detail: "sig"})
		return ErrInvalidSignature
	}
	m.cfg.Devices.TouchLastUsed(auth.DeviceID, now) // 尽力而为，失败不影响放行
	return ""
}

// nonceSeen 报告 (device, nonce) 是否在 120s 滑动窗口内出现过（票 24 防
// 重放）：窗口外的条目顺带修剪。首次出现即登记（先判后记——同一帧只过
// 一次）。调用方持 m.mu 或在读循环单协程调用。
func (m *SessionManager) nonceSeen(deviceID, nonce string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seenNonces == nil {
		m.seenNonces = map[string]map[string]time.Time{}
	}
	byDev := m.seenNonces[deviceID]
	if byDev == nil {
		byDev = map[string]time.Time{}
		m.seenNonces[deviceID] = byDev
	}
	for k, until := range byDev {
		if now.After(until) {
			delete(byDev, k) // 窗口外：修剪（map 内 delete 安全）
		}
	}
	if _, dup := byDev[nonce]; dup {
		return true
	}
	byDev[nonce] = now.Add(CommandNonceWindow)
	return false
}

// approvalRejectMessage 是验签失败的 deny 附言（票 24 规范文案，写死）。
const approvalRejectMessage = "未通过本机签名验证，已拒绝"

// newApprovalChallenge 生成一次 permission.request 的方向 2 挑战（票 24）：
// 128-bit nonce、expires_at = now + 120s，用本机身份密钥对规范串签名。
// 本机身份未装配（最小装配/测试）时返回零值挑战——帧不带挑战字段。
func (m *SessionManager) newApprovalChallenge(toolUseID, sessionRowID, toolName string, input json.RawMessage, risk string) cmdChallenge {
	if m.cfg.Identity == nil {
		return cmdChallenge{}
	}
	nonce, err := newNonce128()
	if err != nil {
		m.cfg.Log.Warn("failed to generate challenge nonce", "err", err)
		return cmdChallenge{}
	}
	inputHash, err := canonicalInputHash(input)
	if err != nil {
		return cmdChallenge{}
	}
	expiresAt := m.cfg.Now().Add(ApprovalTTL).Unix()
	msg := permReqSigningString(toolUseID, sessionRowID, toolName, inputHash, risk, nonce, expiresAt)
	sig, err := m.cfg.Identity.Sign([]byte(msg))
	if err != nil {
		m.cfg.Log.Warn("failed to sign permission request", "err", err)
		return cmdChallenge{}
	}
	return cmdChallenge{nonce: nonce, expiresAt: expiresAt, proxyFP: m.cfg.Identity.Fingerprint(), proxySig: sig}
}

// canonicalInputHash 计算 sha256(canonical_json(tool_input))（票 24）：
// 规范化失败视为不可签（返回错误，调用方按不可放行处理）。
func canonicalInputHash(input json.RawMessage) (string, error) {
	canon, err := CanonicalJSON(input)
	if err != nil {
		return "", fmt.Errorf("failed to canonicalize tool input: %w", err)
	}
	return sha256Hex(canon), nil
}

// verifyApproval 校验 allow 决策附带的批准证明（票 24 工具门）。返回空
// 串=通过；非空=错误码（恒为 invalid_approval）。逐项：
//  1. 档位不要求签名 → 直接过（deny 永不进这里——调用方只在 allow 分支调）
//  2. 代理侧 risk 已在本机判定；设备必须在清单里（每次重读盘，撤销即时生效）
//  3. nonce 与代理发出挑战一致（挑战单次有效——relay 协程一次一challenge）
//  4. now ≤ expires_at 且 expires_at 与发出时一致（服务器改时间在此暴露）
//  5. updated_input 非空时哈希必须与 ask.Input 一致（服务器偷换参数在此暴露）
//  6. 签名串用代理自己留存的 tool_name 与输入哈希构造——服务器偷换
//     tool_input/tool_name 时验签必败
func (m *SessionManager) verifyApproval(decision agentserver.Frame, ch cmdChallenge, ask permissionAsk, risk string) string {
	mode := m.cfg.Security.RequireSigned
	if !approvalSignatureRequired(mode, risk) {
		return ""
	}
	if m.cfg.Identity == nil || m.cfg.Devices == nil {
		return ErrInvalidApproval
	}
	proof := decision.Approval
	if proof == nil || proof.DeviceID == "" || proof.Nonce == "" || proof.Sig == "" || proof.ExpiresAt <= 0 {
		m.cfg.Audit.Record(AuditEntry{Action: "invalid_approval", Tool: ask.ToolName, Detail: "missing_proof"})
		return ErrInvalidApproval
	}
	devices, err := m.cfg.Devices.List()
	if err != nil {
		m.cfg.Log.Warn("failed to read paired devices", "err", err)
		return ErrInvalidApproval
	}
	var pub string
	found := false
	for _, dev := range devices {
		if dev.DeviceID == proof.DeviceID {
			pub = dev.PubKey
			found = true
			break
		}
	}
	if !found {
		m.cfg.Audit.Record(AuditEntry{Action: "invalid_approval", Tool: ask.ToolName, Detail: "device"})
		return ErrInvalidApproval
	}
	if ch.nonce == "" || proof.Nonce != ch.nonce || proof.ExpiresAt != ch.expiresAt {
		m.cfg.Audit.Record(AuditEntry{Action: "invalid_approval", Tool: ask.ToolName, Detail: "challenge"})
		return ErrInvalidApproval
	}
	if m.cfg.Now().Unix() > ch.expiresAt {
		m.cfg.Audit.Record(AuditEntry{Action: "invalid_approval", Tool: ask.ToolName, Detail: "expired"})
		return ErrInvalidApproval
	}
	inputHash, err := canonicalInputHash(ask.Input)
	if err != nil {
		return ErrInvalidApproval
	}
	// updated_input 非空时（permission 工具的回填）必须与原始输入一致：
	// 服务器把 updated_input 换成攻击者的参数在此暴露。
	if len(decision.UpdatedInput) > 0 {
		updatedHash, err := canonicalInputHash(decision.UpdatedInput)
		if err != nil || updatedHash != inputHash {
			m.cfg.Audit.Record(AuditEntry{Action: "invalid_approval", Tool: ask.ToolName, Detail: "updated_input"})
			return ErrInvalidApproval
		}
	}
	msg := approvalSigningString(m.cfg.Identity.Fingerprint(), ask.ToolUseID, ask.ToolName, inputHash, proof.Nonce, proof.ExpiresAt)
	if !VerifyP1363(pub, []byte(msg), proof.Sig) {
		m.cfg.Audit.Record(AuditEntry{Action: "invalid_approval", Tool: ask.ToolName, Detail: "sig"})
		return ErrInvalidApproval
	}
	m.cfg.Devices.TouchLastUsed(proof.DeviceID, m.cfg.Now())
	return ""
}

// permissionDecisionLabel 折决策审计标签（票 24）：验签失败的 allow 记
// invalid_approval（deny 原样保留），其余按原决策词汇。
func permissionDecisionLabel(allow bool, decision agentserver.Frame) string {
	if allow {
		return decision.Decision
	}
	if decision.Decision == agentserver.PermissionDecisionAllow {
		return "invalid_approval"
	}
	return decision.Decision
}
