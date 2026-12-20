// 到期清理的存储层用例（system-design 1.4）：按表按时长执行，
// 内容置空保元数据，事件流与会话、审计整行删除；未到期的行不动。
package cleanup_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/repository/cleanup"
)

var baseTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// harness 是清理用例的宿主：真实库 + 清理仓储。
type harness struct {
	DB    *gorm.DB
	Store *cleanup.Store
}

func start(t *testing.T) *harness {
	t.Helper()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "cleanup.db"))
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	sqlDB, err := db.DB()
	require.NoError(t, err)
	provider, err := migrate.NewProvider("sqlite", sqlDB)
	require.NoError(t, err)
	_, err = migrate.Up(context.Background(), provider)
	require.NoError(t, err)
	return &harness{DB: db, Store: cleanup.NewStore(db)}
}

// TestNullExpiredRequestContent 到期请求的内容三列置空，元数据保留；
// 未到期与已置空的行不动。
func TestNullExpiredRequestContent(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	seed := func(id string, createdAt time.Time, withContent bool) {
		t.Helper()
		req := model.Request{
			ID: id, UserID: "u1", ClaudeSessionID: "s1",
			Kind: model.RequestKindPermission, Status: model.RequestStatusExpired,
			HookEvent: model.HookEventPermissionRequest, ToolName: "Bash",
			Summary: "npm test", CreatedAt: createdAt,
		}
		if withContent {
			req.Content = []byte(`{"command":"x"}`)
			req.DecisionMessage = []byte("附言")
			req.Answers = []byte(`{"q":"a"}`)
		}
		require.NoError(t, h.DB.Create(&req).Error)
	}
	seed("old-full", baseTime.Add(-8*24*time.Hour), true)
	seed("old-empty", baseTime.Add(-8*24*time.Hour), false)
	seed("new-full", baseTime, true)

	n, err := h.Store.NullExpiredRequestContent(ctx, baseTime)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n, "已置空的行不重复命中")

	var oldRow, newRow model.Request
	require.NoError(t, h.DB.Where("id = ?", "old-full").First(&oldRow).Error)
	assert.Nil(t, oldRow.Content, "到期内容置空")
	assert.Nil(t, oldRow.DecisionMessage)
	assert.Nil(t, oldRow.Answers)
	assert.Equal(t, "npm test", oldRow.Summary, "元数据保留")
	assert.Equal(t, model.RequestStatusExpired, oldRow.Status, "状态保留")
	assert.Equal(t, "u1", oldRow.UserID, "属主保留")

	require.NoError(t, h.DB.Where("id = ?", "new-full").First(&newRow).Error)
	require.NotNil(t, newRow.Content, "未到期的不动")

	// 幂等：再跑一遍 0 行。
	n, err = h.Store.NullExpiredRequestContent(ctx, baseTime)
	require.NoError(t, err)
	assert.Equal(t, int64(0), n)
}

// TestNullExpiredNoticeBodies 到期提醒正文置空，行保留。
func TestNullExpiredNoticeBodies(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	seed := func(id string, createdAt time.Time, body string) {
		t.Helper()
		n := model.Notice{
			ID: id, UserID: "u1", ClaudeSessionID: "s1",
			Kind: model.NoticeKindTurnFinished, Title: "完成",
			CreatedAt: createdAt,
		}
		if body != "" {
			n.Body = []byte(body)
		}
		require.NoError(t, h.DB.Create(&n).Error)
	}
	seed("old", baseTime.Add(-8*24*time.Hour), "旧正文")
	seed("new", baseTime, "新正文")
	seed("null", baseTime.Add(-8*24*time.Hour), "")

	n, err := h.Store.NullExpiredNoticeBodies(ctx, baseTime)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)

	var rows []model.Notice
	require.NoError(t, h.DB.Order("id").Find(&rows).Error)
	require.Len(t, rows, 3, "清理只置空，不删行")
	byID := map[string]model.Notice{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	assert.Nil(t, byID["old"].Body, "到期正文置空")
	assert.Equal(t, "完成", byID["old"].Title, "元数据保留")
	require.NotNil(t, byID["new"].Body, "未到期的不动")
	assert.Nil(t, byID["null"].Body)
}

// TestDeleteEventsAuditByAge 事件流、入口记录与审计按到期整行删除；
// 未到期的不动。
func TestDeleteEventsAuditByAge(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	seedRow := func(v any) {
		t.Helper()
		require.NoError(t, h.DB.Create(v).Error)
	}
	seedRow(&model.HookEvent{ID: "he-old", UserID: "u1", APITokenID: "t1",
		Event: model.HookEventUserPromptSubmit, Outcome: model.HookOutcomePassed, CreatedAt: baseTime.Add(-8 * 24 * time.Hour)})
	seedRow(&model.HookEvent{ID: "he-new", UserID: "u1", APITokenID: "t1",
		Event: model.HookEventUserPromptSubmit, Outcome: model.HookOutcomePassed, CreatedAt: baseTime})
	seedRow(&model.UserEvent{UserID: "u1", Seq: 1, Type: string(model.UserEventRequestCreated),
		CreatedAt: baseTime.Add(-8 * 24 * time.Hour)})
	seedRow(&model.UserEvent{UserID: "u1", Seq: 2, Type: string(model.UserEventRequestCreated),
		CreatedAt: baseTime})
	seedRow(&model.AuditEntry{ID: "au-old", Action: model.AuditAuthLogin, CreatedAt: baseTime.Add(-181 * 24 * time.Hour)})
	seedRow(&model.AuditEntry{ID: "au-new", Action: model.AuditAuthLogin, CreatedAt: baseTime})

	deletedHook, err := h.Store.DeleteHookEventsBefore(ctx, baseTime)
	require.NoError(t, err)
	deletedUser, err := h.Store.DeleteUserEventsBefore(ctx, baseTime)
	require.NoError(t, err)
	deletedAudit, err := h.Store.DeleteAuditBefore(ctx, baseTime)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deletedHook, "入口记录删一条")
	assert.Equal(t, int64(1), deletedUser, "事件流删一条")
	assert.Equal(t, int64(1), deletedAudit, "审计删一条")

	assert.Equal(t, int64(1), count(t, h.DB, &model.HookEvent{}), "入口记录只留未到期的")
	assert.Equal(t, int64(1), count(t, h.DB, &model.UserEvent{}), "事件流只留未到期的")
	assert.Equal(t, int64(1), count(t, h.DB, &model.AuditEntry{}), "审计只留未到期的")
}

// TestDeleteEndedSessionsBefore 只删 ended/idle 且到期的会话；
// running/waiting 不删。
func TestDeleteEndedSessionsBefore(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	now := baseTime
	old := now.Add(-31 * 24 * time.Hour)

	endedAt := old.Add(time.Hour)
	seed := func(id, state string, lastEvent *time.Time, ended *time.Time) {
		t.Helper()
		s := model.ClaudeSession{
			ID: id, UserID: "u1", APITokenID: "t-" + id, SessionKey: id,
			State: state, LastEventAt: lastEvent, EndedAt: ended,
			FirstSeenAt: old, CreatedAt: old,
		}
		require.NoError(t, h.DB.Create(&s).Error)
	}
	// ended 且 ended_at 在 30 天前：删。
	seed("old-ended", model.ClaudeSessionStateEnded, &endedAt, &endedAt)
	// idle 但 last_event_at 在 31 天前：删（长期不活跃）。
	seed("old-idle", model.ClaudeSessionStateIdle, &old, nil)
	// idle 但最近还有活动：不删。
	recent := now.Add(time.Hour)
	seed("new-idle", model.ClaudeSessionStateIdle, &recent, nil)
	// ended 但还没到 30 天：不删。
	seed("new-ended", model.ClaudeSessionStateEnded, &recent, &recent)
	// running 31 天前的事件：不删（不是清理对象）。
	seed("old-running", model.ClaudeSessionStateRunning, &old, nil)

	n, err := h.Store.DeleteEndedSessionsBefore(ctx, now)
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
	assert.Equal(t, int64(3), count(t, h.DB, &model.ClaudeSession{}), "只删 ended/idle 且到期的两行")
}

// TestDeleteEndedSessionsBefore_DeletesAgentMessages 到期会话被删时其代理
// 消息一并删除（agent_messages 无外键，不能留孤儿）；未到期会话的消息保留。
func TestDeleteEndedSessionsBefore_DeletesAgentMessages(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	now := baseTime
	old := now.Add(-31 * 24 * time.Hour)
	recent := now.Add(time.Hour)

	seedSession := func(id, state string, lastEvent *time.Time, ended *time.Time) {
		t.Helper()
		s := model.ClaudeSession{
			ID: id, UserID: "u1", APITokenID: "t-" + id, SessionKey: id,
			State: state, LastEventAt: lastEvent, EndedAt: ended,
			FirstSeenAt: old, CreatedAt: old,
		}
		require.NoError(t, h.DB.Create(&s).Error)
	}
	seedMsg := func(sessionID string, seq int64) {
		t.Helper()
		m := model.AgentMessage{
			ID:              fmt.Sprintf("msg-%s-%d", sessionID, seq),
			ClaudeSessionID: sessionID, Seq: seq,
			Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("加密前的应用层数据（仓储用例不读 codec）"), CreatedAt: old,
		}
		require.NoError(t, h.DB.Create(&m).Error)
	}

	// 到期 ended：会话与消息都应删除。
	endedAt := old.Add(time.Hour)
	seedSession("old-ended", model.ClaudeSessionStateEnded, &endedAt, &endedAt)
	seedMsg("old-ended", 1)
	seedMsg("old-ended", 2)
	// 未到期 idle：会话与消息都应保留。
	seedSession("new-idle", model.ClaudeSessionStateIdle, &recent, nil)
	seedMsg("new-idle", 1)

	n, err := h.Store.DeleteEndedSessionsBefore(ctx, now)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n, "返回受影响会话行数（原语义）")

	var sessions []model.ClaudeSession
	require.NoError(t, h.DB.Order("id").Find(&sessions).Error)
	require.Len(t, sessions, 1)
	assert.Equal(t, "new-idle", sessions[0].ID, "只删到期的会话行")

	var msgs []model.AgentMessage
	require.NoError(t, h.DB.Order("claude_session_id, seq").Find(&msgs).Error)
	require.Len(t, msgs, 1, "到期会话的消息一并删除，不留孤儿")
	assert.Equal(t, "new-idle", msgs[0].ClaudeSessionID)
	assert.Equal(t, int64(1), msgs[0].Seq, "未到期会话的消息保留")
}

// count 数表里的行数。
func count(t *testing.T, db *gorm.DB, model any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(model).Count(&n).Error)
	return n
}

// TestErrorPathsWhenDatabaseClosed 连接关闭后每个清理方法都返回错误：
// janitor 对失败只记日志，下一轮再试（错误路径的覆盖）。
func TestErrorPathsWhenDatabaseClosed(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	sqlDB, err := h.DB.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	before := baseTime
	_, err = h.Store.NullExpiredRequestContent(ctx, before)
	require.Error(t, err)
	_, err = h.Store.NullExpiredNoticeBodies(ctx, before)
	require.Error(t, err)
	_, err = h.Store.DeleteHookEventsBefore(ctx, before)
	require.Error(t, err)
	_, err = h.Store.DeleteUserEventsBefore(ctx, before)
	require.Error(t, err)
	_, err = h.Store.DeleteEndedSessionsBefore(ctx, before)
	require.Error(t, err)
	_, err = h.Store.DeleteAuditBefore(ctx, before)
	require.Error(t, err)
}

// TestDeleteEndedSessionsBefore_ViewOnlyRows 票 65 的清理规则：(1) 关联本机行
// 的只读跟随行与原本机行同寿——本机行到期时一并删除（先删消息再删行）；
// (2) 本机行还在跑时它再老也留着；(3) 没有关联的只读跟随行按普通规则到期
// 删除；(4) 已接管（view_only=false、保留 follows_session_id）的远程行不
// 会被原本机行的到期连带删掉。
func TestDeleteEndedSessionsBefore_ViewOnlyRows(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	now := baseTime
	old := now.Add(-31 * 24 * time.Hour)

	seed := func(id, state string, viewOnly bool, follows string, createdAt, endedAt time.Time) {
		t.Helper()
		s := model.ClaudeSession{
			ID: id, UserID: "u1", APITokenID: "t-" + id, SessionKey: id,
			ProjectName: "demo", CWD: `C:/work/demo`,
			State: state, FirstSeenAt: createdAt, CreatedAt: createdAt,
			ViewOnly: viewOnly, FollowsSessionID: follows,
		}
		if !endedAt.IsZero() {
			at := endedAt
			s.EndedAt = &at
		}
		require.NoError(t, h.DB.Create(&s).Error)
	}
	seedMsg := func(sessionID string, seq int64) {
		t.Helper()
		m := model.AgentMessage{
			ID:              fmt.Sprintf("msg-%s-%d", sessionID, seq),
			ClaudeSessionID: sessionID, Seq: seq,
			Role: model.AgentMessageRoleAssistant, ContentType: model.AgentMessageContentTypeText,
			Text: []byte("消息"), CreatedAt: old,
		}
		require.NoError(t, h.DB.Create(&m).Error)
	}

	// (1) 到期的本机行 + 它的跟随行（跟随行自己创建/结束都很新，仍随本机行删）。
	seed("local-expired", model.ClaudeSessionStateEnded, false, "", old, old.Add(time.Hour))
	seed("follow-expired", model.ClaudeSessionStateEnded, true, "local-expired", now, now)
	seedMsg("follow-expired", 1)
	seedMsg("follow-expired", 2)
	// (2) 还在跑的本机行 + 它的老跟随行：都留下。
	seed("local-live", model.ClaudeSessionStateRunning, false, "", old, time.Time{})
	seed("follow-live", model.ClaudeSessionStateEnded, true, "local-live", old, old)
	// (3) 无关联的老跟随行：没再同步过的按普通规则到期删除。
	seed("follow-unattached", model.ClaudeSessionStateEnded, true, "", old, old)
	seedMsg("follow-unattached", 1)
	// (3b) 无关联、建行与结束都很老但最近仍在同步的跟随行：按最后一次同步
	// 计算寿命，未满 30 天保留（票 65 审查）。
	seed("follow-synced", model.ClaudeSessionStateEnded, true, "", old, old)
	// (4) 已接管（view_only=false、保留 follows_session_id）且仍新的远程行：
	// 不随本机行到期被连带删除。
	seed("remote-taken-over", model.ClaudeSessionStateEnded, false, "local-expired", now, now)
	seedMsg("remote-taken-over", 1)
	// 关联本机行的跟随行即使最近还在同步（last_event_at 很新），寿命仍跟
	// 原本机行走：本机行到期它照样删，本机行还在跑它照样留。
	require.NoError(t, h.DB.Model(&model.ClaudeSession{}).
		Where("id IN ?", []string{"follow-expired", "follow-live", "follow-synced"}).
		Update("last_event_at", now).Error)

	n, err := h.Store.DeleteEndedSessionsBefore(ctx, now)
	require.NoError(t, err)
	assert.Equal(t, int64(3), n, "删除本机行、其跟随行与无关联跟随行共三行")

	var remaining []model.ClaudeSession
	require.NoError(t, h.DB.Order("id").Find(&remaining).Error)
	ids := make([]string, 0, len(remaining))
	for _, r := range remaining {
		ids = append(ids, r.ID)
	}
	assert.Equal(t, []string{"follow-live", "follow-synced", "local-live", "remote-taken-over"}, ids)

	var msgs []model.AgentMessage
	require.NoError(t, h.DB.Order("claude_session_id, seq").Find(&msgs).Error)
	msgSessions := map[string]int{}
	for _, m := range msgs {
		msgSessions[m.ClaudeSessionID]++
	}
	assert.Zero(t, msgSessions["follow-expired"], "跟随行的消息一并删除")
	assert.Zero(t, msgSessions["follow-unattached"], "无关联跟随行的消息一并删除")
	assert.Equal(t, 1, msgSessions["remote-taken-over"], "已接管的远程行消息保留")
}
