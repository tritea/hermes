// 连接处理与同 IP 未认证会计（票 01）：BeginUnauth 是传输层升级前必须
// 拿到的名额；HandleConnection 跑首帧认证与认证后的帧循环。
package agentserver

import (
	"log/slog"
	"sync"
	"time"

	"git.podcode.net/podcode/hermes/pkg/clock"
)

// Config 是构造参数。Clock、Tokens、Store、Feed、Tx 必填；Log 允许为 nil
// （用 slog.Default()）。AuthTimeout 与 MaxUnauthPerIP 遵循 ADR-0013 默认
// （30 秒、5 条），非正数回默认——测试注入更小的值。
type Config struct {
	Clock          clock.Clock
	Tokens         AgentTokenVerifier
	Store          MessageStore
	Feed           FeedAppender
	Tx             Transactor
	Log            *slog.Logger
	AuthTimeout    time.Duration
	MaxUnauthPerIP int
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
	if maxUnauth <= 0 {
		maxUnauth = DefaultMaxUnauthPerIP
	}
	return &Service{
		clock:       cfg.Clock,
		tokens:      cfg.Tokens,
		store:       cfg.Store,
		feed:        cfg.Feed,
		tx:          cfg.Tx,
		log:         cfg.Log,
		authTimeout: authTimeout,
		maxUnauth:   maxUnauth,
		registry:    newRegistry(),
		unauth:      map[string]int{},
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
