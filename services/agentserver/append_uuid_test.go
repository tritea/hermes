// messages.append 的消息 uuid（票 64，spec 决策 72）连接级用例：字符集与
// 长度校验（违规整帧 invalid_frame）；整帧都被去重时（仓储返回空行集）不
// 发 agent.message 事件、水位照常推进。
package agentserver_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// TestHandleConnection_AppendUUIDClosedCharset uuid 的校验口径（与 origin
// 同帧级拒收）：合法取值落库，违规取值整帧 invalid_frame、不落库。
func TestHandleConnection_AppendUUIDClosedCharset(t *testing.T) {
	valid := []string{
		"", // 缺省即旧语义
		"3f2504e0-4f89-11d3-9a0c-0305e82c3301#2",
		"hermes:note:local_window",
		strings.Repeat("a", 128),
	}
	for _, uuid := range valid {
		t.Run("合法_"+uuidSuffix(uuid), func(t *testing.T) {
			h := newHarness(t)
			h.connect(t)
			h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 1,
				ClaudeSessionID: "sess-a",
				Messages: []agentserver.IncomingMessage{{
					Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
					Text: "带键消息", UUID: uuid,
				}}})
			require.Eventually(t, func() bool { return h.store.callCount() == 1 }, time.Second, 5*time.Millisecond)
			rows := h.store.lastMessages()
			require.Len(t, rows, 1)
			assert.Equal(t, uuid, rows[0].SourceUUID, "uuid 原样进仓储")
			assert.Equal(t, 1, h.feed.count(), "合法帧落库并发生成事件")
		})
	}
	invalid := []string{
		"has space",
		"with/slash",
		"中文#0",
		strings.Repeat("a", 129),
	}
	for _, uuid := range invalid {
		t.Run("违规_"+uuidSuffix(uuid), func(t *testing.T) {
			h := newHarness(t)
			h.connect(t)
			h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 1,
				ClaudeSessionID: "sess-a",
				Messages: []agentserver.IncomingMessage{{
					Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
					Text: "违规帧", UUID: uuid,
				}}})
			frames := h.conn.awaitFrames(t, 2)
			last := frames[len(frames)-1]
			assert.Equal(t, agentserver.FrameError, last.Type)
			assert.Equal(t, "invalid_frame", last.Error)
			assert.Equal(t, 0, h.store.callCount(), "违规帧不落库")
		})
	}
}

// uuidSuffix 是子测试名里的 uuid 摘要：空串与长串缩短，其余原样。
func uuidSuffix(uuid string) string {
	switch {
	case uuid == "":
		return "缺省"
	case len(uuid) > 16:
		return uuid[:8] + "..."
	}
	return uuid
}

// TestHandleConnection_AppendAllDuplicatesNoEventWatermarkAdvances 整帧都
// 被去重（仓储返回空行集）时：不发 agent.message 事件，但水位照常推进——
// 下一帧（seq+1）必须被正常处理，否则会被当跳号永久错位。
func TestHandleConnection_AppendAllDuplicatesNoEventWatermarkAdvances(t *testing.T) {
	h := newHarness(t)
	h.store.mu.Lock()
	h.store.dropUUIDs = true
	h.store.mu.Unlock()
	h.connect(t)

	// 第一帧：单条带 uuid 的消息，整帧被去重——仓储被调用、零行、无事件。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 1,
		ClaudeSessionID: "sess-a",
		Messages: []agentserver.IncomingMessage{{
			Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: "重放的尾部", UUID: "dup#0",
		}}})
	require.Eventually(t, func() bool { return h.store.callCount() == 1 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, 0, h.feed.count(), "整帧被去重时不发事件")

	// 第二帧 seq=2 正常处理：证明水位已随上一帧推进（没有事件也推进）。
	h.conn.push(agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: 2,
		ClaudeSessionID: "sess-a",
		Messages: []agentserver.IncomingMessage{{
			Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: "新消息",
		}}})
	require.Eventually(t, func() bool { return h.store.callCount() == 2 }, time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { return h.feed.count() == 1 }, time.Second, 5*time.Millisecond)
	ev := h.feed.last()
	assert.Equal(t, int64(1), ev.Payload["max_seq"], "跳过的消息不占号：新消息是库里第一行（seq 从真插入的行数接着分配）")
}

// TestHandleConnection_AppendPublishesBusWake 消息落库后要唤醒等待中的长轮
// 捎（票 64）：agent.message 事件与消息在同一事务里写入，事务内的写入不会
// 触发 userfeed 的提交后唤醒，得由这里在提交后往总线发一条；否则电脑上的
// 窗口写入的内容（没有流式增量顺带唤醒）要等这一轮 25 秒的长轮询到期才
// 出现在网页上。整帧都被去重时不发。
func TestHandleConnection_AppendPublishesBusWake(t *testing.T) {
	h := newDeltaHarness(t)
	h.connect(t)
	sub := h.bus.Subscribe(agentToken.UserID)
	defer sub.Close()
	appendFrame := func(seq int64, text, uuid string) agentserver.Frame {
		return agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: seq,
			ClaudeSessionID: "row-1",
			Messages: []agentserver.IncomingMessage{{
				Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
				Text: text, UUID: uuid,
			}}}
	}

	h.conn.push(appendFrame(1, "电脑上的窗口刚写的", "u1#0"))
	select {
	case ev := <-sub.C:
		assert.Equal(t, string(model.UserEventAgentMessage), ev.Type)
		assert.Equal(t, "row-1", ev.RefID)
		assert.Equal(t, "row-1", ev.Payload["claude_session_id"])
	case <-time.After(time.Second):
		t.Fatal("消息落库后应往总线发一条唤醒事件")
	}

	// 整帧重复：不落库、不发事件，也不发唤醒。
	h.store.mu.Lock()
	h.store.dropUUIDs = true
	h.store.mu.Unlock()
	h.conn.push(appendFrame(2, "电脑上的窗口刚写的", "u1#0"))
	require.Eventually(t, func() bool { return h.store.callCount() == 2 }, time.Second, 5*time.Millisecond)
	select {
	case ev := <-sub.C:
		t.Fatalf("整帧重复不应发唤醒事件，收到 %+v", ev)
	case <-time.After(150 * time.Millisecond):
	}
}
