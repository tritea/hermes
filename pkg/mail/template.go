package mail

import (
	"bytes"
	"embed"
	"fmt"
	"text/template"
	"time"
)

//go:embed templates/*.txt
var templateFS embed.FS

// 邮件主题常量：主题不走模板，正文才需要渲染。
const (
	SubjectVerificationCode = "Hermes 登录验证码"
	SubjectPasswordReset    = "Hermes 重置口令"
	SubjectNewDeviceLogin   = "Hermes 新设备登录提醒"
	SubjectRefreshReuse     = "Hermes 安全提醒：登录已全部下线"
	// 高危操作邮箱二次验证（票 26）。
	SubjectStepUpCode     = "Hermes 邮箱安全验证码"
	SubjectStepUpLocked   = "Hermes 安全提醒：高危操作已临时锁定"
	SubjectRequestPending = "Hermes 有请求等待处理"
	SubjectNoticeFinished = "Hermes 提醒：一轮工作结束"
	// 提醒按类型分派主题（票 P2-02）：异常结束与本机确认各有自己的主题；
	// 未知类型用中性主题，标题在正文里。
	SubjectNoticeTurnFailed     = "Hermes 提醒：一轮工作异常结束"
	SubjectNoticePermissionSeen = "Hermes 提醒：本机有确认在等"
	SubjectNoticeGeneric        = "Hermes 提醒"
)

// render 用嵌入的模板渲染正文。解析失败是打包错误，直接返回错误。
func render(name string, data any) (string, error) {
	raw, err := templateFS.ReadFile("templates/" + name)
	if err != nil {
		return "", fmt.Errorf("failed to read template %s: %w", name, err)
	}
	tmpl, err := template.New(name).Parse(string(raw))
	if err != nil {
		return "", fmt.Errorf("failed to parse template %s: %w", name, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("failed to render template %s: %w", name, err)
	}
	return buf.String(), nil
}

// RenderVerificationCode 渲染验证码邮件正文。渲染失败返回错误，
// 调用方不得在渲染失败时继续发信。
func RenderVerificationCode(code string, ttl time.Duration, maxAttempts int) (string, error) {
	return render("verification_code.txt", map[string]any{
		"Code":        code,
		"TTLMinutes":  minutes(ttl),
		"MaxAttempts": maxAttempts,
	})
}

// RenderPasswordReset 渲染重置口令邮件正文。
func RenderPasswordReset(link string, ttl time.Duration) (string, error) {
	return render("password_reset.txt", map[string]any{
		"Link":       link,
		"TTLMinutes": minutes(ttl),
	})
}

// RenderNewDeviceLogin 渲染新设备登录提醒正文：时间、地址与浏览器标识。
func RenderNewDeviceLogin(at time.Time, ip, userAgent string) (string, error) {
	return render("new_device_login.txt", map[string]any{
		"Time":      at.UTC().Format(time.RFC3339),
		"IP":        ip,
		"UserAgent": userAgent,
	})
}

// RenderRefreshReuse 渲染重放提醒正文：失效凭证被再次使用，整组登录已下线。
func RenderRefreshReuse(at time.Time) (string, error) {
	return render("refresh_reuse.txt", map[string]any{
		"Time": at.UTC().Format(time.RFC3339),
	})
}

// minutes 把时长折算成整数分钟（向上取整），供模板显示。
func minutes(d time.Duration) int {
	m := int((d + time.Minute - 1) / time.Minute)
	if m < 1 {
		m = 1
	}
	return m
}

// —— 通知渠道的模板数据（票 13）：摘要之外不带任何工具输入 ———

// RequestPendingData 是请求等待处理邮件的模板数据：只有 Token 名、工具名、
// 摘要（不超过 200 字符的纯文本，构造时已截断）、来源行（票 07：项目 ·
// 短标识，缺项整行不渲染）与链接。完整工具输入（tool_input）绝不进邮件。
type RequestPendingData struct {
	TokenName string
	ToolName  string
	Summary   string
	Source    string
	Link      string
}

// NoticeFinishedData 是提醒邮件的模板数据：标题、来源行（票 07：项目 ·
// 短标识，缺项整行不渲染）与提醒详情链接（票 07 改深链）。
type NoticeFinishedData struct {
	Title  string
	Source string
	Link   string
}

// StepUpCodeData 是高危操作二次验证码邮件的数据：验证码、时间、客户
// 地址、设备、有效期与尝试上限。验证码明文只出现在邮件里。
type StepUpCodeData struct {
	Code        string
	Purpose     string
	Time        string
	IP          string
	UserAgent   string
	TTLMinutes  int
	MaxAttempts int
}

// RenderStepUpCode 渲染高危操作二次验证码邮件正文。
func RenderStepUpCode(data StepUpCodeData) (string, error) {
	return render("step_up_code.txt", data)
}

// StepUpLockedData 是账号被锁定时的安全告警邮件数据。
type StepUpLockedData struct {
	Time        string
	IP          string
	UserAgent   string
	MaxAttempts int
	LockMinutes int
}

// RenderStepUpLocked 渲染账号被锁定的安全告警邮件正文。
func RenderStepUpLocked(data StepUpLockedData) (string, error) {
	return render("step_up_locked.txt", data)
}

// RenderRequestPending 渲染请求等待处理的邮件正文。
func RenderRequestPending(data RequestPendingData) (string, error) {
	return render("request_pending.txt", data)
}

// RenderNoticeFinished 渲染一轮工作结束提醒的邮件正文。
func RenderNoticeFinished(data NoticeFinishedData) (string, error) {
	return render("notice_finished.txt", data)
}
