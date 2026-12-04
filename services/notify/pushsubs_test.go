// 推送订阅登记用例（api.md 第 10 节的服务层语义）：同一用户重复登记
// 是更新（复用行）、别人的 endpoint 409、撤销幂等。
package notify

import (
	"context"
	"errors"
	"testing"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/repository/push"
)

func TestSubscribePush_NewAndConflict(t *testing.T) {
	h := newHarness(t)
	if err := h.svc.SubscribePush(context.Background(), testUser, "https://push.example/a", "p256dh-16-bytes", "auth-16-bytes"); err != nil {
		t.Fatalf("登记失败: %v", err)
	}
	if len(h.subs.upserted) != 1 || h.subs.upserted[0].Endpoint != "https://push.example/a" {
		t.Fatalf("新订阅应 upsert: %+v", h.subs.upserted)
	}
	// 登记行进 fake 表（仓储语义：行已在库里），同用户重复登记：更新（不报错）。
	h.subs.subs[testUser] = []model.PushSubscription{{
		ID: "s-1", UserID: testUser, Endpoint: "https://push.example/a", P256DH: "p", Auth: "a",
	}}
	if err := h.svc.SubscribePush(context.Background(), testUser, "https://push.example/a", "p256dh-new-16b", "auth-new-16bytes"); err != nil {
		t.Fatalf("重复登记应按更新处理: %v", err)
	}
	if len(h.subs.upserted) != 1 {
		t.Fatalf("同 endpoint 的重复登记不应新建行: %d", len(h.subs.upserted))
	}
	// 别人的 endpoint：409 conflict。
	h.subs.takenErr = push.ErrEndpointTaken
	err := h.svc.SubscribePush(context.Background(), "u-2", "https://push.example/a", "p256dh-16-bytes", "auth-16-bytes")
	var svcErr interface{ Error() string }
	if !errors.As(err, &svcErr) || !containsStr(err.Error(), "conflict") {
		t.Fatalf("别人的 endpoint 应 409 conflict: %v", err)
	}
	_ = model.CodeConflict
}

func TestUnsubscribePush_Idempotent(t *testing.T) {
	h := newHarness(t)
	h.subs.deleteN = 0 // endpoint 不存在：仍成功（不泄露存在性）
	if err := h.svc.UnsubscribePush(context.Background(), testUser, "https://push.example/absent"); err != nil {
		t.Fatalf("撤销失败: %v", err)
	}
	if len(h.subs.deleted) != 1 {
		t.Fatalf("应发起删除: %v", h.subs.deleted)
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
