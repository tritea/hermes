package model

import (
	"net/url"
	"time"
)

// PushSubscription 是一条浏览器推送订阅（system-design 1.3
// push_subscriptions）：Service Worker 向推送服务订阅后交给服务端的
// endpoint 与密钥。endpoint 全局唯一；disabled_at 非空表示推送端已不再
// 接受这条订阅（404/410），分发器跳过它。
type PushSubscription struct {
	ID            string     `gorm:"column:id;primaryKey;size:36"`
	UserID        string     `gorm:"column:user_id;size:36;index;not null"`
	Endpoint      string     `gorm:"column:endpoint;uniqueIndex;not null"`
	P256DH        string     `gorm:"column:p256dh;not null"`
	Auth          string     `gorm:"column:auth;not null"`
	LastSuccessAt *time.Time `gorm:"column:last_success_at"`
	DisabledAt    *time.Time `gorm:"column:disabled_at"`
	CreatedAt     time.Time  `gorm:"column:created_at;not null"`
}

// TableName 指定表名：push_subscriptions（system-design 1.3）。
func (PushSubscription) TableName() string { return "push_subscriptions" }

// pushURLLimit 是 endpoint 的长度上限：推送服务的 URL 都很短，
// 上限只用来挡住把数据列当垃圾场灌大表。
const pushURLLimit = 2048

// pushKeyMinLength 是 p256dh/auth 密钥的最短 base64url 长度：
// p256dh 是 65 字节的 P-256 公钥（88 字符），auth 至少 16 字节（22 字符），
// 再放宽一点只挡空串与明显残缺。
const pushKeyMinLength = 16

// ValidatePushSubscription 校验订阅形态（api.md 第 10 节）：endpoint 必须是
// https URL 且不超长，两个密钥必须是非空 base64url。返回字段级问题，
// 空切片表示合法。
func ValidatePushSubscription(endpoint, p256dh, auth string) []FieldIssue {
	var issues []FieldIssue
	if len(endpoint) == 0 || len(endpoint) > pushURLLimit || !isHTTPSURL(endpoint) {
		issues = append(issues, FieldIssue{Field: "endpoint", Rule: "url"})
	}
	if len(p256dh) < pushKeyMinLength {
		issues = append(issues, FieldIssue{Field: "keys.p256dh", Rule: "required"})
	}
	if len(auth) < pushKeyMinLength {
		issues = append(issues, FieldIssue{Field: "keys.auth", Rule: "required"})
	}
	return issues
}

// isHTTPSURL 报告 s 是否是 https 的绝对 URL（推送端点必须 https）。
func isHTTPSURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != ""
}
