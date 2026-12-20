// backfill.go 是票 68 审查第 3 条要求的按助手令牌补齐（取代早先“启动时
// 跑一轮 + 进程级一次”）：只在服务器启动路径（app.Build）注册回调，每个
// 助手令牌在本次进程里第一次上报非空允许文件夹后，在由应用生命周期派生的
// 独立协程里补一轮该助手的无链接本机主行；同一令牌再次上报不再补；空白名单
// 不补也不消耗这一次。admin CLI 等只调 BuildServices 的路径不注册。
// 幂等、失败只记日志；应用关闭（ctx 取消）时在途补及时收手。
package app

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"git.podcode.net/podcode/hermes/model"
	servicesagentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// followBackfillTimeout 是单个令牌一轮补齐的独立上限。
const followBackfillTimeout = 30 * time.Second

// followBackfillTrigger 按助手令牌记录“本次进程已补过”：每个令牌第一次
// 收到非空白名单上报后放行一轮；空白名单不补也不标记；之后同一令牌再次
// 上报不重复补；多台助手先后上报各自补各自的。
type followBackfillTrigger struct {
	whitelist func(tokenID string) ([]string, bool)
	run       func(tok model.APIToken)

	mu        sync.Mutex
	triggered map[string]bool
}

// OnAnnounce 是 agentserver.SetAnnounceHook 的回调（agentserver 在独立
// 协程里调用，不阻塞 announce 处理）。生产装配里 run 自身再起独立协程并
// 绑定应用生命周期 ctx；这里只做白名单判断与按令牌去重。
func (t *followBackfillTrigger) OnAnnounce(tok model.APIToken) {
	if t == nil || t.run == nil {
		return
	}
	if tok.ID == "" {
		return
	}
	if t.whitelist != nil {
		folders, ok := t.whitelist(tok.ID)
		if !ok || len(folders) == 0 {
			return // 白名单为空：不补，也不消耗该令牌的这一次
		}
	}
	t.mu.Lock()
	if t.triggered == nil {
		t.triggered = map[string]bool{}
	}
	if t.triggered[tok.ID] {
		t.mu.Unlock()
		return
	}
	t.triggered[tok.ID] = true
	t.mu.Unlock()
	t.run(tok)
}

// newFollowBackfillTrigger 构造服务器启动路径用的触发：白名单取
// agentserver 的 LastAnnounced，补齐在从应用生命周期派生的独立协程里跑。
func newFollowBackfillTrigger(parent context.Context, agents *servicesagentserver.Service, log *slog.Logger) *followBackfillTrigger {
	if agents == nil || parent == nil {
		return nil
	}
	return &followBackfillTrigger{
		whitelist: func(tokenID string) ([]string, bool) {
			ann, ok := agents.LastAnnounced(tokenID)
			if !ok {
				return nil, false
			}
			return ann.Folders, true
		},
		run: func(tok model.APIToken) {
			go runBackfillGuarded(parent, agents, tok, log)
		},
	}
}

// runBackfillGuarded 在独立协程里跑一轮该助手的补齐并吞掉恐慌（只记日志）。
func runBackfillGuarded(parent context.Context, agents *servicesagentserver.Service, tok model.APIToken, log *slog.Logger) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("follow backfill panicked", "token_id", tok.ID, "err", r)
		}
	}()
	ctx, cancel := context.WithTimeout(parent, followBackfillTimeout)
	defer cancel()
	processed := agents.BackfillFollowForToken(ctx, tok)
	log.Info("follow backfill finished",
		"token_id", tok.ID, "user_id", tok.UserID, "processed", processed)
}
