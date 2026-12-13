package model

import "time"

// LoginSession 是一条登录记录（system-design 1.1 login_sessions）。
// 每次登录一行：承载 refresh token 的散列与所属登录族。
// 续期轮换落新行并带轮换原因吊销旧行，旧行保留供重放检测。
type LoginSession struct {
	ID           string     `gorm:"column:id;primaryKey;size:36"`
	UserID       string     `gorm:"column:user_id;size:36;not null"`
	FamilyID     string     `gorm:"column:family_id;size:36;not null"`
	RefreshHash  string     `gorm:"column:refresh_hash;size:64;not null"`
	UserAgent    string     `gorm:"column:user_agent;size:512;not null"`
	IP           string     `gorm:"column:ip;size:64;not null"`
	LastSeenAt   time.Time  `gorm:"column:last_seen_at;not null"`
	ExpiresAt    time.Time  `gorm:"column:expires_at;not null"`
	RevokedAt    *time.Time `gorm:"column:revoked_at"`
	RevokeReason string     `gorm:"column:revoke_reason;size:64;not null;default:''"`
	// StepUpVerifiedUntil 是这条登录通过邮箱安全验证后的解锁到期时间
	// （票 26）。解锁严格绑定当前登录：换设备/新登录/登出/到期即失效；
	// refresh 轮换落新行时原样带过去。
	StepUpVerifiedUntil *time.Time `gorm:"column:step_up_verified_until"`
	CreatedAt           time.Time  `gorm:"column:created_at;not null"`
}

// 吊销原因的封闭词汇：一次登录为什么下线。轮换作废旧的 refresh token，
// 重放检测下线整个登录族，改密码与重置密码按各自的范围下线，
// 停用用户时全部登录下线（system-design 2.4，票 14）。
const (
	SessionRevokeRotated        = "rotated"          // 续期轮换：旧 refresh token 作废
	SessionRevokeLogout         = "logout"           // 用户主动退出这一条登录
	SessionRevokeRevoked        = "revoked"          // 用户在登录列表里手动下线
	SessionRevokePasswordChange = "password_changed" // 修改密码：其它登录全部下线
	SessionRevokePasswordReset  = "password_reset"   // 重置密码：全部登录下线
	SessionRevokeRefreshReuse   = "refresh_reuse"    // 重放检测：整个登录族下线
	SessionRevokeUserDisabled   = "user_disabled"    // 管理员停用用户（票 14）
	// 异地登录验证通过：可信地区被替换，其他设备全部下线（票 25）。
	SessionRevokeRegionChanged = "region_changed"
)

// SessionSummary 是登录列表里的一条（api.md 第 5 节）：浏览器标识、IP、
// 登录时间、最近活跃，以及是否是调用方正在用的这一条。
type SessionSummary struct {
	ID         string
	UserAgent  string
	IP         string
	CreatedAt  time.Time
	LastSeenAt time.Time
	IsCurrent  bool
}

// IssuedLogin 是一次登录发行的结果：一对令牌加用户视图。
// verify-email 验证通过后直接登录，响应不带 expires_in（api.md 第 5 节），
// 登录接口另带 expires_in，由传输层按接口形态挑选字段。
type IssuedLogin struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int64 // Access Token 剩余秒数
	User         User
	Settings     UserSettings
}
