package hookevent_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	hookeventrepo "git.podcode.net/podcode/hermes/repository/hookevent"
)

func TestCreateHookEventAppendOnly(t *testing.T) {
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "hookevent.db"))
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
	store := hookeventrepo.NewStore(db)

	now := fake.Now()
	rec := &model.HookEvent{
		ID: newID(), UserID: "u1", APITokenID: "t1", ClaudeSessionID: "s1",
		Event: model.HookEventUserPromptSubmit, Outcome: model.HookOutcomePassed,
		HTTPStatus: 200, LatencyMs: 3, RequestID: "req-1", CreatedAt: now,
	}
	require.NoError(t, store.CreateHookEvent(context.Background(), rec))

	var row model.HookEvent
	require.NoError(t, db.Where("id = ?", rec.ID).First(&row).Error)
	assert.Equal(t, model.HookEventUserPromptSubmit, row.Event)
	assert.Equal(t, model.HookOutcomePassed, row.Outcome)
	assert.Equal(t, 200, row.HTTPStatus)
	assert.Equal(t, "s1", row.ClaudeSessionID)
	assert.Equal(t, "req-1", row.RequestID)

	// 未处理事件也记一行：会话 ID 为空（不登记会话）。
	unhandled := &model.HookEvent{
		ID: newID(), UserID: "u1", APITokenID: "t1",
		Event: "PreToolUse", Outcome: model.HookOutcomeUnhandled,
		HTTPStatus: 200, CreatedAt: now,
	}
	require.NoError(t, store.CreateHookEvent(context.Background(), unhandled))
	var row2 model.HookEvent
	require.NoError(t, db.Where("id = ?", unhandled.ID).First(&row2).Error)
	assert.Equal(t, model.HookOutcomeUnhandled, row2.Outcome)
	assert.Equal(t, "", row2.ClaudeSessionID)
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// TestCreateHookEventErrorOnClosedDB 关闭连接池后写入报错：
// 仓储把底层错误包起来返回，不 panic。
func TestCreateHookEventErrorOnClosedDB(t *testing.T) {
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "closed.db"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	store := hookeventrepo.NewStore(db)
	require.NoError(t, sqlDB.Close())

	rec := &model.HookEvent{ID: newID(), UserID: "u1", APITokenID: "t1",
		Event: model.HookEventStop, Outcome: model.HookOutcomePassed, CreatedAt: time.Now().UTC()}
	err = store.CreateHookEvent(context.Background(), rec)
	require.Error(t, err, "连接池已关闭，写入必须失败")
}
