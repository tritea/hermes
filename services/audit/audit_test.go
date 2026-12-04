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
	auditrepo "git.podcode.net/podcode/hermes/repository/audit"
	servicesaudit "git.podcode.net/podcode/hermes/services/audit"
)

func TestRecorder_ClonesMetaAndAppends(t *testing.T) {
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

	recorder := servicesaudit.NewRecorder(auditrepo.NewStore(db))
	meta := map[string]any{"reason": "bad_password"}
	entry := model.AuditEntry{
		ID:        "a1",
		UserID:    "u1",
		IP:        "1.2.3.4",
		Action:    model.AuditAuthLoginFailed,
		TargetID:  "u1",
		Meta:      meta,
		CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	require.NoError(t, recorder.Record(ctx, entry))

	// 调用方事后改 map 不得影响已存的记录（meta 拷贝）。
	meta["reason"] = "mutated"
	var got model.AuditEntry
	require.NoError(t, db.Where("id = ?", "a1").First(&got).Error)
	assert.Equal(t, "bad_password", got.Meta["reason"], "meta 应为写入时的快照")
}
