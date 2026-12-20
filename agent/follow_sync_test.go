// 尾部同步的用例（票 64 方案 B）：只传最近 200 条、offset 是读到的文件大
// 小、逐条带 `<行uuid>#N` 幂等键、origin 只在 markLocal 时带、合成行与打断
// 标记行跳过、文件缺失不算错误、字节预算把 uuid 计入。白盒直连，不跑子进
// 程。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// syncLineOf 种一行带 uuid 的 user 文本行（timestamp 随序号递增）。
func syncLineOf(sid, uuid, text string, i int) string {
	return fmt.Sprintf(`{"type":"user","sessionId":%q,"uuid":%q,"timestamp":"2026-12-19T%02d:%02d:00Z","message":{"role":"user","content":%q}}`,
		sid, uuid, i/60, i%60, text)
}

// seedSyncTranscript 种 n 行带 uuid 的 transcript 并返回文件大小。
func seedSyncTranscript(t *testing.T, m *SessionManager, folder, sid string, n int) int64 {
	t.Helper()
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(syncLineOf(sid, fmt.Sprintf("u-%03d", i), fmt.Sprintf("行-%03d", i), i))
		b.WriteString("\n")
	}
	path := m.transcriptPath(folder, sid)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(b.String()), 0o644))
	info, err := os.Stat(path)
	require.NoError(t, err)
	return info.Size()
}

// TestSyncTail_Last200LinesAndOffset ①：300 行只传后 200 条、顺序不变、最新
// 一条在场；offset 等于文件大小（监视器从这里续读）；每条 uuid 为 `<uuid>#0`
// （一行只折一条也带 #0，规则唯一）。
func TestSyncTail_Last200LinesAndOffset(t *testing.T) {
	m, _ := newTestManager(t, nil)
	folder := startOf(m)
	size := seedSyncTranscript(t, m, folder, "tail-sid", 300)

	batch, offset, firstAt, err := m.syncTail("row-tail", "tail-sid", folder, true)
	require.NoError(t, err)
	require.Len(t, batch, 200, "只同步最近 200 条")
	assert.Equal(t, size, offset, "offset 是读到的文件大小")
	assert.Equal(t, "2026-12-19T01:40:00Z", firstAt, "firstAt 是批内最早的 transcript 时间戳")
	for i, msg := range batch {
		assert.True(t, strings.HasPrefix(msg.Text, fmt.Sprintf("行-%03d", 100+i)),
			"顺序不变且从第 %d 条（尾部起点）开始，实际 %q", 100, msg.Text[:6])
		assert.Equal(t, fmt.Sprintf("u-%03d#0", 100+i), msg.UUID, "每条带 <行uuid>#N 幂等键")
		assert.Equal(t, agentserver.MessageOriginLocalWindow, msg.Origin, "markLocal 时带本机窗口标注")
	}
	assert.Equal(t, "行-299", batch[len(batch)-1].Text, "最新一条必须在场")
}

// TestSyncTail_MarksOriginOnlyWhenAsked ②：import_history 的第一次同步（
// markLocal=false）不带 origin；行上已有消息的同步（true）带。
func TestSyncTail_MarksOriginOnlyWhenAsked(t *testing.T) {
	m, _ := newTestManager(t, nil)
	folder := startOf(m)
	seedSyncTranscript(t, m, folder, "mark-sid", 3)

	plain, _, _, err := m.syncTail("row-mark", "mark-sid", folder, false)
	require.NoError(t, err)
	require.Len(t, plain, 3)
	for _, msg := range plain {
		assert.Empty(t, msg.Origin, "第一次同步（行上没有消息）不带 origin")
	}
	marked, _, _, err := m.syncTail("row-mark", "mark-sid", folder, true)
	require.NoError(t, err)
	require.Len(t, marked, 3)
	for _, msg := range marked {
		assert.Equal(t, agentserver.MessageOriginLocalWindow, msg.Origin)
	}
}

// TestSyncTail_SkipsSyntheticAndInterruptLines ③（§0 第 6 条）：实时路径从
// 不上传的两类行不进同步批量——合成助手行（"No response requested."）与
// 正文恰为打断标记的 user 行。
func TestSyncTail_SkipsSyntheticAndInterruptLines(t *testing.T) {
	m, _ := newTestManager(t, nil)
	folder := startOf(m)
	lines := []string{
		syncLineOf("skip-sid", "sk-1", "真实问题", 0),
		fmt.Sprintf(`{"type":"assistant","sessionId":"skip-sid","uuid":"sk-2","timestamp":"2026-12-19T00:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"No response requested."}]}}`),
		fmt.Sprintf(`{"type":"user","sessionId":"skip-sid","uuid":"sk-3","timestamp":"2026-12-19T00:00:10Z","message":{"role":"user","content":"[Request interrupted by user]"}}`),
		syncLineOf("skip-sid", "sk-4", "真实回答之后的行", 1),
	}
	path := m.transcriptPath(folder, "skip-sid")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644))

	batch, _, _, err := m.syncTail("row-skip", "skip-sid", folder, true)
	require.NoError(t, err)
	require.Len(t, batch, 2, "合成行与打断标记行都跳过")
	assert.Equal(t, "真实问题", batch[0].Text)
	assert.Equal(t, "真实回答之后的行", batch[1].Text)
}

// TestSyncTail_MissingFileIsNotAnError ④：文件缺失（新建行的常态）返回空
// 批量、offset 0、无错误；审计仍落（count 0）。
func TestSyncTail_MissingFileIsNotAnError(t *testing.T) {
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	audit, err := OpenAuditLog(auditPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = audit.Close() })
	m, _ := newTestManager(t, func(c *SessionConfig) { c.Audit = audit })
	folder := startOf(m)

	batch, offset, firstAt, err := m.syncTail("row-none", "ghost-sid", folder, true)
	require.NoError(t, err, "文件缺失不是错误")
	assert.Empty(t, batch)
	assert.Zero(t, offset)
	assert.Empty(t, firstAt)

	var syncs []AuditEntry
	for _, e := range readAuditEntries(t, auditPath) {
		if e.Action == "follow.sync" {
			syncs = append(syncs, e)
		}
	}
	require.Len(t, syncs, 1, "count 为 0 也落审计")
	assert.Equal(t, "row-none", syncs[0].SessionRowID)
	assert.Zero(t, syncs[0].Count)
}

// TestSyncTail_ByteBudgetCountsUUID ⑤：字节预算把 uuid 计入（消息经
// json.Marshal 计量）——超预算从最旧一端裁，最新一条保留，最终批量不超预算。
func TestSyncTail_ByteBudgetCountsUUID(t *testing.T) {
	m, _ := newTestManager(t, func(c *SessionConfig) { c.BackfillLimit = 10 })
	folder := startOf(m)
	// 3 条 × ~99KB 文本 + uuid ≈ 300KB，远超 256KiB——裁掉最旧的之后落回
	// 预算内（最新一条单条不超预算）。
	var b strings.Builder
	for i := 0; i < 3; i++ {
		b.WriteString(syncLineOf("budget-sid", fmt.Sprintf("big-%d", i),
			fmt.Sprintf("长文-%d-%s", i, strings.Repeat("长", 33_000)), i))
		b.WriteString("\n")
	}
	path := m.transcriptPath(folder, "budget-sid")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(b.String()), 0o644))

	batch, _, _, err := m.syncTail("row-budget", "budget-sid", folder, true)
	require.NoError(t, err)
	require.NotEmpty(t, batch)
	assert.Less(t, len(batch), 3, "超预算应裁掉最旧的消息")
	assert.Equal(t, "长文-2-"+strings.Repeat("长", 33_000), batch[len(batch)-1].Text, "最新一条保留")

	size := appendFrameOverhead
	for _, msg := range batch {
		raw, err := json.Marshal(msg)
		require.NoError(t, err)
		size += len(raw)
	}
	assert.LessOrEqual(t, size, maxBackfillBytes, "裁剪后序列化体积应在预算内")
}

// TestTrimTail_PureFunction 纯函数边界：条数上限、字节上限从最旧一端裁、
// 最新一条永不丢——单条自身超预算时保留它。
func TestTrimTail_PureFunction(t *testing.T) {
	mk := func(text, uuid string) transcriptMessage {
		return transcriptMessage{Role: "user", ContentType: "text", Text: text, UUID: uuid}
	}
	t.Run("count limit trims oldest", func(t *testing.T) {
		msgs := []transcriptMessage{mk("a", "u0#0"), mk("b", "u1#0"), mk("c", "u2#0")}
		out, dropped, _ := trimTail(msgs, 2, 1<<30)
		require.Len(t, out, 2)
		assert.Equal(t, "b", out[0].Text)
		assert.Equal(t, 1, dropped)
	})
	t.Run("byte budget trims oldest", func(t *testing.T) {
		msgs := []transcriptMessage{mk(strings.Repeat("长", 4000), "u0#0"), mk(strings.Repeat("长", 4000), "u1#0")}
		out, dropped, _ := trimTail(msgs, 0, 8192)
		require.Len(t, out, 1)
		assert.Equal(t, "u1#0", out[0].UUID, "最新一条保留，更旧的裁掉")
		assert.Equal(t, 1, dropped)
	})
	t.Run("single over-budget newest kept", func(t *testing.T) {
		big := mk(strings.Repeat("长", 300_000), "big#0")
		small := mk("小", "small#0")
		out, dropped, _ := trimTail([]transcriptMessage{small, big}, 0, maxBackfillBytes)
		require.Len(t, out, 1)
		assert.Equal(t, "big#0", out[0].UUID, "单条自身超预算时保留它")
		assert.Equal(t, 1, dropped)
	})
}
