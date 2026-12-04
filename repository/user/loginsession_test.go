package user_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// seedSession 落一条登录记录（测试用）。
func seedSession(t *testing.T, store interface {
	CreateLoginSession(ctx context.Context, session *model.LoginSession) error
}, id, userID, family, hash, ua string, now time.Time) {
	t.Helper()
	require.NoError(t, store.CreateLoginSession(context.Background(), &model.LoginSession{
		ID: id, UserID: userID, FamilyID: family, RefreshHash: hash,
		UserAgent: ua, IP: "1.2.3.4", LastSeenAt: now, ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}))
}

func TestUserStore_LoginSessionLookupAndRevoke(t *testing.T) {
	ctx := context.Background()
	db, store := openStore(t)
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	seedSession(t, store, "s1", "u1", "f1", "hash-1", "UA/1", now)
	seedSession(t, store, "s2", "u1", "f1", "hash-2", "UA/1", now.Add(time.Minute))
	seedSession(t, store, "s3", "u2", "f3", "hash-3", "UA/2", now.Add(time.Minute))

	// 按散列定位：续期与退出的入口。
	got, err := store.GetLoginSessionByRefreshHash(ctx, "hash-2")
	require.NoError(t, err)
	assert.Equal(t, "s2", got.ID)
	_, err = store.GetLoginSessionByRefreshHash(ctx, "nope")
	require.ErrorIs(t, err, model.ErrNotFound)

	// 属主 scoped 读取：别人的登录查不到。
	got, err = store.GetLoginSessionByID(ctx, "u1", "s2")
	require.NoError(t, err)
	assert.Equal(t, "s2", got.ID)
	_, err = store.GetLoginSessionByID(ctx, "u2", "s2")
	require.ErrorIs(t, err, model.ErrNotFound, "不属于自己的登录按不存在处理")

	// 列表只含未吊销，新的在前。
	list, err := store.ListLoginSessionsByUser(ctx, "u1")
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "s2", list[0].ID)

	// 按浏览器标识计数：只看该用户、该标识、窗口内。
	count, err := store.CountLoginSessionsByUserAgentSince(ctx, "u1", "UA/1", now.Add(-time.Minute))
	require.NoError(t, err)
	assert.EqualValues(t, 2, count)
	count, err = store.CountLoginSessionsByUserAgentSince(ctx, "u1", "UA/2", now)
	require.NoError(t, err)
	assert.Zero(t, count, "别的浏览器标识不算")

	// 条件吊销单条：命中返回 true，再吊销一次返回 false。
	ok, err := store.RevokeLoginSessionByID(ctx, "u1", "s2", model.SessionRevokeLogout, now.Add(time.Hour))
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = store.RevokeLoginSessionByID(ctx, "u1", "s2", model.SessionRevokeLogout, now.Add(time.Hour))
	require.NoError(t, err)
	assert.False(t, ok, "已吊销的行不再命中")
	ok, err = store.RevokeLoginSessionByID(ctx, "u2", "s1", model.SessionRevokeLogout, now.Add(time.Hour))
	require.NoError(t, err)
	assert.False(t, ok, "不属于自己的登录吊销不了")

	// 吊销整个族：只动该族未吊销的行。
	rows, err := store.RevokeLoginSessionsOfFamily(ctx, "u1", "f1", model.SessionRevokeRefreshReuse, now.Add(2*time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows, "s2 已吊销，只有 s1 命中")
	list, err = store.ListLoginSessionsByUser(ctx, "u1")
	require.NoError(t, err)
	assert.Empty(t, list, "族内全部下线后列表为空")

	// 吊销全部（保留当前）：改密码与重置密码共用。
	seedSession(t, store, "s4", "u1", "f4", "hash-4", "UA/3", now.Add(3*time.Hour))
	seedSession(t, store, "s5", "u1", "f5", "hash-5", "UA/4", now.Add(3*time.Hour))
	rows, err = store.RevokeLoginSessionsOf(ctx, "u1", "s4", model.SessionRevokePasswordChange, now.Add(4*time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows, "保留的当前登录不动")
	var kept model.LoginSession
	var db2 = db
	require.NoError(t, db2.Where("id = ?", "s4").First(&kept).Error)
	assert.Nil(t, kept.RevokedAt)

	// 保留传空串：全下线（重置密码）。
	rows, err = store.RevokeLoginSessionsOf(ctx, "u1", "", model.SessionRevokePasswordReset, now.Add(5*time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows)
	list, err = store.ListLoginSessionsByUser(ctx, "u1")
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestUserStore_PasswordResetConsumeAndPasswordUpdate(t *testing.T) {
	ctx := context.Background()
	db, store := openStore(t)
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, store.CreateUser(ctx, newUser("u1", "a@example.com", now)))

	// 按散列取令牌；查不到返回 ErrNotFound。
	require.NoError(t, store.CreatePasswordReset(ctx, &model.PasswordReset{
		ID: "p1", UserID: "u1", TokenHash: "th", ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}))
	got, err := store.GetPasswordResetByTokenHash(ctx, "th")
	require.NoError(t, err)
	assert.Equal(t, "p1", got.ID)
	_, err = store.GetPasswordResetByTokenHash(ctx, "nope")
	require.ErrorIs(t, err, model.ErrNotFound)

	// 一次性消费：第二次返回 false。
	consumed, err := store.ConsumePasswordResetByID(ctx, "u1", "p1", now.Add(time.Minute))
	require.NoError(t, err)
	assert.True(t, consumed)
	consumed, err = store.ConsumePasswordResetByID(ctx, "u1", "p1", now.Add(2*time.Minute))
	require.NoError(t, err)
	assert.False(t, consumed, "已消费的令牌不再命中")

	// 属主取用户与改口令。
	user, err := store.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	assert.Equal(t, "a@example.com", user.Email)
	_, err = store.GetUserByID(ctx, "ghost")
	require.ErrorIs(t, err, model.ErrNotFound)
	require.NoError(t, store.UpdateUserPasswordByID(ctx, "u1", "new-hash", now))
	var u model.User
	require.NoError(t, db.Where("id = ?", "u1").First(&u).Error)
	assert.Equal(t, "new-hash", u.PasswordHash)
	err = store.UpdateUserPasswordByID(ctx, "ghost", "x", now)
	require.ErrorIs(t, err, model.ErrNotFound)
}
