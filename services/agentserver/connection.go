// WS 连接的帧循环（票 01）：首帧认证与认证后的帧循环骨架。messages.append
// 的处理在 append.go。
package agentserver

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// outQueueSize 是每条连接出站帧队列的深度：下发通道异步投递，
// 慢消费者不能拖住发布方（Registry.Send 的 WHY 注释）。
const outQueueSize = 64

// 读上限按认证状态分档（票 43，spec 决策 50）：认证前 32 KiB 足够承载
// 首帧 auth（只有 Token 与协议版本）；认证后代理发来的是整包业务帧
// （messages.append 一轮/整份回填、resumable.report、dir.report），默认
// 32768 字节一超就按 1009 断开整条连接——生产实测把运行中的会话全部打
// 成“已结束”。认证后放宽到 4 MiB，配合代理侧的分帧与列表分页。
const (
	// AgentReadLimitPreAuth 是首帧认证前的读上限（与库默认一致，显式写
	// 出来让两档的分界在代码里可见）。
	AgentReadLimitPreAuth = 32 << 10
	// AgentReadLimit 是认证后的读上限。
	AgentReadLimit = 4 << 20
)

// readLimitSetter 是传输层（真实 WS 连接）可选的读上限能力：接口断言成
// 功才上调，测试里的假连接不必实现（票 43）。
type readLimitSetter interface {
	SetReadLimit(n int64)
}

// isFrameTooLarge 报告读错误是否因超过读上限（1009）：coder/websocket 把
// 原因放在 close 错误文本里（"read limited at N bytes" / StatusMessageTooBig），
// 代理包不依赖该库，按文本识别。
func isFrameTooLarge(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "read limited") || strings.Contains(msg, "StatusMessageTooBig")
}

// writeTimeout 是一帧下发的写预算：写卡住说明对端或网络已死，读循环会
// 随之感知断开。
const writeTimeout = 10 * time.Second

// HandleConnection 跑一条代理连接的完整生命周期：首帧认证（认证窗口内
// 丢弃非 auth 帧）→ 注册进注册表 → 帧循环 → 退出时注销并触发下线回调。
// releaseUnauth 是传输层升级前取到的未认证名额（BeginUnauth）：认证一旦
// 落定（无论成败）就不再占“未认证并发”的名额（ADR-0013 只限未认证连接）。
func (s *Service) HandleConnection(ctx context.Context, conn AgentConn, releaseUnauth func()) {
	tok, ok := s.authenticate(ctx, conn)
	releaseUnauth()
	if !ok {
		return
	}
	// 票 43：认证通过后上调读上限——业务帧是整包的，认证前的 32 KiB 会
	// 把正常的一轮消息、列表回报打成 1009 断开整条连接。可选接口：测试
	// 里的假连接不实现即保持原行为。
	if limiter, ok := conn.(readLimitSetter); ok {
		limiter.SetReadLimit(AgentReadLimit)
	}
	s.runLoop(ctx, conn, tok)
}

// authenticate 跑首帧认证：窗口内丢弃非 auth 帧，校验通过返回 Token 行。
// 失败（凭证、proto、超时）回 auth_error 后按 1008 断开并返回 false。
func (s *Service) authenticate(ctx context.Context, conn AgentConn) (tok model.APIToken, ok bool) {
	// WHY 用定时器而不是读超时（ctx deadline）：读侧的 ctx 取消会把底层
	// 连接打成失败态，随后想补发的 auth_error 与 1008 关闭帧都发不出去；
	// 定时器触发时连接还健康，能按契约回帧再关闭。窗口计时从连接升级起。
	var timerFired atomic.Bool
	timer := time.AfterFunc(s.authTimeout, func() {
		timerFired.Store(true)
		s.rejectAuth(conn, "auth timeout")
	})
	// 回执与回调可能赛跑：定时器已触发（回调在跑或跑完）时，连接已被按
	// 超时拒绝，认证结果作废——否则 runLoop 的写协程会与 rejectAuth 并发
	// 写同一条连接。
	defer func() {
		timer.Stop()
		if timerFired.Load() {
			tok = model.APIToken{}
			ok = false
		}
	}()
	for {
		frame, err := conn.ReadFrame(ctx)
		if err != nil {
			// 票 43：超限在读侧表现为 1009，原因不明说就只剩一行笼统的
			// “invalid auth frame”——把上限与原因记进日志，下次一眼可诊断。
			if isFrameTooLarge(err) {
				s.log.Warn("agent frame exceeded pre-auth read limit, closing connection",
					"limit", AgentReadLimitPreAuth, "err", err)
			}
			// 定时器已触发的超时路径在上面拒绝过了；连接先断或 ctx 取消
			// （服务器关闭）时无事可做，都不重复拒绝。
			if !timerFired.Load() {
				s.rejectAuth(conn, "invalid auth frame")
			}
			return model.APIToken{}, false
		}
		if frame.Type != FrameAuth {
			continue // WHY：认证前的帧一律丢弃，不回应、不处理（ADR-0013）
		}
		if frame.Proto != ProtoVersion {
			s.rejectAuth(conn, "proto version")
			return model.APIToken{}, false
		}
		verified, err := s.tokens.VerifyAgentToken(ctx, frame.Token)
		if err != nil {
			s.rejectAuth(conn, "invalid token")
			return model.APIToken{}, false
		}
		return verified, true
	}
}

// rejectAuth 回一帧 auth_error，再按策略违规（1008）断开。定时器触发时
// 连接仍健康，两步都会成功；对端先断时错误被忽略——拒绝只是给健康连接
// 一个机器可读的原因，不与断开竞争。
func (s *Service) rejectAuth(conn AgentConn, reason string) {
	wctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = conn.WriteFrame(wctx, Frame{Type: FrameAuthError})
	_ = conn.Close(ClosePolicyViolation, reason)
}

// runLoop 跑认证后的帧循环：注册表登记、出站写协程、帧分发。
// 同一 token 的旧连接被注册表替换时就地关闭（读循环随之退出）。
func (s *Service) runLoop(ctx context.Context, conn AgentConn, tok model.APIToken) {
	out := make(chan Frame, outQueueSize)
	// 认证回执先进出站队列（写协程是唯一的写者，避免并发写连接）。
	// WHY out 永不 close：注册表 Send 的发起方（REST 指令、票 03 的决策
	// 回执）与连接清理并发——close(ch) 会与在途的 chansend 相撞（race
	// detector 实测）。写协程经 entryDone 退出，通道随双方退出被回收。
	out <- Frame{Type: FrameAuthOK, AgentID: tok.PublicID}
	writeDone := make(chan struct{})
	// 服务器出站帧的连接内序号：写协程是唯一写者，计数随写推进、连接结束
	// 归零。代理按它做入站指令幂等（票 02）——同一 seq 重投是重连重放的
	// 残留，代理丢弃即可。
	serverSeq := int64(0)
	entryDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		// writeOne 是写协程内唯一的写出点：盖连接内 seq、带写预算；写失败
		// 说明连接已死，返回 false 让调用方退出（读循环会很快感知断开）。
		writeOne := func(frame Frame) bool {
			serverSeq++
			frame.Seq = serverSeq
			wctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
			err := conn.WriteFrame(wctx, frame)
			cancel()
			if err != nil {
				s.log.Warn("failed to write agent frame", "token_id", tok.ID, "err", err)
				return false
			}
			// 出站队列刚腾出一个位置：顺手补投该 Token 积压的决策回执
			// （票 03）。正常断联走上线回调补投；这里兜住“在线但队列
			// 瞬时满导致 Send=false 入队”的情形——回执不能丢，丢了
			// claude 挂死在 can_use_tool 上。
			s.flushPendingDecisions(tok.ID)
			return true
		}
		// 先排空队列里已在排队的帧：auth_ok 恒在队首（它先于写协程入队），
		// 代理把首帧当认证回执读，follow 不能抢在它前面。
	drain:
		for {
			select {
			case frame := <-out:
				if !writeOne(frame) {
					return
				}
			default:
				break drain
			}
		}
		// 票 64：认证回执之后、常规循环之前，为名下 cwd 非空的对话行直写
		// session.follow（一行一帧）。不经 out——它深 64、非阻塞投递满了
		// 即丢，几百行会丢掉大半；写协程是唯一写者，直写不会与循环竞争。
		// 依赖缺省或查询失败时 followFrames 返回 nil（不发，下次重连再发）。
		for _, frame := range s.followFrames(ctx, tok) {
			if !writeOne(frame) {
				return
			}
		}
		for {
			select {
			case frame := <-out:
				if !writeOne(frame) {
					return
				}
			case <-entryDone:
				return
			}
		}
	}()

	entry := &registryEntry{
		send: func(frame Frame) bool {
			// WHY 非阻塞投递：慢消费者不能拖住发布方，队列满按
			// Registry.Send 的既有契约丢弃（断线重连会重放，票 03 的决策
			// 回执另有离线补投队列兜底）。
			select {
			case out <- frame:
				return true
			default:
				return false
			}
		},
		close: func() { conn.CloseNow() },
		done:  entryDone,
	}
	s.registry.register(tok.ID, entry)
	defer func() {
		// 先注销（触发下线回调），再关登记信号停掉写协程与后续投递。
		s.registry.remove(tok.ID, entryDone)
		close(entryDone)
		<-writeDone
	}()

	watermark := int64(0)
	for {
		frame, err := conn.ReadFrame(ctx)
		if err != nil {
			// 票 43：超限断开必须说清原因（今日生产里它只表现为笼统的读
			// 失败，排查一轮才知道是 32768 的读上限）。
			if isFrameTooLarge(err) {
				s.log.Warn("agent frame exceeded read limit, closing connection",
					"token_id", tok.ID, "limit", AgentReadLimit, "err", err)
			}
			return // 对端断开或 ctx 取消：走统一的退出清理
		}
		if errFrame := s.dispatch(ctx, tok, frame, &watermark); errFrame != nil {
			select {
			case out <- *errFrame:
			default:
				// 队列满：错误帧丢弃（连接已不可救药，读循环随之退出）。
			}
		}
	}
}
