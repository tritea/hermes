package model

import (
	"fmt"
	"strings"
	"time"
)

// 用户聚合（system-design 1.1、2.4）。gorm 标签只做列名映射，不引入任何依赖；
// 表结构由 migrations 里的版本快照负责（ADR-0003）。
type User struct {
	ID              string     `gorm:"column:id;primaryKey;size:36"`
	Email           string     `gorm:"column:email;size:255;not null"`
	PasswordHash    string     `gorm:"column:password_hash;size:255;not null"`
	Role            string     `gorm:"column:role;size:16;not null"`
	Status          string     `gorm:"column:status;size:16;not null"`
	EmailVerifiedAt *time.Time `gorm:"column:email_verified_at"`
	QuotaMaxTokens  *int       `gorm:"column:quota_max_tokens"`
	QuotaMaxHolds   *int       `gorm:"column:quota_max_holds"`
	// 高危操作二次验证的账号级锁定状态（票 26）：连续输错验证码达到上限
	// 后锁定一段时间，状态落在数据库里，重启服务也不会被清零。
	StepUpFailCount   int        `gorm:"column:step_up_fail_count;not null;default:0"`
	StepUpLockedUntil *time.Time `gorm:"column:step_up_locked_until"`
	// 异地登录地区守卫（票 25）：每个账号只保留一个可信地区（默认城市级），
	// 跨地区登录先过邮箱验证码；连续输错后锁定登录一段时间。状态全部
	// 落库，重启服务不会清零。
	TrustedRegion      string     `gorm:"column:trusted_region;size:128;not null;default:''"`
	TrustedRegionLabel string     `gorm:"column:trusted_region_label;size:128;not null;default:''"`
	RegionFailCount    int        `gorm:"column:region_fail_count;not null;default:0"`
	RegionLockedUntil  *time.Time `gorm:"column:region_locked_until"`
	CreatedAt          time.Time  `gorm:"column:created_at;not null"`
	UpdatedAt          time.Time  `gorm:"column:updated_at;not null"`
}

// 角色取值（system-design 1.1）。管理员同时也是普通用户（ADR-0005）。
const (
	UserRoleUser  = "user"
	UserRoleAdmin = "admin"
)

// 状态取值与状态机（system-design 2.4）：pending 验证通过后变 active，
// 管理员在 active 与 disabled 之间切换，disabled 不能登录。
const (
	UserStatusPending  = "pending"
	UserStatusActive   = "active"
	UserStatusDisabled = "disabled"
)

// 用户状态的有效取值，供入口校验。
var userStatuses = map[string]bool{
	UserStatusPending:  true,
	UserStatusActive:   true,
	UserStatusDisabled: true,
}

// IsValidUserStatus 报告给定的状态是否在封闭词汇内。
func IsValidUserStatus(status string) bool {
	return userStatuses[status]
}

// IsValidUserRole 报告给定的角色是否在封闭词汇内。
func IsValidUserRole(role string) bool {
	return role == UserRoleUser || role == UserRoleAdmin
}

// IsActivateable 报告用户是否允许从 pending 激活为 active：
// 只有待验证状态可以走验证激活这条路。
func (u User) IsActivateable() bool {
	return u.Status == UserStatusPending
}

// NormalizeEmail 归一化邮箱：去掉首尾空白并转小写。
// users.email 一律以小写存储（system-design 1.1）。
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// 邮箱的结构约束。总长与列宽一致，格式只做实用层面的检查。
const (
	emailMaxLength = 255
)

// ValidateEmail 校验归一化后的邮箱格式，返回问题列表；空列表表示合法。
// 规则是有恰好一个 @，本地与域名部分都非空且不含空白，域名至少带一个点。
func ValidateEmail(email string) []FieldIssue {
	var issues []FieldIssue
	if email == "" {
		return []FieldIssue{{Field: "email", Rule: "required"}}
	}
	if len(email) > emailMaxLength {
		issues = append(issues, FieldIssue{Field: "email", Rule: "max"})
	}
	if strings.Count(email, "@") != 1 {
		return append(issues, FieldIssue{Field: "email", Rule: "email"})
	}
	local, domain, _ := strings.Cut(email, "@")
	if local == "" || domain == "" || strings.ContainsAny(email, " \t\r\n") {
		return append(issues, FieldIssue{Field: "email", Rule: "email"})
	}
	if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		issues = append(issues, FieldIssue{Field: "email", Rule: "email"})
	}
	return issues
}

// SameEmail 报告给定的口令候选与邮箱是否相同（忽略大小写与首尾空白）。
// 口令不允许与邮箱相同（api.md 第 5 节）。
func SameEmail(password, email string) bool {
	return strings.EqualFold(strings.TrimSpace(password), strings.TrimSpace(email))
}

// String 返回调试用的简短表示，不包含口令散列等敏感内容。
func (u User) String() string {
	return fmt.Sprintf("user{%s %s %s %s}", u.ID, u.Email, u.Role, u.Status)
}
