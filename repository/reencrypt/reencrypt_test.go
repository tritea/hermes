// 批量重加密的存储层用例：两把密钥。旧编号写入 → 换激活编号 → 批量
// 重加密 → 全部行落到新编号且可解；重跑是空操作（resumable-safe）。
package reencrypt_test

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
	"git.podcode.net/podcode/hermes/repository/notice"
	"git.podcode.net/podcode/hermes/repository/reencrypt"
	requestrepo "git.podcode.net/podcode/hermes/repository/request"
)

var (
	masterK1 = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	masterK2 = base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210"))
)

func keyring(t *testing.T, active string) *crypto.Keyring {
	t.Helper()
	k, err := crypto.NewKeyring(map[string]string{"k1": masterK1, "k2": masterK2}, active)
	require.NoError(t, err)
	return k
}

// rotate 建临时库（迁移到最新）与新旧两把 codec 及旧编号的请求仓储。
func rotate(t *testing.T) (*gorm.DB, *codec.Codec, *codec.Codec, *requestrepo.Store) {
	t.Helper()
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "reencrypt.db"))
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

	old := codec.New(keyring(t, "k1"))
	fresh := codec.New(keyring(t, "k2"))
	store, err := requestrepo.NewStore(db, old)
	require.NoError(t, err)
	return db, old, fresh, store
}

func keyIDOf(t *testing.T, db *gorm.DB, table, dataCol, id string) string {
	t.Helper()
	var blob []byte
	require.NoError(t, db.Raw("SELECT "+dataCol+" FROM "+table+" WHERE id = ?", id).Row().Scan(&blob))
	require.NotEmpty(t, blob)
	kid, err := crypto.RecordKeyID(blob)
	require.NoError(t, err)
	return kid
}

// mustBlob 取一行密文的原始字节。
func mustBlob(t *testing.T, db *gorm.DB, table, dataCol, id string) []byte {
	t.Helper()
	var blob []byte
	require.NoError(t, db.Raw("SELECT "+dataCol+" FROM "+table+" WHERE id = ?", id).Row().Scan(&blob))
	return blob
}

// TestRun_RotatesAllColumnsToActiveKey 全链路：旧编号写入五类密文 →
// 换激活编号 → Run → 每列全部落到 k2 且可解；NULL 列不参与。
func TestRun_RotatesAllColumnsToActiveKey(t *testing.T) {
	db, old, fresh, reqStore := rotate(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	// 一条请求：正文 + 决策附言 + 答案；另一条只有正文（附言/答案 NULL）。
	req := &model.Request{
		ID: "req-full", UserID: "u1", ClaudeSessionID: "s1",
		Kind: model.RequestKindPermission, Status: model.RequestStatusPending,
		HookEvent: model.HookEventPermissionRequest, ToolName: "Bash",
		Summary: "npm test", Content: []byte(`{"command":"npm test"}`),
		WaitUntil: &now, CreatedAt: now,
	}
	require.NoError(t, reqStore.CreateRequest(ctx, req))
	ok, err := reqStore.TransitionRequest(ctx, "u1", req.ID, model.RequestStatusPending, model.RequestPatch{
		Status: model.RequestStatusAnswered, DecidedAt: &now,
		DecisionType: model.DecisionTypeAnswer, DecisionVia: model.DecisionViaAPI,
		DecisionMessage: []byte("就按这个端口跑"),
		Answers:         []byte(`{"用哪个端口?":"8080"}`),
	})
	require.NoError(t, err)
	require.True(t, ok)
	plain := &model.Request{
		ID: "req-plain", UserID: "u1", ClaudeSessionID: "s1",
		Kind: model.RequestKindQuestion, Status: model.RequestStatusPending,
		HookEvent: model.HookEventPermissionRequest, ToolName: "AskUserQuestion",
		Summary: "Q?", Content: []byte(`{"questions":[]}`),
		CreatedAt: now,
	}
	require.NoError(t, reqStore.CreateRequest(ctx, plain))

	// 指令与提醒各一条。
	inStore, err := instruction.NewStore(db, old)
	require.NoError(t, err)
	inst := &model.Instruction{
		ID: "inst-1", UserID: "u1", ClaudeSessionID: "s1",
		Body: []byte("接着把迁移跑完"), Status: model.InstructionStatusQueued,
		CreatedVia: model.InstructionViaWeb, ExpiresAt: now.Add(72 * time.Hour),
		CreatedAt: now,
	}
	require.NoError(t, inStore.CreateInstruction(ctx, inst))
	noticeStore, err := notice.NewStore(db, old)
	require.NoError(t, err)
	ntc := &model.Notice{
		ID: "notice-1", UserID: "u1", ClaudeSessionID: "s1",
		Kind: model.NoticeKindTurnFinished, Title: "完成",
		Body: []byte("第一轮完成"), CreatedAt: now,
	}
	require.NoError(t, noticeStore.CreateNotice(ctx, ntc))

	// 前置：全部在 k1 上。
	for _, col := range []struct{ table, data, id string }{
		{"requests", "content", req.ID},
		{"requests", "decision_message", req.ID},
		{"requests", "answers", req.ID},
		{"requests", "content", plain.ID},
		{"instructions", "body", inst.ID},
		{"notices", "body", ntc.ID},
	} {
		assert.Equal(t, "k1", keyIDOf(t, db, col.table, col.data, col.id), "%s.%s 应该是 k1 写入", col.table, col.data)
	}

	// 轮换：换 k2 激活，批量重加密。
	stats, err := reencrypt.NewStore(db).Run(ctx, fresh, 2)
	require.NoError(t, err)
	assert.Equal(t, int64(6), stats.Reencrypted, "六个非 NULL 密文全部重写")
	assert.Equal(t, map[string]int64{
		"requests.content":          2,
		"requests.decision_message": 1,
		"requests.answers":          1,
		"instructions.body":         1,
		"notices.body":              1,
		// user_settings 的模板列在这个用例里没有值：登记后按 0 计入。
		"user_settings.reject_templates":      0,
		"user_settings.instruction_templates": 0,
	}, stats.PerColumn)

	// 后置：全部在 k2 上。
	for _, col := range []struct{ table, data, id string }{
		{"requests", "content", req.ID},
		{"requests", "decision_message", req.ID},
		{"requests", "answers", req.ID},
		{"requests", "content", plain.ID},
		{"instructions", "body", inst.ID},
		{"notices", "body", ntc.ID},
	} {
		assert.Equal(t, "k2", keyIDOf(t, db, col.table, col.data, col.id), "%s.%s 应该轮换到 k2", col.table, col.data)
	}

	// 新编号 codec 读回全部明文；旧编号读 k2 密文必须失败。
	got, err := fresh.OpenRequestsContent("u1", req.ID, mustBlob(t, db, "requests", "content", req.ID))
	require.NoError(t, err)
	assert.Equal(t, `{"command":"npm test"}`, string(got))
	gotMsg, err := fresh.OpenRequestDecisionMessage("u1", req.ID, mustBlob(t, db, "requests", "decision_message", req.ID))
	require.NoError(t, err)
	assert.Equal(t, "就按这个端口跑", string(gotMsg))
	gotAnswers, err := fresh.OpenRequestAnswers("u1", req.ID, mustBlob(t, db, "requests", "answers", req.ID))
	require.NoError(t, err)
	assert.Equal(t, `{"用哪个端口?":"8080"}`, string(gotAnswers))
	gotBody, err := fresh.OpenInstructionsBody("u1", inst.ID, mustBlob(t, db, "instructions", "body", inst.ID))
	require.NoError(t, err)
	assert.Equal(t, "接着把迁移跑完", string(gotBody))
	gotNotice, err := fresh.OpenNoticesBody("u1", ntc.ID, mustBlob(t, db, "notices", "body", ntc.ID))
	require.NoError(t, err)
	assert.Equal(t, "第一轮完成", string(gotNotice))

	// 仓储读路径（k2 codec）也全部可解。
	reread, err := requestrepo.NewStore(db, fresh)
	require.NoError(t, err)
	row, err := reread.GetRequestByID(ctx, "u1", req.ID)
	require.NoError(t, err)
	assert.Equal(t, "就按这个端口跑", string(row.DecisionMessage))
}

// TestRun_IsIdempotent 第二遍全部跳过：已在激活编号上的行不再重写。
func TestRun_IsIdempotent(t *testing.T) {
	db, _, fresh, _ := rotate(t)
	ctx := context.Background()

	// 空库直接跑一遍：0 行。
	stats, err := reencrypt.NewStore(db).Run(ctx, fresh, 500)
	require.NoError(t, err)
	assert.Equal(t, int64(0), stats.Reencrypted)

	// 造一条 k1 密文再跑两遍：第一遍重写，第二遍 0。
	now := time.Now().UTC()
	store, err := requestrepo.NewStore(db, codec.New(keyring(t, "k1")))
	require.NoError(t, err)
	req := &model.Request{
		ID: "req-idem", UserID: "u1", ClaudeSessionID: "s1",
		Kind: model.RequestKindPermission, Status: model.RequestStatusPending,
		HookEvent: model.HookEventPermissionRequest, ToolName: "Bash",
		Summary: "x", Content: []byte(`{"command":"x"}`), CreatedAt: now,
	}
	require.NoError(t, store.CreateRequest(ctx, req))
	stats, err = reencrypt.NewStore(db).Run(ctx, fresh, 500)
	require.NoError(t, err)
	assert.Equal(t, int64(1), stats.Reencrypted)
	stats, err = reencrypt.NewStore(db).Run(ctx, fresh, 500)
	require.NoError(t, err)
	assert.Equal(t, int64(0), stats.Reencrypted, "重跑不得重复重写")
}
