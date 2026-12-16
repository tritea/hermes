// 已发提示登记（票 38，spec 决策 46）：CLI 写 transcript 用户行的时刻早于
// stdout 回放（2026-12-15 实测滞后 3.5~12.3s），监视器轮询落进滞后窗时
// “uuid 未注册”的判定会把网页自己发的提示误判成外部写入。本文件收口“一
// 条提示已成功写给 claude”的登记与消费：写入成功时登记（runSession 的首
// 条提示与 handleMessageSend 的各直写分支），监视器按文本认领自己的滞后行
// 时消费一次，回放到达或 TTL 过期即剔除。
package main

import (
	"strings"
	"time"
)

// sentPrompt 是一条已发提示的登记条目：text 是监视器按内容认领自己行的匹
// 配键，at 用于 TTL 剔除。
type sentPrompt struct {
	text string
	at   time.Time
}

// sentPromptTTL 是已发提示条目的默认保留时长（票 38）：从未到达 claude 的
// 提示（写入失败后回放永远不来）不会长期占位。测试缝 SessionConfig.SentPromptTTL
// 可收窄。
const sentPromptTTL = 30 * time.Minute

// registerSentPrompt 收口“一条提示已成功写给 claude”：登记已发提示条目
// （监视器按内容认领自己行的对照材料）。runSession 的首条提示走这里；
// handleMessageSend 的直写分支持锁已在内，直接调 promptWrittenLocked。
func (m *SessionManager) registerSentPrompt(sess *managedSession, text string) {
	m.mu.Lock()
	m.promptWrittenLocked(sess, text)
	m.mu.Unlock()
}

// promptWrittenLocked 是 registerSentPrompt 的锁内形态：空白提示 CLI 照样
// 写出行，但空白文本匹配不到可辨认的内容，登记只会占位，故不登记。
func (m *SessionManager) promptWrittenLocked(sess *managedSession, text string) {
	if strings.TrimSpace(text) != "" {
		m.pruneSentPromptsLocked(sess)
		sess.sentPrompts = append(sess.sentPrompts, sentPrompt{text: text, at: m.cfg.Clock.Now()})
	}
}

// pruneSentPromptsLocked 剔除超过 TTL 的已发提示条目（票 38）：任意一次
// 触碰时惰性清理即可——条目只在登记、匹配、回放移除三处被访问；从未到达
// claude 的提示（写入失败后回放永远不来）不会长期占位。
func (m *SessionManager) pruneSentPromptsLocked(sess *managedSession) {
	ttl := m.cfg.SentPromptTTL
	if ttl <= 0 {
		ttl = sentPromptTTL
	}
	now := m.cfg.Clock.Now()
	kept := sess.sentPrompts[:0]
	for _, sp := range sess.sentPrompts {
		if now.Sub(sp.at) < ttl {
			kept = append(kept, sp)
		}
	}
	sess.sentPrompts = kept
}

// takeSentPromptLocked 按文本消费一条未过期的已发提示（票 38）：texts 里
// 任一文本命中最早的匹配条目即移除并报告 true（同一文本连发两次各有条目，
// 两行各消费一条；条目耗尽后同文本行不再被认领）。监视器认领自己的行与
// 回放到达后的条目移除共用同一语义。调用方已持 m.mu。
func (m *SessionManager) takeSentPromptLocked(sess *managedSession, texts []string) bool {
	m.pruneSentPromptsLocked(sess)
	for _, text := range texts {
		for i, sp := range sess.sentPrompts {
			if strings.TrimSpace(sp.text) == text {
				kept := append(sess.sentPrompts[:i], sess.sentPrompts[i+1:]...)
				sess.sentPrompts = kept
				return true
			}
		}
	}
	return false
}

// consumeSentPromptEventLocked 把 user 文本事件对到已发提示条目并移除
// （票 38）：stdout 回放与 transcript 行同 uuid 但滞后到达，回放落地后条
// 目不必久留——留着只会让 TTL 内同文本的外部行被误吞。监视器已按文本消
// 费过的条目此处是空操作。只比对 text 块（tool_result 摘要不是已发提示）。
// 调用方已持 m.mu。
func (m *SessionManager) consumeSentPromptEventLocked(sess *managedSession, ev claudeEvent) {
	for _, b := range ev.Blocks {
		if b.Kind != "text" {
			continue
		}
		m.takeSentPromptLocked(sess, []string{strings.TrimSpace(b.Text)})
	}
}
