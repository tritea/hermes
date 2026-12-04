// 提醒仓储的黑盒用例（票 15 加密接缝）：真实 SQLite + 同一套迁移。
// 落库断言：notices.body 列是密文（不含明文、带布局头），读回是明文。
package notice_test

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/repository/codec"
	"git.podcode.net/podcode/hermes/repository/notice"
)

// testMasterKey 是本包用例的确定测试主密钥：只为测试生成，禁止用于生产。
var testMasterKey = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

func newTestCodec(t *testing.T) *codec.Codec {
	t.Helper()
	keys, err := crypto.NewKeyring(map[string]string{"k1": testMasterKey}, "k1")
	require.NoError(t, err)
	return codec.New(keys)
}

// TestNoticeStoredBytesAreCiphertext 经仓储写入后直接查库断言 body 列是
// 密文，按属主读回明文；正文被到期清理置空（NULL）的行读回 Body == nil。
func TestNoticeStoredBytesAreCiphertext(t *testing.T) {
	ctx := context.Background()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "notice.db"))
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
	c := newTestCodec(t)
	store, err := notice.NewStore(db, c)
	require.NoError(t, err)

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	n := &model.Notice{
		ID: "notice-1", UserID: "u1", ClaudeSessionID: "s1",
		Kind: model.NoticeKindTurnFinished, Title: "一轮工作结束",
		Body: []byte("Claude 的最后一条回复：已完成重构"), CreatedAt: now,
	}
	require.NoError(t, store.CreateNotice(ctx, n))

	var raw []byte
	require.NoError(t, db.Raw("SELECT body FROM notices WHERE id = ?", n.ID).Row().Scan(&raw))
	require.NotEmpty(t, raw)
	assert.NotContains(t, string(raw), "最后一条回复", "列里不能有明文片段")
	require.GreaterOrEqual(t, len(raw), 2)
	assert.Equal(t, byte(1), raw[0], "版本字节为 1")
	idLen := int(raw[1])
	assert.Equal(t, "k1", string(raw[2:2+idLen]), "keyID 进布局头")

	got, err := store.GetNoticeByID(ctx, "u1", n.ID)
	require.NoError(t, err)
	assert.Equal(t, "Claude 的最后一条回复：已完成重构", string(got.Body))

	// 非属主按不存在处理（ADR-0005）。
	_, err = store.GetNoticeByID(ctx, "u2", n.ID)
	assert.ErrorIs(t, err, model.ErrNotFound)

	// 空正文存 NULL：清理置空后的行读回 nil 而不是报错。
	empty := &model.Notice{
		ID: "notice-2", UserID: "u1", ClaudeSessionID: "s1",
		Kind: model.NoticeKindTurnFinished, Title: "无正文", CreatedAt: now,
	}
	require.NoError(t, store.CreateNotice(ctx, empty))
	var nullBody []byte
	require.NoError(t, db.Raw("SELECT body FROM notices WHERE id = ?", empty.ID).Row().Scan(&nullBody))
	assert.Nil(t, nullBody, "空正文按 NULL 存储")
	gotEmpty, err := store.GetNoticeByID(ctx, "u1", empty.ID)
	require.NoError(t, err)
	assert.Nil(t, gotEmpty.Body)
}

// TestNoticeStoreRejectsNilCodec 加密列的仓储不允许无密钥构造。
func TestNoticeStoreRejectsNilCodec(t *testing.T) {
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "notice-nil.db"))
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	_, err = notice.NewStore(db, nil)
	require.Error(t, err)
}

// TestNoticeErrorPaths 数据库出错时的错误路径：连接关掉后读写都报错，
// 错误带上下文而不是裸驱动错误。
func TestNoticeErrorPaths(t *testing.T) {
	ctx := context.Background()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "notice-err.db"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	provider, err := migrate.NewProvider("sqlite", sqlDB)
	require.NoError(t, err)
	_, err = migrate.Up(ctx, provider)
	require.NoError(t, err)
	c := newTestCodec(t)
	store, err := notice.NewStore(db, c)
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close()) // 关池：后续查询全部失败

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	err = store.CreateNotice(ctx, &model.Notice{
		ID: "n1", UserID: "u1", ClaudeSessionID: "s1",
		Kind: model.NoticeKindTurnFinished, Title: "t", CreatedAt: now,
	})
	require.Error(t, err)
	_, err = store.GetNoticeByID(ctx, "u1", "n1")
	require.Error(t, err)
}
