package apitoken_test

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
	"git.podcode.net/podcode/hermes/repository/apitoken"
)

// openStore 打开临时库、迁移到最新并返回仓储。与生产同一份迁移。
func openStore(t *testing.T) (*gorm.DB, *apitoken.Store) {
	t.Helper()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "repo.db"))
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
	return db, apitoken.NewStore(db)
}

// seedToken 落一条 Token（测试用）。
func seedToken(t *testing.T, store interface {
	CreateAPIToken(ctx context.Context, tok *model.APIToken) error
}, id, userID, publicID string, now time.Time) *model.APIToken {
	t.Helper()
	tok := &model.APIToken{
		ID: id, UserID: userID, Name: "name-" + id, PublicID: publicID,
		SecretHash: []byte("hash-" + id), Purpose: model.APITokenPurposeHooks, CreatedAt: now,
	}
	require.NoError(t, store.CreateAPIToken(context.Background(), tok))
	return tok
}

func TestAPITokenStore_CRUDAndScopes(t *testing.T) {
	ctx := context.Background()
	db, store := openStore(t)
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	seedToken(t, store, "t1", "u1", "pub1", now)
	seedToken(t, store, "t2", "u1", "pub2", now.Add(time.Minute))
	seedToken(t, store, "t3", "u2", "pub3", now.Add(2*time.Minute))

	// 属主 scoped 读取：别人的 Token 查不到。
	got, err := store.GetAPITokenByID(ctx, "u1", "t2")
	require.NoError(t, err)
	assert.Equal(t, "t2", got.ID)
	_, err = store.GetAPITokenByID(ctx, "u2", "t1")
	require.ErrorIs(t, err, model.ErrNotFound, "不属于自己的 Token 按不存在处理")

	// 按 public_id 定位：hook 鉴权的入口（不属主 scoped，先定位再校验散列）。
	got, err = store.GetAPITokenByPublicID(ctx, "pub3")
	require.NoError(t, err)
	assert.Equal(t, "u2", got.UserID)
	_, err = store.GetAPITokenByPublicID(ctx, "nope")
	require.ErrorIs(t, err, model.ErrNotFound)

	// 列表只含该属主，新的在前。
	list, err := store.ListAPITokensByUser(ctx, "u1")
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "t2", list[0].ID)
	assert.Equal(t, "t1", list[1].ID)
	list, err = store.ListAPITokensByUser(ctx, "ghost")
	require.NoError(t, err)
	assert.Empty(t, list)

	// 有效计数：吊销与过期的都不算“有效”。
	expired := seedToken(t, store, "t4", "u1", "pub4", now.Add(3*time.Minute))
	at := now.Add(4 * time.Minute)
	require.NoError(t, db.Exec(
		`UPDATE api_tokens SET expires_at = ? WHERE id = 't4'`, at).Error)
	count, err := store.CountValidAPITokensByUser(ctx, "u1", at)
	require.NoError(t, err)
	assert.EqualValues(t, 2, count, "过期的不算有效")

	ok, err := store.RevokeAPITokenByID(ctx, "u1", "t1", at)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = store.RevokeAPITokenByID(ctx, "u1", "t1", at)
	require.NoError(t, err)
	assert.False(t, ok, "已吊销的行不再命中")
	ok, err = store.RevokeAPITokenByID(ctx, "u2", "t2", at)
	require.NoError(t, err)
	assert.False(t, ok, "不属于自己的 Token 吊销不了")

	count, err = store.CountValidAPITokensByUser(ctx, "u1", at)
	require.NoError(t, err)
	assert.EqualValues(t, 1, count, "吊销的不算有效")

	// 最近使用：只有属主的这一条被盖时间戳。
	require.NoError(t, store.TouchAPITokenUsage(ctx, "u1", "t2", at, "9.9.9.9"))
	var row model.APIToken
	require.NoError(t, db.Where("id = ?", "t2").First(&row).Error)
	require.NotNil(t, row.LastUsedAt)
	assert.True(t, row.LastUsedAt.Equal(at))
	assert.Equal(t, "9.9.9.9", row.LastUsedIP)
	_ = expired
}
