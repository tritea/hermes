// Package codec 是仓储层的记录级加解密小类型（architecture.md 第 6 节“加密”）：
// 敏感字段在写入库之前按记录加密，读出后解密，仓储用它统一处理。
// pkg/crypto 已保证 AAD 任一分量不匹配就解密失败（票 02）；本包把
// 表名、字段名、属主与记录 ID 的 AAD 约定固化成按列的方法，仓储实现
// 只调用这些方法，不再手拼 AAD 分量。
//
// 空值语义与一个驱动怪癖：空明文按“没有值”处理（存 SQL NULL），open
// 对 NULL 与零长度密文都返回 nil, nil——SQLite 的驱动会把结构体里的
// nil []byte 存成零长度 BLOB 而不是 NULL，读回来两种形态都会出现。
// 依赖“是否还有内容”判断的调用方（到期清理的 WHERE 条件、视图的空值
// 分支）必须把 NULL 与零长度都当作“没有值”，不要只判 IS NULL。
package codec

import (
	"fmt"

	"git.podcode.net/podcode/hermes/pkg/crypto"
)

// 表与字段名是 AAD 分量：入库时绑定进派生上下文，之后不可再改。
const (
	TableRequests     = "requests"
	TableInstructions = "instructions"
	TableNotices      = "notices"
	TableUserSettings = "user_settings"
	TableAgentMessage = "agent_messages"

	FieldContent              = "content"
	FieldDecisionMessage      = "decision_message"
	FieldAnswers              = "answers"
	FieldBody                 = "body"
	FieldRejectTemplates      = "reject_templates"
	FieldInstructionTemplates = "instruction_templates"
	FieldText                 = "text"
)

// Codec 是绑定主密钥表的加解密小类型。
type Codec struct {
	keys *crypto.Keyring
}

// New 返回绑定密钥表的 codec。keys 必须非 nil：装配层从配置建它，
// 测试用 pkg/crypto 的测试密钥表。
func New(keys *crypto.Keyring) *Codec {
	return &Codec{keys: keys}
}

// ActiveKeyID 返回当前用于加密的密钥编号：轮换命令用它挑出还不是
// 激活编号的行。
func (c *Codec) ActiveKeyID() string { return c.keys.ActiveID() }

// Seal/Open 是按显式表与字段名的通用入口：轮换命令按登记表逐列调用，
// 各列的类型化方法内部也走到这里。
func (c *Codec) Seal(table, field, recordID, ownerID string, plaintext []byte) ([]byte, error) {
	return c.seal(table, field, recordID, ownerID, plaintext)
}

// Open 按显式表与字段名解密一段密文。
func (c *Codec) Open(table, field, recordID, ownerID string, blob []byte) ([]byte, error) {
	return c.open(table, field, recordID, ownerID, blob)
}

// seal 统一入口：空明文按“没有值”处理（存 NULL）；非空才加密。
// 错误带表、字段与记录 ID 上下文，不回显明文。
func (c *Codec) seal(table, field, recordID, ownerID string, plaintext []byte) ([]byte, error) {
	if len(plaintext) == 0 {
		return nil, nil
	}
	blob, err := c.keys.Seal(table, field, recordID, ownerID, plaintext)
	if err != nil {
		return nil, fmt.Errorf("failed to seal %s.%s (record %s): %w", table, field, recordID, err)
	}
	return blob, nil
}

// open 统一出口：空密文按“没有值”处理（列是 NULL）。解密失败返回错误：
// AAD 分量不匹配或密钥缺失都是数据错误，绝不把密文当明文放行。
func (c *Codec) open(table, field, recordID, ownerID string, blob []byte) ([]byte, error) {
	if len(blob) == 0 {
		return nil, nil
	}
	pt, err := c.keys.Open(table, field, recordID, ownerID, blob)
	if err != nil {
		return nil, fmt.Errorf("failed to open %s.%s (record %s): %w", table, field, recordID, err)
	}
	return pt, nil
}

// ---- requests.content ----

// SealRequestsContent 加密属主一条请求的正文。
func (c *Codec) SealRequestsContent(ownerID, requestID string, plaintext []byte) ([]byte, error) {
	return c.seal(TableRequests, FieldContent, requestID, ownerID, plaintext)
}

// OpenRequestsContent 解密属主一条请求的正文；列是 NULL 时返回 nil, nil。
func (c *Codec) OpenRequestsContent(ownerID, requestID string, blob []byte) ([]byte, error) {
	return c.open(TableRequests, FieldContent, requestID, ownerID, blob)
}

// ---- requests.decision_message ----

// SealRequestDecisionMessage 加密属主一条请求的决策附言。
func (c *Codec) SealRequestDecisionMessage(ownerID, requestID string, plaintext []byte) ([]byte, error) {
	return c.seal(TableRequests, FieldDecisionMessage, requestID, ownerID, plaintext)
}

// OpenRequestDecisionMessage 解密属主一条请求的决策附言。
func (c *Codec) OpenRequestDecisionMessage(ownerID, requestID string, blob []byte) ([]byte, error) {
	return c.open(TableRequests, FieldDecisionMessage, requestID, ownerID, blob)
}

// ---- requests.answers ----

// SealRequestAnswers 加密属主一条请求的决策答案。
func (c *Codec) SealRequestAnswers(ownerID, requestID string, plaintext []byte) ([]byte, error) {
	return c.seal(TableRequests, FieldAnswers, requestID, ownerID, plaintext)
}

// OpenRequestAnswers 解密属主一条请求的决策答案。
func (c *Codec) OpenRequestAnswers(ownerID, requestID string, blob []byte) ([]byte, error) {
	return c.open(TableRequests, FieldAnswers, requestID, ownerID, blob)
}

// ---- instructions.body ----

// SealInstructionsBody 加密属主一条指令的正文。
func (c *Codec) SealInstructionsBody(ownerID, instructionID string, plaintext []byte) ([]byte, error) {
	return c.seal(TableInstructions, FieldBody, instructionID, ownerID, plaintext)
}

// OpenInstructionsBody 解密属主一条指令的正文。
func (c *Codec) OpenInstructionsBody(ownerID, instructionID string, blob []byte) ([]byte, error) {
	return c.open(TableInstructions, FieldBody, instructionID, ownerID, blob)
}

// ---- agent_messages.text ----

// SealAgentMessageText 加密属主一条代理消息的文本（票 01，ADR-0013）。
func (c *Codec) SealAgentMessageText(ownerID, messageID string, plaintext []byte) ([]byte, error) {
	return c.seal(TableAgentMessage, FieldText, messageID, ownerID, plaintext)
}

// OpenAgentMessageText 解密属主一条代理消息的文本；列是 NULL 时返回 nil, nil。
func (c *Codec) OpenAgentMessageText(ownerID, messageID string, blob []byte) ([]byte, error) {
	return c.open(TableAgentMessage, FieldText, messageID, ownerID, blob)
}

// ---- notices.body ----

// SealNoticesBody 加密属主一条提醒的正文。
func (c *Codec) SealNoticesBody(ownerID, noticeID string, plaintext []byte) ([]byte, error) {
	return c.seal(TableNotices, FieldBody, noticeID, ownerID, plaintext)
}

// OpenNoticesBody 解密属主一条提醒的正文。
func (c *Codec) OpenNoticesBody(ownerID, noticeID string, blob []byte) ([]byte, error) {
	return c.open(TableNotices, FieldBody, noticeID, ownerID, blob)
}

// ---- user_settings.reject_templates / instruction_templates ----
//
// user_settings 的主键是 user_id：记录 ID 与属主是同一个值。两列存的是
// JSON 数组的密文（票 P2-04），AAD 仍按“表、字段、记录 ID、属主”约定。

// SealUserSettingsRejectTemplates 加密属主的拒绝附言模板。
func (c *Codec) SealUserSettingsRejectTemplates(ownerID string, plaintext []byte) ([]byte, error) {
	return c.seal(TableUserSettings, FieldRejectTemplates, ownerID, ownerID, plaintext)
}

// OpenUserSettingsRejectTemplates 解密属主的拒绝附言模板。
func (c *Codec) OpenUserSettingsRejectTemplates(ownerID string, blob []byte) ([]byte, error) {
	return c.open(TableUserSettings, FieldRejectTemplates, ownerID, ownerID, blob)
}

// SealUserSettingsInstructionTemplates 加密属主的指令模板。
func (c *Codec) SealUserSettingsInstructionTemplates(ownerID string, plaintext []byte) ([]byte, error) {
	return c.seal(TableUserSettings, FieldInstructionTemplates, ownerID, ownerID, plaintext)
}

// OpenUserSettingsInstructionTemplates 解密属主的指令模板。
func (c *Codec) OpenUserSettingsInstructionTemplates(ownerID string, blob []byte) ([]byte, error) {
	return c.open(TableUserSettings, FieldInstructionTemplates, ownerID, ownerID, blob)
}
