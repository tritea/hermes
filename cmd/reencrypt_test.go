// reencrypt 命令的黑盒用例：不 spawn 进程，直接经 cobra 走到 RunE。
// 两把密钥：旧编号写入 → 换激活编号跑命令 → 全部行落到新编号且可解。
package cmd

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/repository/codec"
	"git.podcode.net/podcode/hermes/repository/instruction"
	"git.podcode.net/podcode/hermes/repository/notice"
	requestrepo "git.podcode.net/podcode/hermes/repository/request"
)

// reencryptMasterKeys 是命令行用例的两把确定测试主密钥：只为测试生成。
var (
	reencryptMasterK1 = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	reencryptMasterK2 = base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210"))
)

// writeReencryptConfig 写一份完整合法的配置，激活编号由参数给：
// reencrypt 跑两遍（k1 激活、k2 激活），同一份密钥表换激活编号。
func writeReencryptConfig(t *testing.T, dir, active string) string {
	t.Helper()
	path := filepath.Join(dir, "config-"+active+".yaml")
	dsn := filepath.ToSlash(filepath.Join(dir, "hermes.db"))
	body := "server:\n" +
		"  public_url: \"https://hermes.test\"\n" +
		"database:\n" +
		"  driver: sqlite\n" +
		"  dsn: '" + dsn + "'\n" +
		"auth:\n" +
		"  jwt_secret: \"" + testJWTSecret + "\"\n" +
		"mail:\n" +
		"  smtp:\n" +
		"    host: \"smtp.test\"\n" +
		"    port: 587\n" +
		"    from: \"Hermes <no-reply@hermes.test>\"\n" +
		"    encryption: starttls\n" +
		"crypto:\n" +
		"  active_key: \"" + active + "\"\n" +
		"  master_keys:\n" +
		"    k1: \"" + reencryptMasterK1 + "\"\n" +
		"    k2: \"" + reencryptMasterK2 + "\"\n" +
		"registration:\n" +
		"  mode: open\n"
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// runReencrypt 执行一次 reencrypt 命令。
func runReencrypt(t *testing.T, cfgPath string) {
	t.Helper()
	root := NewRootCmd()
	root.SetArgs([]string{"reencrypt", "--config", cfgPath})
	require.NoError(t, root.ExecuteContext(context.Background()))
}

// TestReencryptCmd_RotatesToNewActiveKey 命令行全链路：k1 写入 →
// 换 k2 激活跑命令 → 原始列的 keyID 全部变成 k2 且内容可解。
func TestReencryptCmd_RotatesToNewActiveKey(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dsn := filepath.Join(dir, "hermes.db")

	// 先用 k1 写入一条请求、一条指令、一条提醒。
	db, err := database.OpenSQLite(dsn)
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	provider, err := migrate.NewProvider("sqlite", sqlDB)
	require.NoError(t, err)
	_, err = migrate.Up(ctx, provider)
	require.NoError(t, err)
	keys, err := crypto.NewKeyring(map[string]string{
		"k1": reencryptMasterK1, "k2": reencryptMasterK2,
	}, "k1")
	require.NoError(t, err)
	old := codec.New(keys)
	reqStore, err := requestrepo.NewStore(db, old)
	require.NoError(t, err)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	req := &model.Request{
		ID: "req-cli", UserID: "u1", ClaudeSessionID: "s1",
		Kind: model.RequestKindPermission, Status: model.RequestStatusPending,
		HookEvent: model.HookEventPermissionRequest, ToolName: "Bash",
		Summary: "npm test", Content: []byte(`{"command":"npm run build"}`),
		CreatedAt: now,
	}
	require.NoError(t, reqStore.CreateRequest(ctx, req))
	inStore, err := instruction.NewStore(db, old)
	require.NoError(t, err)
	require.NoError(t, inStore.CreateInstruction(ctx, &model.Instruction{
		ID: "inst-cli", UserID: "u1", ClaudeSessionID: "s1",
		Body: []byte("跑完构建发通知"), Status: model.InstructionStatusQueued,
		CreatedVia: model.InstructionViaWeb, ExpiresAt: now.Add(72 * time.Hour),
		CreatedAt: now,
	}))
	noticeStore, err := notice.NewStore(db, old)
	require.NoError(t, err)
	require.NoError(t, noticeStore.CreateNotice(ctx, &model.Notice{
		ID: "notice-cli", UserID: "u1", ClaudeSessionID: "s1",
		Kind: model.NoticeKindTurnFinished, Title: "完成",
		Body: []byte("构建完成"), CreatedAt: now,
	}))

	// 换 k2 激活，跑命令。
	path := writeReencryptConfig(t, dir, "k2")
	runReencrypt(t, path)

	// 直接查库：三个表的密文编号都是 k2。
	var contentBlob, bodyBlob, noticeBlob []byte
	require.NoError(t, db.Raw("SELECT content FROM requests WHERE id = ?", req.ID).Row().Scan(&contentBlob))
	require.NoError(t, db.Raw("SELECT body FROM instructions WHERE id = ?", "inst-cli").Row().Scan(&bodyBlob))
	require.NoError(t, db.Raw("SELECT body FROM notices WHERE id = ?", "notice-cli").Row().Scan(&noticeBlob))
	for name, blob := range map[string][]byte{"requests.content": contentBlob, "instructions.body": bodyBlob, "notices.body": noticeBlob} {
		kid, err := crypto.RecordKeyID(blob)
		require.NoError(t, err, name)
		assert.Equal(t, "k2", kid, "%s 应该已轮换到 k2", name)
	}

	// 内容可解：明文与写入时一致。
	fresh := codec.New(keys)
	got, err := fresh.OpenRequestsContent("u1", req.ID, contentBlob)
	require.NoError(t, err)
	assert.Equal(t, `{"command":"npm run build"}`, string(got))
	gotBody, err := fresh.OpenInstructionsBody("u1", "inst-cli", bodyBlob)
	require.NoError(t, err)
	assert.Equal(t, "跑完构建发通知", string(gotBody))
	gotNotice, err := fresh.OpenNoticesBody("u1", "notice-cli", noticeBlob)
	require.NoError(t, err)
	assert.Equal(t, "构建完成", string(gotNotice))

	// 再跑一遍：已经在激活编号上的行全部跳过（resumable-safe 的空操作）。
	runReencrypt(t, path)
	var recheck []byte
	require.NoError(t, db.Raw("SELECT content FROM requests WHERE id = ?", req.ID).Row().Scan(&recheck))
	kid2, err := crypto.RecordKeyID(recheck)
	require.NoError(t, err)
	assert.Equal(t, "k2", kid2)

	require.NoError(t, sqlDB.Close())
}

// TestReencryptAll_RejectsBadConfigOrDatabase 配置与数据库的错误路径：
// 密钥表不合法、库打不开都返回错误，不部分执行。
func TestReencryptAll_RejectsBadConfigOrDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// 密钥表不合法（active 指向不存在的编号）。
	cfg := &config.Config{}
	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = filepath.Join(dir, "nope.db")
	cfg.Crypto.MasterKeys = map[string]string{"k1": reencryptMasterK1}
	cfg.Crypto.ActiveKey = "missing"
	_, err := ReencryptAll(ctx, cfg, 500)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "keyring")

	// 数据库打不开（PostgreSQL 驱动对不存在的服务器）。
	cfg2 := &config.Config{}
	cfg2.Database.Driver = "postgres"
	cfg2.Database.DSN = "postgres://127.0.0.1:1/nope?sslmode=disable"
	cfg2.Crypto.MasterKeys = map[string]string{"k1": reencryptMasterK1}
	cfg2.Crypto.ActiveKey = "k1"
	_, err = ReencryptAll(ctx, cfg2, 500)
	require.Error(t, err)
}
