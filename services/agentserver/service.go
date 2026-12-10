// 连接处理与同 IP 未认证会计（票 01）：BeginUnauth 是传输层升级前必须
// 拿到的名额；HandleConnection 跑首帧认证与认证后的帧循环。
package agentserver

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"git.podcode.net/podcode/hermes/pkg/clock"
)

// Config 是构造参数。Clock、Tokens、Store、Feed、Tx 必填；Log 允许为 nil
// （用 slog.Default()）。AuthTimeout 与 MaxUnauthPerIP 遵循 ADR-0013 默认
// （30 秒、5 条），非正数回默认——测试注入更小的值。Sessions 与 States
// 是票 02 指令通道的会话行依赖；Permissions 是票 03 权限转发的请求审批域
// 桥接；缺省（nil）时对应业务处理报错、入站帧忽略——只有最小装配的单元
// 测试会缺省，生产装配恒有。
type Config struct {
	Clock          clock.Clock
	Tokens         AgentTokenVerifier
	Store          MessageStore
	Feed           FeedAppender
	Tx             Transactor
	Log            *slog.Logger
	AuthTimeout    time.Duration
	MaxUnauthPerIP int
	Sessions       AgentSessionReader
	States         SessionStateWriter
	Permissions    PermissionAwaiter
}

// Service 是代理通道域服务：连接注册表、同 IP 未认证会计与连接处理。
type Service struct {
	clock       clock.Clock
	tokens      AgentTokenVerifier
	store       MessageStore
	feed        FeedAppender
	tx          Transactor
	log         *slog.Logger
	authTimeout time.Duration
	maxUnauth   int
	registry    *Registry
	// sessions/states 是指令通道的会话行读取与状态写入（票 02）。
	sessions AgentSessionReader
	states   SessionStateWriter
	// permissions 是请求审批域的桥接（票 03）：permission.request 落请求行
	// 并等待决策；nil 时权限帧按未知帧处理。
	permissions PermissionAwaiter
	// pendingDecisions 是各 Token 离线期间排队的决策回执（票 03）：下发
	// 失败进队，重连登记（online 回调）时冲掉——回执不能丢（丢了 claude
	// 挂死在 can_use_tool 上）。
	pendingMu        sync.Mutex
	pendingDecisions map[string][]Frame
	// announced 是各 Token 当前连接上报的白名单（票 02，announce.go）：
	// 连接级生命周期，下线即清除。
	annMu     sync.Mutex
	announced map[string]AnnouncedWhitelist
	// unauth 是同 IP 未认证连接的计数（ADR-0013：上限 5）。只计“已升级
	// 未认证”的连接：认证后的连接不占未认证名额，对端断开即释放。
	unauth   map[string]int
	unauthMu sync.Mutex
}

// New 按配置构造服务。AuthTimeout/MaxUnauthPerIP 非正数时取默认值。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	authTimeout := cfg.AuthTimeout
	if authTimeout <= 0 {
		authTimeout = DefaultAuthTimeout
	}
	maxUnauth := cfg.MaxUnauthPerIP
	// 下线回调：清除白名单登记 + 把该 Token 名下未结束的会话标记结束
	// （“代理重启后 web 显示离线”，票 02 验收）。代理重连后会重新上报
	// 白名单与会话状态，最终一致；连接抖动的瞬间误标会被重连上报纠正。
	svc := &Service{
		clock:            cfg.Clock,
		tokens:           cfg.Tokens,
		store:            cfg.Store,
		feed:             cfg.Feed,
		tx:               cfg.Tx,
		log:              cfg.Log,
		authTimeout:      authTimeout,
		maxUnauth:        maxUnauth,
		sessions:         cfg.Sessions,
		states:           cfg.States,
		permissions:      cfg.Permissions,
		registry:         newRegistry(),
		pendingDecisions: map[string][]Frame{},
		announced:        map[string]AnnouncedWhitelist{},
		unauth:           map[string]int{},
	}
	svc.registry.SetOfflineHook(svc.onOffline)
	// 票 03：重连登记时补投离线期间排队的决策回执（断联兜底的另一半）。
	svc.registry.SetOnlineHook(svc.flushPendingDecisions)
	return svc
}

// onOffline 在一条连接下线时跑：清白名单登记，并把该 Token 名下未结束的
// 会话标记结束。States 缺省（最小装配）时只清登记。
func (s *Service) onOffline(tokenID string) {
	s.clearAnnounced(tokenID)
	if s.states != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := s.states.EndActiveSessionsByToken(ctx, tokenID, s.clock.Now()); err != nil {
			s.log.Warn("failed to end active agent sessions on offline",
				"token_id", tokenID, "err", err)
		}
	}
}

// Registry 暴露连接注册表：传输层与后续工单经它查询在线代理、下发指令帧。
func (s *Service) Registry() *Registry { return s.registry }

// Online 报告某个 token 是否有在线代理连接。
func (s *Service) Online(tokenID string) bool {
	return s.registry.Online(tokenID)
}

// Send 向在线代理下发一帧；离线时返回 false（调用方决定重试或放弃）。
func (s *Service) Send(tokenID string, frame Frame) bool {
	return s.registry.Send(tokenID, frame)
}

// BeginUnauth 取一个未认证名额：超过该 IP 上限时返回 nil（传输层收到 nil
// 就拒绝升级）；否则返回释放名额的函数，重复调用安全（幂等释放一次）。
func (s *Service) BeginUnauth(ip string) func() {
	s.unauthMu.Lock()
	if s.unauth[ip] >= s.maxUnauth {
		s.unauthMu.Unlock()
		return nil
	}
	s.unauth[ip]++
	s.unauthMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.unauthMu.Lock()
			s.unauth[ip]--
			if s.unauth[ip] <= 0 {
				delete(s.unauth, ip)
			}
			s.unauthMu.Unlock()
		})
	}
}
