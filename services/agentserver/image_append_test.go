// 入站 image 帧的两道防线（票 54）：messages.append 的占位守卫与
// image.chunk 的严格 seq 门。与取图编排的用例分文件存放（每文件 ≤800 行）。
package agentserver_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// TestHandleAppend_ImageTextGuard 占位防线（plan §3.2）：content_type=image
// 的消息必须是 ≤1024 字节的可解析占位，否则整帧 invalid_frame、不落库。
func TestHandleAppend_ImageTextGuard(t *testing.T) {
	line := contractLine
	good := placeholderOf("sid-ok", line, 0, 390, 844, 23813, "image/png")
	tooBig := `{"v":1,"sid":"big","line":"` + line + `","n":0,"w":0,"h":0,"bytes":0,"sha256":"` +
		strings.Repeat("a", 64) + `","pad":"` + strings.Repeat("x", 1200) + `"}`
	tests := []struct {
		name      string
		text      string
		wantStore bool
		wantError string
	}{
		{name: "合法占位落库", text: good, wantStore: true},
		{name: "超过 1024 字节拒收", text: tooBig, wantStore: false, wantError: "invalid_frame"},
		{name: "非法 JSON 拒收", text: `{"v":1,`, wantStore: false, wantError: "invalid_frame"},
		{name: "sid 含路径分隔拒收", text: `{"v":1,"sid":"a/b","line":"` + line + `","n":0,"w":0,"h":0,"bytes":0,"sha256":"` + strings.Repeat("a", 64) + `"}`, wantStore: false, wantError: "invalid_frame"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newImageHarness(t, nil)
			h.connect(t)
			h.conn.push(agentserver.Frame{
				Type: agentserver.FrameMessagesAppend, Seq: 1, ClaudeSessionID: "sess-a",
				Messages: []agentserver.IncomingMessage{{
					Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeImage,
					Text: tt.text,
				}},
			})
			if tt.wantStore {
				require.Eventually(t, func() bool { return h.storeCallCount() == 1 }, time.Second, 5*time.Millisecond)
			} else {
				frames := h.conn.awaitFrames(t, 2)
				last := frames[len(frames)-1]
				assert.Equal(t, agentserver.FrameError, last.Type)
				assert.Equal(t, tt.wantError, last.Error)
				assert.Zero(t, h.storeCallCount(), "被拒批次不得落库")
			}
		})
	}
}

// TestHandleImageChunk_WatermarkAndUnknownDropped image.chunk 与其余入站帧
// 同一严格 seq 门：重复/跳号丢弃不推进水位；request_id 空回 invalid_frame；
// 未知 request_id 只记日志丢弃且水位照常推进。
func TestHandleImageChunk_WatermarkAndUnknownDropped(t *testing.T) {
	h := newImageHarness(t, nil)
	h.connect(t)
	// 跳号：seq=2（水位 0）丢弃，水位不动。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameImageChunk, Seq: 2, RequestID: "r1", Index: 0})
	// 合法 seq=1 但 request_id 空：invalid_frame（水位仍为 0）。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameImageChunk, Seq: 1, RequestID: ""})
	frames := h.conn.awaitFrames(t, 2)
	last := frames[len(frames)-1]
	assert.Equal(t, agentserver.FrameError, last.Type)
	assert.Equal(t, "invalid_frame", last.Error)
	// 未知 request_id：丢弃、水位推进到 1。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameImageChunk, Seq: 1, RequestID: "unknown", Index: 0})
	time.Sleep(100 * time.Millisecond)
	// 水位已是 1：seq=1 重复丢弃（无新错误帧）。
	before := len(h.conn.snapshot())
	h.conn.push(agentserver.Frame{Type: agentserver.FrameImageChunk, Seq: 1, RequestID: "again", Index: 0})
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, before, len(h.conn.snapshot()), "重复 seq 幂等丢弃")
	// 未知 request_id 只记日志丢弃、水位照常推进（2 与 3 都合法）。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameImageChunk, Seq: 2, RequestID: "unknown", Index: 0})
	h.conn.push(agentserver.Frame{Type: agentserver.FrameImageChunk, Seq: 3, RequestID: "unknown", Index: 1})
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, before, len(h.conn.snapshot()), "未知 request_id 只丢弃、无错误帧")
}
