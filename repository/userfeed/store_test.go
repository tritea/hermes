// 用户事件流仓储的黑盒用例：真实 SQLite + 同一套迁移。
// 并发用例用真实的并发写入制造撞键，断言序号不重不漏（testing.md 第 4 节）。
package userfeed_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/repository/userfeed"
)

// openStore 打开临时库、迁移到最新并返回库句柄与仓储。与生产同一份迁移。
func openStore(t *testing.T) (*gorm.DB, *userfeed.Store) {
	t.Helper()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "userfeed.db"))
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
	return db, userfeed.NewStore(db)
}

// newEvent 构造一条待写入的事件行（Seq 由仓储分配）。
func newEvent(userID string, seq int64, at time.Time) *model.UserEvent {
	return &model.UserEvent{
		UserID:    userID,
		Seq:       seq,
		Type:      string(model.UserEventRequestCreated),
		RefID:     "ref-1",
		Payload:   map[string]any{"k": "v"},
		CreatedAt: at,
	}
}

// TestAppendUserEvent_AllocatesSequentially: 序号按用户从 1 开始严格递增，
// 不同用户各自计数互不影响。
func TestAppendUserEvent_AllocatesSequentially(t *testing.T) {
	_, s := openStore(t)
	ctx := context.Background()

	for _, want := range []int64{1, 2, 3} {
		ev := newEvent("u1", 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		require.NoError(t, s.AppendUserEvent(ctx, ev))
		assert.Equal(t, want, ev.Seq)
	}
	for _, want := range []int64{1, 2} {
		ev := newEvent("u2", 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		require.NoError(t, s.AppendUserEvent(ctx, ev))
		assert.Equal(t, want, ev.Seq)
	}
}

// TestListUserEventsSince_FiltersByOwnerAndCursor: 只返回属主大于游标的
// 事件，按 seq 升序，limit 生效。
func TestListUserEventsSince_FiltersByOwnerAndCursor(t *testing.T) {
	_, s := openStore(t)
	ctx := context.Background()

	for range 3 {
		require.NoError(t, s.AppendUserEvent(ctx, newEvent("u1", 0, time.Now())))
	}
	require.NoError(t, s.AppendUserEvent(ctx, newEvent("u2", 0, time.Now())))

	rows, err := s.ListUserEventsSince(ctx, "u1", 0, 200)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, []int64{1, 2, 3}, []int64{rows[0].Seq, rows[1].Seq, rows[2].Seq})
	assert.True(t, model.ValidUserEventType(rows[0].Type))

	afterFirst, err := s.ListUserEventsSince(ctx, "u1", 1, 200)
	require.NoError(t, err)
	assert.Len(t, afterFirst, 2)

	limited, err := s.ListUserEventsSince(ctx, "u1", 0, 2)
	require.NoError(t, err)
	assert.Len(t, limited, 2)

	others, err := s.ListUserEventsSince(ctx, "u3", 0, 200)
	require.NoError(t, err)
	assert.Empty(t, others)
}

// TestAppendUserEvent_RetriesWhenSeqConflicts: 连接 A 先占住写锁写入
// seq=1 但不提交，随后放行连接 B——B 分配出的序号必然撞 A 的行，
// 撞键后重读 MAX 拿到新序号，不重不漏（system-design 第 4 节）。
func TestAppendUserEvent_RetriesWhenSeqConflicts(t *testing.T) {
	db, s := openStore(t)
	ctx := context.Background()

	written := make(chan struct{})
	commit := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- dbtx.WithinTx(ctx, db, func(ctx context.Context) error {
			if err := s.AppendUserEvent(ctx, newEvent("u1", 0, time.Now())); err != nil {
				return err
			}
			close(written)
			<-commit // 握住写锁，逼下一个连接撞键
			return nil
		})
	}()
	<-written

	conflicted := make(chan error, 1)
	go func() {
		conflicted <- s.AppendUserEvent(context.Background(), newEvent("u1", 0, time.Now()))
	}()
	// 给冲突方一点时间走到 INSERT，再放行持有者提交。
	time.Sleep(100 * time.Millisecond)
	close(commit)

	require.NoError(t, <-holderDone)
	require.NoError(t, <-conflicted)

	var seqs []int64
	require.NoError(t, db.Model(&model.UserEvent{}).Where("user_id = ?", "u1").
		Order("seq").Pluck("seq", &seqs).Error)
	assert.Equal(t, []int64{1, 2}, seqs)
}

// TestListUserEventsSince_ZeroLimitReturnsNothing: limit 非正时不发查询。
func TestListUserEventsSince_ZeroLimitReturnsNothing(t *testing.T) {
	_, s := openStore(t)
	ctx := context.Background()
	require.NoError(t, s.AppendUserEvent(ctx, newEvent("u1", 0, time.Now())))

	rows, err := s.ListUserEventsSince(ctx, "u1", 0, 0)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

// TestAppendUserEvent_ErrorOnClosedDB: 数据库不可用时错误带上下文上抛。
func TestAppendUserEvent_ErrorOnClosedDB(t *testing.T) {
	db, s := openStore(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	err = s.AppendUserEvent(context.Background(), newEvent("u1", 0, time.Now()))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read max user event seq")
}
