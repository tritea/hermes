// 推送订阅仓储用例：真 SQLite 临时库。登记（新建/同用户更新/别人
// 冲突）、按 endpoint 撤销（幂等、属主条件）、发送名单、禁用。
package push

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
)

func newDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := db.AutoMigrate(&model.PushSubscription{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return db
}

func sub(id, userID, endpoint string) model.PushSubscription {
	return model.PushSubscription{
		ID: id, UserID: userID, Endpoint: endpoint,
		P256DH: "p256dh-" + id, Auth: "auth-" + id,
		CreatedAt: time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC),
	}
}

func TestPushStore_UpsertLifecycle(t *testing.T) {
	db := newDB(t)
	s := NewStore(db)
	ctx := context.Background()

	// 新建：回 true。
	first := sub("s-1", "u-1", "https://push.example/a")
	if created, err := s.UpsertSubscription(ctx, &first); err != nil || !created {
		t.Fatalf("新建应成功: %v %v", created, err)
	}
	// 同用户重复登记：更新，不新建。
	second := sub("s-2", "u-1", "https://push.example/a")
	second.P256DH = "rotated-key"
	if created, err := s.UpsertSubscription(ctx, &second); err != nil || created {
		t.Fatalf("同 endpoint 应按更新处理: %v %v", created, err)
	}
	var row model.PushSubscription
	if err := db.Where("endpoint = ?", "https://push.example/a").First(&row).Error; err != nil {
		t.Fatalf("读行失败: %v", err)
	}
	if row.ID != "s-1" || row.P256DH != "rotated-key" {
		t.Fatalf("更新应保留原行换密钥: %+v", row)
	}
	// 别人的 endpoint：冲突。
	other := sub("s-3", "u-2", "https://push.example/a")
	if _, err := s.UpsertSubscription(ctx, &other); !errors.Is(err, ErrEndpointTaken) {
		t.Fatalf("别人的 endpoint 应冲突: %v", err)
	}
}

func TestPushStore_DeleteAndList(t *testing.T) {
	db := newDB(t)
	s := NewStore(db)
	ctx := context.Background()
	for _, r := range []model.PushSubscription{sub("s-1", "u-1", "https://push.example/a"), sub("s-2", "u-1", "https://push.example/b"), sub("s-3", "u-2", "https://push.example/c")} {
		if _, err := s.UpsertSubscription(ctx, &r); err != nil {
			t.Fatalf("登记失败: %v", err)
		}
	}
	// 发送名单：只有属主未禁用的。
	subs, err := s.ListActiveSubscriptions(ctx, "u-1")
	if err != nil || len(subs) != 2 {
		t.Fatalf("属主应有两条可用订阅: %d %v", len(subs), err)
	}
	// 禁用后退出名单。
	if err := s.DisableSubscription(ctx, "https://push.example/a", time.Now()); err != nil {
		t.Fatalf("禁用失败: %v", err)
	}
	subs, _ = s.ListActiveSubscriptions(ctx, "u-1")
	if len(subs) != 1 || subs[0].Endpoint != "https://push.example/b" {
		t.Fatalf("禁用的订阅不应在名单: %+v", subs)
	}
	// 撤销：属主条件 + 幂等。
	if n, err := s.DeleteSubscription(ctx, "u-1", "https://push.example/b"); err != nil || n != 1 {
		t.Fatalf("撤销应删一行: %d %v", n, err)
	}
	if n, _ := s.DeleteSubscription(ctx, "u-1", "https://push.example/b"); n != 0 {
		t.Fatalf("再撤销应 0 行: %d", n)
	}
	if n, _ := s.DeleteSubscription(ctx, "u-1", "https://push.example/c"); n != 0 {
		t.Fatalf("别人的 endpoint 撤销应 0 行: %d", n)
	}
}
