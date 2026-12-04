// Package admin 是管理员域的业务（api.md 第 11 节）：用户列表、启停
// （ADR-0005 的约束与停用级联）、额度调整、注册开关、审计查询与汇总
// 统计。管理员同时也是普通用户（ADR-0005）：这些接口只动“管理端”
// 能动的东西——属主级的数据操作（改状态、吊销登录与 Token、abandon
// 请求）全部复用既有属主路径，管理员不经过特殊通道。
//
// 依赖：model、pkg、services/requests 与 services/account（服务方向：
// admin ──▶ requests、admin ──▶ account，architecture.md 第 4 节）。
// 仓储接口在本包定义，由 repository/admin、repository/user、
// repository/apitoken 实现。
package admin

import (
	"context"
	"log/slog"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
)

// AdminStore 是管理端仓储能力，由 repository/admin.Store 实现。
type AdminStore interface {
	ListUserViews(ctx context.Context, f model.AdminUserFilter) ([]model.AdminUserView, int64, error)
	GetUserView(ctx context.Context, userID string) (*model.AdminUserView, error)
	GetStats(ctx context.Context) (model.AdminStats, error)
	GetSystemSetting(ctx context.Context, key string) (*model.SystemSetting, error)
	UpsertSystemSetting(ctx context.Context, setting *model.SystemSetting) error
}

// AuditReader 是审计的查询能力，由 repository/audit.Store 实现：
// 管理接口按动作过滤分页取全站的审计记录。
type AuditReader interface {
	List(ctx context.Context, action string, page, limit int) ([]model.AuditEntry, int64, error)
}

// UserStore 是管理端要用的用户仓储能力，由 repository/user.Store 实现
// （与 services/account 共用同一实现，不重复造数据访问）。
type UserStore interface {
	GetUserByID(ctx context.Context, userID string) (*model.User, error)
	GetUserByEmail(ctx context.Context, email string) (*model.User, error)
	SetUserStatusByID(ctx context.Context, userID, status string, now time.Time) error
	CountActiveAdmins(ctx context.Context) (int64, error)
	RevokeLoginSessionsOf(ctx context.Context, userID, keepSessionID, reason string, now time.Time) (int64, error)
	UpdateQuotaByID(ctx context.Context, userID string, patch model.QuotaPatch, now time.Time) error
}

// TokenRevoker 是 API Token 的吊销能力，由 repository/apitoken.Store 实现：
// 停用用户时一并收走其全部有效 Token（system-design 2.4）。
type TokenRevoker interface {
	RevokeValidAPITokensOf(ctx context.Context, userID string, at time.Time) (int64, error)
}

// HoldShedder 是停用收尾能力，由 services/requests.Service 实现：
// 该用户挂起的调用立即回空回应，请求转 abandoned（system-design 2.4）。
type HoldShedder interface {
	ShedForDisabledUser(ctx context.Context, userID string) (int, error)
}

// AuditRecorder 是审计能力，由 services/audit.Recorder 实现。
type AuditRecorder interface {
	Record(ctx context.Context, entry model.AuditEntry) error
}

// Transactor 把事务经 context 传播给仓储，由 repository.TxRunner 实现。
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// Config 是构造参数，全部必填（Log 允许为 nil，用 slog.Default()）。
type Config struct {
	Clock    clock.Clock
	Admins   AdminStore
	Audits   AuditReader
	Users    UserStore
	Tokens   TokenRevoker
	Requests HoldShedder
	Account  *servicesaccount.Service // 重置邮件复用找回流程（ADR-0005：管理员不经手令牌）
	Audit    AuditRecorder
	Tx       Transactor
	Log      *slog.Logger
}

// Service 是管理员域服务。
type Service struct {
	clock    clock.Clock
	admins   AdminStore
	audits   AuditReader
	users    UserStore
	tokens   TokenRevoker
	requests HoldShedder
	account  *servicesaccount.Service
	audit    AuditRecorder
	tx       Transactor
	log      *slog.Logger
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = defaultLog()
	}
	return &Service{
		clock:    cfg.Clock,
		admins:   cfg.Admins,
		audits:   cfg.Audits,
		users:    cfg.Users,
		tokens:   cfg.Tokens,
		requests: cfg.Requests,
		account:  cfg.Account,
		audit:    cfg.Audit,
		tx:       cfg.Tx,
		log:      cfg.Log,
	}
}

// defaultLog 兜底日志。
func defaultLog() *slog.Logger { return slog.Default() }
