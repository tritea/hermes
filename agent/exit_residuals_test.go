// 进程退出路径的残留加固用例（票 42）：读协程在 done 关闭后仍要投递可投的
// 事件、排空的截止是硬上限、排空尾部里到达的权限请求就地拒绝。
package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// nopWriteCloser 让 stdout 回执写入可观测（进程已死时真实管道写会失败）。
type nopWriteCloser struct{ *bytes.Buffer }

func (nopWriteCloser) Close() error { return nil }

// TestReadEvents_DeliversAfterDone ①：done 已关闭、缓冲有空位时，读协程仍
// 必须把事件投递出去（旧实现里 select 两分支同就绪、每轮 50% 概率放弃）。
func TestReadEvents_DeliversAfterDone(t *testing.T) {
	line := `{"type":"assistant","session_id":"s","uuid":"u-1","message":{"role":"assistant","content":[{"type":"text","text":"尾行"}]}}` + "\n"
	for i := 0; i < 200; i++ {
		events := make(chan claudeEvent, 1)
		done := make(chan struct{})
		close(done)
		p := &claudeProcess{events: events, done: done, readerDone: make(chan struct{})}
		p.readEvents(strings.NewReader(line))
		select {
		case ev := <-events:
			assert.Equal(t, "尾行", ev.Blocks[0].Text, "第 %d 轮：事件应已投递", i)
		default:
			t.Fatalf("第 %d 轮：done 关闭后缓冲有空位，事件仍被丢弃", i)
		}
	}
}

// scriptedNow 让“现在”按脚本推进：前两次是 t0（取界 + 等待），之后直接
// 越过截止——把“每处理完一个事件检查硬上限”变成确定性行为。
type scriptedNow struct {
	t0    time.Time
	calls int
}

func (s *scriptedNow) Now() time.Time {
	s.calls++
	if s.calls <= 1 {
		return s.t0 // 第一调用取界；之后立即越过截止
	}
	return s.t0.Add(2 * time.Hour)
}

// TestDrainTailEvents_HardDeadline ③：截止到点后不再多处理事件——处理完
// 一个事件就检查，超过界立刻返回（旧实现里 deadline 分支持续就绪，概率性
// 多处理约一个事件；这里缓冲里还有 49 条）。
func TestDrainTailEvents_HardDeadline(t *testing.T) {
	m, up := newTestManager(t, nil)
	now := &scriptedNow{t0: time.Now()}
	m.cfg.Now = now.Now
	m.cfg.ExitDrain = time.Hour
	sess := &managedSession{rowID: "row-hard", state: stateRunning, known: map[string]bool{}}
	events := make(chan claudeEvent, 64)
	for i := 0; i < 50; i++ {
		events <- claudeEvent{Type: "user", IsReplay: true, Blocks: []claudeBlock{{Kind: "text", Text: "排空事件"}}}
	}
	close(events)
	sess.proc = tailStubProc(events)

	m.drainTailEvents(sess)
	assert.Len(t, uploadedUserTexts(up.snapshot(), "row-hard"), 1,
		"硬上限：处理完第一条后已过界，不再处理后续缓冲事件")
}

// TestDrainTailEvents_PermissionDeniedLocally ④：进程已退出（排空阶段）时
// 到达的 can_use_tool 不再转发——就地回 deny（“进程已退出”）并留一行系统
// 说明，网页看到的是已决痕迹而不是注定超时的审批卡。
func TestDrainTailEvents_PermissionDeniedLocally(t *testing.T) {
	m, up := newTestManager(t, nil)
	var stdin bytes.Buffer
	done := make(chan struct{})
	close(done)
	events := make(chan claudeEvent, 4)
	events <- claudeEvent{
		Type: eventPermissionRequest, UUID: "perm-tail",
		Permission: &permissionAsk{RequestID: "req-1", ToolUseID: "t-1", ToolName: "Bash"},
	}
	close(events)
	sess := &managedSession{rowID: "row-perm-tail", state: stateRunning, known: map[string]bool{}}
	sess.proc = &claudeProcess{events: events, done: done, stdin: nopWriteCloser{&stdin}, readerDone: make(chan struct{})}

	m.drainTailEvents(sess)

	for _, f := range up.snapshot() {
		if f.Type == agentserver.FramePermissionRequest {
			t.Fatal("进程已退出时的权限请求不得转发（会留下注定超时的审批卡）")
		}
	}
	var notes []string
	for _, msg := range appendsOf(up.snapshot()) {
		if msg.Role == "system" {
			notes = append(notes, msg.Text)
		}
	}
	require.Len(t, notes, 1, "应留一行系统说明")
	assert.Contains(t, notes[0], "进程已退出")
	assert.Contains(t, notes[0], "Bash")

	// 就地回 deny：写到 claude stdin 的回执里能看到 deny 与原因。
	assert.Contains(t, stdin.String(), `"behavior":"deny"`)
	assert.Contains(t, stdin.String(), "进程已退出")
}
