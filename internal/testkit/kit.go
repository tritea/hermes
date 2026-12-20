// Package testkit 是黑盒测试缝（testing.md 第 2 节）：真实路由、真实装配、
// 临时数据库、假时钟。只有 _test.go 文件可以导入它；
// 它像 cmd 一样可以导入一切。禁止在测试里重新拼装路由——
// 测到的必须是生产装配。
package testkit

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/cmd"
	"git.podcode.net/podcode/hermes/internal/app"
	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/pkg/geoip"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	servicesagentserver "git.podcode.net/podcode/hermes/services/agentserver"
	servicesinstructions "git.podcode.net/podcode/hermes/services/instructions"
	servicesuserfeed "git.podcode.net/podcode/hermes/services/userfeed"
)

// Kit 是一个黑盒用例的宿主：httptest 服务器 + 临时数据库 + 假时钟 + 假渠道。
type Kit struct {
	T        *testing.T
	Clock    *clock.Fake               // Advance(d) 推进；After(d) 的计时器随之触发
	Mail     *MailRecorder             // 记录型假邮件渠道（生产装配的注入实现）
	Push     *PushRecorder             // 记录型假推送渠道（票 13：推送载荷断言用）
	Client   *http.Client              // 走 httptest.Server，超时 10 秒
	Base     string                    // server.URL
	Token    string                    // 登录后的 Access Token；VerifyEmail、Login 帮助函数填充
	DB       *gorm.DB                  // 断言数据库状态与引导用户用的同一句柄（黑盒断言缝）
	UserFeed *servicesuserfeed.Service // 事件流域服务：经生产路径写事件唤醒长轮询
	// Agents 是代理通道服务（票 01）：黑盒用例经生产注册表查询在线状态、
	// 向在线代理下发帧（Send 通道与下线回调的驱动缝）。
	Agents *servicesagentserver.Service
	// Instructions 是指令队列服务（票 70）：老接口下线后，既有用例经
	// SeedInstruction 走同一条业务路径直接入队。
	Instructions *servicesinstructions.Service
	cfg          *config.Config // 装配用的配置：CLI 测试缝要拿 DSN 与密钥
}

// Options 允许用例覆盖默认装配；nil 字段取 testkit 的默认值。
type Options struct {
	Clock *clock.Fake
	Cfg   *config.Config
	Mail  *MailRecorder
	// Log 覆盖装配日志：日志卫生用例注入 LogRecorder 抓全部输出
	// （票 15），nil 用安静的默认日志。
	Log *slog.Logger
	// ClientTimeout 覆盖客户端超时：挂起类用例要等假时钟推进到
	// 等待窗口结束，默认的 10 秒不够。
	ClientTimeout time.Duration
	// GeoIP 注入内存解析器（票 25 的异地登录用例）：避免依赖真实 xdb 数据文件。
	GeoIP geoip.Resolver
}

// New 起一个完整的测试服务：迁移应用到最新，装配与 cmd/serve 同一份。
func New(t *testing.T, opts ...Options) *Kit {
	t.Helper()
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	cfg := o.Cfg
	if cfg == nil {
		cfg = NewTestConfig(t)
	}
	k := &Kit{T: t, cfg: cfg}
	if o.Clock != nil {
		k.Clock = o.Clock
	} else {
		k.Clock = clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	}
	k.Mail = o.Mail
	if k.Mail == nil {
		k.Mail = NewMailRecorder()
	}
	k.Push = NewPushRecorder()
	log := o.Log
	if log == nil {
		log = quietLogger()
	}

	db, dsn := OpenDB(t)
	k.DB = db
	// 命令行测试缝（AddAdminUser）要用另一条连接打开同一个库：
	// sqlite 前缀剥掉后是文件路径；PostgreSQL 是独立测试库的连接串。
	cfg.Database.DSN = strings.TrimPrefix(dsn, "sqlite:")
	sqlDB, err := db.DB()
	require.NoError(t, err)
	provider, err := migrate.NewProvider(cfg.Database.Driver, sqlDB)
	require.NoError(t, err)
	_, err = migrate.Up(context.Background(), provider)
	require.NoError(t, err)

	application, err := app.Build(cfg, db, app.Deps{
		Clock: k.Clock,
		Log:   log,
		Mail:  k.Mail, // 注入记录型假渠道：注册与找回的邮件都能断言
		Push:  k.Push, // 注入记录型假推送渠道：通知载荷都能断言（票 13）
		GeoIP: o.GeoIP,
	})
	require.NoError(t, err)

	srv := httptest.NewServer(application.Router())
	t.Cleanup(srv.Close)
	// App.Close 停掉后台清理循环再关连接池；连接池的关闭是幂等的，
	// 与下面的兜底清理互不冲突。
	t.Cleanup(func() { _ = application.Close() })
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	k.Client = srv.Client()
	k.Client.Timeout = 10 * time.Second
	if o.ClientTimeout > 0 {
		k.Client.Timeout = o.ClientTimeout
	}
	k.Base = srv.URL
	k.UserFeed = application.Services().UserFeed
	k.Agents = application.Services().Agents
	k.Instructions = application.Services().Instructions
	return k
}

// SeedInstruction 经服务层直接给会话入队一条指令（票 70：老的下指令接口
// 不再注册，测排队/送达/守卫的既有用例走同一条业务路径）。属主取自会话行；
// 返回指令 ID。
func (k *Kit) SeedInstruction(sessionID, body string, onStop, onPrompt bool) string {
	k.T.Helper()
	var session model.ClaudeSession
	require.NoError(k.T, k.DB.Where("id = ?", sessionID).First(&session).Error,
		"SeedInstruction 需要已登记且属于某用户的会话行")
	row, err := k.Instructions.CreateWithDelivery(context.Background(),
		session.UserID, sessionID, body, model.InstructionViaWeb, onStop, onPrompt)
	require.NoError(k.T, err, "入队指令必须成功")
	return row.ID
}

// Config 返回装配用的配置副本句柄：CLI 测试缝（AddAdminUser）需要同一份
// 数据库 DSN 与密钥。
func (k *Kit) Config() *config.Config { return k.cfg }

// Envelope 是响应包络的黑盒视图（api.md 第 1 节）。
type Envelope struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   *ErrorBody      `json:"error"`
	Meta    map[string]any  `json:"meta"`
}

// ErrorBody 是包络里的错误对象。validation_failed 在 details 里列出字段。
type ErrorBody struct {
	Code    string       `json:"code"`
	Message string       `json:"message"`
	Details []FieldError `json:"details,omitempty"`
}

// FieldError 是一条字段级校验问题，形态与 httpx.FieldError 对齐。
type FieldError struct {
	Field string `json:"field"`
	Rule  string `json:"rule"`
}

// PostJSON 发一个 JSON POST 并解析包络。返回 HTTP 状态码与包络。
func (k *Kit) PostJSON(path string, body any) (int, Envelope) {
	k.T.Helper()
	raw, err := json.Marshal(body)
	require.NoError(k.T, err)
	req, err := http.NewRequest(http.MethodPost, k.Base+path, strings.NewReader(string(raw)))
	require.NoError(k.T, err)
	req.Header.Set("Content-Type", "application/json")
	if k.Token != "" {
		req.Header.Set("Authorization", "Bearer "+k.Token)
	}
	resp, err := k.Client.Do(req)
	require.NoError(k.T, err)
	defer resp.Body.Close()
	var env Envelope
	require.NoError(k.T, json.NewDecoder(resp.Body).Decode(&env), "回应必须是包络 JSON")
	return resp.StatusCode, env
}

// Register 注册一个用户，返回状态码与包络（恒定 202，重复注册也一样）。
func (k *Kit) Register(email, password string) (int, Envelope) {
	return k.PostJSON("/api/v1/auth/register", map[string]string{"email": email, "password": password})
}

// ResendCode 重发验证码。
func (k *Kit) ResendCode(email string) (int, Envelope) {
	return k.PostJSON("/api/v1/auth/resend-code", map[string]string{"email": email})
}

// ForgotPassword 申请找回密码。
func (k *Kit) ForgotPassword(email string) (int, Envelope) {
	return k.PostJSON("/api/v1/auth/forgot-password", map[string]string{"email": email})
}

// Login 用口令登录；成功时把 Access Token 填进 k.Token。
func (k *Kit) Login(email, password string) (int, Envelope) {
	status, env := k.PostJSON("/api/v1/auth/login", map[string]string{"email": email, "password": password})
	if status == http.StatusOK {
		k.SetToken(env)
	}
	return status, env
}

// VerifyEmail 提交验证码；成功即直接登录，Access Token 填进 k.Token。
func (k *Kit) VerifyEmail(email, code string) (int, Envelope) {
	status, env := k.PostJSON("/api/v1/auth/verify-email", map[string]string{"email": email, "code": code})
	if status == http.StatusOK {
		k.SetToken(env)
	}
	return status, env
}

// SetToken 从包络 data 里取 access_token 存进 k.Token。
func (k *Kit) SetToken(env Envelope) {
	k.T.Helper()
	var data struct {
		AccessToken string `json:"access_token"`
	}
	require.NoError(k.T, json.Unmarshal(env.Data, &data))
	require.NotEmpty(k.T, data.AccessToken, "成功回应必须带 access_token")
	k.Token = data.AccessToken
}

// AddAdminUser 经命令行同一条业务路径创建引导用户（注册因此开放）。
func (k *Kit) AddAdminUser(email, password, role string) {
	k.T.Helper()
	err := cmd.AddAdminUser(context.Background(), k.cfg, email, password, role)
	require.NoError(k.T, err)
}

// DoJSON 发一个任意方法的请求并解析包络；token 非空时带 Authorization。
// 204 无正文时返回空包络。多设备用例用它带上各自的令牌。
func (k *Kit) DoJSON(method, path, token string, body any) (int, Envelope) {
	k.T.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(k.T, err)
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, k.Base+path, reader)
	require.NoError(k.T, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := k.Client.Do(req)
	require.NoError(k.T, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(k.T, err)
	var env Envelope
	if len(raw) > 0 {
		require.NoError(k.T, json.Unmarshal(raw, &env), "回应必须是包络 JSON")
	}
	return resp.StatusCode, env
}

// PostJSONAs 发一个带额外请求头的 JSON POST：新设备判定用 User-Agent 区分设备。
func (k *Kit) PostJSONAs(path string, body any, header map[string]string) (int, Envelope) {
	k.T.Helper()
	raw, err := json.Marshal(body)
	require.NoError(k.T, err)
	req, err := http.NewRequest(http.MethodPost, k.Base+path, strings.NewReader(string(raw)))
	require.NoError(k.T, err)
	req.Header.Set("Content-Type", "application/json")
	for key, value := range header {
		req.Header.Set(key, value)
	}
	resp, err := k.Client.Do(req)
	require.NoError(k.T, err)
	defer resp.Body.Close()
	var env Envelope
	require.NoError(k.T, json.NewDecoder(resp.Body).Decode(&env), "回应必须是包络 JSON")
	return resp.StatusCode, env
}

// LoginWithUA 用指定浏览器标识登录（不动 k.Token），返回状态码与包络。
func (k *Kit) LoginWithUA(email, password, ua string) (int, Envelope) {
	return k.PostJSONAs("/api/v1/auth/login",
		map[string]string{"email": email, "password": password},
		map[string]string{"User-Agent": ua})
}

// TokenPair 从发行回应里取令牌对：多设备用例各自持有自己的对。
func TokenPair(t *testing.T, env Envelope) (access, refresh string) {
	t.Helper()
	var data struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data))
	require.NotEmpty(t, data.AccessToken)
	require.NotEmpty(t, data.RefreshToken)
	return data.AccessToken, data.RefreshToken
}

// PostJSONWithToken 以指定凭证发一个 JSON POST（不切换 k.Token）：
// 非属主与 API Token 越权用例用它。
func (k *Kit) PostJSONWithToken(path string, body any, token string) (int, Envelope) {
	k.T.Helper()
	raw, err := json.Marshal(body)
	require.NoError(k.T, err)
	req, err := http.NewRequest(http.MethodPost, k.Base+path, strings.NewReader(string(raw)))
	require.NoError(k.T, err)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := k.Client.Do(req)
	require.NoError(k.T, err)
	defer resp.Body.Close()
	var env Envelope
	require.NoError(k.T, json.NewDecoder(resp.Body).Decode(&env), "回应必须是包络 JSON")
	return resp.StatusCode, env
}
