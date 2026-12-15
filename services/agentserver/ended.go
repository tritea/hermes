// 服务端主动结束会话的可见化（票 35）：代理连接下线时 onOffline 把该
// Token 名下未结束的 running/waiting 行标 ended（票 02 的写库语义不动），
// 本文件只补“发布”——对每条被结束的行发一条 agent.session_ended 用户
// 事件。离线结束后不会再有任何轮次信号（agent.message / turn_finished
// 都不会来），而前端状态收敛的唯一通道是轮次信号触发的静默重拉，不发事
// 件打开中的页面会永远停在“正在工作”。与票 27 的拒绝事件同形同机制，
// 但不是拒绝语义：载荷不带 code，前端不 toast。
package agentserver

import (
	"context"

	"git.podcode.net/podcode/hermes/model"
)

// publishAgentSessionEnded 发布一条离线结束事件（票 35）：经
// publishUserEvent 落 user_events 并发总线唤醒（长轮询跟同一机制走）。
// 载荷 {claude_session_id} 的值是会话行 ID，ref_id 也是行 ID——与
// agent.session_rejected 同形，前端按行 ID 匹配当前会话。
func (s *Service) publishAgentSessionEnded(ctx context.Context, userID, rowID string) {
	s.publishUserEvent(ctx, userID, model.UserEventAgentSessionEnded, rowID, map[string]any{
		"claude_session_id": rowID,
	})
}
