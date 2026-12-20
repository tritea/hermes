// 消息幂等键去重的用例（票 64）：按（对话、uuid）去重——已存在的跳过且不
// 占 seq；存量行（还没有任何带 uuid 的消息）首次按内容一对一匹配（role、
// content_type、text 全等，created_at 相差不超过 60 秒），窗口外的旧行不吸
// 收；混合帧保持帧内顺序分配 seq；MessagePresence 批量报告行上是否有消息。
package agentmessage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// uuidMsg 构造一条带幂等键的消息。
func uuidMsg(role, text, sourceUUID string, at time.Time) model.AgentMessage {
	return model.AgentMessage{
		Role:        role,
		ContentType: model.AgentMessageContentTypeText,
		Text:        []byte(text),
		SourceUUID:  sourceUUID,
		CreatedAt:   at,
	}
}

// dbCount 数会话行上的消息行数（断言用，不依赖返回值）。
func dbCount(t *testing.T, h *harness, sessionID string) int64 {
	t.Helper()
	var count int64
	require.NoError(t, h.DB.Model(&model.AgentMessage{}).
		Where("claude_session_id = ?", sessionID).Count(&count).Error)
	return count
}

// uuidCount 数会话行上带 uuid 的消息行数（判定“存量行只此一次”用）。
func uuidCount(t *testing.T, h *harness, sessionID string) int64 {
	t.Helper()
	var count int64
	require.NoError(t, h.DB.Model(&model.AgentMessage{}).
		Where("claude_session_id = ? AND source_uuid IS NOT NULL", sessionID).Count(&count).Error)
	return count
}

func TestAppendMessages_SkipsKnownUUIDWithoutSeq(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	// 第一批：u1#0 落库，seq 1。
	first, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		uuidMsg(model.AgentMessageRoleUser, "第一条", "u1#0", h.Clock.Now()),
	})
	require.NoError(t, err)
	require.Len(t, first, 1)
	assert.Equal(t, int64(1), first[0].Seq)
	assert.Equal(t, "u1#0", first[0].SourceUUID, "返回行带回幂等键")

	// 第二批：u1#0 已存在 → 跳过不占 seq；u2#0 新增拿 seq 2。
	second, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		uuidMsg(model.AgentMessageRoleUser, "第一条（重放）", "u1#0", h.Clock.Now()),
		uuidMsg(model.AgentMessageRoleUser, "第二条", "u2#0", h.Clock.Now()),
	})
	require.NoError(t, err)
	require.Len(t, second, 1, "已存在的 uuid 应被跳过")
	assert.Equal(t, "u2#0", second[0].SourceUUID)
	assert.Equal(t, int64(2), second[0].Seq, "跳过的不占 seq")
	assert.Equal(t, int64(2), dbCount(t, h, "sess-a"), "库里恰两行")
}

// TestAppendMessages_LegacyContentMatchOneToOne 存量行首次按内容一对一匹
// 配（票 64）：最近 600 行内、同 role+content_type+text 且 created_at 相差
// 不超过 60 秒的行吸收一条；600 行之外的旧同文本不吸收。
func TestAppendMessages_LegacyContentMatchOneToOne(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	base := h.Clock.Now()

	// 存量行（不带 uuid）：seq 1 在窗口外，seq 2..601 是填充，seq 602 在
	// 窗口内（最近 600 行 = seq 3..602）。
	_, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("窗口外同文本"), CreatedAt: base.Add(-10 * time.Minute)},
	})
	require.NoError(t, err)
	filler := make([]model.AgentMessage, 0, 600)
	for i := 0; i < 600; i++ {
		filler = append(filler, model.AgentMessage{
			Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("填充"), CreatedAt: base.Add(-5 * time.Minute),
		})
	}
	_, err = h.Store.AppendMessages(ctx, h.UserA, "sess-a", filler)
	require.NoError(t, err)
	_, err = h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("尾部同文本"), CreatedAt: base.Add(2 * time.Minute)},
	})
	require.NoError(t, err)
	require.Equal(t, int64(602), dbCount(t, h, "sess-a"))

	// 带uuid 的帧：窗口外的同文本不吸收（插入 seq 603）；窗口内的尾部同
	// 文本被吸收（跳过）；无匹配的新内容插入（seq 604）。
	inserted, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		uuidMsg(model.AgentMessageRoleUser, "窗口外同文本", "out#0", base.Add(-9*time.Minute+30*time.Second)),
		uuidMsg(model.AgentMessageRoleUser, "尾部同文本", "in#0", base.Add(2*time.Minute+12*time.Second)),
		uuidMsg(model.AgentMessageRoleUser, "新内容", "new#0", base.Add(3*time.Minute)),
	})
	require.NoError(t, err)
	require.Len(t, inserted, 2, "窗口内同文本被吸收，其余插入")
	assert.Equal(t, "out#0", inserted[0].SourceUUID)
	assert.Equal(t, int64(603), inserted[0].Seq)
	assert.Equal(t, "new#0", inserted[1].SourceUUID)
	assert.Equal(t, int64(604), inserted[1].Seq)
	assert.Equal(t, int64(604), dbCount(t, h, "sess-a"))
}

// TestAppendMessages_LegacyContentMatchWindow 存量匹配的容差：created_at
// 相差 12 秒算同一条（吸收）；相差 61 秒算新条（插入）。
func TestAppendMessages_LegacyContentMatchWindow(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	base := h.Clock.Now()

	_, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("同一句话"), CreatedAt: base},
	})
	require.NoError(t, err)

	// 差 12 秒：同一条，吸收（跳过，不占 seq）。
	absorbed, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		uuidMsg(model.AgentMessageRoleUser, "同一句话", "w1#0", base.Add(12*time.Second)),
	})
	require.NoError(t, err)
	assert.Empty(t, absorbed, "60 秒内的同内容应被吸收")
	assert.Equal(t, int64(1), uuidCount(t, h, "sess-a"), "吸收后 uuid 记在被吸收的那行上")

	// 差 61 秒：新条，插入。
	fresh, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		uuidMsg(model.AgentMessageRoleUser, "同一句话", "w2#0", base.Add(61*time.Second)),
	})
	require.NoError(t, err)
	require.Len(t, fresh, 1)
	assert.Equal(t, int64(2), fresh[0].Seq)
}

// TestAppendMessages_LegacyAbsorbedRemembersUUID 存量行被内容匹配吸收的
// 消息要把 uuid 记到被吸收的那行上（审查发现）：否则行上一旦有了带 uuid 的
// 消息，之后的同步只按 uuid 判重，代理重启后重传整段尾部时存量消息会再插
// 一遍。
func TestAppendMessages_LegacyAbsorbedRemembersUUID(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	base := h.Clock.Now()

	// 存量行（不带 uuid）。
	_, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("存量消息"), CreatedAt: base},
	})
	require.NoError(t, err)

	// 首次带 uuid 的帧：存量消息被吸收，新消息落库——行进入 uuid 去重模式。
	tail := []model.AgentMessage{
		uuidMsg(model.AgentMessageRoleUser, "存量消息", "old#0", base.Add(10*time.Second)),
		uuidMsg(model.AgentMessageRoleUser, "新消息", "new#0", base.Add(time.Minute)),
	}
	inserted, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", tail)
	require.NoError(t, err)
	require.Len(t, inserted, 1)
	assert.Equal(t, int64(2), dbCount(t, h, "sess-a"))
	assert.Equal(t, int64(2), uuidCount(t, h, "sess-a"), "被吸收的存量行记下了 uuid")

	// 代理重启后重传同一段尾部：两条都判为已存在，库里不新增。
	replayed, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", tail)
	require.NoError(t, err)
	assert.Empty(t, replayed, "重传的尾部整帧都是已存在")
	assert.Equal(t, int64(2), dbCount(t, h, "sess-a"), "存量消息不因重传而重复")
}

// TestAppendMessages_SeqConflictIsNotDuplicate 插入撞唯一索引时不只撞
// (对话, uuid) 一种：同一属主的两条连接并发追加会撞 (对话, seq)。按 uuid 再
// 查确实已存在才算重复；查不到说明这条消息没落库，必须报错让代理重发，不能
// 当成重复静默跳过。用 SQLite 触发器在插入前抢同一个 seq 制造冲突（触发
// 器插的那行属于同一条语句，语句失败时随之回滚，不留痕迹）。
func TestAppendMessages_SeqConflictIsNotDuplicate(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	cases := []struct {
		name      string
		trigger   string
		sessionID string
		// storedBefore：这条 uuid 是否已被上一条连接落库（并发去重的情形）。
		storedBefore bool
	}{
		{name: "撞序号且消息未落库：报错", trigger: "take_seq_a", sessionID: "sess-conflict-a"},
		{name: "撞序号但同 uuid 已落库：按重复跳过", trigger: "take_seq_b", sessionID: "sess-conflict-b", storedBefore: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h.seedSession(h.UserA, tc.sessionID, tc.sessionID)
			if tc.storedBefore {
				_, err := h.Store.AppendMessages(ctx, h.UserA, tc.sessionID, []model.AgentMessage{
					uuidMsg(model.AgentMessageRoleUser, "并发追加的消息", "dup#0", h.Clock.Now()),
				})
				require.NoError(t, err)
			}
			// 触发器：真插入之前先插一行占用同一个 seq。SQLite 默认不递归
			// 触发，这一行不会再触发自身；触发器体里不能用绑定参数。
			require.NoError(t, h.DB.Exec(`CREATE TRIGGER `+tc.trigger+`
				BEFORE INSERT ON agent_messages
				WHEN NEW.claude_session_id = '`+tc.sessionID+`'
				BEGIN
					INSERT INTO agent_messages (id, claude_session_id, seq, role, content_type, text, created_at, origin, source_uuid)
					VALUES ('conflict-' || NEW.seq, NEW.claude_session_id, NEW.seq, NEW.role, NEW.content_type, NEW.text, NEW.created_at, '', NULL);
				END`).Error)

			got, err := h.Store.AppendMessages(ctx, h.UserA, tc.sessionID, []model.AgentMessage{
				uuidMsg(model.AgentMessageRoleUser, "并发追加的消息", "dup#0", h.Clock.Now()),
			})
			if !tc.storedBefore {
				require.Error(t, err, "消息没落库不能当作重复")
				assert.Nil(t, got)
				assert.Equal(t, int64(0), dbCount(t, h, tc.sessionID), "失败的那条没有落库")
				return
			}
			require.NoError(t, err)
			assert.Empty(t, got, "同 uuid 已落库，按重复跳过")
			assert.Equal(t, int64(1), dbCount(t, h, tc.sessionID), "库里仍只有先落库的那一条")
		})
	}
}

func TestAppendMessages_MixedFrameKeepsOrder(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	// 预置一条带 uuid 的消息：会话进入 uuid 去重模式。
	_, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		uuidMsg(model.AgentMessageRoleUser, "已知", "known#0", h.Clock.Now()),
	})
	require.NoError(t, err)

	// 混合帧：无 uuid、已知 uuid（跳过）、新 uuid、无 uuid——插入的按帧内
	// 顺序接着分配 seq。
	mixed, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText, Text: []byte("无键一")},
		uuidMsg(model.AgentMessageRoleUser, "已知", "known#0", h.Clock.Now()),
		uuidMsg(model.AgentMessageRoleUser, "新二", "fresh#0", h.Clock.Now()),
		{Role: model.AgentMessageRoleUser, ContentType: model.AgentMessageContentTypeText, Text: []byte("无键二")},
	})
	require.NoError(t, err)
	require.Len(t, mixed, 3, "已知 uuid 跳过，其余插入")
	assert.Equal(t, "无键一", string(mixed[0].Text))
	assert.Equal(t, int64(2), mixed[0].Seq)
	assert.Equal(t, "fresh#0", mixed[1].SourceUUID)
	assert.Equal(t, int64(3), mixed[1].Seq)
	assert.Equal(t, "无键二", string(mixed[2].Text))
	assert.Equal(t, int64(4), mixed[2].Seq)
	assert.Equal(t, int64(4), dbCount(t, h, "sess-a"))
}

// TestMessagePresence 批量报告行上是否有消息（票 64：session.follow 的
// import_history 判定）：有消息的行在集合里，空行与不存在的行不在；属主
// 条件内建。
func TestMessagePresence(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	_, err := h.Store.AppendMessages(ctx, h.UserA, "sess-a", []model.AgentMessage{
		appendMsg(model.AgentMessageRoleUser, "有消息"),
	})
	require.NoError(t, err)

	presence, err := h.Store.MessagePresence(ctx, h.UserA, []string{"sess-a", "sess-b"})
	require.NoError(t, err)
	assert.True(t, presence["sess-a"], "有消息的行在集合里")
	assert.False(t, presence["sess-b"], "空行不在集合里")

	// 属主条件：sess-b 属 UserB——UserA 查不到它的消息（join 属主）。
	_, err = h.Store.AppendMessages(ctx, h.UserB, "sess-b", []model.AgentMessage{
		appendMsg(model.AgentMessageRoleUser, "别人的消息"),
	})
	require.NoError(t, err)
	presence, err = h.Store.MessagePresence(ctx, h.UserA, []string{"sess-b"})
	require.NoError(t, err)
	assert.False(t, presence["sess-b"], "别人的行不在集合里")
	presence, err = h.Store.MessagePresence(ctx, h.UserB, []string{"sess-b"})
	require.NoError(t, err)
	assert.True(t, presence["sess-b"])

	// 空清单直接返回空集合。
	presence, err = h.Store.MessagePresence(ctx, h.UserA, nil)
	require.NoError(t, err)
	assert.Empty(t, presence)
}
