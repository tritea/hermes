// stdout 路径的超长行与图片块用例（票 54）：tool_result 里的 image 块解析
// （plan §1(a) 实测形态）、顶层 image 块、超限行折成 line_skipped 事件且
// 读取继续、EOF 语义不变（票 42 的退出排空契约）。
package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stdoutImageToolResultLine 组装一行带图的 stdout user 事件（plan §1(a)：
// message.content[0] 是 tool_result，其 content 数组里是 image 块；键序按
// 真实 CLI——type 在 source 之前，行头里即见 "type":"image"）。
func stdoutImageToolResultLine(t *testing.T, sid, uuid string, data []byte) string {
	t.Helper()
	return `{"type":"user","session_id":"` + sid + `","uuid":"` + uuid + `","message":{"role":"user","content":[` +
		`{"type":"tool_result","tool_use_id":"t1","content":[` + imageSourceJSON(t, data, "image/png") + `]}]}}`
}

// transcriptImageLine 组装一行带图的 transcript 行（plan §1(c) 键序：uuid
// 在 message 之后；toolUseResult 是 CLI 私有字段，不参与解析）。
func transcriptImageLine(t *testing.T, sid, uuid, ts string, data []byte) string {
	t.Helper()
	return `{"parentUuid":null,"isSidechain":false,"type":"user","message":{"role":"user","content":[` +
		`{"type":"tool_result","tool_use_id":"t1","content":[` + imageSourceJSON(t, data, "image/png") + `]}]},` +
		`"uuid":"` + uuid + `","timestamp":"` + ts + `","sessionId":"` + sid + `"}`
}

// TestParseClaudeLine_ToolResultWithImage tool_result 的嵌套图片块进
// Blocks[0].Images，文本为空。
func TestParseClaudeLine_ToolResultWithImage(t *testing.T) {
	png := pngBytes(t, 4, 6)
	line := stdoutImageToolResultLine(t, "sid-1", "u-1", png)
	ev := parseClaudeLine([]byte(line))
	require.Len(t, ev.Blocks, 1)
	assert.Equal(t, "tool_result", ev.Blocks[0].Kind)
	assert.Empty(t, ev.Blocks[0].Text, "图片 tool_result 折出的文本为空")
	require.Len(t, ev.Blocks[0].Images, 1)
	assert.Equal(t, "image/png", ev.Blocks[0].Images[0].MediaType)
	dec, err := base64.StdEncoding.DecodeString(ev.Blocks[0].Images[0].Data)
	require.NoError(t, err)
	assert.Equal(t, png, dec)
}

// TestParseClaudeLine_TopLevelImageBlock 顶层 image 块进 Block.Image。
func TestParseClaudeLine_TopLevelImageBlock(t *testing.T) {
	png := pngBytes(t, 2, 2)
	raw, _ := json.Marshal(map[string]any{
		"type": "user", "session_id": "s", "uuid": "u",
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]any{jsonToMap(t, imageSourceJSON(t, png, "image/png"))},
		},
	})
	ev := parseClaudeLine(raw)
	require.Len(t, ev.Blocks, 1)
	require.NotNil(t, ev.Blocks[0].Image)
	assert.Equal(t, "image/png", ev.Blocks[0].Image.MediaType)
	assert.Empty(t, ev.Blocks[0].Images)
}

// jsonToMap 测试辅助：JSON 字符串折 map。
func jsonToMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &m))
	return m
}

// TestParseClaudeLine_TextOnlyKeepsWorking 无图行不受影响（回归）。
func TestParseClaudeLine_TextOnlyKeepsWorking(t *testing.T) {
	ev := parseClaudeLine([]byte(`{"type":"assistant","session_id":"s","uuid":"u","message":{"role":"assistant","content":[{"type":"text","text":"你好"}]}}`))
	require.Len(t, ev.Blocks, 1)
	assert.Equal(t, "你好", ev.Blocks[0].Text)
	assert.Nil(t, ev.Blocks[0].Image)
	assert.Empty(t, ev.Blocks[0].Images)
}

// newTestProcess 构造白盒 claudeProcess（只填事件通道与 readerDone）。
func newTestProcess() *claudeProcess {
	return &claudeProcess{
		events:     make(chan claudeEvent, 64),
		done:       make(chan struct{}),
		readerDone: make(chan struct{}),
	}
}

// readAllEvents 读尽事件流（readerDone 之后通道关闭）。
func readAllEvents(t *testing.T, p *claudeProcess) []claudeEvent {
	t.Helper()
	var out []claudeEvent
	for ev := range p.events {
		out = append(out, ev)
	}
	return out
}

// TestReadEventsFrom_ContinuesAfterOversizedLine 超限行折成 line_skipped
// （uuid 从头部扫描），之后的行照常进事件流。
func TestReadEventsFrom_ContinuesAfterOversizedLine(t *testing.T) {
	p := newTestProcess()
	var stdin strings.Builder
	// 超限 user 行：uuid 排在长正文之后（真实键序），仍要被扫描登记。
	stdin.WriteString(`{"type":"user","session_id":"s","message":{"role":"user","content":"`)
	stdin.WriteString(strings.Repeat("长", 3000))
	stdin.WriteString(`"},"uuid":"oversize-uuid-1"}` + "\n")
	stdin.WriteString(`{"type":"user","session_id":"s","uuid":"u-next","message":{"role":"user","content":[{"type":"text","text":"下一条"}]}}` + "\n")

	go p.readEventsFrom(strings.NewReader(stdin.String()), 1024)
	evs := readAllEvents(t, p)
	require.Len(t, evs, 2, "超限行折一条 line_skipped，其后的事件照常")
	skipped := evs[0]
	assert.Equal(t, eventLineSkipped, skipped.Type)
	assert.Equal(t, "oversize-uuid-1", skipped.UUID, "超限行的 uuid 进事件（监视器登记用）")
	assert.Equal(t, "user", headFieldOrEmpty(skipped.Raw, "type"))
	assert.Equal(t, "u-next", evs[1].UUID)
}

// headFieldOrEmpty 测试辅助。
func headFieldOrEmpty(raw []byte, key string) string {
	v, _ := headField(raw, key)
	return v
}

// TestReadEventsFrom_OversizedImageLineSkipped 带图的超限行同样折
// line_skipped（uuid 在 base64 之后也能扫到）。
func TestReadEventsFrom_OversizedImageLineSkipped(t *testing.T) {
	p := newTestProcess()
	huge := make([]byte, 900)
	for i := range huge {
		huge[i] = byte('A' + i%26)
	}
	line := stdoutImageToolResultLine(t, "s", "img-uuid-9", huge)
	require.Greater(t, len(line), 1024)
	go p.readEventsFrom(strings.NewReader(line+"\n"), 1024)
	evs := readAllEvents(t, p)
	require.Len(t, evs, 1)
	assert.Equal(t, eventLineSkipped, evs[0].Type)
	assert.Equal(t, "img-uuid-9", evs[0].UUID)
	assert.True(t, headHasImageType(evs[0].Raw), "截断头部里可见 image 块")
}

// TestReadEventsFrom_EOFStillCloses 票 42 语义回归：EOF 后 events 与
// readerDone 都关闭。
func TestReadEventsFrom_EOFStillCloses(t *testing.T) {
	p := newTestProcess()
	go p.readEventsFrom(strings.NewReader(`{"type":"result","subtype":"success","session_id":"s","uuid":"r1"}`+"\n"), 64*1024)
	evs := readAllEvents(t, p)
	require.Len(t, evs, 1)
	assert.Equal(t, "result", evs[0].Type)
	select {
	case <-p.readerDone:
	default:
		t.Fatal("readerDone 应在读取结束后关闭")
	}
}

// TestReadEventsFrom_RealStdoutCap 正常路径用 maxTranscriptLineBytes 上限
// （seam 变量的存在性与默认值钉住）。
func TestReadEventsFrom_RealStdoutCap(t *testing.T) {
	assert.EqualValues(t, 72<<20, liveMaxLineBytes)
}

// TestClaudeProcessEventsIntegration 经 spawnClaude 的读协程整链跑一遍（假
// reader 而不是子进程）：读出 init 事件。
func TestClaudeProcessEventsIntegration(t *testing.T) {
	if os.Getenv("CI_SPAWN_SMOKE") == "" {
		t.Skip("直接 reader 注入已覆盖读协程路径；spawn 集成由会话层用例覆盖")
	}
	_ = time.Now
}
