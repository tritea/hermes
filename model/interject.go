// Package model：插话（票 67，spec 决策 76）的详情视图载荷。插话是"留给
// 电脑上的对话、一轮结束时送达"的指令；本视图由 services/sessions 在读
// 时拼装（库里没有对应列，GET /sessions/{id} 的 interject 块）。
package model

import "time"

// InterjectView 是会话详情的 interject 块（api.md 第 8 节，票 67）：
// Enabled=true 当且仅当能解析出本机行——页面行是 hooks 用途的本机行，或
// 只读跟随行且同一会话键下有本机行。没有装 Hermes hook 的电脑条目
// （同键没有本机行）不能插话：指令只在 hook 事件到达时才有送达时机。
//
// LocalSessionID 是插话挂靠的本机行 ID（指令队列按行取；页面行本身是
// 本机行时与详情 id 相同）。State 是本机行按读视图校正后的状态，说明
// 文案按它分档；HoldUntil 只在 followup_until 晚于当前时刻时给出
// （值守挂起中的倒计时）；HoldNoticeID 是该本机行上最新的未结束
// turn_finished 提醒（"结束等待"要用的 ID）。JSON 输出经传输层映射：
// LocalSessionID/State 为空、HoldUntil/HoldNoticeID 为 nil 都输出 null。
type InterjectView struct {
	Enabled        bool
	LocalSessionID string
	State          string
	HoldUntil      *time.Time
	HoldNoticeID   string
}
