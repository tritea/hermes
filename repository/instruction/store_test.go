// 指令仓储的黑盒用例：真实 SQLite + 同一套迁移。状态转换全部带
// status='queued' 条件（system-design 2.2），影响行数为 0 就是输给并发。
package instruction_test

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/repository/codec"
	"git.podcode.net/podcode/hermes/repository/instruction"
)

// testMasterKey 是本包用例的确定测试主密钥：32 字节、标准 base64。
// 只为测试生成，禁止用于生产。
var testMasterKey = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

// newTestCodec 返回绑定单密钥表（编号 k1）的 codec。
func newTestCodec(t *testing.T) *codec.Codec {
	t.Helper()
	keys, err := crypto.NewKeyring(map[string]string{"k1": testMasterKey}, "k1")
	require.NoError(t, err)
	return codec.New(keys)
}

// openStore 打开临时库、迁移到最新并返回库句柄、加解密 codec 与仓储。
// 与生产同一份迁移。
func openStore(t *testing.T) (*gorm.DB, *codec.Codec, *instruction.Store) {
	t.Helper()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "instruction.db"))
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
	c := newTestCodec(t)
	store, err := instruction.NewStore(db, c)
	require.NoError(t, err)
	return db, c, store
}

var baseTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// seedInstruction 插一条指令行，返回 ID。正文先经 codec 加密：
// 直接落库的行也要是密文（与生产写入路径同一份加密约定）。
func seedInstruction(t *testing.T, db *gorm.DB, c *codec.Codec, in model.Instruction) string {
	t.Helper()
	blob, err := c.SealInstructionsBody(in.UserID, in.ID, in.Body)
	require.NoError(t, err)
	require.NotEmpty(t, blob, "正文不能为空")
	in.BodyLen = len([]rune(string(in.Body))) // 明文字符数，先于密文替换记下
	in.Body = blob
	require.NoError(t, db.Create(&in).Error)
	return in.ID
}

// newRow 构造一条排队中的指令行。
func newRow(userID, sessionID, body string, createdAt time.Time) model.Instruction {
	return model.Instruction{
		ID:              "inst-" + body,
		UserID:          userID,
		ClaudeSessionID: sessionID,
		Body:            []byte(body),
		BodyLen:         len([]rune(body)),
		Status:          model.InstructionStatusQueued,
		CreatedVia:      model.InstructionViaWeb,
		ExpiresAt:       createdAt.Add(72 * time.Hour),
		CreatedAt:       createdAt,
	}
}

// TestStoreCreateInstruction 经生产写入路径（store.CreateInstruction）插行：
// 密文落库、读回明文、BodyLen 记明文字符数；空正文与 nil codec 按错误拒绝。
func TestStoreCreateInstruction(t *testing.T) {
	db, _, s := openStore(t)
	ctx := context.Background()

	row := newRow("u1", "s1", "经仓储创建", baseTime)
	require.NoError(t, s.CreateInstruction(ctx, &row))

	var raw []byte
	require.NoError(t, db.Raw("SELECT body FROM instructions WHERE id = ?", row.ID).Row().Scan(&raw))
	assert.NotContains(t, string(raw), "经仓储创建", "列里是密文")

	got, err := s.GetInstructionByID(ctx, "u1", row.ID)
	require.NoError(t, err)
	assert.Equal(t, "经仓储创建", string(got.Body))
	assert.Equal(t, len([]rune("经仓储创建")), got.BodyLen)

	// 空正文按错误拒绝（列 NOT NULL，空正文也没有意义）。
	empty := newRow("u1", "s1", "占位", baseTime)
	empty.Body = nil
	require.Error(t, s.CreateInstruction(ctx, &empty))

	// codec 为 nil 时拒绝构造：加密列的仓储不允许无密钥写明文。
	_, err = instruction.NewStore(db, nil)
	require.Error(t, err)
}

// TestCreateAndGet 属主隔离：属主取得到，别人按不存在处理。
func TestCreateAndGet(t *testing.T) {
	db, c, s := openStore(t)
	ctx := context.Background()
	id := seedInstruction(t, db, c, newRow("u1", "s1", "先跑测试", baseTime))

	row, err := s.GetInstructionByID(ctx, "u1", id)
	require.NoError(t, err)
	assert.Equal(t, "先跑测试", string(row.Body))
	assert.Equal(t, model.InstructionStatusQueued, row.Status)
	assert.Equal(t, len([]rune("先跑测试")), row.BodyLen)

	_, err = s.GetInstructionByID(ctx, "u2", id)
	require.ErrorIs(t, err, model.ErrNotFound, "非属主按不存在处理")
	_, err = s.GetInstructionByID(ctx, "u1", "missing")
	require.ErrorIs(t, err, model.ErrNotFound)
}

// TestListBySession_FIFO 与属主隔离：只取本会话的行，按创建顺序升序。
func TestListBySession_FIFO(t *testing.T) {
	db, c, s := openStore(t)
	ctx := context.Background()
	seedInstruction(t, db, c, newRow("u1", "s1", "第一条", baseTime))
	seedInstruction(t, db, c, newRow("u1", "s1", "第二条", baseTime.Add(time.Minute)))
	seedInstruction(t, db, c, newRow("u1", "s2", "别的会话", baseTime.Add(2*time.Minute)))
	seedInstruction(t, db, c, newRow("u2", "s1", "别人的", baseTime.Add(3*time.Minute)))

	rows, err := s.ListInstructionsBySession(ctx, "u1", "s1")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "第一条", string(rows[0].Body))
	assert.Equal(t, "第二条", string(rows[1].Body))
}

// TestListQueuedBySession 只取排队中且未过期的行，顺序不变。
func TestListQueuedBySession(t *testing.T) {
	db, c, s := openStore(t)
	ctx := context.Background()
	now := baseTime.Add(time.Hour)

	queued := newRow("u1", "s1", "排队", now)
	seedInstruction(t, db, c, queued)
	cancelled := newRow("u1", "s1", "已撤", now)
	cancelled.Status = model.InstructionStatusCancelled
	seedInstruction(t, db, c, cancelled)
	overdue := newRow("u1", "s1", "过期", now.Add(-time.Hour))
	overdue.ExpiresAt = now.Add(-time.Minute)
	seedInstruction(t, db, c, overdue)

	rows, err := s.ListQueuedBySession(ctx, "u1", "s1", now)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "排队", string(rows[0].Body))
}

// TestDeliverQueued 原子认领：只有仍是 queued 的行被置为 delivered 并带上
// 送达记录；顺序里第一次失手就停在那里（保持 FIFO），返回带走的行。
func TestDeliverQueued(t *testing.T) {
	db, c, s := openStore(t)
	ctx := context.Background()
	first := newRow("u1", "s1", "第一条", baseTime)
	second := newRow("u1", "s1", "第二条", baseTime.Add(time.Minute))
	taken := newRow("u1", "s1", "被别人带走", baseTime.Add(2*time.Minute))
	taken.Status = model.InstructionStatusDelivered
	seedInstruction(t, db, c, first)
	seedInstruction(t, db, c, second)
	seedInstruction(t, db, c, taken)

	at := baseTime.Add(time.Hour)
	delivered, err := s.DeliverQueued(ctx, "u1", "s1",
		[]string{first.ID, taken.ID, second.ID},
		model.InstructionDeliveredViaPromptSubmit, "hook-evt-1", at)
	require.NoError(t, err)
	require.Len(t, delivered, 1, "顺序里第一次失手就停住：后面的不越过（FIFO）")
	assert.Equal(t, first.ID, delivered[0].ID)
	for _, row := range delivered {
		assert.Equal(t, model.InstructionStatusDelivered, row.Status)
		require.NotNil(t, row.DeliveredAt)
		assert.True(t, row.DeliveredAt.Equal(at))
		assert.Equal(t, model.InstructionDeliveredViaPromptSubmit, row.DeliveredVia)
		assert.Equal(t, "hook-evt-1", row.DeliveredEventID)
	}

	// 停住的行留在队列里，下一次送达按序带走。
	var secondRow model.Instruction
	require.NoError(t, db.Where("id = ?", second.ID).First(&secondRow).Error)
	assert.Equal(t, model.InstructionStatusQueued, secondRow.Status)

	// 属主条件：别人的会话认领不到任何行。
	none, err := s.DeliverQueued(ctx, "u2", "s1", []string{first.ID},
		model.InstructionDeliveredViaTurnEnd, "evt", at)
	require.NoError(t, err)
	assert.Empty(t, none)
}

// TestExpireOverdueQueued 懒惰过期：超过有效期的排队行转 expired 并返回；
// 已是终态的不动；别的会话不受影响。
func TestExpireOverdueQueued(t *testing.T) {
	db, c, s := openStore(t)
	ctx := context.Background()
	now := baseTime.Add(96 * time.Hour)

	overdue := newRow("u1", "s1", "过期", baseTime)
	overdue.ExpiresAt = baseTime.Add(72 * time.Hour)
	seedInstruction(t, db, c, overdue)
	fresh := newRow("u1", "s1", "还在有效期", baseTime.Add(time.Hour))
	fresh.ExpiresAt = now.Add(time.Hour)
	seedInstruction(t, db, c, fresh)
	ended := newRow("u1", "s1", "已结束", baseTime)
	ended.ExpiresAt = baseTime
	ended.Status = model.InstructionStatusCancelled
	seedInstruction(t, db, c, ended)

	expired, err := s.ExpireOverdueQueued(ctx, "u1", "s1", now)
	require.NoError(t, err)
	require.Len(t, expired, 1)
	assert.Equal(t, overdue.ID, expired[0].ID)
	assert.Equal(t, model.InstructionStatusExpired, expired[0].Status)

	// 幂等：再扫一遍没有新行。
	again, err := s.ExpireOverdueQueued(ctx, "u1", "s1", now)
	require.NoError(t, err)
	assert.Empty(t, again)

	// 恰好在到期时刻的行算过期（expires_at <= now）。
	boundary := newRow("u1", "s1", "边界", baseTime)
	boundary.ExpiresAt = now
	seedInstruction(t, db, c, boundary)
	b, err := s.ExpireOverdueQueued(ctx, "u1", "s1", now)
	require.NoError(t, err)
	require.Len(t, b, 1)
}

// TestCancelQueued 带条件撤销：只有 queued 能转 cancelled，输给并发或
// 不存在都返回 false。
func TestCancelQueued(t *testing.T) {
	db, c, s := openStore(t)
	ctx := context.Background()
	queued := newRow("u1", "s1", "排队", baseTime)
	seedInstruction(t, db, c, queued)
	delivered := newRow("u1", "s1", "已送", baseTime)
	delivered.Status = model.InstructionStatusDelivered
	seedInstruction(t, db, c, delivered)

	at := baseTime.Add(time.Hour)
	ok, err := s.CancelQueuedByID(ctx, "u1", queued.ID, at)
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = s.CancelQueuedByID(ctx, "u1", delivered.ID, at)
	require.NoError(t, err)
	assert.False(t, ok, "已送达的指令撤销不了")

	ok, err = s.CancelQueuedByID(ctx, "u1", "missing", at)
	require.NoError(t, err)
	assert.False(t, ok, "不存在的指令撤销不了")

	ok, err = s.CancelQueuedByID(ctx, "u2", queued.ID, at)
	require.NoError(t, err)
	assert.False(t, ok, "非属主撤销不了")
}

// TestStoredBytesAreCiphertext（票 15 落库断言）：经仓储写入后，直接查库
// 的 body 列是密文——不含明文、带密文布局头（版本字节与 keyID），且按属主
// 读回的是明文。轮换后旧密文仍可解。
func TestStoredBytesAreCiphertext(t *testing.T) {
	db, c, s := openStore(t)
	ctx := context.Background()
	body := "先删除 /tmp/scratch 再跑部署脚本"
	id := seedInstruction(t, db, c, model.Instruction{
		ID: "inst-cipher", UserID: "u1", ClaudeSessionID: "s1",
		Body: []byte(body), Status: model.InstructionStatusQueued,
		CreatedVia: model.InstructionViaWeb,
		ExpiresAt:  baseTime.Add(72 * time.Hour), CreatedAt: baseTime,
	})

	var raw []byte
	require.NoError(t, db.Raw("SELECT body FROM instructions WHERE id = ?", id).Row().Scan(&raw))
	require.NotEmpty(t, raw)
	assert.NotContains(t, string(raw), "删除 /tmp", "列里不能有明文片段")
	require.GreaterOrEqual(t, len(raw), 2)
	assert.Equal(t, byte(1), raw[0], "版本字节为 1")
	idLen := int(raw[1])
	assert.Equal(t, "k1", string(raw[2:2+idLen]), "keyID 进布局头")

	row, err := s.GetInstructionByID(ctx, "u1", id)
	require.NoError(t, err)
	assert.Equal(t, body, string(row.Body), "读回的是明文")
	assert.Equal(t, len([]rune(body)), row.BodyLen, "BodyLen 记明文字符数")

	// 列表路径同样解密。
	rows, err := s.ListInstructionsBySession(ctx, "u1", "s1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, body, string(rows[0].Body))
}
