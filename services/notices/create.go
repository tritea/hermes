// create.go：一轮工作结束的提醒创建（system-design 3.3 其它分支第 1 步）。
package notices

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
	"git.podcode.net/podcode/hermes/pkg/realtime"
)

// TurnFinishedInput 是创建一轮工作结束提醒的全部输入：标题取项目名
// （没有项目名用固定文案），正文取 Claude 的最后一条回复并截断。
// NotBefore 是通知行的最早发出时刻；nil 表示立即（非值守路径）。
type TurnFinishedInput struct {
	UserID               string
	ClaudeSessionID      string
	ProjectName          string
	LastAssistantMessage string
	NotBefore            *time.Time
}

// CreateTurnFinished 创建一条 turn_finished 提醒（system-design 3.3）：
// 构造（标题按项目名、正文截断到 4000 字符）→ 提醒行与 notice.created
// 事件原子生效（services/userfeed 的协作契约）→ 提交后发布总线（长轮询
// 与其它等待方被唤醒）。纯创建，不做通知分发——出站接缝随票 13 消费
// notice 行与事件，本包只落行与事件（接缝注释：notification_outbox 的
// 写入不在这里，票 13 的分发器从这里拿到 notice 的 kind/ref_id）。
func (s *Service) CreateTurnFinished(ctx context.Context, in TurnFinishedInput) (*model.Notice, error) {
	now := s.clock.Now()
	row := model.BuildTurnFinishedNotice(newNoticeID(), in.UserID, in.ClaudeSessionID,
		in.ProjectName, in.LastAssistantMessage, now)
	// 提醒行、created 事件与通知出站行原子生效（票 13 接缝：分发器从
	// 出站表拿到 kind/ref_id，发送时重读提醒标题）；本方法开启事务时
	// 提交后发布总线。入队失败让创建失败：turns 的提醒分支按“降级放行”
	// 处理，宁可不提醒也不留下没有通知的提醒行。
	ownsTx := !dbtx.HasTx(ctx)
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.store.CreateNotice(ctx, &row); err != nil {
			return err
		}
		if _, err := s.feed.Append(ctx, in.UserID, model.UserEventNoticeCreated, row.ID, noticeSummaryPayload(row)); err != nil {
			return err
		}
		if s.notifications != nil {
			notBefore := now
			if in.NotBefore != nil {
				notBefore = *in.NotBefore
			}
			return s.notifications.EnqueueNoticeNotificationAt(ctx, in.UserID, row.ID, notBefore)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create turn-finished notice: %w", err)
	}
	if ownsTx && s.bus != nil {
		s.bus.Publish(in.UserID, realtime.Event{Type: realtime.EventNoticeCreated, RefID: row.ID})
	}
	return &row, nil
}

// noticeSummaryPayload 拼提醒摘要视图载荷：与事件流契约一致（不含加密
// 字段），REST 列表不经过这里。
func noticeSummaryPayload(n model.Notice) map[string]any {
	raw, err := json.Marshal(model.NoticeSummaryOf(n))
	if err != nil {
		// 视图全是可序列化字段，编不出错；真发生了也退回最小载荷。
		return map[string]any{"id": n.ID, "kind": n.Kind}
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return map[string]any{"id": n.ID, "kind": n.Kind}
	}
	return payload
}
