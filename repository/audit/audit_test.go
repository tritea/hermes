package audit_test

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
	"git.podcode.net/podcode/hermes/repository/audit"
)

func TestAuditStore_AppendsEntries(t *testing.T) {
	ctx := context.Background()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "audit.db"))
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
	_, err = migrate.Up(ctx, provider)
	require.NoError(t, err)

	store := audit.NewStore(db)
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	entry := &model.AuditEntry{
		ID:         "a1",
		UserID:     "u1",
		IP:         "1.2.3.4",
		Action:     model.AuditUserRegister,
		TargetType: model.AuditTargetUser,
		TargetID:   "u1",
		Meta:       map[string]any{"k": "v"},
		CreatedAt:  now,
	}
	require.NoError(t, store.Create(ctx, entry), "追加审计必须成功")

	var got model.AuditEntry
	require.NoError(t, db.Where("id = ?", "a1").First(&got).Error)
	assert.Equal(t, model.AuditUserRegister, got.Action)
	assert.Equal(t, "u1", got.UserID)
	assert.Equal(t, now.UTC(), got.CreatedAt.UTC())
	assert.Equal(t, "v", got.Meta["k"], "meta 走 JSON 序列化")

	// 追加只写：再来一条不影响第一条。
	require.NoError(t, store.Create(ctx, &model.AuditEntry{ID: "a2", Action: model.AuditAuthLogin, CreatedAt: now.Add(time.Minute)}))
	var count int64
	require.NoError(t, db.Model(&model.AuditEntry{}).Count(&count).Error)
	assert.Equal(t, int64(2), count)
}

func TestAuditStore_CreateWrapsDBError(t *testing.T) {
	ctx := context.Background()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "audit2.db"))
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
	_, err = migrate.Up(ctx, provider)
	require.NoError(t, err)

	store := audit.NewStore(db)
	entry := &model.AuditEntry{ID: "dup", Action: model.AuditAuthLogin, CreatedAt: time.Now().UTC()}
	require.NoError(t, store.Create(ctx, entry))
	require.Error(t, store.Create(ctx, entry), "重复主键必须返回错误而不是吞掉")
}
