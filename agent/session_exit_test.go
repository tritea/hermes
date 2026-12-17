// claude 进程退出时尾部事件的排空用例（票 41，spec 决策 49，BDD）：会话循
// 环的 select 同时等 Events() 与 Wait()，两分支同就绪时随机选择——选到
// Wait 就直接收尾、缓冲的尾部事件被丢（网页少最后几条消息；行 uuid 不注
// 册 → 观察期后判外部行）。用桩进程确定性复现：done 已关闭、事件通道里压
// 着多条尾部事件。
package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// tailStubProc 构造一个桩 claude 进程：done 已关闭（进程已退出）、事件通
// 道里压着给定的尾部事件（读协程不会再生产、也永不关闭通道——EOF 路径的
// 用例另建）。白盒直连：cmd 等真实进程字段保持零值（runSession/
// finishSession/handleEvent 都不碰它们）。
func tailStubProc(events chan claudeEvent) *claudeProcess {
	done := make(chan struct{})
	close(done)
	return &claudeProcess{events: events, done: done, readerDone: make(chan struct{})}
}

// uploadedTextsOfRow 取某会话行上传的全部消息文本（票 42：逐轮断言必须按
// 行过滤，累计快照里的旧轮次文本会让“包含”断言检测不到丢失）。
func uploadedTextsOfRow(frames []agentserver.Frame, rowID string) []string {
	var out []string
	for _, f := range frames {
		if f.Type != agentserver.FrameMessagesAppend || f.ClaudeSessionID != rowID {
			continue
		}
		for _, msg := range f.Messages {
			out = append(out, msg.Text)
		}
	}
	return out
}

// bufferedTailEvents 灌入一轮的尾部事件：回显（即时合帧上传）、助手文本、
// result（轮边界合帧上传）——各自的 uuid 都必须被注册。缓冲后立即关闭通
// 道：真 CLI 退出时读协程读到 EOF 即关通道，这是排空的 EOF 形态（通道迟迟
// 不关、排空走上限的形态由 TestSessionExit_DrainBoundEndsWithoutEOF 覆盖）。
func bufferedTailEvents(i int) chan claudeEvent {
	events := make(chan claudeEvent, 8)
	events <- claudeEvent{
		Type: "user", UUID: fmt.Sprintf("tail-u-%d", i), SessionID: "sid-tail", IsReplay: true,
		Blocks: []claudeBlock{{Kind: "text", Text: "尾部回显"}},
	}
	events <- claudeEvent{
		Type: "assistant", UUID: fmt.Sprintf("tail-a-%d", i), SessionID: "sid-tail",
		Blocks: []claudeBlock{{Kind: "text", Text: "尾部回答"}},
	}
	events <- claudeEvent{
		Type: "result", Subtype: "success", SessionID: "sid-tail",
		NumTurns: 1, DurationMS: 100,
	}
	close(events)
	return events
}

// ①进程退出时事件通道里已有缓冲事件 → 全部被处理（上传/注册），一个不丢。
// 桩的 done 已关、三条尾部事件已缓冲——select 两分支同就绪随机选择，重复
// 多轮：旧行为必有丢失（每轮丢一条的概率很高），新行为一个不丢。runSession
// 返回即已收尾，断言在返回后做（时序确定）。
func TestSessionExit_DrainsBufferedTailEvents(t *testing.T) {
	m, up := newTestManager(t, nil)
	for i := 0; i < 20; i++ {
		rowID := fmt.Sprintf("row-drain-%d", i)
		sess := &managedSession{
			rowID: rowID, claudeSID: "sid-tail", state: stateRunning,
			proc: tailStubProc(bufferedTailEvents(i)), known: map[string]bool{},
		}
		m.mu.Lock()
		m.sessions[rowID] = sess
		m.mu.Unlock()

		m.runSession(sess, "")

		// 全部缓冲事件必须已处理：回显与 result 摘要落库、助手文本入批量
		// 随轮边界放行、三个 uuid 全部注册（监视器的自行判定靠它）。
		// 按本行过滤（票 42）：累计快照里的旧轮次文本会让“包含”断言从第
		// 2 轮起检测不到丢失；uuid 断言仍是独立的检测器。
		texts := uploadedTextsOfRow(up.snapshot(), rowID)
		assert.Contains(t, texts, "尾部回显", "第 %d 轮：尾部回显不得丢失", i)
		assert.Contains(t, texts, "尾部回答", "第 %d 轮：尾部助手文本不得丢失", i)
		assert.Contains(t, texts, "本轮结束（success，1 轮，耗时 0.1s）", "第 %d 轮：result 摘要不得丢失", i)
		m.mu.Lock()
		for _, want := range []string{
			fmt.Sprintf("tail-u-%d", i), fmt.Sprintf("tail-a-%d", i),
		} {
			assert.True(t, sess.known[want], "第 %d 轮：uuid %q 应已注册", i, want)
		}
		state := sess.state
		m.mu.Unlock()
		assert.Equal(t, stateExited, state, "第 %d 轮：排空后应照常收尾", i)
	}
	require.Eventually(t, func() bool {
		for _, f := range up.snapshot() {
			if f.Type == agentserver.FrameSessionState && f.State == agentserver.SessionStateExited &&
				f.SessionRowID == "row-drain-19" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "收尾应上报 exited")
}

// ②通道在退出后迟迟不关闭（桩的读协程永不 EOF）→ 排空在上限处结束，会话
// 照常收尾、上报 exited；已缓冲的事件也已处理（上限后的非阻塞清尾）。
func TestSessionExit_DrainBoundEndsWithoutEOF(t *testing.T) {
	const bound = 80 * time.Millisecond
	m, up := newTestManager(t, func(c *SessionConfig) { c.ExitDrain = bound })
	events := make(chan claudeEvent, 8)
	events <- claudeEvent{
		Type: "user", UUID: "tail-bound-u", SessionID: "sid-tail", IsReplay: true,
		Blocks: []claudeBlock{{Kind: "text", Text: "上限前缓冲的回显"}},
	}
	sess := &managedSession{
		rowID: "row-drain-bound", claudeSID: "sid-tail", state: stateRunning,
		proc: tailStubProc(events), known: map[string]bool{},
	}
	m.mu.Lock()
	m.sessions["row-drain-bound"] = sess
	m.mu.Unlock()

	start := time.Now()
	m.runSession(sess, "")
	elapsed := time.Since(start)

	// 排空在上限处结束：等满上限（EOF 永远不来），但不等到默认 2s 或更久。
	assert.GreaterOrEqual(t, elapsed, bound-20*time.Millisecond, "应等满排空上限")
	assert.Less(t, elapsed, time.Second, "排空不得越过上限无限等 EOF")
	assert.Contains(t, uploadedTexts(up.snapshot()), "上限前缓冲的回显", "已缓冲事件应被处理")
	m.mu.Lock()
	state := sess.state
	m.mu.Unlock()
	assert.Equal(t, stateExited, state, "排空结束后会话照常收尾")
	waitForState(t, up, agentserver.SessionStateExited, 5*time.Second)
}
