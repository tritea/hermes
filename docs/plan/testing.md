# Hermes 测试与工具链

> 读者：实现者与审查者。接续 `tech-doc.md`：测试怎么组织、黑盒缝怎么搭、每类检查的确切命令。测什么见 `.scratch/mvp/spec.md` 的 Testing Decisions，所有 Go 包覆盖率不低于 80%。工具版本见 `tech-doc.md` 第 1 节，全部在 Go 1.24.5 下实际运行过。

## 1. 测试布局

| 位置 | 内容 |
|---|---|
| 与被测包同目录的 `*_test.go` | 纯函数与算法的表驱动测试：hook 载荷解码、封闭回应编码（`transports/http/hooks`）、高风险正则（`model`）、记录加密（`pkg/crypto`）、JWT、argon2、限流与上限计数 |
| `internal/testkit/` | 黑盒缝：真实路由 + 真实 services + 真实 repository + 临时数据库，注入假时钟与假渠道。只有 `_test.go` 可以导入它；它像 `cmd` 一样可以导入一切 |
| `transports/http/*_test.go`（包 `http_test`） | 端到端用例：注册、验证、登录、建 Token、上报 hook、长轮询、决策、断言 hook 回应 JSON |
| `frontend/src/**/__tests__/*.spec.ts` | Vitest：组件、store、client、纯文本渲染守卫 |
| `frontend/e2e/*.spec.ts` | Playwright：从登录到批准的完整流程 |

`internal/` 是 Go 的内建机制，仓库外的模块导不进来。`architecture.md` 第 3 节没有列出这个目录，这是本文对布局的唯一补充。

## 2. 黑盒缝：`internal/testkit`

```go
// internal/testkit/kit.go
type Kit struct {
	T       *testing.T
	Clock   *clock.Fake        // Now() 可被 Advance(d) 推进；After(d) 的计时器随之触发
	Mail    *fakemail.Recorder // Sent() 返回已发出的邮件
	Push    *fakepush.Recorder
	Client  *http.Client       // 走 httptest.Server，超时 10 秒
	Base    string             // server.URL
	Token   string             // 登录后的 Access Token；Register()、Login() 帮助函数填充
	Outbox  func()             // 同步执行一次分发器，不依赖每秒轮询
}
func New(t *testing.T) *Kit {
	t.Helper()
	db := OpenDB(t) // 见下：SQLite 临时文件；HERMES_TEST_PG_DSN 非空时改为 PostgreSQL
	require.NoError(t, migrate.Up(context.Background(), db)) // 与生产同一个 goose provider
	k := Wire(t, db, Options{ // 与 cmd/serve 相同的装配函数，只把时钟与渠道换成假实现
		Clock: clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Mail:  fakemail.New(), Push: fakepush.New(),
		Cfg:   testConfig(t), // 固定 jwt_secret、master_keys、public_url、hooks 默认值
	})
	srv := httptest.NewServer(k.Router())
	t.Cleanup(srv.Close)
	t.Cleanup(func() { _ = db.Close() })
	k.Base, k.Client = srv.URL, srv.Client()
	return k
}
```

要点：

- **装配函数只写一份。** `cmd/serve` 与 `testkit.Wire` 调用同一个 `app.Build(cfg, deps)`（放在 `cmd` 可导入的位置，例如 `internal/app`），差别只在 `deps` 里的时钟和渠道实现。禁止在测试里重新拼装路由，否则测到的不是生产装配。
- **时钟。** `pkg/clock` 提供两个方法：`Now() time.Time` 和 `After(d time.Duration) <-chan time.Time`。等待窗口、通知延迟、追问窗口、长轮询的 `wait` 一律用 `clock.After`，不直接用 `time.NewTimer`，否则测试只能真的等。`Fake.Advance(d)` 触发所有到期计时器。断言“超时不带回决定”就是：上报 hook → `Clock.Advance(waitUntil + 1s)` → 读 hook 响应，应为 `{}`，请求状态 `expired` 或 `denied_timeout`。
- **hook 调用是阻塞的。** 在 goroutine 里发起，把响应写回 channel；测试主流程用 `select` 配合 `time.After`（真实时间）防止死锁：

```go
// internal/testkit/hook.go —— 返回的 resp 在 hook 调用返回后才有效
func (k *Kit) HookAsync(token, event string, payload any) <-chan HookResult {
	out := make(chan HookResult, 1)
	body, _ := json.Marshal(payload)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, k.Base+"/api/v1/hooks/"+event, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := k.Client.Do(req)
		if err != nil { out <- HookResult{Err: err}; return }
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		out <- HookResult{Status: resp.StatusCode, Body: raw}
	}()
	return out
}
```

- **假渠道。** `fakemail.Recorder`、`fakepush.Recorder` 实现 `pkg/mail.Sender` 与 `pkg/webpush.Sender` 接口，只把调用记进切片；测试用 `k.Mail.Sent()` 断言“延迟 15 秒后才发、期间已处理就不发”。
- **分发器。** 生产里每秒轮询出站表；测试用 `k.Outbox()` 同步跑一轮，再用 `k.Clock.Advance` 控制到期。

主流程用例的形状：

```go
func TestApproveFromPhone(t *testing.T) {
	k := testkit.New(t)
	k.Register("u@example.com", "pw-12345678")                     // 202
	code := k.Mail.LastCode()                                       // 假渠道截获的验证码
	k.VerifyEmail("u@example.com", code)                            // 验证后直接登录，填好 k.Token
	token := k.CreateAPIToken("工作笔记本")                          // 明文只出现这一次
	res := k.HookAsync(token, "permission-request", testkit.PermissionRequestPayload("rm -rf /tmp/x"))
	req := k.AwaitRequest()                                         // 轮询 GET /requests?status=pending 直到出现
	k.Decide(req.ID, `{"type":"allow"}`)
	r := <-res
	require.Equal(t, 200, r.Status)
	assert.JSONEq(t, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`, string(r.Body))
}
```

spec 里列的必测行为各自是一个用例：非属主访问 404、用 API Token 调决策接口 403、超时与对端断开不带回决定、追问窗口、带指令续做后的结束不再开窗口、refresh 重放全族下线、挂起上限触发后回 `{}`。

## 3. 同一套用例跑 PostgreSQL

```go
// internal/testkit/db.go
func OpenDB(t *testing.T) *gorm.DB {
	t.Helper()
	if dsn := os.Getenv("HERMES_TEST_PG_DSN"); dsn != "" {
		t.Log("running on PostgreSQL from HERMES_TEST_PG_DSN")
		return openPostgresDB(t, dsn) // 用 dsn 连上去 CREATE DATABASE hermes_it_<随机>，Cleanup 时 DROP；需要 CREATEDB 权限
	}
	f := filepath.Join(t.TempDir(), "hermes.db")
	db, err := database.OpenSQLite(f)
	require.NoError(t, err)
	return db
}
// 单独的 PostgreSQL 子测试：没配 DSN 时明确跳过，输出里能看到 SKIP 而不是悄悄通过
func TestDecide_OnPostgres(t *testing.T) {
	if os.Getenv("HERMES_TEST_PG_DSN") == "" {
		t.Skip("HERMES_TEST_PG_DSN is empty: PostgreSQL run skipped")
	}
	runDecideSuite(t, testkit.New(t))
}
func runDecideSuite(t *testing.T, k *testkit.Kit) { /* 与 SQLite 用例共用 */ }
```

`HERMES_TEST_PG_DSN` 形如 `postgres://hermes:hermes@127.0.0.1:5432/hermes_test?sslmode=disable`。每个 Kit 一个独立数据库，互不干扰；没有 Docker 时用本机 PostgreSQL 或 CI 的 service 容器。

## 4. 表驱动测试（testify）

```go
// transports/http/hooks/encode_test.go —— 纯函数用表驱动；require 断前置条件，assert 断结果
func TestEncodePermissionResponse(t *testing.T) {
	cases := []struct {
		name string
		in   model.Decision
		want string
	}{
		{"allow", model.DecisionAllow, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`},
		{"deny with message", model.Decision{Type: model.DecisionDeny, Message: "换一种做法"}, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"换一种做法"}}}`},
		{"hand back", model.Decision{Type: model.DecisionHandBack}, `{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := hooks.EncodePermissionResponse(tc.in)
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, got)
		})
	}
}
// 另有一条“封闭集合”测试：遍历 model 里的全部决策类型，断言编码结果只可能是 api.md 第 4 节列出的形态
```

规则：只断言外部可观察的行为（响应 JSON、数据库状态、发往渠道的内容），不断言内部调用顺序或私有函数；表项命名用行为而不是输入；`t.Run` 的名字用下划线连接的关键词，`go test -run` 能直接选中。

## 5. 命令

```bash
export GOTOOLCHAIN=local     # 防止 go run 工具时悄悄换工具链；GOPROXY 已是 goproxy.cn
# 格式：两条都无输出即通过（-l 只列出；-w 就地改）
gofmt -l .
go run golang.org/x/tools/cmd/goimports@v0.42.0 -l .
# 静态检查：三者都无输出、退出码 0 即通过
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@v0.6.1 ./...
go run github.com/securego/gosec/v2/cmd/gosec@v2.23.0 ./...
# 测试：带 -race；覆盖率按包不低于 80%，低于的包与 FAIL 一样让命令失败（cmd/ 除外）
go test -race -count=1 ./...
go test -race -count=1 -cover ./... | awk '{for(i=1;i<=NF;i++) if($i=="coverage:" && $(i+1)+0<80 && $0 !~ /\/cmd\//) {print "LOW", $(i+1), $1; fail=1}} $1=="FAIL" {fail=1} END {exit fail}'
# PostgreSQL：设了 DSN 才跑，子测试不再 SKIP
HERMES_TEST_PG_DSN='postgres://hermes:hermes@127.0.0.1:5432/hermes_test?sslmode=disable' go test -race -count=1 ./...
```

```bash
cd frontend
npm run type-check                 # vue-tsc --build
npm run test:unit                  # vitest run
npx playwright install chromium    # 一次；浏览器 207 MiB，装到用户缓存目录
npm run test:e2e                   # playwright test，自己 build 并起 preview
```

gosec 的 G104（未处理错误）会盯住每一处 `Close()`、`Write()`：该处理的处理，确实可忽略的写 `// #nosec G104 -- <原因>`，不要全局排除。

## 6. 前端单元测试（Vitest 5.1.2，jsdom）

```ts
// frontend/vitest.config.ts —— 复用 vite.config.ts 的 alias 与插件
import { fileURLToPath } from 'node:url'
import { mergeConfig, defineConfig } from 'vitest/config'
import viteConfig from './vite.config.ts'
export default mergeConfig(viteConfig, defineConfig({
  test: { environment: 'jsdom', include: ['src/**/__tests__/**/*.spec.ts'], root: fileURLToPath(new URL('./', import.meta.url)) },
}))
```

```ts
// frontend/src/__tests__/RequestCard.spec.ts —— 组件测试装上真实的 pinia、router、i18n；Vant 组件按需注册
import { describe, it, expect } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia } from 'pinia'
import RequestCard from '@/components/RequestCard.vue'
import { i18n } from '@/i18n'
import { router } from '@/router'
describe('RequestCard', () => {
  it('renders the command as text, never HTML', async () => {
    const wrapper = mount(RequestCard, { props: { request: { id: 'x', toolName: 'Bash', content: { command: '<b>rm -rf /</b>' } } as never },
      global: { plugins: [createPinia(), router, i18n] } })
    await flushPromises()
    expect(wrapper.find('pre.command').text()).toContain('<b>rm -rf /</b>') // 原样显示标签，没有被解析成粗体
    expect(wrapper.find('pre.command b').exists()).toBe(false)
  })
})
```

store 测试用 `createPinia()` + `setActivePinia()`；`api/client.ts` 的单飞续期用 `vi.stubGlobal('fetch', vi.fn())` 模拟两次并发的 401，断言 refresh 只被调用一次。

**纯文本渲染守卫**（spec 要求的强制项）：

```ts
// frontend/src/__tests__/noRawHtml.spec.ts
import { describe, it, expect } from 'vitest'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
const ROOT = join(import.meta.dirname, '..', '..')
const FORBIDDEN = [/\bv-html\b/, /\binnerHTML\b/, /\bouterHTML\b/, /insertAdjacentHTML/, /document\.write\(/]
function walk(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const full = join(dir, name)
    if (statSync(full).isDirectory()) { if (name !== '__tests__') walk(full, out) } else if (/\.(vue|ts|tsx|js)$/.test(name)) out.push(full)
  }
  return out
}
describe('plain-text rendering (system-design §7)', () => {
  it('no source file renders raw HTML', () => {
    const offenders: string[] = []
    for (const file of walk(join(ROOT, 'src'))) {
      const text = readFileSync(file, 'utf8')
      for (const re of FORBIDDEN) if (re.test(text)) offenders.push(`${relative(ROOT, file)}: ${re}`)
    }
    expect(offenders).toEqual([])
  })
})
```

## 7. Playwright（1.65.1）

```ts
// frontend/playwright.config.ts —— Windows 上 vite preview 默认只绑 localhost（::1），必须显式 --host 127.0.0.1 才能被轮询到
import { defineConfig } from '@playwright/test'
export default defineConfig({
  testDir: './e2e',
  use: { baseURL: 'http://127.0.0.1:4173', trace: 'on-first-retry' },
  webServer: {
    command: 'npm run build && npm run preview -- --host 127.0.0.1 --port 4173 --strictPort',
    url: 'http://127.0.0.1:4173',
    reuseExistingServer: !process.env.CI,
    timeout: 120_000,
  },
})
```

`vite preview` 只提供静态产物，`/api` 会 404；完整流程（登录 → 建 Token → 上报 hook → 两步同意 → 断言 hook 回应）需要真实的 `hermes serve`。做法：`webServer.command` 换成一个脚本 `e2e/serve.sh`，它 `hermes migrate` 后用环境变量启动 `hermes serve`（临时 SQLite、固定的 `HERMES_AUTH_JWT_SECRET`、`HERMES_CRYPTO_MASTER_KEYS`，`server.port` 8080），再用 `npm run preview` 加代理把 `/api` 转给 8080；首个用户由 `hermes admin user add --email e2e@example.com --role admin --password-stdin` 创建，直接是已验证状态，绕开邮件验证码。hook 由测试自己用 `playwright.request` 在后台 POST（Token 明文从创建成功页取），页面端点两下“同意”后读 hook 响应。产物预览与 API 不同源时 `preview` 的代理写法与开发时 `server.proxy` 相同。浏览器：`npx playwright install chromium`。

## 8. 完成定义里的检查清单

每个切片合并前：`gofmt`、`goimports`、`vet`、`staticcheck`、`gosec` 无输出；`go test -race` 全绿且覆盖率门槛通过；`HERMES_TEST_PG_DSN` 配好时 PostgreSQL 子测试不再 SKIP；`npm run type-check`、`npm run test:unit`、`npm run test:e2e` 通过；`go test -v ./...` 输出里没有被跳过的测试（PostgreSQL 未配置的那一条除外）。
