// 读视图层的状态校正（票 06，spec 4.4）：库里的状态机不回追事实——决策
// 热路径不回写会话状态、SessionEnd 只记时间点不进终态，读端点给出的
// state 因此可能与事实漂移。校正只发生在回应：按同一份事实（pending
// 请求计数、ended_at）重算给前端看的状态，不写库、不发 session.updated。
package sessions

import (
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// EffectiveSessionState 按读视图校正会话状态（票 06，spec 4.4）。纯函数：
// 不读库、不改入参，规则按优先级——
//
//  1. 有 pending 请求就是 waiting（有没有东西在等是最要紧的信息，
//     压过结束时间点：决策热路径不回写状态，存值经常滞后）；
//  2. ended_at 非空就是 ended（SessionEnd 只记时间点，存值停在 idle/
//     running，/exit 之后列表不能再显示“进行中”）；
//  3. 存的是 waiting 但已无 pending 就是 running（请求已决策，等待应当
//     解除）；存值 waiting 且 pending>0 由规则 1 覆盖，不会走到这里；
//  4. 其余（running、idle 等与事实一致的存值）照原样返回。
//
// pending 的语义是“必须处理的请求行数”（status=pending），值守等待中的
// 提醒不算——那是“可以继续”，不是“必须处理”。
func EffectiveSessionState(state string, endedAt *time.Time, pending int64) string {
	if pending > 0 {
		return model.ClaudeSessionStateWaiting
	}
	if endedAt != nil {
		return model.ClaudeSessionStateEnded
	}
	if state == model.ClaudeSessionStateWaiting {
		return model.ClaudeSessionStateRunning
	}
	return state
}
