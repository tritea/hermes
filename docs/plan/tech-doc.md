# Hermes 技术参考

> 读者：实现者与审查者。回答“用哪个库、哪个版本、在本项目里怎么用”。行为见 `.scratch/mvp/spec.md`，数据与算法见 `system-design.md`，接口见 `api.md`，本文不复述。测试与工具链命令见 `testing.md`。版本与 API 于 2026-11-29 核对；每个片段都按第 1 节的版本编译运行过。片段省略机械性的错误包装：每个 `err` 都用 `fmt.Errorf("<动作>: %w", err)` 包装后返回，省略的 import 按包名补。

## 0. 先读：版本约束

- 机器是 Go 1.24.5，模块 `go 1.24.0`。**今日最新版里要求 Go 1.25/1.26 的都不能用**：gin 1.12.0、postgres driver 1.6.1+、goose 3.27.0+、x/crypto 0.49.0+、x/time 0.15.0+、validator 10.30.2+、go-mail 0.8.0+、staticcheck 0.7.0+、gosec 2.24.0+、x/tools 0.43.0+。第 1 节给的是各自能在 Go 1.24 下解析的最新版，已用 `GOTOOLCHAIN=local` 实际 `go get` 验证。
- `GOTOOLCHAIN=auto`（默认）会在 `go get xxx@latest` 时悄悄下载新工具链并把 go 行改成 1.25+。只在第 2 节的命令里 `go get` 并写死版本；开发机设 `GOTOOLCHAIN=local`。
- TypeScript 用 6.0.x，不用 7：7 是原生编译器 tsgo，没有 JS 版编译器，而 vue-tsc 3.x 是 tsc 的包装器；create-vue 3.24.0 也默认 `~6.0.0`。
- npm 12 默认 `allow-remote=none`。本机 registry 是 `http://mirrors.cloud.tencent.com/npm/`，镜像的 tarball 却是 `https://`，会被当作远程来源拒绝（`EALLOWREMOTE`）。项目 `.npmrc` 写 `registry=https://mirrors.cloud.tencent.com/npm/`。Vite 8 只支持 Sass modern API，不要写 `css.preprocessorOptions.scss.api`。

## 1. 技术选型表

### 1.1 Go（进 go.mod）

| 模块 | 版本 | 用途 | 许可证 |
|---|---|---|---|
| `github.com/gin-gonic/gin` | v1.11.0 | HTTP 路由与中间件 | MIT |
| `gorm.io/gorm` | v1.31.2 | ORM | MIT |
| `github.com/glebarez/sqlite` | v1.11.0 | SQLite 驱动，纯 Go，底层 `modernc.org/sqlite` | MIT |
| `gorm.io/driver/postgres` | v1.6.0 | PostgreSQL 驱动，底层 pgx v5 | MIT |
| `github.com/pressly/goose/v3` | v3.26.0 | 版本化迁移 | MIT |
| `github.com/spf13/cobra` | v1.10.2 | 命令行：serve、migrate、admin | Apache-2.0 |
| `github.com/spf13/viper` | v1.21.0 | 配置文件与环境变量 | MIT |
| `github.com/golang-jwt/jwt/v5` | v5.3.1 | Access Token | MIT |
| `golang.org/x/crypto` | v0.48.0 | argon2id。HKDF 用标准库 `crypto/hkdf` | BSD-3-Clause |
| `golang.org/x/time` | v0.14.0 | `rate.Limiter` 令牌桶 | BSD-3-Clause |
| `github.com/google/uuid` | v1.6.0 | UUIDv7 | BSD-3-Clause |
| `github.com/SherClockHolmes/webpush-go` | v1.4.0 | Web Push：RFC 8291 加密 + VAPID | MIT |
| `github.com/wneessen/go-mail` | v0.7.2 | SMTP，支持 STARTTLS 与 465 | MIT |
| `github.com/go-playground/validator/v10` | v10.30.1 | 请求结构体校验 | MIT |
| `github.com/stretchr/testify` | v1.12.1 | 测试断言 | MIT |
| `github.com/swaggo/gin-swagger` / `swaggo/files` | v1.6.1 / v1.0.1 | Swagger UI 与静态资源，`server.docs_enabled`（默认 false）开启时才挂载 `/swagger/*any` | MIT |
| `github.com/swaggo/swag` | v1.16.6 | 注解解析库（与 CLI 同版本对齐） | MIT |
| `log/slog`、`crypto/hkdf`、`net/http`、`embed` | 标准库 | 日志、HKDF、服务器、嵌入单页应用 | — |

不用 WebSocket 库。webpush-go 最后发版于 2025-01，仓库 2026-04 仍有提交、未归档，GitHub 上没有同等成熟的库，保留；glebarez/sqlite 2024-03 后未发版，仓库 2026-08 仍有提交、未归档。工具用 `go run` 固定版本，不进 go.mod：`honnef.co/go/tools/cmd/staticcheck@v0.6.1`、`github.com/securego/gosec/v2/cmd/gosec@v2.23.0`、`golang.org/x/tools/cmd/goimports@v0.42.0`、`github.com/swaggo/swag/cmd/swag@v1.16.6`（各自的下一个版本都要 Go 1.25）。来源：`https://goproxy.cn/<模块>/@latest`、`@v/list` 与各版本 `.mod`；许可证来自各仓库 LICENSE。

**Swagger 流程**（票 05 起）：注解写在 handler 上（描述用中文、用词同 `api.md` 与术语表），`swag fmt ./...` 后 `swag init -g main.go -o docs` 重新生成；每张票把自己的接口注解作为完成定义的一部分。文档形态与 `api.md` 冲突时改注解不改 `api.md`，并把冲突报给主会话。

### 1.2 前端（进 package.json，全部精确版本）

| 包 | 版本 | 用途 | 许可证 |
|---|---|---|---|
| `vue` | 3.5.46 | 框架 | MIT |
| `vite` / `@vitejs/plugin-vue` | 8.4.0 / 6.0.11 | 构建与开发服务器 / SFC | MIT |
| `typescript` / `vue-tsc` | 6.0.3 / 3.3.14 | 类型检查引擎 / `.vue` 类型检查 | Apache-2.0 / MIT |
| `@vue/tsconfig` / `@tsconfig/node26` | 0.9.1 / 26.0.2 | tsconfig 基线 | MIT |
| `vue-router` | 5.5.3 | 路由。v5 无破坏性变更 | MIT |
| `pinia` + `@vue/devtools-api` | 4.1.0 + 8.2.1 | 状态。pinia 4 把 devtools-api 列为必装的对等依赖 | MIT |
| `vant` | 4.10.2 | 移动端组件 | MIT |
| `vue-i18n` | 11.4.24 | 中英双语 | MIT |
| `vite-plugin-pwa` | 2.0.0 | PWA 与 Service Worker 构建 | MIT |
| `workbox-precaching` / `-routing` / `-core` | 7.4.1 | 自定义 Service Worker，`injectManifest` 必需 | MIT |
| `zod` | 4.6.7 | 响应校验 | MIT |
| `vitest` / `jsdom` / `@vue/test-utils` | 5.1.2 / 31.0.1 / 2.6.0 | 单元测试 | MIT |
| `@playwright/test` | 1.65.1 | E2E | Apache-2.0 |
| `sass` / `@types/node` | 1.108.2 / 26.6.11 | SCSS / Node 类型 | MIT |

Zod 是 4.x：`z.string().email()` 已弃用写 `z.email()`；`z.record` 必须给键和值两个类型；RFC3339 用 `z.iso.datetime()`。来源：`npm view <包> version license peerDependencies`；整套依赖已在临时工程走通 `npm install`、`vue-tsc --build`、`vite build`、`vitest run`、`playwright test`。

## 2. 工程初始化

### 2.1 Go 模块

```bash
cd hermes && go mod init git.podcode.net/podcode/hermes && go mod edit -go=1.24.0
export GOTOOLCHAIN=local   # 开发机常设；GOPROXY 已是 goproxy.cn，GOSUMDB 经它校验
go get github.com/gin-gonic/gin@v1.11.0 gorm.io/gorm@v1.31.2 github.com/glebarez/sqlite@v1.11.0 \
  gorm.io/driver/postgres@v1.6.0 github.com/pressly/goose/v3@v3.26.0 github.com/spf13/cobra@v1.10.2 \
  github.com/spf13/viper@v1.21.0 github.com/golang-jwt/jwt/v5@v5.3.1 golang.org/x/crypto@v0.48.0 \
  golang.org/x/time@v0.14.0 github.com/google/uuid@v1.6.0 github.com/SherClockHolmes/webpush-go@v1.4.0 \
  github.com/wneessen/go-mail@v0.7.2 github.com/go-playground/validator/v10@v10.30.1 github.com/stretchr/testify@v1.12.1
```

`go.mod` 的 `go 1.24.0` 不变（可能多一行 `toolchain go1.24.5`，无害）。提交 `web/dist/.gitkeep`：`//go:embed all:dist` 在目录为空时编译失败；`web/dist` 其余内容进 `.gitignore`。

### 2.2 前端

```bash
mkdir -p frontend && cd frontend && npm init -y
npm pkg set type=module private=true scripts.dev=vite scripts.build="vue-tsc --build && vite build" \
  scripts.type-check="vue-tsc --build" scripts.test:unit="vitest run" scripts.test:e2e="playwright test" scripts.preview="vite preview"
npm install -E --registry=https://mirrors.cloud.tencent.com/npm/ vue@3.5.46 vue-router@5.5.3 pinia@4.1.0 \
  vant@4.10.2 vue-i18n@11.4.24 zod@4.6.7
npm install -E -D --registry=https://mirrors.cloud.tencent.com/npm/ vite@8.4.0 @vitejs/plugin-vue@6.0.11 \
  typescript@6.0.3 vue-tsc@3.3.14 @vue/tsconfig@0.9.1 @tsconfig/node26@26.0.2 @types/node@26.6.11 vite-plugin-pwa@2.0.0 \
  workbox-precaching@7.4.1 workbox-routing@7.4.1 workbox-core@7.4.1 @vue/devtools-api@8.2.1 vitest@5.1.2 \
  jsdom@31.0.1 @vue/test-utils@2.6.0 @playwright/test@1.65.1 sass@1.108.2
```

`frontend/.npmrc`：`registry=https://mirrors.cloud.tencent.com/npm/`。`env.d.ts` 两行：`/// <reference types="vite/client" />`、`/// <reference types="vite-plugin-pwa/client" />`。tsconfig 用 create-vue 的多项目结构，`tsconfig.json` 只有 `references` 指向四个文件，`vue-tsc --build` 靠它串起来：

```jsonc
// tsconfig.app.json
{ "extends": "@vue/tsconfig/tsconfig.dom.json", "include": ["env.d.ts", "src/**/*", "src/**/*.vue"],
  "exclude": ["src/**/__tests__/*", "src/sw.ts"], "compilerOptions": { "noUncheckedIndexedAccess": true, "paths": { "@/*": ["./src/*"] } } }
// tsconfig.node.json：extends @tsconfig/node26/tsconfig.json，include vite.config.*、vitest.config.*、playwright.config.*，
//   compilerOptions { "module": "preserve", "moduleResolution": "bundler", "allowImportingTsExtensions": true, "types": ["node"], "noEmit": true }
// tsconfig.vitest.json：extends ./tsconfig.app.json，include ["src/**/__tests__/*", "env.d.ts"]，exclude []，compilerOptions { "types": ["node"] }
// tsconfig.sw.json：extends @vue/tsconfig/tsconfig.json，include ["src/sw.ts"]，compilerOptions { "lib": ["ESNext", "WebWorker"], "types": [] }
//   Service Worker 单独一个项目：WebWorker lib 与 DOM lib 不能同在一个编译单元
```

`@vue/tsconfig` 开了 `verbatimModuleSyntax`：只用作类型的导入必须 `import type`。

```ts
// frontend/vite.config.ts
import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { VitePWA } from 'vite-plugin-pwa'
export default defineConfig({
  plugins: [vue(), VitePWA({
    strategies: 'injectManifest', srcDir: 'src', filename: 'sw.ts', registerType: 'autoUpdate',
    manifest: { name: 'Hermes', short_name: 'Hermes', start_url: '/', display: 'standalone', lang: 'zh-CN', background_color: '#ffffff', theme_color: '#111827',
      icons: [{ src: '/pwa-192x192.png', sizes: '192x192', type: 'image/png' }, { src: '/pwa-512x512.png', sizes: '512x512', type: 'image/png' }] },
  })],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: { proxy: { '/api': { target: 'http://127.0.0.1:8080', changeOrigin: true } } }, // 开发时代理到 hermes serve
  build: { outDir: '../web/dist', emptyOutDir: true }, // outDir 在工程外，emptyOutDir 必须显式为 true
})
```

先 `npm run build` 产出 `web/dist/`，再 `go build` 嵌入。图标放 `frontend/public/`。

## 3. 配置

配置文件是 YAML，每个键可被 `HERMES_` 前缀环境变量覆盖，层级换成 `_`（`auth.jwt_secret` → `HERMES_AUTH_JWT_SECRET`）。键与默认值见 `system-design.md` 第 5、6 节。

```go
// pkg/config/config.go —— 每个字段一个 mapstructure 标签且与 YAML 键同名；时长用 time.Duration；master_keys 用 map[string]string；gofmt 会把压成一行的子结构体展开
type Config struct {
	Server   struct { Host string `mapstructure:"host"`; Port int `mapstructure:"port"`; PublicURL string `mapstructure:"public_url"`; TrustedProxies []string `mapstructure:"trusted_proxies"` } `mapstructure:"server"`
	Database struct { Driver string `mapstructure:"driver"`; DSN string `mapstructure:"dsn"` } `mapstructure:"database"`
	Auth     struct { JWTSecret string `mapstructure:"jwt_secret"`; AccessTTL time.Duration `mapstructure:"access_ttl"`; RefreshTTL time.Duration `mapstructure:"refresh_ttl"` } `mapstructure:"auth"`
	Mail     struct { SMTP struct { Host, Username, Password, From, Encryption string; Port int /* 每个字段加同名 mapstructure 标签 */ } `mapstructure:"smtp"` } `mapstructure:"mail"`
	Crypto   struct { MasterKeys map[string]string `mapstructure:"master_keys"`; ActiveKey string `mapstructure:"active_key"` } `mapstructure:"crypto"`
	Registration struct { Mode string `mapstructure:"mode"` } `mapstructure:"registration"`
	Hooks    struct { GraceSeconds, WaitSeconds, PresenceSeconds, FollowupSeconds, MaxHoldsPerToken, MaxHoldsPerUser, MaxHoldsGlobal, InstructionTTLHours int /* 同名标签 */; MaxBodyBytes int64 `mapstructure:"max_body_bytes"` } `mapstructure:"hooks"`
	WebPush  struct { VAPIDPublicKey, VAPIDPrivateKey, VAPIDSubject string /* vapid_public_key 等同名标签 */ } `mapstructure:"webpush"`
	Log      struct { Level, Format string } `mapstructure:"log"`
}
```

viper 的坑：`Unmarshal` 只认 viper “知道”的键（来自配置文件、`SetDefault`、`BindEnv`），`AutomaticEnv` 对只在环境变量里出现的键不起作用。所以**每个键都要 `SetDefault`**，哪怕默认是空串：

```go
// pkg/config/load.go
func Load(path string) (*Config, error) {
	v := viper.New()
	v.SetEnvPrefix("HERMES")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	v.SetConfigType("yaml")
	if path != "" { v.SetConfigFile(path); if err := v.ReadInConfig(); err != nil { return nil, fmt.Errorf("read config %s: %w", path, err) } }
	setDefaults(v) // 对 YAML 的每个键调用 v.SetDefault；必填项默认空串，交给 Validate 报错
	var cfg Config
	if err := v.Unmarshal(&cfg, viper.DecodeHook(mapstructure.ComposeDecodeHookFunc(
		mapstructure.StringToTimeDurationHookFunc(), // "2h" → time.Duration
		mapstructure.StringToSliceHookFunc(","),      // 环境变量里的 "a,b" → []string
	))); err != nil { return nil, fmt.Errorf("decode config: %w", err) }
	if err := cfg.Validate(); err != nil { return nil, fmt.Errorf("invalid config: %w", err) }
	return &cfg, nil
}
```

`Validate` 只做 `system-design.md` 第 5 节写明的几条：`jwt_secret` 至少 32 字节；`master_keys` 每个值 base64 解码后恰好 32 字节且 `active_key` 在表里；`smtp.host`、`smtp.from` 必填（注册必须通过邮件验证码）；`public_url` 经 `url.Parse` 后 `Scheme == "https"` 且 `Host != ""`；`smtp.encryption` 只能是 `starttls`、`smtps`、`none`。`mapstructure` 是 `github.com/go-viper/mapstructure/v2`，viper 已带入。cobra：`hermes serve --config etc/config.yaml`，`--config` 默认 `etc/config.yaml`，默认文件不存在不报错（容器里只用环境变量）。

`etc/config.example.yaml`：

```yaml
# 复制为 etc/config.yaml。任何键可用 HERMES_<键路径大写，层级换成下划线> 覆盖，例如 HERMES_AUTH_JWT_SECRET
server:
  host: "0.0.0.0"                 # 监听地址
  port: 8080                      # 监听端口
  public_url: "https://hermes.example.com"  # 必填，必须 https；邮件与推送里的链接以此为前缀
  trusted_proxies: []             # 可信代理网段，如 ["10.42.0.0/16"]（Traefik 所在网段）；空 = 不信任任何转发头
database:
  driver: sqlite                  # sqlite 或 postgres
  dsn: "data/hermes.db"           # sqlite：文件路径；postgres：postgres://user:pass@host:5432/hermes?sslmode=require
auth:
  jwt_secret: "REPLACE_openssl_rand_-base64_48"   # 必填，至少 32 字节
  access_ttl: 2h                  # Access Token 有效期
  refresh_ttl: 720h               # refresh token 有效期，滑动续期
mail:                             # 必填：注册必须通过邮件验证码
  smtp:
    host: "smtp.example.com"
    port: 587                     # STARTTLS 用 587；隐式 TLS 用 465 并把 encryption 设为 smtps
    username: "no-reply@example.com"
    password: "REPLACE"
    from: "Hermes <no-reply@example.com>"
    encryption: starttls          # starttls（强制）| smtps | none
crypto:
  active_key: "k1"                # 当前加密用的密钥编号
  master_keys:                    # 必填。编号 → 32 字节 base64（openssl rand -base64 32）。轮换 = 加新编号再改 active_key
    k1: "REPLACE_openssl_rand_-base64_32"
registration:
  mode: open                      # open | closed，只是 system_settings.registration_mode 的初始值
hooks:                            # 默认值与上限，见 system-design 第 6 节
  grace_seconds: 15
  wait_seconds: 300
  presence_seconds: 300
  followup_seconds: 60
  instruction_ttl_hours: 72
  max_holds_per_token: 10
  max_holds_per_user: 30
  max_holds_global: 2000
  max_body_bytes: 262144          # hook 请求体上限 256 KiB
webpush:                          # 可选；不配则 GET /push/vapid-key 返回 404
  vapid_public_key: "REPLACE_base64url"    # webpush.GenerateVAPIDKeys() 生成，见 4.14
  vapid_private_key: "REPLACE_base64url"
  vapid_subject: "mailto:admin@example.com"
log:
  level: info                     # debug | info | warn | error
  format: json                    # json | text
```

## 4. 关键用法

各个库在 Hermes 里的最小正确用法单独放在 `tech-patterns.md`，小节编号 4.1 到 4.16 不变。

## 5. 前端约定

```
frontend/src/
├── main.ts          createApp + pinia + router + i18n + Vant 组件注册 + registerSW
├── App.vue          只有 <router-view> 与全局 toast
├── api/             client.ts（fetch 封装）、schema.ts（全部 Zod schema 与推导类型）
├── realtime/        longPoll.ts
├── stores/          auth.ts、inbox.ts、sessions.ts、settings.ts，一个领域一个 store
├── router/          index.ts；meta.requiresAuth；全局 beforeEach 守卫
├── views/           页面，PascalCase：InboxView.vue、RequestDetailView.vue…
├── components/      跨页面复用：TwoStepApproveButton.vue、CommandText.vue…
├── locales/         zh-CN.ts（默认）、en-US.ts，键结构一致
├── styles/          tokens.scss、global.scss
└── sw.ts            Service Worker（4.15）
```

**API 客户端。** 所有请求经 `src/api/client.ts`，返回值必须用 Zod schema `.parse` 过才交给 store。Access/refresh token 存 localStorage，请求带 `Authorization: Bearer <access>`。收到 401 时续期一次再重试，多个请求同时 401 只续期一次：

```ts
let refreshing: Promise<string | null> | null = null
function doRefresh(): Promise<string | null> {           // 单飞：所有并发 401 共享同一个 Promise
  refreshing ??= authStore.refresh().finally(() => { refreshing = null })
  return refreshing
}
async function request<T>(schema: ZodType<T>, path: string, init?: RequestInit, retried = false): Promise<T> {
  const res = await fetch(`/api/v1${path}`, withAuth(init))
  if (res.status === 401 && !retried && authStore.refreshToken && !path.startsWith('/auth/')) {
    if (!(await doRefresh())) { authStore.logout(); throw new ApiError(401, 'unauthorized', '登录已过期') }
    return request<T>(schema, path, init, true)
  }
  const env = envelopeSchema.parse(await res.json())     // { success, data, error, meta }
  if (!env.success) throw new ApiError(res.status, env.error.code, env.error.message, env.meta.retry_after)
  return schema.parse(env.data)
}
```

`ApiError` 带 `status`、`code`、`retryAfter`；界面按 `code` 显示文案，不解析 `message`。
**长轮询。** `src/realtime/longPoll.ts` 一个全局循环：`GET /events?cursor=&wait=25`，拿到事件按 `type` 分发到 store 并用返回的 `cursor` 继续；`document.hidden` 或离线时暂停，`visibilitychange` 与 `online` 唤醒；出错指数退避 1 秒到 30 秒；401/403 停止。登出时调用它返回的停止函数。
**Zod。** `src/api/schema.ts` 定义每个响应的 schema 并 `export type X = z.infer<typeof xSchema>`。枚举 `z.enum`，ID `z.uuid()`，时间 `z.iso.datetime()`，未知载荷 `z.unknown()`。请求体不做 schema，直接构造。
**i18n。** `createI18n({ legacy: false, locale: 'zh-CN', fallbackLocale: 'en-US', messages })`；组件里 `const { t } = useI18n()`；键按领域分层（`inbox.title`）；用户设置里的 `locale` 登录后覆盖默认。
**SCSS tokens。** `src/styles/tokens.scss` 只放变量与 mixin（`$color-text`、`$color-danger`、`$space-sm`、`$font-mono`）；组件用 `@use '@/styles/tokens' as *;`，不写颜色字面量。Vant 主题变量在 `global.scss` 覆盖。manifest 在 2.2 节的 `VitePWA({ manifest })`，图标 192 与 512 放 `public/`。
**纯文本渲染。** 全站不出现 `v-html`、`innerHTML`、`outerHTML`、`insertAdjacentHTML`、`document.write`；命令与 Claude 的文字一律 `{{ }}` 插值，等宽字体用 `<pre class="command">`。由 `src/__tests__/noRawHtml.spec.ts` 扫描 `src/**/*.{vue,ts}` 强制，写法见 `testing.md`。
**类型。** 导出函数写参数与返回类型；外部数据先 `unknown` 再收窄；对象形状用 `interface`，联合用 `type`，不用 `enum`；不用 `any`；没有 `console.log`。

## 6. 代码规范

`~/.claude/rules/` 里对本项目有约束力的条款的落地版本；与库默认行为冲突时以规则为准。
- **文件与函数。** 文件 200 到 400 行，上限 800；函数不超过 50 行；嵌套不超过 4 层。`model` 一个聚合一个文件，`services`、`repository` 按领域分子包。Go 文件名小写、不用下划线（`_test.go` 除外）；包名小写单词（`httpx`、`dbtx`、`jwtauth`）。前端组件 PascalCase，模块 camelCase，测试 `__tests__/*.spec.ts`，SCSS 分片 `_name.scss`。
- **错误。** 每层都处理错误，用 `fmt.Errorf("failed to <动作>: %w", err)` 加上下文向上传，不吞错。对外回应走 `pkg/httpx`：`code` 用 `api.md` 第 2 节的稳定值，`message` 是给用户的中英文说明，500 `internal` 不带内部细节。日志 `log/slog` JSON，带 `request_id`；不记录 Token、口令、hook 载荷和解密后的内容；数据库日志不输出参数值。
- **接口与注入。** 接受接口、返回结构体；接口 1 到 3 个方法；接口定义在使用它的包里（`services` 定义仓储接口与 `Transactor`；`pkg/realtime`、`pkg/mail` 由 services 定义小接口）。构造函数注入依赖，可选项用 `WithX` 函数式选项。`services` 不接触 `*gorm.DB`，`transports` 不接触 `repository`。
- **边界校验。** 请求体经 `ShouldBindJSON` + `validate` 标签（4.16）；配置启动时校验，缺了就退出；hook 载荷、推送订阅、环境变量都是不可信输入。封闭词汇（决策类型、事件名、审计动作名、错误码）是 `model` 里的常量。
- **不可变。** 规则的精神是不产生隐藏副作用。Go 的落地：`model` 的纯函数不改参数、只返回新值；跨包传递的切片与 map 返回前拷贝；结构体默认值接收者，只有持有 `sync` 状态的类型用指针接收者。GORM 实体与 store 是例外。前端用展开运算符更新 state。
- **安全。** 不硬编码密钥，启动时校验必填密钥存在；SQL 只经 GORM 参数化；每个端点都有体积上限与限流（健康探针除外）；网页不渲染 HTML，CSP 见 4.1；提交前过一遍 `~/.claude/rules/common/security.md` 的清单。
- **流程。** 先写测试再实现；每个切片完成后跑 `testing.md` 第 5 节的全部命令；审查三件事：分层与依赖规则、数据访问带属主条件、没有封闭集合之外的 hook 回应。提交信息 `<type>: <描述>`。
- **与所有者通用规则的三处出入，按设计走，不要改回去（ADR-0006）。** 所有者的 Repository 模式列的是 `findAll、findById、create、update、delete`，本项目要求仓储只提供带属主条件的方法（`architecture.md` 第 6 节），方法名写成 `GetOwned`、`ListByUser`。所有者的前端响应包络是 `error?: string`，本项目 `api.md` 的 `error` 是 `{ code, message }` 对象或 `null`。列表接口按规则用 `page`、`limit`、`total` 分页，只有事件流 `GET /events` 用游标。
