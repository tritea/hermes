// WS 连接的帧循环（票 01）：首帧认证与认证后的帧循环骨架。messages.append
// 的处理在 append.go。
package agentserver

import (
	"context"
	"sync/atomic"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// outQueueSize 是每条连接出站帧队列的深度：下发通道异步投递，
// 慢消费者不能拖住发布方（Registry.Send 的 WHY 注释）。
const outQueueSize = 64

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
		for {
			select {
			case frame := <-out:
				serverSeq++
				frame.Seq = serverSeq
				wctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
				err := conn.WriteFrame(wctx, frame)
				cancel()
				if err != nil {
					// 写失败说明连接已死：退出写协程，读循环会很快感知断开。
					s.log.Warn("failed to write agent frame", "token_id", tok.ID, "err", err)
					return
				}
				// 出站队列刚腾出一个位置：顺手补投该 Token 积压的决策回执
				// （票 03）。正常断联走上线回调补投；这里兜住“在线但队列
				// 瞬时满导致 Send=false 入队”的情形——回执不能丢，丢了
				// claude 挂死在 can_use_tool 上。
				s.flushPendingDecisions(tok.ID)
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
