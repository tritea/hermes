// seq/水位一致性修复的回归用例（票 07）：保活帧推进水位、session.state 与
// whitelist.announce 的严格 seq 门。修复前 ping 夹在两条 append 之间会把
// 第二条静默吞掉（丢消息的实测根因），重复/跳号的 state/announce 会跳水位
// 掩盖错位。
package agentserver_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services/agentserver"
)

// appendOf 构造一条 messages.append（单条 user 文本）。
func appendOf(seq int64, text string) agentserver.Frame {
	return agentserver.Frame{Type: agentserver.FrameMessagesAppend, Seq: seq,
		ClaudeSessionID: "sess-a",
		Messages: []agentserver.IncomingMessage{{
			Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: text, Seq: 1,
		}}}
}

// 保活帧消耗 seq：ping 夹在两条 append 之间，两条都必须落库。修复前
// dispatch 对 ping 静默处理但不推进水位，第二条 append（seq != 水位+1）
// 被严格门静默丢弃——无日志、无错误帧、消息永久丢失（票 07 实测根因）。
func TestHandleConnection_PingAdvancesWatermarkBetweenAppends(t *testing.T) {
	h := newHarness(t)
	h.connect(t)

	h.conn.push(appendOf(1, "第一条"))
	require.Eventually(t, func() bool { return h.store.callCount() == 1 }, time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { return h.feed.count() == 1 }, time.Second, 5*time.Millisecond)

	// 保活帧：代理出站写循环给它盖了 seq=2（connection 的注释：每帧都盖章）。
	h.conn.push(agentserver.Frame{Type: agentserver.FramePing, Seq: 2})
	time.Sleep(50 * time.Millisecond)

	h.conn.push(appendOf(3, "第二条"))
	require.Eventually(t, func() bool {
		return h.store.callCount() == 2
	}, time.Second, 10*time.Millisecond, "ping 之后的第一条 append 不得被静默丢弃")
	require.Eventually(t, func() bool { return h.feed.count() == 2 }, time.Second, 10*time.Millisecond,
		"ping 间隔两侧的两条消息都要发事件")
}

// session.state 严格 seq 门：重复的 state 丢弃且不推进水位、跳号的 state
// 丢弃；合法的 seq 必须接得上。修复前无条件 *watermark = frame.Seq 跳号
// 推进，掩盖了与保活帧之间的序号错位。
func TestHandleConnection_SessionStateStrictSeqGate(t *testing.T) {
	h := newCommandHarness(t)
	h.connect(t)

	stateOf := func(seq int64, state string) agentserver.Frame {
		return agentserver.Frame{Type: agentserver.FrameSessionState, Seq: seq,
			SessionRowID: "row-1", ClaudeSessionID: "sess-key-1", State: state}
	}

	h.conn.push(stateOf(1, agentserver.SessionStateRunning))
	require.Eventually(t, func() bool { return len(h.states.snapshot()) == 1 }, time.Second, 5*time.Millisecond)

	// 重复 seq：丢弃，不重复落行；跳号：丢弃，不推进水位。
	h.conn.push(stateOf(1, agentserver.SessionStateRunning))
	h.conn.push(stateOf(3, agentserver.SessionStateIdle))
	time.Sleep(80 * time.Millisecond)
	require.Len(t, h.states.snapshot(), 1, "重复与跳号的 state 不得落行")

	// seq=2 接得上：证明水位仍停在 1（没有被重复/跳号推进）。
	h.conn.push(stateOf(2, agentserver.SessionStateIdle))
	require.Eventually(t, func() bool {
		return len(h.states.snapshot()) == 2
	}, time.Second, 5*time.Millisecond, "水位停在 1 时 seq=2 的 state 必须被处理")
}

// whitelist.announce 严格 seq 门：重复的 announce 不再覆盖登记、跳号的
// announce 不再跳水位推进；两者都不得吞掉紧随的合法 append。
func TestHandleConnection_AnnounceStrictSeqGate(t *testing.T) {
	h := newHarness(t)
	h.connect(t)

	announceOf := func(seq int64, folder string) agentserver.Frame {
		return agentserver.Frame{Type: agentserver.FrameWhitelistAnnounce, Seq: seq,
			Folders: []string{folder}, ClaudeVersion: "2.1.91"}
	}

	h.conn.push(announceOf(1, `C:/work/first`))
	require.Eventually(t, func() bool {
		got, ok := h.svc.Announced(agentToken.ID)
		return ok && len(got.Folders) == 1 && got.Folders[0] == `C:/work/first`
	}, time.Second, 5*time.Millisecond)

	// 重复 seq 与跳号的 announce 都不登记。
	h.conn.push(announceOf(1, `C:/work/dup`))
	h.conn.push(announceOf(3, `C:/work/gap`))
	time.Sleep(80 * time.Millisecond)
	got, ok := h.svc.Announced(agentToken.ID)
	require.True(t, ok)
	assert.Equal(t, []string{`C:/work/first`}, got.Folders, "重复与跳号的 announce 不得覆盖登记")

	// 水位仍停在 1：合法的 append(seq=2) 必须落库（修复前被跳号推进吞掉）。
	h.conn.push(appendOf(2, "第一条"))
	require.Eventually(t, func() bool {
		return h.store.callCount() == 1
	}, time.Second, 5*time.Millisecond, "announce 重复/跳号不得推进水位，append(seq=2) 必须落库")
}
