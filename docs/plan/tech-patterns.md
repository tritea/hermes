# Hermes 技术用法示例

> 读者：实现者。每一段是对应的库在 Hermes 里的最小正确用法，版本以 `tech-doc.md` 的选型表为准。行为见 `system-design.md` 与 `api.md`，测试与工具链见 `testing.md`。

## 4. 关键用法

### 4.1 gin：路由、安全头、体积上限、客户端地址

```go
gin.SetMode(gin.ReleaseMode) // 测试用 gin.TestMode
r := gin.New()               // 不用 gin.Default()：它的日志不走 slog，自己写访问日志中间件
if err := r.SetTrustedProxies(cfg.Server.TrustedProxies); err != nil { return err } // 空列表传 nil
r.Use(gin.Recovery(), securityHeaders(), accessLog(log)) // 恢复 → 安全头 → 访问日志（生成 request_id）
hooks := r.Group("/api/v1/hooks", bodyLimit(cfg.Hooks.MaxBodyBytes)) // 体积上限挂在鉴权之前；api 组用 64<<10
hooks.POST("/:event", requireAPIToken(svc), handleHook)
func bodyLimit(n int64) gin.HandlerFunc { return func(c *gin.Context) {
	if c.Request.ContentLength > n { httpx.Error(c, http.StatusRequestEntityTooLarge, "payload_too_large", "请求体过大"); c.Abort(); return } // 带 Content-Length 的在鉴权前就 413
	if c.Request.Body != nil { c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, n) } // 分块传输的在读取时触发：errors.As(err, &*http.MaxBytesError)
	c.Next()
} }
```

`c.ClientIP()` 已按可信代理规则工作：直连对端不在 `TrustedProxies` 就返回 `RemoteAddr`，在就按 `X-Forwarded-For`、`X-Real-IP` 从右往左取第一个不可信地址；Traefik 默认追加 XFF。`securityHeaders` 对每个响应 `h.Set`：`Content-Security-Policy` = `default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; manifest-src 'self'; worker-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'`（`'unsafe-inline'` 只为 Vant 与 Vue 的 `:style` 绑定，脚本没有）；`X-Content-Type-Options: nosniff`；`X-Frame-Options: DENY`；`Referrer-Policy: no-referrer`；`Permissions-Policy: camera=(), microphone=(), geolocation=()`（不要写 `notifications`，推送需要它）；`Strict-Transport-Security: max-age=31536000`。

### 4.2 优雅退出

```go
srv := &http.Server{Addr: net.JoinHostPort(cfg.Server.Host, strconv.Itoa(cfg.Server.Port)), Handler: r, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second} // 不设 Read/WriteTimeout：hook 最长挂 9 分钟
go func() { _ = srv.ListenAndServe() }()
ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
defer stop()
<-ctx.Done()                        // SIGTERM / SIGINT
coordinator.Drain(5 * time.Second)  // 停接新 hook；等待中的调用回 {} 并把请求记为 client_gone；长轮询立即返回空
shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()
_ = srv.Shutdown(shutdownCtx)       // 然后 sqlDB.Close()
```

### 4.3 嵌入单页应用，同源同端口

```go
// web/embed.go
//go:embed all:dist
var Dist embed.FS
// transports/http/spa.go；fsys 由 fs.Sub(web.Dist, "dist") 得到。NoRoute 里先对 /api/ 前缀回 JSON 404 not_found，再交给它，否则 API 的未知路径会落到 index.html
func SPA(fsys fs.FS) gin.HandlerFunc { return func(c *gin.Context) {
	p := strings.TrimPrefix(c.Request.URL.Path, "/")
	if f, err := fsys.Open(p); err == nil {
		f.Close()
		ext := path.Ext(p)
		if ext != "" && ext != ".html" && ext != ".webmanifest" { c.Header("Cache-Control", "public, max-age=31536000, immutable") } else { c.Header("Cache-Control", "no-cache") } // 带 hash 的 assets/ 长缓存；index.html、sw.js、manifest 每次校验
		http.FileServer(http.FS(fsys)).ServeHTTP(c.Writer, c.Request)
		return
	}
	c.Header("Cache-Control", "no-cache") // 客户端路由回退
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil { httpx.Error(c, http.StatusServiceUnavailable, "internal", "前端未构建"); return }
	c.Data(http.StatusOK, "text/html; charset=utf-8", index)
} }
```

### 4.4 GORM：context 传播事务、SQLite、PostgreSQL、日志

```go
// pkg/dbtx/dbtx.go
type txKey struct{}
func WithTx(ctx context.Context, db *gorm.DB, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(*gorm.DB); ok { return fn(ctx) } // 已在事务里：直接加入
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return fn(context.WithValue(ctx, txKey{}, tx)) })
}
func From(ctx context.Context, db *gorm.DB) *gorm.DB { // 仓储每次取句柄都从这里拿；services 通过自己的 Transactor 接口调 WithTx
	if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok { return tx.WithContext(ctx) }
	return db.WithContext(ctx)
}
```

```go
// pkg/database
func OpenSQLite(path string) (*gorm.DB, error) { // WAL、忙等待、外键、secure_delete、立即事务
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=secure_delete(1)&_txlock=immediate"
	return open(sqlite.Open(dsn), 4)
}
func OpenPostgres(dsn string) (*gorm.DB, error) { return open(postgres.Open(dsn), 10) }
func open(d gorm.Dialector, maxOpen int) (*gorm.DB, error) {
	dbLogger := logger.NewSlogLogger(slog.Default(), logger.Config{SlowThreshold: 200 * time.Millisecond, ParameterizedQueries: true, IgnoreRecordNotFoundError: true, LogLevel: logger.Warn}) // ParameterizedQueries：只打占位符，参数值永不输出
	db, err := gorm.Open(d, &gorm.Config{TranslateError: true, Logger: dbLogger, NowFunc: func() time.Time { return time.Now().UTC() }}) // TranslateError：唯一键冲突 → gorm.ErrDuplicatedKey，两种库一致
	if err != nil { return nil, err }
	sqlDB, err := db.DB()
	if err != nil { return nil, err }
	sqlDB.SetMaxOpenConns(maxOpen)
	sqlDB.SetMaxIdleConns(maxOpen)
	sqlDB.SetConnMaxLifetime(time.Hour)
	return db, nil
}
```

`_txlock=immediate` 让每个事务在 BEGIN 时就拿写锁并受 `busy_timeout` 保护，避免 WAL 下“先读后写”升级锁时的立即失败。时间列用 `time.Time`：PostgreSQL 落 `timestamptz`；glebarez 驱动在 SQLite 里用自己的 `2006-01-02 15:04:05.999999999-07:00` 文本格式而不是 RFC3339，读回仍是 UTC 的 `time.Time`，接口层统一按 RFC3339 输出。

**NULL `[]byte` 列的驱动差异（票 16 记录）**：modernc 驱动把 Go 侧的 nil `[]byte` 落成 0 字节的 BLOB 而不是 SQL NULL——SQLite 里 `IS NULL` 匹配不到它，PostgreSQL（bytea）没有这个偏差。凡是“指针语义”的加密正文列（`requests.content`、`decision_message`、`answers`、`notices.body`、`instructions.body`）与可空元数据列（`api_tokens.secret_hash` 之外的可空二进制）都不要用 `IS NULL` 判空，按“长度为 0 或 NULL 都算空”处理；查询侧同理，`wait_until` 这类可空时间列不受影响（驱动对 nil `time.Time` 指针落真 NULL）。

### 4.5 goose：Go 迁移对模型快照 AutoMigrate，只向前

```go
// migrations/00001_init.go —— 文件名前缀就是版本号；模型是当时的快照，不从 model 包导入
func init() { goose.AddMigrationContext(up00001, nil) } // down 为 nil：只向前
func up00001(ctx context.Context, tx *sql.Tx) error { return automigrate(tx, "sqlite", &s1User{}, &s1APIToken{}, &s1Request{}) }
// migrations/helpers.go —— 把 *sql.Tx 或 *sql.DB 包成 GORM 会话；dialect 由 cmd 传入
func automigrate(conn gorm.ConnPool, dialect string, models ...any) error {
	var d gorm.Dialector = sqlite.Dialector{Conn: conn}
	if dialect == "postgres" { d = postgres.Postgres{Config: &postgres.Config{Conn: conn}} }
	db, err := gorm.Open(d, &gorm.Config{})
	if err != nil { return err }
	return db.AutoMigrate(models...) // 改列名、删列 AutoMigrate 做不到，用 tx.Exec 显式补（ADR-0003）
}
// pkg/migrate：provider, err := goose.NewProvider(dialect, sqlDB, nil) // goose.DialectSQLite3 / goose.DialectPostgres
// hermes migrate：provider.Up(ctx)。启动：HasPending(ctx) 为真就退出并提示 hermes migrate。readyz：Status(ctx) 无 StatePending
```

### 4.6 JWT HS256，算法写死

```go
type AccessClaims struct { UserID string `json:"uid"`; SessionID string `json:"sid"`; jwt.RegisteredClaims }
func IssueAccess(secret []byte, uid, sid string, now time.Time, ttl time.Duration) (string, error) {
	c := AccessClaims{uid, sid, jwt.RegisteredClaims{Subject: uid, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(ttl)), ID: uuid.NewString()}}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(secret)
}
func VerifyAccess(secret []byte, token string, now time.Time) (*AccessClaims, error) {
	var c AccessClaims
	_, err := jwt.ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), // 不加就可能被 alg 混淆攻击
		jwt.WithExpirationRequired(), jwt.WithTimeFunc(func() time.Time { return now })) // now 来自 pkg/clock
	return &c, err
}
// 过期：errors.Is(err, jwt.ErrTokenExpired)。通过后还要查 login_sessions：sid 未吊销、用户 active
```

### 4.7 refresh token 轮换与重放检测（system-design 3.7）

```go
// 明文是 32 字节随机数 base64url，只存 SHA-256。调用方：s.tx.WithinTx(ctx, func(ctx) error { pair, err = s.rotate(ctx, hex(sha256(plain))); return err })
func (s *AuthService) rotate(ctx context.Context, hashHex string) (*TokenPair, error) {
	sess, err := s.sessions.ByRefreshHash(ctx, hashHex)
	if errors.Is(err, model.ErrNotFound) { return nil, ErrInvalidRefresh } // 查不到：拒绝，不动任何记录
	if err != nil { return nil, err }
	if sess.RevokedAt != nil {                                           // 已吊销又被拿来用：重放
		if err := s.sessions.RevokeFamily(ctx, sess.FamilyID, model.ReasonRefreshReuse); err != nil { return nil, err }
		s.audit.Record(ctx, model.AuditRefreshReuse, sess.UserID)
		s.outbox.Enqueue(ctx, sess.UserID, model.NoticeRefreshReuse)      // 写出站表，邮件由分发器发
		return nil, ErrInvalidRefresh
	}
	if sess.ExpiresAt.Before(s.clock.Now()) { return nil, ErrInvalidRefresh }
	return s.issue(ctx, sess) // 作废旧 refresh，插入同 family 的新 refresh，签发新 access
}
```

### 4.8 argon2id 与并发信号量

```go
var argonSem = make(chan struct{}, 4) // 同时计算最多 4 个，64 MiB × 4
func HashPassword(password string, salt []byte) string {
	argonSem <- struct{}{}
	defer func() { <-argonSem }()
	key := argon2.IDKey([]byte(password), salt, 1, 64*1024, 4, 32) // 迭代 1、内存 64 MiB、并行 4、输出 32 字节
	return fmt.Sprintf("$argon2id$v=19$m=65536,t=1,p=4$%s$%s", base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}
// 校验：解析编码串取参数与盐，重算后 subtle.ConstantTimeCompare；验证码走同一函数
```

### 4.9 记录级加密（system-design 第 4 节）

```go
// pkg/crypto/record.go。info = 表名、字段名、记录 ID、属主 ID 用 \x1f 连接，同时作 HKDF 的 info 和 GCM 的 AAD，密文挪到别的记录就解不开
// 存储布局：1 字节版本(=1) | 1 字节 keyID 长度 | keyID | 32 字节盐 | 12 字节 nonce | 密文+16 字节 tag；列类型 []byte（BLOB / bytea）
func Seal(keys Keyring, active, table, field, recordID, owner string, plaintext []byte) ([]byte, error) {
	master, err := keys.Get(active) // base64 解码后的 32 字节
	if err != nil { return nil, err }
	salt, nonce := make([]byte, 32), make([]byte, 12)
	if _, err := rand.Read(salt); err != nil { return nil, err }
	if _, err := rand.Read(nonce); err != nil { return nil, err }
	inf := info(table, field, recordID, owner)
	key, err := hkdf.Key(sha256.New, master, salt, inf, 32) // 标准库 crypto/hkdf
	if err != nil { return nil, err }
	block, _ := aes.NewCipher(key)
	gcm, err := cipher.NewGCM(block)
	if err != nil { return nil, err }
	out := append([]byte{1, byte(len(active))}, active...)
	return append(out, append(salt, gcm.Seal(nonce, nonce, plaintext, []byte(inf))...)...), nil
}
// Open：按前两字节取 keyID 选主密钥，其余同上，gcm.Open(nil, nonce, ct, []byte(inf))
```

### 4.10 API Token 生成与校验

```go
// 明文 hermes_<public_id 12 字符>_<secret 40 字符>，base64url 无填充：public_id 9 字节，secret 30 字节（240 位）
func NewAPIToken() (plain, publicID string, secretHash []byte, err error) {
	pub, sec := make([]byte, 9), make([]byte, 30)
	if _, err = rand.Read(pub); err != nil { return }
	if _, err = rand.Read(sec); err != nil { return }
	publicID, s := base64.RawURLEncoding.EncodeToString(pub), base64.RawURLEncoding.EncodeToString(sec)
	h := sha256.Sum256([]byte(s))
	return "hermes_" + publicID + "_" + s, publicID, h[:], nil
}
// 校验：strings.Cut 两段 → 按 public_id 查记录（未吊销、未过期）→ secret 做 SHA-256 后 subtle.ConstantTimeCompare；每次都查库，吊销才能立即生效；更新 last_used_at、last_used_ip
```

### 4.11 进程内事件总线与长轮询（system-design 3.6 的双检）

```go
// pkg/realtime —— 每用户一组订阅通道；Publish 非阻塞，通道里最多积一个信号；Subscribe(userID) 返回 (ch, cancel)，调用方 defer cancel
type Bus struct { mu sync.Mutex; subs map[string]map[chan struct{}]struct{} }
func (b *Bus) Publish(userID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs[userID] { select { case ch <- struct{}{}: default: } } // 没在等也没关系，它醒来会再查库
}
// transports/http/poll.go
func LongPoll(ctx context.Context, bus *realtime.Bus, ev EventReader, userID string, cursor int64, wait time.Duration) ([]model.UserEvent, int64, error) {
	query := func() ([]model.UserEvent, error) { return ev.Since(ctx, userID, cursor, 200) }
	if evs, err := query(); err != nil || len(evs) > 0 { return evs, last(evs, cursor), err } // 1. 先查库
	ch, cancel := bus.Subscribe(userID)
	defer cancel()
	if evs, err := query(); err != nil || len(evs) > 0 { return evs, last(evs, cursor), err } // 2. 订阅后再查一次，堵住两次操作之间的事件
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ch: evs, err := query(); return evs, last(evs, cursor), err // 3. 被唤醒：再查库
	case <-t.C: return nil, cursor, nil                                 // 4. 超时：空列表 + 原游标
	case <-ctx.Done(): return nil, cursor, ctx.Err()
	}
}
```

`last` 返回最后一条事件的 `seq`，没有则原游标。每用户同时最多 3 个长轮询：`map[string]int` 计数，超出直接返回空列表和原游标。`wait` 上限 25 秒。

### 4.12 挂起上限、限流、登录退避

```go
// services/requests/holds.go —— 三层计数在进程内；release 幂等
type Holds struct { mu sync.Mutex; byToken, byUser map[string]int; total int; max model.HoldLimits }
func (h *Holds) Acquire(tokenID, userID string, userMax int) (release func(), ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.byToken[tokenID] >= h.max.PerToken || h.byUser[userID] >= min(userMax, h.max.PerUser) || h.total >= h.max.Global { return nil, false }
	h.byToken[tokenID]++
	h.byUser[userID]++
	h.total++
	var once sync.Once
	return func() { once.Do(func() { h.mu.Lock(); h.byToken[tokenID]--; h.byUser[userID]--; h.total--; h.mu.Unlock() }) }, true
}
// 限流：每个键一个 rate.Limiter，键形如 "register:ip:1.2.3.4"、"hook:token:<id>"，阈值见 system-design 第 4 节
type Limiter struct { mu sync.Mutex; per map[string]*rate.Limiter; r rate.Limit; burst int }
func (l *Limiter) Allow(key string) (ok bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.per[key] == nil { l.per[key] = rate.NewLimiter(l.r, l.burst) } // rate.Every(time.Hour/5) = 每小时 5 次；间隔 60 秒 = burst 1
	if l.per[key].Allow() { return true, 0 }
	return false, l.per[key].Reserve().Delay() // → meta.retry_after（秒）
}
// 登录退避：按用户与地址分别记连续失败次数，第 5 次起延迟 2^(n-5) 分钟，上限 15 分钟，成功清零，不永久锁定。限流器的键由清理任务每小时回收
```

### 4.13 邮件（go-mail）与模板

```go
// pkg/mail —— 模板用 text/template 与 html/template，go:embed 进二进制；html/template 自动转义命令文本。测试里用记录型假实现替换 Sender 接口
func (s *Sender) Send(ctx context.Context, to, subject, tpl string, data any) error {
	opts := []mail.Option{mail.WithPort(s.port), mail.WithTimeout(10 * time.Second)}
	switch s.encryption {
	case "smtps": opts = append(opts, mail.WithSSL())                        // 465 隐式 TLS
	case "none": opts = append(opts, mail.WithTLSPolicy(mail.NoTLS))
	default: opts = append(opts, mail.WithTLSPolicy(mail.TLSMandatory)) // starttls：587 必须升级成功，也是 go-mail 的默认策略
	}
	if s.username != "" { opts = append(opts, mail.WithSMTPAuth(mail.SMTPAuthPlain), mail.WithUsername(s.username), mail.WithPassword(s.password)) }
	c, err := mail.NewClient(s.host, opts...)
	if err != nil { return err }
	m := mail.NewMsg()
	if err := m.From(s.from); err != nil { return err }
	if err := m.To(to); err != nil { return err }
	m.Subject(subject)
	m.SetBodyString(mail.TypeTextPlain, s.renderText(tpl, data))
	m.AddAlternativeString(mail.TypeTextHTML, s.renderHTML(tpl, data)) // HTML 作为纯文本的替代版本
	return c.DialAndSendWithContext(ctx, m)
}
```

### 4.14 Web Push（VAPID）

```go
// pkg/webpush —— 响应体必须读完并关闭。密钥：prv, pub, _ := webpush.GenerateVAPIDKeys()，都是 base64url 字符串，直接填进配置
func (c *Client) Send(ctx context.Context, sub model.PushSubscription, payload []byte) error { // 载荷只放 {"title","body","url"}
	resp, err := webpush.SendNotificationWithContext(ctx, payload,
		&webpush.Subscription{Endpoint: sub.Endpoint, Keys: webpush.Keys{Auth: sub.Auth, P256dh: sub.P256dh}},
		&webpush.Options{Subscriber: c.subject, VAPIDPublicKey: c.publicKey, VAPIDPrivateKey: c.privateKey, TTL: 60, Urgency: webpush.UrgencyHigh, Topic: sub.Topic})
	if err != nil { return err }
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusNotFound { return ErrSubscriptionGone } // 调用方把订阅标为 disabled
	if resp.StatusCode >= 300 { return fmt.Errorf("webpush: status %d", resp.StatusCode) }
	return nil
}
// GET /push/vapid-key 返回 {public_key}，前端转成 Uint8Array 作 applicationServerKey
```

### 4.15 Service Worker（`injectManifest`，处理 push 与 notificationclick）

```ts
// frontend/src/sw.ts —— 由 VitePWA 单独编译成 sw.js；不写 /// <reference> 指令，类型来自 tsconfig.sw.json 的 WebWorker lib
import { cleanupOutdatedCaches, createHandlerBoundToURL, precacheAndRoute } from 'workbox-precaching'
import { NavigationRoute, registerRoute } from 'workbox-routing'
import { clientsClaim } from 'workbox-core'
declare let self: ServiceWorkerGlobalScope // 本文件是模块，这里的 self 遮蔽全局声明
self.skipWaiting() // registerType: 'autoUpdate' 要求下面两行
clientsClaim()
cleanupOutdatedCaches()
precacheAndRoute(self.__WB_MANIFEST) // 预缓存带 hash 的资源
registerRoute(new NavigationRoute(createHandlerBoundToURL('/index.html'))) // 离线时客户端路由回退到壳；/api/ 不注册任何缓存路由
self.addEventListener('push', (event) => {
  let data: { title: string; body?: string; url?: string } | undefined
  try { data = (event as PushEvent).data?.json() } catch { data = undefined }
  if (!data) return
  event.waitUntil(self.registration.showNotification(data.title, { body: data.body, tag: 'hermes-request', data: { url: data.url ?? '/' } }))
})
self.addEventListener('notificationclick', (event) => {
  const target = ((event as NotificationEvent).notification.data as { url?: string })?.url ?? '/'
  event.waitUntil((async () => {
    const wins = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
    const existing = wins.find((w) => 'focus' in w)
    if (existing) { await existing.focus(); return } // 已有窗口就聚焦，否则打开对应请求详情
    await self.clients.openWindow(target)
  })())
})
```

`main.ts` 里 `registerSW({ immediate: true })`（`import { registerSW } from 'virtual:pwa-register'`），插件就不再注入 `registerSW.js`。

### 4.16 请求校验（validator）

gin 的 `ShouldBindJSON` 已经会用 validator 校验 `validate` 标签，不用再建 `validator.New()`。请求结构体写 `validate:"required,oneof=allow deny"`、`validate:"omitempty,max=2000"` 这类标签；绑定失败时 `errors.As(err, &validator.ValidationErrors)` 成立就把每一项的 `fe.Field()`、`fe.Tag()` 映射成 `details: [{field, rule}]` 回 400 `validation_failed`；`errors.As(err, &*http.MaxBytesError)` 成立回 413；其它绑定错误回 400。`answers` 的键值是否属于该请求的问题与选项是业务规则，在 services 里校验。hook 载荷不信任：解码到只含 `api.md` 第 4 节列出的字段的结构体，忽略多余字段，`session_id` 缺失就回 `{}`。

