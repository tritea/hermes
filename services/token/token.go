// Package token 负责 API Token 域的业务：创建（明文只显示一次）、列表
// （永远没有明文）、撤销，以及 hook-config 模板（api.md 第 6 节）。
// 另导出 hook 鉴权助手 VerifyHookToken，供工单 06 的 hook 接收接口复用：
// 按前缀区分的规则见 api.md 第 3 节，hermes_ 凭证只能上报 hook 事件。
// 仓储接口在本包定义，由 repository/apitoken 实现；事务经 context 传播。
package token

import (
	"context"
	"log/slog"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
)

// Transactor 把事务经 context 传播给仓储，由 repository.TxRunner 实现。
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// AuditRecorder 是审计能力，由 services/audit.Recorder 实现。
type AuditRecorder interface {
	Record(ctx context.Context, entry model.AuditEntry) error
}

// TokenStore 是 API Token 的仓储能力，由 repository/apitoken.Store 实现。
// 全部方法都带属主条件或唯一业务键，没有裸主键直取（ADR-0006）。
type TokenStore interface {
	CreateAPIToken(ctx context.Context, tok *model.APIToken) error
	GetAPITokenByID(ctx context.Context, userID, tokenID string) (*model.APIToken, error)
	GetAPITokenByPublicID(ctx context.Context, publicID string) (*model.APIToken, error)
	ListAPITokensByUser(ctx context.Context, userID string) ([]model.APIToken, error)
	UpdateAPITokenPolicy(ctx context.Context, userID, tokenID string, patch model.APITokenPolicyPatch) (*model.APIToken, error)
	CountValidAPITokensByUser(ctx context.Context, userID string, at time.Time) (int64, error)
	RevokeAPITokenByID(ctx context.Context, userID, tokenID string, at time.Time) (bool, error)
	TouchAPITokenUsage(ctx context.Context, userID, tokenID string, at time.Time, ip string) error
}

// UserLookup 是属主状态读取：撤销守卫读额度上限，hook 鉴权确认用户
// 仍然有效（system-design 2.4）。由 repository/user.Store 实现。
type UserLookup interface {
	GetUserByID(ctx context.Context, userID string) (*model.User, error)
}

// SettingsReader 读属主设置：hook-config 的超时值按用户的等待窗口与
// 追问窗口计算（api.md 第 4 节）。由 repository/user.Store 实现。
type SettingsReader interface {
	GetSettingsByUserID(ctx context.Context, userID string) (*model.UserSettings, error)
}

// Config 是构造参数，全部必填（Log 允许为 nil，用 slog.Default()）。
type Config struct {
	Clock     clock.Clock
	PublicURL string // 对外访问地址，hook-config 模板里的 url 以它为前缀
	Tokens    TokenStore
	Users     UserLookup
	Settings  SettingsReader
	Audit     AuditRecorder
	Tx        Transactor
	// OnRevoked 是令牌成功撤销后的回调（票 68 审查第 7 条：清理该令牌的
	// 可续开扫描快照）。可选；由装配层晚绑定到 agentserver。
	OnRevoked func(tokenID string)
	Log       *slog.Logger
}

// Service 是 API Token 域服务。
type Service struct {
	clock     clock.Clock
	publicURL string
	tokens    TokenStore
	users     UserLookup
	settings  SettingsReader
	audit     AuditRecorder
	tx        Transactor
	onRevoked func(tokenID string)
	log       *slog.Logger
}

// New 按配置构造服务。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{
		clock:     cfg.Clock,
		publicURL: cfg.PublicURL,
		tokens:    cfg.Tokens,
		users:     cfg.Users,
		settings:  cfg.Settings,
		audit:     cfg.Audit,
		tx:        cfg.Tx,
		onRevoked: cfg.OnRevoked,
		log:       cfg.Log,
	}
}
