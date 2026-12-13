// Package http 是传输层：路由装配、中间件、REST 处理器、hook 接收、长轮询。
// 依赖规则：可以依赖 model、services、pkg，不依赖 repository 与数据库。
package http

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/httpx"
	"git.podcode.net/podcode/hermes/pkg/ratelimit"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
	servicesadmin "git.podcode.net/podcode/hermes/services/admin"
	servicesagentserver "git.podcode.net/podcode/hermes/services/agentserver"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
	servicesingest "git.podcode.net/podcode/hermes/services/ingest"
	servicesinstructions "git.podcode.net/podcode/hermes/services/instructions"
	servicesnotices "git.podcode.net/podcode/hermes/services/notices"
	servicesnotify "git.podcode.net/podcode/hermes/services/notify"
	servicesrequests "git.podcode.net/podcode/hermes/services/requests"
	servicessessions "git.podcode.net/podcode/hermes/services/sessions"
	servicessettings "git.podcode.net/podcode/hermes/services/settings"
	servicessetup "git.podcode.net/podcode/hermes/services/setup"
	servicestoken "git.podcode.net/podcode/hermes/services/token"

	_ "git.podcode.net/podcode/hermes/docs" // swag 生成的文档注册进 swag 库
)

// Readiness 是就绪探针依赖的能力：数据库可达且迁移是最新时返回 nil。
// 接口定义在使用它的本包里，由 internal/app 实现。
type Readiness interface {
	Ready(ctx context.Context) error
}

// Deps 是路由装配需要的全部依赖。
type Deps struct {
	Log              *slog.Logger
	Clock            clock.Clock
	SPA              fs.FS    // 前端构建产物（fs.Sub(web.Dist, "dist")）
	TrustedProxies   []string // 可信代理网段；空 = 不信任任何转发头
	DocsEnabled      bool     // 打开时挂 /swagger 文档 UI（默认关闭）
	Readiness        Readiness
	MaxHookBodyBytes int64                         // hook 接收接口的请求体上限；0 用默认 25 KiB
	Account          *servicesaccount.Service      // 账户域服务
	Auth             *servicesauth.Service         // 认证域服务
	Token            *servicestoken.Service        // API Token 域服务
	Ingest           *servicesingest.Service       // hook 接收（事件编排入口半边）
	Requests         *servicesrequests.Service     // 请求协调（状态机、等待窗口、决策）
	Instructions     *servicesinstructions.Service // 指令队列（入队、撤销、列表）
	Notices          *servicesnotices.Service      // 提醒域（列表、已读标记，票 11）
	Settings         *servicessettings.Service     // 用户设置（读取与部分更新，票 13）
	Notify           *servicesnotify.Service       // 通知域（推送订阅的登记与撤销，票 13）
	Admin            *servicesadmin.Service        // 管理域（用户列表、启停、额度、注册开关、审计、统计，票 14）
	Sessions         *servicessessions.Service     // 会话视图（列表、详情、事件时间线，票 14）
	Agents           *servicesagentserver.Service  // 代理通道（WS 端点、注册表，票 01）
	Setup            *servicessetup.Service        // 首次初始化（状态、提交，票 01）
	VAPIDPublicKey   string                        // 浏览器推送的 VAPID 公钥；空 = 推送未配置（vapid-key 404）
	Events           EventFeed                     // 事件流读取（services/userfeed.Service）
	Wake             WakeWaiter                    // 事件唤醒订阅（services/userfeed.Service 或 pkg/realtime 的事件总线）；nil 退化为只靠超时再查
	Realtime         *realtime.Bus                 // 进程内事件总线（票 07）：agent.delta 的透传订阅端；nil 时透传旁路关闭
	// AgentRateLimit 是远程动作的每用户限流器（票 23 C0）：建会话/续开/发
	// 消息三类入口共享；nil = 关闭（未配置，测试装配缺省关闭）。
	AgentRateLimit *ratelimit.Limiter
}

// NewRouter 装配路由：恢复 → 请求 ID → 访问日志；健康探针不带 /api/v1 前缀；
// /api/v1 组带 64 KiB 请求体上限并挂认证接口；未匹配的 /api/* 回 JSON 404，
// 其余交给单页应用。
func NewRouter(deps Deps) (*gin.Engine, error) {
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	gin.SetMode(gin.ReleaseMode)
	r := gin.New() // 不用 gin.Default()：它的日志不走 slog，访问日志自己写
	if err := r.SetTrustedProxies(deps.TrustedProxies); err != nil {
		return nil, err
	}
	r.Use(gin.Recovery(), securityHeaders(), requestID(), accessLog(deps.Log))

	r.GET("/healthz", handleHealthz)
	r.GET("/readyz", handleReadyz(deps.Log, deps.Readiness))

	api := r.Group("/api/v1", requestMeta(), bodyLimit(DefaultMaxBodyBytes))
	registerSetupRoutes(api, deps)
	registerAuthRoutes(api, deps)
	registerStepUpRoutes(api, deps)
	registerSessionRoutes(api, deps)
	registerTokenRoutes(api, deps)
	registerRequestRoutes(api, deps)
	registerInstructionRoutes(api, deps)
	registerNoticeRoutes(api, deps)
	registerSettingsRoutes(api, deps)
	registerPushRoutes(api, deps)
	registerEventRoutes(api, deps)
	registerClaudeSessionRoutes(api, deps)
	registerAdminRoutes(api, deps)
	registerAgentRoutes(api, deps)

	registerHookRoutes(r, deps)

	if deps.DocsEnabled {
		registerSwaggerRoutes(r)
	}

	r.NoRoute(noRoute(deps.SPA))
	return r, nil
}

// noRoute 先对 /api 前缀回 JSON 404（否则 API 的未知路径会落到 index.html），
// 其余交给单页应用。
func noRoute(spaFS fs.FS) gin.HandlerFunc {
	spaHandler := SPA(spaFS)
	return func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api") {
			httpx.Error(c, http.StatusNotFound, "not_found", "资源不存在，或不属于当前用户")
			return
		}
		spaHandler(c)
	}
}
