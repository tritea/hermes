// views.go：列表与详情的读路径（api.md 第 7 节）。
package requests

import (
	"context"
	"errors"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// requestsDefaultLimit 是分页参数缺省时的每页条数（传输层也有自己的
// 默认与上限，这里是服务层的兜底）。
const requestsDefaultLimit = 20

// ListRequestViews 分页取属主的请求视图；onlyPending 对应 api.md 第 7 节
// 的 status=pending|all。
func (s *Service) ListRequestViews(ctx context.Context, userID string, onlyPending bool, page, limit int) ([]model.RequestView, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = requestsDefaultLimit
	}
	views, total, err := s.store.ListRequestViewsByUser(ctx, userID, onlyPending, page, limit)
	if err != nil {
		return nil, 0, err
	}
	for i := range views {
		s.attachChallenge(&views[i])
	}
	return views, total, nil
}

// GetRequestView 取属主的一条请求视图；非属主一律 404 not_found，
// 不泄露是否存在（api.md 第 2 节）。
func (s *Service) GetRequestView(ctx context.Context, userID, requestID string) (*model.RequestView, error) {
	view, err := s.store.GetRequestViewByID(ctx, userID, requestID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
		}
		return nil, err
	}
	s.attachChallenge(view)
	return view, nil
}

// attachChallenge 把内存里的代理挑战挂到读视图上（票 24）：只影响回应，
// 不改库；请求终态后挑战已被清走，视图自然回到 null。
func (s *Service) attachChallenge(view *model.RequestView) {
	ch, ok := s.AgentChallengeOf(view.Request.ID)
	if !ok {
		return
	}
	view.AgentChallenge = &model.RequestAgentChallenge{
		ProxyFP:     ch.ProxyFP,
		Risk:        ch.Risk,
		RiskReasons: append([]string(nil), ch.RiskReasons...),
		ToolUseID:   ch.ToolUseID,
		Nonce:       ch.Nonce,
		ExpiresAt:   ch.ExpiresAt,
		ProxySig:    ch.ProxySig,
	}
}
