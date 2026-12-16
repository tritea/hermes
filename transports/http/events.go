// 事件流接口（api.md 第 9 节）：GET /events 长轮询，按用户游标增量
// 交付新事件。没有新事件时最多挂 wait 秒（上限 25 秒）返回原游标；
// 每个用户最多同时挂 3 个长轮询，超出的立即返回空列表。
// 等待用 tech-patterns 4.11 的双检：先查库，订阅后再查一次，然后等
// 唤醒或超时，杜绝两次操作之间的事件被漏掉。
// 票 07 的透传旁路：bus-only 的 agent.delta（实时流式增量，不落
// user_events、不占事件 seq）经总线订阅直达等待中的长轮询，事件条目
// 不带 seq（前端不做 seq 去重），游标不推进。
package http

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/services"
)

// 长轮询的参数边界（api.md 第 9 节、system-design 第 6 节）。
const (
	// DefaultPollWait 是 wait 缺省时的挂起时长。
	DefaultPollWait = 25 * time.Second
	// MaxPollWait 是 wait 的上限。
	MaxPollWait = 25 * time.Second
	// PollEventLimit 是单次查询最多返回的事件条数（tech-patterns 4.11）。
	PollEventLimit = 200
	// MaxPollsPerUser 是每个用户同时挂起的长轮询上限。
	MaxPollsPerUser = 3
)

// EventFeed 是事件流读取能力，由 services/userfeed.Service 实现。
// 接口定义在使用它的本包里。
type EventFeed interface {
	Since(ctx context.Context, userID string, cursor int64, limit int) ([]model.UserEvent, error)
}

// WakeWaiter 是事件唤醒的订阅能力：写入方提交后，等待中的轮询经它
// 收到信号立即醒来重查库。由 services/userfeed.Service（内置枢纽）或
// pkg/realtime 的事件总线实现；为 nil 时退化为只靠超时再查。
type WakeWaiter interface {
	Subscribe(userID string) (<-chan struct{}, func())
}

// pollGate 是并发长轮询的进程内闸门：每用户最多同时挂 3 个。
type pollGate struct {
	mu     sync.Mutex
	active map[string]int
}

// newPollGate 返回空闸门。
func newPollGate() *pollGate {
	return &pollGate{active: make(map[string]int)}
}

// acquire 占一个挂起名额；超出上限返回 ok=false。release 幂等。
func (g *pollGate) acquire(userID string) (release func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active[userID] >= MaxPollsPerUser {
		return nil, false
	}
	g.active[userID]++
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.active[userID]--
		})
	}, true
}

// registerEventRoutes 挂事件流接口：requireAuth 通过后从上下文取属主。
func registerEventRoutes(api gin.IRouter, deps Deps) {
	h := &eventHandlers{feed: deps.Events, wake: deps.Wake, realtime: deps.Realtime,
		clock: deps.Clock, log: deps.Log, gate: newPollGate()}
	g := api.Group("", requireAuth(deps), requireStepUpGate(deps))
	g.GET("/events", h.events)
}

type eventHandlers struct {
	feed EventFeed
	wake WakeWaiter
	// realtime 是进程内事件总线（票 07）：agent.delta 的透传订阅端。
	// nil（未装配总线）时透传旁路关闭，长轮询只走既有的存储+唤醒路径。
	realtime *realtime.Bus
	clock    clock.Clock
	log      *slog.Logger
	gate     *pollGate
}

// events 长轮询属主的事件流。
//
// @Summary     事件流长轮询
// @Description 按用户游标增量返回新事件。有新事件立即返回；没有就最多挂 wait 秒（上限 25 秒，缺省 25 秒）返回空列表和原游标。每个用户最多同时挂 3 个长轮询，超出的请求立即返回空列表。游标是上次回应里的 cursor，首次为 0（api.md 第 9 节）。
// @Tags        事件流
// @Produce     json
// @Security    BearerAuth
// @Param       cursor query    integer false "上次拿到的 seq，首次为 0"
// @Param       wait   query    integer false "没有事件时最多等待的秒数，上限 25，缺省 25"
// @Success     200    {object} httpx.Envelope{data=http.EventsPage}
// @Failure     400    {object} httpx.Envelope "validation_failed：cursor 或 wait 不合法"
// @Failure     401    {object} httpx.Envelope "unauthorized：请先登录"
// @Failure     403    {object} httpx.Envelope "forbidden：API Token 只能上报 hook 事件"
// @Router      /api/v1/events [get]
func (h *eventHandlers) events(c *gin.Context) {
	cursor, wait, ok := parsePollParams(c, h.log)
	if !ok {
		return
	}
	userID := userIDOf(c)
	// 闸门在最前面：第 4 个并发长轮询不查询、不挂起，立即返回空列表。
	release, admitted := h.gate.acquire(userID)
	if !admitted {
		httpx.OK(c, http.StatusOK, eventsPayload(nil, nil, cursor, h.clock.Now()))
		return
	}
	defer release()

	evs, deltas, last, err := h.waitEvents(c.Request.Context(), userID, cursor, wait)
	switch {
	case c.Request.Context().Err() != nil:
		return // 对端已断开：没有回应可写（system-design 2.1 client_gone 的对偶）
	case err != nil:
		writeServiceError(c, h.log, err)
	default:
		httpx.OK(c, http.StatusOK, eventsPayload(evs, deltas, last, h.clock.Now()))
	}
}

// waitEvents 是长轮询主体（tech-patterns 4.11 的双检）：查库 → 订阅 →
// 再查库 → 等唤醒或超时。等待计时经 Clock 取（testing.md 第 2 节），
// 测试里的假时钟推进就能触发超时。
// 票 07 的透传旁路：订阅总线后，bus-only 的 agent.delta 到达即返回
// （增量是易失信号，不重放——断线窗口里的 delta 由终稿补全）。返回值
// 里的 deltas 是本次窗口内收到的透传事件（已过滤出 agent.delta）。
func (h *eventHandlers) waitEvents(ctx context.Context, userID string, cursor int64, wait time.Duration) ([]model.UserEvent, []realtime.Event, int64, error) {
	query := func() ([]model.UserEvent, error) {
		return h.feed.Since(ctx, userID, cursor, PollEventLimit)
	}
	// 订阅先行于首次查询之后的每一步：总线通道在等待分支里才消费，先
	// 订阅才能兜住“查询与订阅之间”到达的 delta（与双检同一道理）。
	var deltaCh <-chan realtime.Event
	if h.realtime != nil {
		sub := h.realtime.Subscribe(userID)
		defer sub.Close()
		deltaCh = sub.C
	}
	evs, err := query() // 1. 先查库
	if err != nil || len(evs) > 0 {
		return evs, drainAgentDeltas(deltaCh), lastSeq(evs, cursor), err
	}
	var wake <-chan struct{}
	if h.wake != nil {
		ch, cancel := h.wake.Subscribe(userID)
		defer cancel()
		wake = ch
		if evs, err = query(); err != nil || len(evs) > 0 { // 2. 订阅后再查一次，堵住两次操作之间的事件
			return evs, drainAgentDeltas(deltaCh), lastSeq(evs, cursor), err
		}
	}
	if wait <= 0 {
		return nil, drainAgentDeltas(deltaCh), cursor, nil // wait=0：最多等 0 秒，不挂起直接回原游标
	}
	select {
	case <-wake: // 3. 被唤醒：再查库（窗口里攒到的 delta 一并交付）
		evs, err := query()
		return evs, drainAgentDeltas(deltaCh), lastSeq(evs, cursor), err
	case ev := <-deltaCh: // 4. 总线事件到达：agent.delta 立即交付（≤300ms 量级）
		drained := drainAgentDeltas(deltaCh)
		// WHY 过滤：总线上还有其他定位型事件（它们有权威行可重读，且已经
		// 体现在存储事件里）——只有 bus-only 的 agent.delta 进透传条目。
		var deltas []realtime.Event
		if ev.Type == realtime.EventAgentDelta {
			deltas = append(deltas, ev)
		}
		deltas = append(deltas, drained...)
		// WHY 再查一次库：唤醒事件与终稿 append 常在同一瞬（代理合帧后
		// 紧跟 append），终稿可能已落库——同一回应里一并带上，前端
		// “终稿到达清空流式气泡”的替换不必等下一轮轮询。
		evs, err := query()
		return evs, deltas, lastSeq(evs, cursor), err
	case <-h.clock.After(wait): // 5. 超时：空列表 + 原游标
		return nil, drainAgentDeltas(deltaCh), cursor, nil
	case <-ctx.Done():
		return nil, drainAgentDeltas(deltaCh), cursor, ctx.Err()
	}
}

// drainAgentDeltas 非阻塞排干通道里积压的 agent.delta（其他总线事件只当
// 唤醒信号，不透传）。nil 通道走 default，返回 nil。
func drainAgentDeltas(ch <-chan realtime.Event) []realtime.Event {
	var out []realtime.Event
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return out
			}
			if ev.Type == realtime.EventAgentDelta {
				out = append(out, ev)
			}
		default:
			return out
		}
	}
}

// parsePollParams 解析并校验 cursor 与 wait（api.md 第 9 节）：cursor 缺省 0，
// 必须是不小于 0 的整数；wait 缺省 25 秒，必须是 0 到 25 的整数，大于 25
// 收敛到 25。不合法时写出 validation_failed 并返回 false。
func parsePollParams(c *gin.Context, log *slog.Logger) (cursor int64, wait time.Duration, ok bool) {
	if raw := c.Query("cursor"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			writeServiceError(c, log,
				services.ValidationError([]model.FieldIssue{{Field: "cursor", Rule: "non_negative_integer"}}))
			return 0, 0, false
		}
		cursor = parsed
	}
	raw := c.Query("wait")
	if raw == "" {
		return cursor, DefaultPollWait, true
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < 0 {
		writeServiceError(c, log,
			services.ValidationError([]model.FieldIssue{{Field: "wait", Rule: "non_negative_integer"}}))
		return 0, 0, false
	}
	wait = time.Duration(seconds) * time.Second
	if wait > MaxPollWait {
		wait = MaxPollWait
	}
	return cursor, wait, true
}

// lastSeq 返回事件列表里最后一条的 seq；没有事件返回原游标。
func lastSeq(evs []model.UserEvent, fallback int64) int64 {
	if len(evs) == 0 {
		return fallback
	}
	return evs[len(evs)-1].Seq
}

// eventsPayload 拼 api.md 第 9 节的回应：事件列表与新游标。deltas 是
// bus-only 的 agent.delta 透传条目（票 07）：不带 seq（前端不做 seq 去重）、
// 不推进游标，排在存储事件之后。
func eventsPayload(evs []model.UserEvent, deltas []realtime.Event, cursor int64, now time.Time) gin.H {
	items := make([]gin.H, 0, len(evs)+len(deltas))
	for _, ev := range evs {
		items = append(items, gin.H{
			"seq":        ev.Seq,
			"type":       ev.Type,
			"ref_id":     ev.RefID,
			"payload":    ev.Payload,
			"created_at": ev.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	for _, d := range deltas {
		payload := d.Payload
		if payload == nil {
			payload = map[string]any{}
		}
		items = append(items, gin.H{
			"type":       d.Type,
			"ref_id":     d.RefID,
			"payload":    payload,
			"created_at": now.UTC().Format(time.RFC3339),
		})
	}
	return gin.H{"events": items, "cursor": cursor}
}
