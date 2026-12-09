// Package agentserver 是远程代理通道的业务（票 01、ADR-0013）：WS 连接的
// 生命周期、连接注册表与消息落地。传输细节（升级握手、JSON 帧编解码、
// 关闭码）由 transports/http 的适配器实现 AgentConn 接口；本包不接触
// net/http 与 websocket 库。
//
// 帧契约（ADR-0013、spec 第 5 节）：首帧认证 {type:"auth", token, proto:1}
// 在认证窗口内到达，认证前的帧一律丢弃；校验失败/超时/非 agent 用途 →
// {type:"auth_error"} 后以 1008 断开；成功回 {type:"auth_ok", agent_id}
// （agent_id 是 token 的 public_id）。业务帧带 seq：服务器按连接水位
// （watermark）幂等去重——只处理 seq == 水位+1 的帧，重复/乱序/跳号一律
// 丢弃（代理按 seq 定位重发）。未知帧类型回错误帧但不断开。
package agentserver

import (
	"context"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// 帧类型的封闭词汇（spec 第 5 节，只增不改）。session.start/resume/stop 与
// message.send 是服务器→代理的业务指令，随票 02/05 接入处理逻辑；
// 本票只打通下发通道（注册表 Send）与 ping/pong保活。
const (
	FrameAuth           = "auth"
	FrameAuthOK         = "auth_ok"
	FrameAuthError      = "auth_error"
	FrameMessagesAppend = "messages.append"
	FramePing           = "ping"
	FramePong           = "pong"
	FrameError          = "error"
	FrameSessionStart   = "session.start"
	FrameSessionResume  = "session.resume"
	FrameSessionStop    = "session.stop"
	FrameMessageSend    = "message.send"
)

// 代理协议版本：auth 帧必须带 proto:1。后续协议演进再开 proto 2。
const ProtoVersion = 1

// ClosePolicyViolation 是 WS 关闭码 1008（策略违规）：首帧认证失败、
// 超时或用途不对都用它断开（ADR-0013）。本包不 import websocket 库，
// 关闭码按 int 定义在这里，传输层适配器按 int 传递。
const ClosePolicyViolation = 1008

// 默认参数（ADR-0013）：首帧认证窗口 30 秒、同 IP 未认证连接上限 5。
// 配置可覆盖（pkg/config 的 agent 节），测试用更小的值。
const (
	DefaultAuthTimeout    = 30 * time.Second
	DefaultMaxUnauthPerIP = 5
)

// Frame 是代理通道上的 JSON 帧。同一结构承载双向的帧：字段按 omitempty
// 只在相关帧里出现，线上形态见 api.md 的“代理通道”一节。
type Frame struct {
	Type            string            `json:"type"`
	Seq             int64             `json:"seq,omitempty"`
	Proto           int               `json:"proto,omitempty"`
	Token           string            `json:"token,omitempty"`
	AgentID         string            `json:"agent_id,omitempty"`
	ClaudeSessionID string            `json:"claude_session_id,omitempty"`
	Messages        []IncomingMessage `json:"messages,omitempty"`
	// Error 是错误帧的错误键（unknown_frame / invalid_frame / bad_frame /
	// unknown_session / internal）；Received 回显收到的未知帧类型。
	Error    string `json:"error,omitempty"`
	Received string `json:"received,omitempty"`
}

// IncomingMessage 是 messages.append 批量里的一条消息。Seq 是代理侧的
// 批内序号（诊断与重发定位用）；服务端 seq 由服务端分配。
type IncomingMessage struct {
	Role        string `json:"role"`
	ContentType string `json:"content_type"`
	Text        string `json:"text"`
	Seq         int64  `json:"seq,omitempty"`
}

// AgentConn 是传输层给 agentserver 用的连接能力（接口定义在使用方）。
// 传输层实现升级后的 WebSocket 连接；Close 按 WS 关闭码收尾。
type AgentConn interface {
	ReadFrame(ctx context.Context) (Frame, error)
	WriteFrame(ctx context.Context, frame Frame) error
	Close(code int, reason string) error
	CloseNow()
}

// AgentTokenVerifier 是代理 Token 鉴权能力，由 services/token 实现。
type AgentTokenVerifier interface {
	VerifyAgentToken(ctx context.Context, plain string) (model.APIToken, error)
}

// MessageStore 是代理消息的仓储能力，由 repository/agentmessage 实现。
type MessageStore interface {
	AppendMessages(ctx context.Context, userID, claudeSessionID string, msgs []model.AgentMessage) ([]model.AgentMessage, error)
}

// FeedAppender 是用户事件流的写入能力，由 services/userfeed.Service 实现。
type FeedAppender interface {
	Append(ctx context.Context, userID string, typ model.UserEventType, refID string, payload map[string]any) (model.UserEvent, error)
}

// Transactor 把事务经 context 传播给仓储，由 repository.TxRunner 实现。
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}
