package notice_test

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
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/repository/notice"
)

// startListHarness 起列表与已读用例的宿主：临时 SQLite + 同一套迁移 +
// 测试密钥的 codec。
func startListHarness(t *testing.T) (*notice.Store, *gorm.DB) {
	t.Helper()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "notice-list.db"))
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
	store, err := notice.NewStore(db, newTestCodec(t))
	require.NoError(t, err)
	return store, db
}

// TestListNoticesByUser 列表新的在前、分页与总数；正文逐条解密；
// 正文被置空的行（NULL/零长度）读回空正文。
func TestListNoticesByUser(t *testing.T) {
	store, _ := startListHarness(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 3 {
		n := &model.Notice{
			ID: "n" + string(rune('1'+i)), UserID: "u1", ClaudeSessionID: "s1",
			Kind: model.NoticeKindTurnFinished, Title: "t",
			Body:      []byte{byte('a' + i)},
			CreatedAt: now.Add(time.Duration(i) * time.Minute),
		}
		require.NoError(t, store.CreateNotice(ctx, n))
	}
	// 另一个用户的行不串。
	require.NoError(t, store.CreateNotice(ctx, &model.Notice{
		ID: "nX", UserID: "u2", ClaudeSessionID: "s9",
		Kind: model.NoticeKindTurnFinished, Title: "x", CreatedAt: now,
	}))

	rows, total, err := store.ListNoticesByUser(ctx, "u1", 1, 2)
	require.NoError(t, err)
	assert.Equal(t, int64(3), total, "total 是属主全部提醒数")
	require.Len(t, rows, 2)
	assert.Equal(t, "n3", rows[0].ID, "新的在前")
	assert.Equal(t, "n2", rows[1].ID)

	// 第二页拿到剩余的一条。
	rows, _, err = store.ListNoticesByUser(ctx, "u1", 2, 2)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "n1", rows[0].ID)
	assert.Equal(t, "a", string(rows[0].Body), "正文逐条解密")
}

// TestMarkNoticeRead 带条件标记：未读的行写入 read_at；已读的行再标
// 返回 false（幂等的仓储一半）；非属主返回 false。
func TestMarkNoticeRead(t *testing.T) {
	store, _ := startListHarness(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, store.CreateNotice(ctx, &model.Notice{
		ID: "n1", UserID: "u1", ClaudeSessionID: "s1",
		Kind: model.NoticeKindTurnFinished, Title: "t", CreatedAt: now,
	}))

	ok, err := store.MarkNoticeRead(ctx, "u1", "n1", now.Add(time.Minute))
	require.NoError(t, err)
	assert.True(t, ok, "未读的行第一次标记成功")

	ok, err = store.MarkNoticeRead(ctx, "u1", "n1", now.Add(2*time.Minute))
	require.NoError(t, err)
	assert.False(t, ok, "已读的行再标返回 false")

	ok, err = store.MarkNoticeRead(ctx, "u2", "n1", now)
	require.NoError(t, err)
	assert.False(t, err == nil && ok, "非属主返回 false")
}

// TestGetNoticeByIDNulledBody 正文被清理置空的行：Get 与 List 都把空正文
// 读回 nil 元数据（codec 的空值语义）。
func TestGetNoticeByIDNulledBody(t *testing.T) {
	store, db := startListHarness(t)
	ctx := context.Background()
	require.NoError(t, store.CreateNotice(ctx, &model.Notice{
		ID: "n1", UserID: "u1", ClaudeSessionID: "s1",
		Kind: model.NoticeKindTurnFinished, Title: "t", Body: []byte("内容"), CreatedAt: time.Now(),
	}))
	require.NoError(t, db.Model(&model.Notice{}).Where("id = ?", "n1").Update("body", nil).Error)

	got, err := store.GetNoticeByID(ctx, "u1", "n1")
	require.NoError(t, err)
	assert.Nil(t, got.Body)

	rows, _, err := store.ListNoticesByUser(ctx, "u1", 1, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Nil(t, rows[0].Body, "列表对空正文同样返回 nil")
}
