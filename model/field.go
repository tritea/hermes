package model

// FieldIssue 是一条字段级校验问题：字段名与命中的请求规则名。
// api.md 封闭错误码表第 2 节的 validation_failed 在 details 里列出字段问题。
type FieldIssue struct {
	Field string `json:"field"`
	Rule  string `json:"rule"`
}

// 口令规则（api.md 第 5 节）：8 到 128 个字符，不能与邮箱相同。
const (
	PasswordMinChars = 8
	PasswordMaxChars = 128
)

// ValidatePassword 校验口令 Argon2id 之外的入口规则，返回问题列表；
// 空列表表示合法。字符按 Unicode 字符数（rune）计。
func ValidatePassword(password, email string) []FieldIssue {
	var issues []FieldIssue
	n := len([]rune(password))
	if n < PasswordMinChars {
		issues = append(issues, FieldIssue{Field: "password", Rule: "min"})
	}
	if n > PasswordMaxChars {
		issues = append(issues, FieldIssue{Field: "password", Rule: "max"})
	}
	if SameEmail(password, email) {
		issues = append(issues, FieldIssue{Field: "password", Rule: "ne_email"})
	}
	return issues
}
