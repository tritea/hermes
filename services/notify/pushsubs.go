// pushsubs.go：推送订阅的登记与撤销（api.md 第 10 节）。登记校验形态
// 后写库：同一 endpoint 重复登记是更新密钥；别人的 endpoint 拒绝（409）。
// 撤销幂等：endpoint 不存在或不属于该用户都不报错。
package notify

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/repository/push"
	"git.podcode.net/podcode/hermes/services"
)

// SubscribePush 登记一条推送订阅：形态校验在 transports 层做（400），
// 这里只管归属与写库。endpoint 被其它用户占用返回 409 conflict。
func (s *Service) SubscribePush(ctx context.Context, userID, endpoint, p256dh, auth string) error {
	now := s.clock.Now()
	sub := &model.PushSubscription{
		ID:        newOutboxID(),
		UserID:    userID,
		Endpoint:  endpoint,
		P256DH:    p256dh,
		Auth:      auth,
		CreatedAt: now,
	}
	_, err := s.pushSubs.UpsertSubscription(ctx, sub)
	if errors.Is(err, push.ErrEndpointTaken) {
		return services.NewError(409, model.CodeConflict, "订阅端点已被其它账号登记")
	}
	if err != nil {
		return fmt.Errorf("failed to subscribe push: %w", err)
	}
	return nil
}

// UnsubscribePush 撤销属主的一条订阅：幂等，删除 0 行也是成功
// （api.md 第 1 节：不泄露资源是否存在）。
func (s *Service) UnsubscribePush(ctx context.Context, userID, endpoint string) error {
	if _, err := s.pushSubs.DeleteSubscription(ctx, userID, endpoint); err != nil {
		return fmt.Errorf("failed to unsubscribe push: %w", err)
	}
	return nil
}
