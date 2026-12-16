// 打断痕迹的证据链（票 39，spec 决策 47 的 evidence 规则）：代理侧发起的
// 打断（stop / interrupt / 急停 / deny_interrupt 四条路径）仅在轮在途
// （running，或 spawning——首条提示写入后 init 尚未到达的窗口，轮已经起
// 跑）时置“已请求停止”请求标记；CLI 的打断痕迹真的出现在 stdout 时落证
// 据标记（stopMarkerSeen）；收尾 result 只有带着证据才改写成白话“已停止”
// 行——只请求未生效的 result 原样保留（success 照常、真实错误保留完整原
// 文，票 34 的规则不变）。
//
// 标签取舍：四条路径共用同一个“已停止”——deny_interrupt 场景，紧邻其上
// 的权限卡已经说明“拒绝并停止”，不再单独区分文案（刻意简化）。
package main

import (
	"strings"
)

// interruptMarkerText 是真 CLI 的打断标记 user 文本（2026-12-15 实测）：
// 系统注入、正文恰为此串。
const interruptMarkerText = "[Request interrupted by user]"

// toolUseInterruptMarker 是 CLI 打断工具执行时嵌在 tool_result 里的变体标
// 记（票 39 实测：Exit code 137 + 换行 + 此串，藏在 tool_result 原始输出
// 里）。改写后的摘要文本是 toolResultPrefix + “已停止”（“工具结果：已停
// 止”），由 toolResultSummary 自然折出。
const toolUseInterruptMarker = "[Request interrupted by user for tool use]"

// requestStop 是所有代理侧发起打断的路径共用的锁外入口（票 39）：轮在途
// （running 或 spawning——首条提示写入后、init 到达前）才置位——idle/exited
// 的打断没有可停止的轮，置位只会误伤后面正常结束的轮；多置无害，改写需
// 要证据（stopMarkerSeen）。
func (m *SessionManager) requestStop(sess *managedSession) {
	m.mu.Lock()
	m.requestStopLocked(sess)
	m.mu.Unlock()
}

// requestStopLocked 是 requestStop 的锁内形态。调用方已持 m.mu。
func (m *SessionManager) requestStopLocked(sess *managedSession) {
	if sess.state == stateRunning || sess.state == stateSpawning {
		sess.stopRequested = true
	}
}

// takeStopEvidenceLocked 取走证据：报告证据是否在场并复位两个标记——它们
// 只覆盖紧接着的这个 result。调用方已持 m.mu。
func (m *SessionManager) takeStopEvidenceLocked(sess *managedSession) bool {
	sess.stopRequested = false
	wasSeen := sess.stopMarkerSeen
	sess.stopMarkerSeen = false
	return wasSeen
}

// applyStopEvidenceToBlocksLocked 在归一化摘要之前处理 user 事件块里的打
// 断痕迹（票 39 evidence 规则）。识别必须看原始块文本：toolResultSummary
// 截断到 ~80 rune，长输出后面的工具打断变体在摘要上会截丢。仅在“已请求
// 停止”标记在场时生效：
//   - 正文恰为 interruptMarkerText 的 text 块 → 移除（可见痕迹由随后的
//     “已停止”轮次结束行表达）；
//   - 原始文本内嵌 toolUseInterruptMarker 的 tool_result 块 → 英文原文不出
//     代理，折算前改写为白话（role 语义不变，网页的工具步骤配对不受影响）。
//
// 命中即落证据标记（stopMarkerSeen）。标记不在场时块原样返回（真实用户恰
// 好输入这段文本的回显不能丢）。调用方已持 m.mu。
func (m *SessionManager) applyStopEvidenceToBlocksLocked(sess *managedSession, blocks []claudeBlock) []claudeBlock {
	if !sess.stopRequested {
		return blocks
	}
	hit := false
	for _, b := range blocks {
		if b.Kind == "text" && b.Text == interruptMarkerText {
			hit = true
			break
		}
		if b.Kind == "tool_result" && strings.Contains(b.Text, toolUseInterruptMarker) {
			hit = true
			break
		}
	}
	if !hit {
		return blocks
	}
	sess.stopMarkerSeen = true
	out := make([]claudeBlock, 0, len(blocks))
	for _, b := range blocks {
		if b.Kind == "text" && b.Text == interruptMarkerText {
			continue
		}
		if b.Kind == "tool_result" && strings.Contains(b.Text, toolUseInterruptMarker) {
			// 改写依赖 IsError 的零值：toolResultSummary 因此走“工具结果：”
			// 前缀（而非“工具出错：…”），折出的摘要恰为“工具结果：已停止”。
			out = append(out, claudeBlock{Kind: "tool_result", Text: "已停止"})
			continue
		}
		out = append(out, b)
	}
	return out
}
