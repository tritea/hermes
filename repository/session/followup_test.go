package session_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/repository/session"
)

// startFollowupHarness 起会话仓储用例的宿主：临时 SQLite + 同一套迁移。
func startFollowupHarness(t *testing.T) *session.Store {
	t.Helper()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "sess-followup.db"))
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
	return session.NewStore(db)
}

// TestFollowupPatchRoundtrip 追问窗口的三类改动都能落到 followup_until：
// 开窗写值，关窗置空，不动不改。
func TestFollowupPatchRoundtrip(t *testing.T) {
	store := startFollowupHarness(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fresh := model.ClaudeSession{
		ID: "s1", UserID: "u1", APITokenID: "tok-1", SessionKey: "k1",
		State: model.ClaudeSessionStateRunning, FirstSeenAt: now, CreatedAt: now,
	}
	_, _, err := store.UpsertClaudeSessionByKey(ctx, &fresh, model.ClaudeSessionPatch{})
	require.NoError(t, err)

	// 开窗。
	until := now.Add(60 * time.Second)
	row, _, err := store.UpsertClaudeSessionByKey(ctx, &fresh, model.ClaudeSessionPatch{
		State:      model.ClaudeSessionStateRunning,
		Followup:   model.FollowupOpen,
		FollowupAt: until,
	})
	require.NoError(t, err)
	require.NotNil(t, row.FollowupUntil)
	assert.True(t, row.FollowupUntil.Equal(until), "开窗把 followup_until 写到行上")

	// 关窗置空。
	row, _, err = store.UpsertClaudeSessionByKey(ctx, &fresh, model.ClaudeSessionPatch{
		State:    model.ClaudeSessionStateIdle,
		Followup: model.FollowupClear,
	})
	require.NoError(t, err)
	assert.Nil(t, row.FollowupUntil, "关窗把 followup_until 置空")

	// 不动：FollowupUnchanged 不碰已有值。
	row, _, err = store.UpsertClaudeSessionByKey(ctx, &fresh, model.ClaudeSessionPatch{
		Followup:   model.FollowupOpen,
		FollowupAt: until,
	})
	require.NoError(t, err)
	require.NotNil(t, row.FollowupUntil)
	row, _, err = store.UpsertClaudeSessionByKey(ctx, &fresh, model.ClaudeSessionPatch{
		State: model.ClaudeSessionStateIdle,
	})
	require.NoError(t, err)
	assert.NotNil(t, row.FollowupUntil, "FollowupUnchanged 不动 followup_until")
}
