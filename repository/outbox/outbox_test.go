// 出站表仓储用例：真 SQLite 临时库，逐个方法过一遍语义（入队、到期
// 选取、终态写回的守卫、节流计数、保留期删除）。
package outbox

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/repository/cleanup"
)

func newDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := db.AutoMigrate(&model.NotificationOutbox{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return db
}

func row(id, channel string, notBefore time.Time) model.NotificationOutbox {
	return model.NotificationOutbox{
		ID: id, UserID: "u-1", Channel: channel, Kind: model.OutboxKindRequestPending,
		RefType: model.OutboxRefTypeRequest, RefID: "r-1",
		NotBefore: notBefore, Status: model.OutboxStatusPending, CreatedAt: notBefore,
	}
}

func TestOutboxStore_Lifecycle(t *testing.T) {
	db := newDB(t)
	s := NewStore(db)
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)

	if err := s.Enqueue(ctx, []model.NotificationOutbox{row("a", model.OutboxChannelEmail, now.Add(-time.Minute)), row("b", model.OutboxChannelPush, now.Add(time.Minute))}); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	due, err := s.ListDue(ctx, now, 10)
	if err != nil || len(due) != 1 || due[0].ID != "a" {
		t.Fatalf("只有到期的行入选: %v %v", due, err)
	}

	// sent 写回带 pending 守卫：再标一次不生效。
	ok, err := s.MarkSent(ctx, "a", now)
	if err != nil || !ok {
		t.Fatalf("标 sent 失败: %v %v", ok, err)
	}
	if ok, _ := s.MarkSent(ctx, "a", now); ok {
		t.Fatalf("已 sent 的行不应再次写回")
	}
	n, err := s.CountSentSince(ctx, "u-1", model.OutboxChannelEmail, now.Add(-time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("节流计数应为一: %d %v", n, err)
	}

	// cancelled 守卫同上；终态不因 MarkCancelled 翻转。
	if ok, _ := s.MarkCancelled(ctx, "a", "x"); ok {
		t.Fatalf("终态行不应可取消")
	}

	// 失败：attempts 累计到上限转 failed，未到上限保持 pending 并后移。
	if err := s.MarkSendFailed(ctx, "b", strings.Repeat("x", 1200), 3, now.Add(time.Minute)); err != nil {
		t.Fatalf("记失败失败: %v", err)
	}
	var b model.NotificationOutbox
	if err := db.Where("id = ?", "b").First(&b).Error; err != nil {
		t.Fatalf("读行失败: %v", err)
	}
	if b.Attempts != 1 || b.Status != model.OutboxStatusPending || len(b.LastError) != 1000 {
		t.Fatalf("第一次失败应 pending 且错误截断: %+v", b)
	}
	if err := s.MarkSendFailed(ctx, "b", "boom", 3, now); err != nil {
		t.Fatalf("记失败失败: %v", err)
	}
	if err := s.MarkSendFailed(ctx, "b", "boom", 3, now); err != nil {
		t.Fatalf("记失败失败: %v", err)
	}
	if err := db.Where("id = ?", "b").First(&b).Error; err != nil {
		t.Fatalf("读行失败: %v", err)
	}
	if b.Status != model.OutboxStatusFailed || b.Attempts != 3 {
		t.Fatalf("三次失败应转 failed: %+v", b)
	}

	// 保留期：只清终态行（repository/cleanup 的删除）。
	cleanup := cleanup.NewStore(db)
	if n, err := cleanup.DeleteFinishedNotificationsBefore(ctx, now.Add(time.Hour)); err != nil || n != 2 {
		t.Fatalf("终态行应被清理: %d %v", n, err)
	}
	var left int64
	db.Model(&model.NotificationOutbox{}).Count(&left)
	if left != 0 {
		t.Fatalf("表应清空: %d", left)
	}
}

func TestOutboxStore_NextDueAt(t *testing.T) {
	db := newDB(t)
	s := NewStore(db)
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)
	if next, err := s.NextDueAt(ctx, now); err != nil || next != nil {
		t.Fatalf("空表无到期: %v %v", next, err)
	}
	if err := s.Enqueue(ctx, []model.NotificationOutbox{row("a", "email", now.Add(3*time.Minute)), row("b", "push", now.Add(time.Minute))}); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	next, err := s.NextDueAt(ctx, now)
	if err != nil || next == nil || !next.Equal(now.Add(time.Minute)) {
		t.Fatalf("最近的到期时刻应是 b: %v %v", next, err)
	}
}
