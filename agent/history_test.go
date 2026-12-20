// 接管/续开的历史回填用例（票 20，spec 决策 32，BDD）：resume 带
// import_history 时代理读本机 transcript 回填上传（原顺序、原时间戳）、
// 回填窗口内的重复 replay 丢弃、真实新消息的回显放行并解除窗口、fork 用
// 源 transcript 回填、transcript 缺失只记日志不拖垮续开。跑假 claude
// （claudefake），transcript 种在注入的 projectsRoot 里。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// seedTranscript 在 projectsRoot 的编码目录下种一份 transcript，返回路径。
// mtime 一并钉到内容里的历史时刻附近（票 22 起）：刚写入的文件会被接管
// 活跃守卫判为“本机仍在跑”而拒绝续开——回填用例模拟的是“历史早已写完”
// 的接管，不是并发写中的会话，夹具必须如实。
func seedTranscript(t *testing.T, m *SessionManager, folder, sid, content string) string {
	t.Helper()
	dir := filepath.Join(m.cfg.ProjectsRoot, encodeProjectDir(folder))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, sid+".jsonl")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	old := time.Date(2026, 12, 13, 1, 1, 0, 0, time.UTC)
	require.NoError(t, os.Chtimes(path, old, old))
	return path
}

// histTranscript 是测试用的最小 transcript：user 提问 → assistant tool_use
// → tool_result → assistant 回答（覆盖四类折算规则与时间戳保留）。
const histTranscript = `{"type":"user","timestamp":"2026-12-13T01:00:00Z","message":{"role":"user","content":"历史问题"}}` + "\n" +
	`{"type":"assistant","timestamp":"2026-12-13T01:00:10Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"内部推理"},{"type":"tool_use","name":"Bash","input":{"command":"echo hi"}}]}}` + "\n" +
	`{"type":"user","timestamp":"2026-12-13T01:00:20Z","message":{"role":"user","content":[{"type":"tool_result","content":"line1\nline2"}]}}` + "\n" +
	`{"type":"assistant","timestamp":"2026-12-13T01:00:30Z","message":{"role":"assistant","content":[{"type":"text","text":"历史回答"}]}}` + "\n"

// appendsOf 取快照里全部 messages.append 帧的消息。
func appendsOf(frames []agentserver.Frame) []agentserver.IncomingMessage {
	var out []agentserver.IncomingMessage
	for _, f := range frames {
		if f.Type == agentserver.FrameMessagesAppend {
			out = append(out, f.Messages...)
		}
	}
	return out
}

// 历史回填主链路：resume 带 import_history → transcript 历史按原顺序原时
// 间戳回填 → 窗口内与回填重复的 replay 丢弃 → 真实新消息的回显放行并解
// 除窗口 → 后续轮次照常上传。
func TestSessionResume_BackfillsHistoryAndSuppressesDupReplay(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_REPLAY_HIST", "历史问题")
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	seedTranscript(t, m, folder, "hist-sid", histTranscript)

	// 带首条消息续开：claudefake 依序发 init → replay(历史问题) → 回显(新消息)
	// → assistant → result。
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-h",
		ClaudeSessionID: "hist-sid", Cwd: folder, ImportHistory: true, Text: "新消息",
	})

	// 帧序：spawning → 回填批量 → running(init) → 新消息回显批量 → 轮批量
	// → idle。与回填重复的 replay 不产生帧（被丢弃）。
	frames := up.awaitFrames(t, 6)
	// 帧序：spawning 状态 → 回填批量 → running 状态 → 新消息回显批量 → …
	assert.Equal(t, agentserver.FrameSessionState, frames[0].Type)
	require.Equal(t, agentserver.FrameMessagesAppend, frames[1].Type, "回填先于一切事件上传")
	assert.Equal(t, "row-h", frames[1].ClaudeSessionID, "回填挂目标行 ID（票 01 契约）")

	// 回填内容：原顺序、原时间戳、折算规则与实况同一套。票 54（决策 64）
	// 起：历史 tool_use 去参数、成功的 tool_result 不上传——批量为 3 条。
	require.Len(t, frames[1].Messages, 3)
	backfill := frames[1].Messages
	assert.Equal(t, "user", backfill[0].Role)
	assert.Equal(t, "历史问题", backfill[0].Text)
	assert.Equal(t, "2026-12-13T01:00:00Z", backfill[0].CreatedAt, "时间戳用 transcript 原值")
	assert.Equal(t, "assistant", backfill[1].Role)
	assert.Equal(t, "调用工具 Bash", backfill[1].Text, "tool_use 折摘要行（不带参数）")
	assert.Equal(t, "2026-12-13T01:00:10Z", backfill[1].CreatedAt)
	assert.Equal(t, "assistant", backfill[2].Role)
	assert.Equal(t, "历史回答", backfill[2].Text)
	assert.Equal(t, "2026-12-13T01:00:30Z", backfill[2].CreatedAt)
	// 成功的工具结果不在回填里。
	for _, msg := range backfill {
		assert.NotContains(t, msg.Text, "工具结果：", "成功的工具结果不上传（决策 64）")
	}
	// thinking 不在回填里。
	for _, msg := range backfill {
		assert.NotContains(t, msg.Text, "内部推理", "thinking 不上传")
	}

	// 回显窗口：claudefake 的 replay(历史问题) 与回填重复 → 不出现在任何
	// 上传帧；echo(新消息) 不在回填集合 → 放行（且解除窗口）。
	require.Eventually(t, func() bool {
		uploaded := appendsOf(up.snapshot())
		for _, msg := range uploaded {
			if msg.Role == "assistant" && msg.Text == "PONG" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "整轮应跑完")
	uploaded := appendsOf(up.snapshot())
	histDups := 0
	for _, msg := range uploaded {
		if msg.Role == "user" && msg.Text == "历史问题" && msg.CreatedAt != "2026-12-13T01:00:00Z" {
			histDups++
		}
	}
	assert.Zero(t, histDups, "与回填重复的 replay 被丢弃（不重复上传）")
	liveEcho := false
	for _, msg := range uploaded {
		if msg.Role == "user" && msg.Text == "新消息" {
			liveEcho = true
		}
	}
	assert.True(t, liveEcho, "真实新消息的回显放行")
}

// fork 场景（票 20 验收：fork 会话同样回填）：帧带源会话键，源 transcript
// 与分叉出的新 transcript 内容相同——spawn 时读源键的文件即可回填，不等
// init 的新键。
func TestSessionResume_ForkBackfillsFromSourceTranscript(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	seedTranscript(t, m, folder, "source-sid", histTranscript)

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-fork",
		ClaudeSessionID: "source-sid", Cwd: folder, Fork: true, ImportHistory: true, Text: "分叉首条",
	})

	frames := up.awaitFrames(t, 2)
	require.Equal(t, agentserver.FrameMessagesAppend, frames[1].Type, "fork 也按源 transcript 回填")
	require.NotEmpty(t, frames[1].Messages)
	assert.Equal(t, "历史问题", frames[1].Messages[0].Text)
}

// transcript 缺失：回填跳过（只记日志），续开本身不受影响——真实回显照常
// 上传，不设抑制窗口。
func TestSessionResume_MissingTranscriptSkipsBackfill(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-none",
		ClaudeSessionID: "ghost-sid", Cwd: folder, ImportHistory: true, Text: "第一条",
	})

	// spawning 状态之后没有回填帧（文件不存在）：上传的只有真实轮次的三
	// 条（回显、PONG、result 摘要）——回填若发生会多出 4 条历史。
	require.Eventually(t, func() bool {
		return len(appendsOf(up.snapshot())) >= 3
	}, 5*time.Second, 10*time.Millisecond, "整轮应跑完")
	assert.Len(t, appendsOf(up.snapshot()), 3, "无 transcript 时不回填，只有真实轮次消息")
}

// 幂等语义升级（票 64 方案 B）：不带 import_history 的 resume（行已有消息
// 的续开——服务器不再置位）改做一次带 origin=local_window 与 uuid 的尾部
// 同步（取代“只在 import_history 时回填”）；重复内容由服务端按 uuid 去重。
// 行为变化是产品语义（票面“行已有消息时的 spawn”要补齐断档），不是旧用例
// 写错。
func TestSessionResume_WithoutImportFlagSyncsTail(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	seedTranscript(t, m, folder, "done-sid",
		`{"type":"user","uuid":"done-u-1","timestamp":"2026-12-13T01:00:00Z","message":{"role":"user","content":"断档期间电脑写的问题"}}`+"\n"+
			`{"type":"assistant","uuid":"done-a-1","timestamp":"2026-12-13T01:00:10Z","message":{"role":"assistant","content":[{"type":"text","text":"断档期间的回答"}]}}`+"\n")

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-done",
		ClaudeSessionID: "done-sid", Cwd: folder, Text: "继续",
	})

	frames := up.awaitFrames(t, 3)
	require.Equal(t, agentserver.FrameSessionState, frames[0].Type)
	require.Equal(t, agentserver.FrameMessagesAppend, frames[1].Type, "无标记的续开先做一次尾部同步")
	require.Len(t, frames[1].Messages, 2)
	first, second := frames[1].Messages[0], frames[1].Messages[1]
	assert.Equal(t, "断档期间电脑写的问题", first.Text)
	assert.Equal(t, agentserver.MessageOriginLocalWindow, first.Origin, "行上已有消息的同步带本机窗口标注")
	assert.Equal(t, "done-u-1#0", first.UUID, "同步消息带 <行uuid>#N 幂等键")
	assert.Equal(t, "断档期间的回答", second.Text)
	assert.Equal(t, "done-a-1#0", second.UUID)
	assert.Equal(t, agentserver.MessageOriginLocalWindow, second.Origin)
}

// —— 票 49（spec 决策 55 A）：回填只传尾部且受条数/字节双上限 ——

// seedLongHistory 种一份含 n 条 user 消息的 transcript（每条带序号前缀）。
func seedLongHistory(t *testing.T, m *SessionManager, folder, sid string, n int, bodyLen int) {
	t.Helper()
	var b strings.Builder
	for i := 0; i < n; i++ {
		text := fmt.Sprintf("历史-%03d-%s", i, strings.Repeat("长", bodyLen))
		b.WriteString(fmt.Sprintf(`{"type":"user","timestamp":"2026-12-13T01:%02d:%02dZ","message":{"role":"user","content":%q}}`,
			i/60, i%60, text))
		b.WriteString("\n")
	}
	seedTranscript(t, m, folder, sid, b.String())
}

// backfillBatch 等回填帧并返回其消息（resume 带 import_history 时第一帧
// append 就是回填批量）。
func backfillBatch(t *testing.T, up *fakeUpstream) []agentserver.IncomingMessage {
	t.Helper()
	frames := up.awaitFrames(t, 2)
	require.Equal(t, agentserver.FrameMessagesAppend, frames[1].Type, "回填先于一切事件上传")
	return frames[1].Messages
}

// TestBackfill_KeepsOnlyTailByCount ①：超过条数上限只上传尾部 N 条、顺序
// 不变、最新一条在场。
func TestBackfill_KeepsOnlyTailByCount(t *testing.T) {
	m, up := newTestManager(t, func(c *SessionConfig) { c.BackfillLimit = 5 })
	folder := startOf(m)
	seedLongHistory(t, m, folder, "hist-cap", 12, 1)

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-cap",
		ClaudeSessionID: "hist-cap", Cwd: folder, ImportHistory: true, Text: "新消息",
	})
	batch := backfillBatch(t, up)
	require.Len(t, batch, 5, "只回填最近 5 条")
	for i, msg := range batch {
		assert.True(t, strings.HasPrefix(msg.Text, fmt.Sprintf("历史-%03d-", 7+i)),
			"顺序不变且从第 8 条（尾部起点）开始，实际第 %d 条：%q", i, msg.Text[:12])
	}
	assert.True(t, strings.HasPrefix(batch[len(batch)-1].Text, "历史-011-"), "最新一条必须在场")
}

// TestBackfill_TrimsToByteBudget ②：条数没超但字节超预算时继续从前面裁剪，
// 最新一条保留，最终批量序列化不超过 maxBackfillBytes。
func TestBackfill_TrimsToByteBudget(t *testing.T) {
	m, up := newTestManager(t, nil) // 默认条数上限 200，不触发条数裁剪
	folder := startOf(m)
	// 10 条 × ~60KB ≈ 600KB，远超 256KiB。
	seedLongHistory(t, m, folder, "hist-bytes", 10, 20_000)

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-bytes",
		ClaudeSessionID: "hist-bytes", Cwd: folder, ImportHistory: true, Text: "新消息",
	})
	batch := backfillBatch(t, up)
	require.NotEmpty(t, batch)
	assert.Less(t, len(batch), 10, "超预算应裁掉前面的历史")
	assert.True(t, strings.HasPrefix(batch[len(batch)-1].Text, "历史-009-"), "最新一条必须保留")

	size := appendFrameOverhead
	for _, msg := range batch {
		raw, err := json.Marshal(msg)
		require.NoError(t, err)
		size += len(raw)
	}
	assert.LessOrEqual(t, size, maxBackfillBytes, "裁剪后序列化体积应在预算内")
}

// TestBackfill_SmallHistoryUntouched ③：小历史整份上传（不裁剪）。
func TestBackfill_SmallHistoryUntouched(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	seedLongHistory(t, m, folder, "hist-small", 3, 1)

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-small",
		ClaudeSessionID: "hist-small", Cwd: folder, ImportHistory: true, Text: "新消息",
	})
	batch := backfillBatch(t, up)
	require.Len(t, batch, 3, "小历史不裁剪")
	assert.True(t, strings.HasPrefix(batch[0].Text, "历史-000-"), "顺序从最旧开始")
	assert.True(t, strings.HasPrefix(batch[2].Text, "历史-002-"))
}
