// CountPendingBySessions 的仓储用例（票 06，spec 4.4）：黑盒计数查询——
// 多条 pending 全数、没有 pending 是 0（键不在 map 里，调用方按 0 处理）、
// 已决策（终态）的不算、别人的请求不串数（属主条件）、多会话一条
// GROUP BY 全数出来。造行与 repository/request 的用例同一形态：真实
// SQLite + 假时钟。
package pendingrequest_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	pendingrequestrepo "git.podcode.net/podcode/hermes/repository/pendingrequest"
)

// harness 是计数查询用例的宿主：真实数据库 + 假时钟。计数只读 requests
// 表，不需要加密 codec——直插的行与生产写入路径不同表字段（Content 列
// 允许 NULL）。
type harness struct {
	DB    *gorm.DB
	Clock *clock.Fake
	Store *pendingrequestrepo.Store
}

func start(t *testing.T) *harness {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "pendingrequest.db"))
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
	return &harness{DB: db, Clock: fake, Store: pendingrequestrepo.NewStore(db)}
}

// seedRequest 直插一条请求行：计数只认 status 与会话/属主条件，其余
// 字段给最小合法值（Content 允许 NULL，不加密）。
func (h *harness) seedRequest(t *testing.T, userID, sessionID, status string) model.Request {
	t.Helper()
	now := h.Clock.Now()
	req := model.Request{
		ID: newID(), UserID: userID, ClaudeSessionID: sessionID,
		Kind: model.RequestKindPermission, Status: status,
		HookEvent: model.HookEventPermissionRequest,
		ToolName:  "Bash", Summary: "npm test",
		WaitUntil: &now, CreatedAt: now,
	}
	require.NoError(t, h.DB.Create(&req).Error)
	return req
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// TestCountPendingBySessions 计数契约：全数、归零、属主隔离与多会话
// 一次查询。
func TestCountPendingBySessions(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	// 会话 A：两条 pending + 一条已决策（done 不计）；会话 B：没有请求。
	sessA := newID()
	h.seedRequest(t, "user-a", sessA, model.RequestStatusPending)
	h.seedRequest(t, "user-a", sessA, model.RequestStatusPending)
	h.seedRequest(t, "user-a", sessA, model.RequestStatusDenied)
	sessB := newID()

	counts, err := h.Store.CountPendingBySessions(ctx, "user-a", []string{sessA, sessB})
	require.NoError(t, err)
	assert.Equal(t, int64(2), counts[sessA], "多条 pending 全数，终态不计")
	_, ok := counts[sessB]
	assert.False(t, ok, "没有 pending 的会话不在 map 里，调用方按 0 处理")

	// 决策掉一条：计数跟着降。
	decided := h.seedRequest(t, "user-a", sessA, model.RequestStatusPending)
	require.NoError(t, h.DB.Model(&model.Request{}).Where("id = ?", decided.ID).
		Update("status", model.RequestStatusDenied).Error)
	counts, err = h.Store.CountPendingBySessions(ctx, "user-a", []string{sessA})
	require.NoError(t, err)
	assert.Equal(t, int64(2), counts[sessA], "只数仍 pending 的行")

	// 属主隔离：别人的 pending 不串进 user-a 的任何计数。
	h.seedRequest(t, "user-b", sessA, model.RequestStatusPending)
	counts, err = h.Store.CountPendingBySessions(ctx, "user-a", []string{sessA})
	require.NoError(t, err)
	assert.Equal(t, int64(2), counts[sessA], "别人的请求不计入")

	// 查一个没有请求的会话：空 map，不发错误。
	counts, err = h.Store.CountPendingBySessions(ctx, "user-a", []string{newID()})
	require.NoError(t, err)
	assert.Empty(t, counts)

	// ids 为空：不发查询，返回空 map。
	counts, err = h.Store.CountPendingBySessions(ctx, "user-a", nil)
	require.NoError(t, err)
	assert.Empty(t, counts)
}

// TestHasPendingBySession 既有存在性查询的属主条件不被计数改动影响。
func TestHasPendingBySession(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	sess := newID()

	// 没有 pending：false。
	has, err := h.Store.HasPendingBySession(ctx, "user-a", sess)
	require.NoError(t, err)
	assert.False(t, has)

	h.seedRequest(t, "user-a", sess, model.RequestStatusPending)
	has, err = h.Store.HasPendingBySession(ctx, "user-a", sess)
	require.NoError(t, err)
	assert.True(t, has, "有 pending 就是 true")

	// 别人的 pending 不算。
	h.seedRequest(t, "user-b", sess, model.RequestStatusPending)
	has, err = h.Store.HasPendingBySession(ctx, "user-a", sess)
	require.NoError(t, err)
	assert.True(t, has, "别人的请求不改变本属主的存在性判定")
}
