// Package app 是装配层：命令行和测试共用同一份装配（testing.md 第 2 节）。
// cmd/serve 与 testkit 都调用 Build，差别只在依赖里的时钟与渠道实现。
package app

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pressly/goose/v3"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/pkg/geoip"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/pkg/ratelimit"
	cleanupstore "git.podcode.net/podcode/hermes/repository/cleanup"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
	servicesnotify "git.podcode.net/podcode/hermes/services/notify"
	transportshttp "git.podcode.net/podcode/hermes/transports/http"
	"git.podcode.net/podcode/hermes/web"
)

// App 是装配完成的服务实例：路由、数据库句柄与迁移执行器。
type App struct {
	router   *gin.Engine
	sqlDB    *sql.DB
	services *Services
	// 后台清理循环（票 15）：stopBg 取消它的 context，bgDone 等它退出。
	stopBg func()
	bgDone chan struct{}
}

// Deps 是装配参数；nil 字段取生产默认值（真实时钟、SMTP 发信、默认日志）。
type Deps struct {
	Clock clock.Clock
	Log   *slog.Logger
	Mail  servicesaccount.MailSender // 测试注入记录型假渠道；nil 用配置的 SMTP
	Push  servicesnotify.PushSender  // 测试注入记录型假渠道；nil 用 pkg/webpush
	// GeoIP 测试注入内存解析器；nil 时按 auth.region_guard.geoip_db 构造
	// ip2region 解析器（票 25）。
	GeoIP geoip.Resolver
}

// Build 用给定的配置与数据库装配服务。db 由调用方打开：
// cmd 从配置打开，测试从 testkit 打开临时库。
func Build(cfg *config.Config, db *gorm.DB, deps Deps) (*App, error) {
	if deps.Clock == nil {
		deps.Clock = clock.NewSystem()
	}
	deps.Log = defaultLog(deps.Log)
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("failed to get sql.DB: %w", err)
	}
	provider, err := migrate.NewProvider(cfg.Database.Driver, sqlDB)
	if err != nil {
		return nil, err
	}
	services, err := BuildServices(cfg, db, deps)
	if err != nil {
		return nil, err
	}
	// 首次初始化（api.md 第 13 节）：未初始化时打印一次初始化码与配置页
	// 地址；已初始化时什么都不打印，之后也绝不打印。表还没迁移时跳过
	// （serve 会因迁移未最新而拒绝启动，readyz 用例走的就是这条路径）。
	if db.Migrator().HasTable(&model.User{}) {
		if code, codeErr := services.Setup.Code(context.Background()); codeErr != nil {
			deps.Log.Warn("failed to inspect setup state", "err", codeErr)
		} else if code != "" {
			deps.Log.Info(fmt.Sprintf("首次初始化：访问 %s/setup ，初始化码：%s",
				strings.TrimRight(cfg.Server.PublicURL, "/"), code))
		}
	}
	spaFS, err := web.Sub()
	if err != nil {
		return nil, fmt.Errorf("failed to open embedded frontend: %w", err)
	}
	router, err := transportshttp.NewRouter(transportshttp.Deps{
		Log:              deps.Log,
		Clock:            deps.Clock,
		SPA:              spaFS,
		TrustedProxies:   cfg.Server.TrustedProxies,
		DocsEnabled:      cfg.Server.DocsEnabled,
		Readiness:        &readiness{sqlDB: sqlDB, provider: provider},
		MaxHookBodyBytes: cfg.Hooks.MaxBodyBytes,
		Account:          services.Account,
		Auth:             services.Auth,
		Token:            services.Token,
		Ingest:           services.Ingest,
		Requests:         services.Requests,
		Instructions:     services.Instructions,
		Notices:          services.Notices,
		Settings:         services.Settings,
		Notify:           services.Notify,
		Admin:            services.Admin,
		Sessions:         services.Sessions,
		Agents:           services.Agents,
		Setup:            services.Setup,
		VAPIDPublicKey:   cfg.WebPush.VAPIDPublicKey,
		Events:           services.UserFeed,
		Wake:             newBusWake(services.Realtime),
		Realtime:         services.Realtime,
		// 票 23 C0：远程动作的每用户令牌桶（建会话/续开/发消息共享）。
		// RateLimitPerMinute <= 0 视为关闭（测试装配缺省关闭）。
		AgentRateLimit: newAgentRateLimiter(deps.Clock, cfg.Agent),
	})
	if err != nil {
		return nil, err
	}
	// 启动接缝（system-design 3.8 第 3 步）：把遗留的 pending 请求标为
	// abandoned——重启后持有它们的调用已不可能存在。失败只进日志，
	// 不挡启动（失败即退回；就绪探针会暴露数据库问题）。
	abandoned, err := services.Requests.MarkAbandonedOnBoot(context.Background())
	if err != nil {
		deps.Log.Warn("failed to mark abandoned requests on boot", "err", err)
	} else if abandoned > 0 {
		deps.Log.Info("marked abandoned requests on boot", "count", abandoned)
	}
	// 后台任务（system-design 3.8 第 4 步）：到期清理循环——保留期清理
	// 每小时一次，遗留 pending 的 abandoned 兜底每分钟一次。时间取装配
	// 的时钟：测试推进假时钟即可驱动。
	bgCtx, stopBg := context.WithCancel(context.Background())
	// 票 68 审查第 3 条：只在服务器启动路径注册按助手令牌的跟随补齐回调；
	// 协程用应用生命周期派生的 ctx（Close 时取消）。admin CLI 只调
	// BuildServices，不注册。
	if services.Agents != nil {
		if trigger := newFollowBackfillTrigger(bgCtx, services.Agents, deps.Log); trigger != nil {
			services.Agents.SetAnnounceHook(trigger.OnAnnounce)
		}
	}
	bgDone := make(chan struct{})
	janitor := newJanitor(deps.Clock, cleanupstore.NewStore(db), services.Requests, cfg.Retention, deps.Log)
	notifySvc := services.Notify
	go func() {
		defer close(bgDone)
		// 通知分发与到期清理共用退出通道：一个 goroutine 跑清理循环，
		// 一个跑通知分发（system-design 3.8 第 4 步“启动通知分发和到期
		// 清理”）。时间取装配的时钟：测试推进假时钟即可驱动。
		done := make(chan struct{})
		go func() {
			defer close(done)
			notifySvc.Run(bgCtx)
		}()
		janitor.Run(bgCtx)
		<-done // 等分发循环退出（ctx 已取消，立即返回）
	}()
	return &App{router: router, sqlDB: sqlDB, services: services,
		stopBg: stopBg, bgDone: bgDone}, nil
}

// Services 暴露装配好的业务服务集合：testkit 的断言缝用它拿服务实例
// （黑盒用例经生产路径写入事件并验证长轮询被唤醒）。cmd 不经过它。
func (a *App) Services() *Services { return a.services }

// Router 返回装配好的 gin 路由。
func (a *App) Router() *gin.Engine { return a.router }

// Close 先停后台清理循环（等它退出，最多 2 秒），再关闭数据库连接池。
// 退出路径的最后一步（architecture.md 第 6 节）。重复调用安全。
func (a *App) Close() error {
	if a.stopBg != nil {
		a.stopBg()
	}
	if a.bgDone != nil {
		select {
		case <-a.bgDone:
		case <-time.After(2 * time.Second):
		}
	}
	// 地区解析器的 searcher 池在应用关闭时释放（票 25）；失败不影响关库。
	if a.services != nil && a.services.Auth != nil {
		_ = a.services.Auth.Close()
	}
	if err := a.sqlDB.Close(); err != nil {
		return fmt.Errorf("failed to close database: %w", err)
	}
	return nil
}

// newAgentRateLimiter 构造远程动作的每用户限流器（票 23 C0）：速率
// rate_limit_per_minute、桶容量 rate_limit_burst（缺省取速率）；每分钟
// <= 0 视为关闭（返回 nil，中间件直通）。测试装配把速率设 0 即关闭。
func newAgentRateLimiter(clock clock.Clock, agent config.AgentConfig) *ratelimit.Limiter {
	if agent.RateLimitPerMinute <= 0 {
		return nil
	}
	return ratelimit.NewLimiterBurst(clock, agent.RateLimitPerMinute, time.Minute, agent.RateLimitBurst)
}

// readiness 实现 transports/http.Readiness：ping 数据库并确认迁移是最新。
// serve 的启动检查与 readyz 共用这一份逻辑（system-design 3.8）。
type readiness struct {
	sqlDB    *sql.DB
	provider *goose.Provider
}

// Ready 数据库可达且迁移是最新时返回 nil，否则返回带原因的错误。
func (r *readiness) Ready(ctx context.Context) error {
	if err := r.sqlDB.PingContext(ctx); err != nil {
		return fmt.Errorf("数据库不可达: %w", err)
	}
	return migrate.EnsureUpToDate(ctx, r.provider)
}
