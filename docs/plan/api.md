# Hermes 接口契约

> 读者：实现者与维护者。所有 JSON 只表示形态，不是逐字的样例数据。

## 1. 通用约定

- 前缀是 `/api/v1`，内容类型是 JSON（UTF-8）。时间是 RFC3339 的 UTC。ID 是 UUIDv7 字符串。
- 响应包络：

```json
{"success": true, "data": {}, "error": null, "meta": null}
{"success": false, "data": null, "error": {"code": "invalid_credentials", "message": "邮箱或密码不正确"}, "meta": null}
```

- 列表接口用 `page` 和 `limit` 翻页，`meta` 里返回 `total`、`page`、`limit`。只有事件流 `GET /events` 用游标，因为它按顺序交付新事件，不适合按页翻。
- `error` 是带 `code` 和 `message` 的对象，不是字符串。这两条都与通用规则的字面不同，是有意的（ADR-0006）。
- 请求体上限 64 KiB，hook 接收接口是 256 KiB。
- `message` 是给用户看的中文或英文说明，随界面语言变化。`code` 是稳定的机器可读值。

## 2. 错误码

| HTTP | `code` | 含义 |
|---|---|---|
| 400 | `validation_failed` | 参数不合法，`details` 里列出字段 |
| 401 | `unauthorized` | 没带凭证，或凭证无效、过期 |
| 401 | `email_not_verified` | 用户还没有通过邮箱验证 |
| 401 | `account_disabled` | 用户已被停用 |
| 401 | `invalid_credentials` | 邮箱或密码不正确 |
| 403 | `forbidden` | 凭证没有权限，例如用 API Token 访问非 hook 接口 |
| 403 | `registration_closed` | 注册当前没有开放 |
| 403 | `invalid_setup_code` | 首次初始化的初始化码不正确 |
| 403 | `step_up_required` | 当前登录还没有通过邮箱安全验证，高危操作被拦下 |
| 429 | `step_up_locked` | 邮箱安全验证连续输错达到上限，高危功能被临时锁定，`meta.retry_after` 给出秒数 |
| 403 | `region_verification_required` | 异地登录：口令正确但登录地区与可信地区不同，`meta` 带 `challenge_token`、`from_region`、`to_region`、`cooldown_seconds`、`expires_in` |
| 429 | `region_locked` | 异地登录验证连续输错达到上限，登录被临时锁定，`meta.retry_after` 给出秒数 |
| 404 | `not_found` | 资源不存在，或不属于当前用户 |
| 409 | `request_not_pending` | 请求已经结束，不再接受决策 |
| 409 | `already_initialized` | 服务已完成初始化，初始化接口不再可用 |
| 409 | `conflict` | 其它状态冲突 |
| 413 | `payload_too_large` | 请求体超过上限；也用于取原图超过 25MiB 上限（票 54，只提供预览） |
| 429 | `rate_limited` | 触发频率限制，`meta.retry_after` 给出秒数 |
| 500 | `internal` | 服务端错误，响应里不带任何内部细节 |

对不属于当前用户的资源一律返回 404，不泄露它是否存在。

## 3. 鉴权

两种凭证都通过 `Authorization: Bearer <凭证>` 传递，按前缀区分：

| 凭证 | 形态 | 能访问的接口 |
|---|---|---|
| API Token | 以 `hermes_` 开头 | hook 接收接口（purpose=hooks）或代理通道（purpose=agent，第 7.1 节，首帧认证） |
| Access Token | JWT | 除 hook 接收接口之外的全部接口 |

用 API Token 访问其它接口返回 403 `forbidden`。用 Access Token 访问 hook 接收接口返回 401 `unauthorized`。两类 API Token 互斥（票 01）：purpose=agent 的 Token 调 hook 接收接口返回 403 `forbidden`；purpose=hooks 的 Token 连代理通道被拒（`auth_error` 后关闭）。

## 4. Hook 接收接口

`POST /api/v1/hooks/{event}`

请求头带 API Token，请求体是 Claude Code 传给 hook 的原始 JSON。

回应：处理成功一律 HTTP 200，响应体是 hook 回应的 JSON，“不带回决定”是空对象 `{}`。鉴权失败返回 401，请求体过大返回 413，触发限流返回 429。载荷无法处理时仍然返回 200 和 `{}`，让 Claude Code 回到它本来的行为。

| 路径 | Hook 事件 | 用到的载荷字段 | 行为 |
|---|---|---|---|
| `user-prompt-submit` | UserPromptSubmit | `session_id`、`cwd`、`agent_id`、`session_title` | 记录本地活动；`session_title` 只在用户自定义了会话标题时出现，有则存会话行；带上排队指令或回空回应；立即返回 |
| `permission-request` | PermissionRequest | `session_id`、`cwd`、`tool_name`、`tool_input`、`agent_id`、`permission_mode` | 创建请求，等待远程答复。提问（AskUserQuestion）和计划审批（ExitPlanMode）在这里一并处理：请求按问题或计划渲染并代答。PreToolUse 一律回空回应，由随后的 PermissionRequest 承接（原型实测：交回后 15 毫秒内到达） |
| `stop` | Stop | `session_id`、`cwd`、`last_assistant_message`、`stop_hook_active`、`background_tasks` | 见系统设计 3.3 |
| `session-end` | SessionEnd | `session_id`、`reason` | 记录会话结束时间点，让排队的指令失效，立即回空回应 |
| `stop-failure` | StopFailure | `session_id`、`cwd`、`error`、`last_assistant_message` | 附加提醒事件（票 P2-02）：一轮工作因 API 报错异常结束。建 `turn_failed` 提醒（正文取 error 与最后一条回复，截断 4000 字符）并立即发通知——无宽限、无挂起：异常结束不能续做，值守开关对它不起作用。会话置 idle，回空回应 |
| `notification` | Notification | `session_id`、`notification_type` | 附加提醒事件（票 P2-02）：只处理 `notification_type=permission_prompt`（本机出现了不触发 PermissionRequest 的确认弹窗）。该会话已有 pending 请求时不重复（PermissionRequest 已接住）；没有才建 `permission_prompt_seen` 提醒（“本机有确认在等，Hermes 无法代答，请在电脑前处理”）并立即发通知。其它类型（idle_prompt 等）按未知事件回空：不登记会话、不存储 |

其它事件（包括 PreToolUse、SessionStart）也接受，但只回空回应，不处理、不存储。`session_id` 缺失时无法处理，按“载荷无法处理”返回。两个附加提醒事件只提醒、不能远程决策（ADR-0004）；它们不在 Token 的 event_policy 里，接不接入由生成的 hook 配置决定（页面勾选后才写进本机设置），本机发来了服务端就处理。

**经远程助手转发（票 66）。** 事件可能由电脑上的远程助手经 Hook 转发送达，而不是 Claude Code 直连：同一端点、同一把 hooks 用途接入码，回应体原样回到 Claude Code；转发失败（不可达、超时、非 2xx、回应不是 JSON 对象）时放行（空回应）、记本机审计 `hook.relay_failed`，不重试。只转发四个核心事件；`cwd` 不在允许的文件夹里的对话不转发、不联网、不落审计。

**回应只有下面这些形态。** 每一种都由服务端按请求构造，接口不接受客户端直接提交 hook 回应。

| 回应 | JSON |
|---|---|
| 同意 | `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}` |
| 拒绝 | `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"<附言>"}}}` |
| 拒绝并停止 | `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","interrupt":true,"message":"<附言>"}}}` |
| 空回应 | `{}` |
| 提问得到答案 | `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","updatedInput":<原始 tool_input，另加 answers 字段>}}}` |
| 计划被同意 | `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","updatedInput":<原始 tool_input>}}}` |
| 带指令续做 | `{"decision":"block","reason":"<固定说明加指令正文>"}` |
| 附带指令 | `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"<固定说明加指令正文>"}}` |

`answers` 是一个对象，键是问题的原文，值是所选选项的标签。多选时多个标签用逗号连接。`answers` 为空时整条决策被拒。

**生成的 hook 配置。** 创建 Token 的页面从下面的模板生成，用户把它合并进自己的设置文件：

```json
{
  "hooks": {
    "UserPromptSubmit":  [{"hooks": ["<指向 user-prompt-submit 的 hook>"]}],
    "PermissionRequest": [{"hooks": ["<指向 permission-request 的 hook>"]}],
    "Stop":              [{"hooks": ["<指向 stop 的 hook>"]}],
    "SessionEnd":        [{"hooks": ["<指向 session-end 的 hook>"]}]
  }
}
```

每个 hook 对象的形态：

```json
{"type": "http", "url": "<public_url>/api/v1/hooks/<event>", "headers": {"Authorization": "Bearer <API Token>"}, "timeout": <秒>}
```

`timeout` 的取值：`permission-request` 是等待窗口加 30 秒，`stop` 是追问窗口加 30 秒（指定 `token_id` 且该 Token 开启值守时，改用 `stop_hold_seconds` 加 30 秒），`user-prompt-submit` 是 25 秒，`session-end` 是 5 秒，`stop-failure` 是 30 秒，`notification` 是 10 秒。

## 5. 认证

| 方法与路径 | 请求 | 回应 |
|---|---|---|
| `POST /auth/register` | `{email, password}` | 202，恒定回应 `{}` |
| `POST /auth/resend-code` | `{email}` | 202，恒定回应 `{}` |
| `POST /auth/verify-email` | `{email, code}` | 200，`{access_token, refresh_token, user}`，验证后直接登录 |
| `POST /auth/login` | `{email, password}` | 200，`{access_token, refresh_token, expires_in, user}`。近 30 天没有相同浏览器标识的登录时，发新设备提醒邮件。口令正确但来自新的地区时返回 403 `region_verification_required`（不发令牌），见 5.2 |
| `POST /auth/verify-region` | `{challenge_token, code}` | 200，同登录；验证通过后替换可信地区并让其他设备全部下线 |
| `POST /auth/resend-region-code` | `{challenge_token}` | 202，恒定回应 `{}`；60 秒冷却，锁定期间 429 |
| `POST /auth/refresh` | `{refresh_token}` | 200，同登录 |
| `POST /auth/logout` | `{refresh_token}` | 204，吊销这一个登录 |
| `GET /auth/me` | | `{user}` |
| `GET /auth/sessions` | | 登录列表：`{id, user_agent, ip, created_at, last_seen_at, is_current}` |
| `DELETE /auth/sessions/{id}` | | 204 |
| `POST /auth/change-password` | `{current_password, new_password}` | 204，其它登录全部下线 |
| `POST /auth/forgot-password` | `{email}` | 202，恒定回应 `{}` |
| `POST /auth/reset-password` | `{token, new_password}` | 204，所有登录全部下线 |
| `GET /auth/step-up/status` | | `{required, unlocked, expires_at, locked_until, retry_after}` |
| `POST /auth/step-up/request` | | 202，恒定回应 `{}`，给当前用户邮箱发 6 位一次性验证码 |
| `POST /auth/step-up/verify` | `{code, remember_days?}` | 200，解锁状态（形态同 status）；`remember_days` 是「N 天内不再要求」的档位（票 78）：1–7 在本次登录内 N 天不再要求，0/缺省维持 30 分钟滑动窗，超过 7 服务端收敛为 7，负数按 0 |
| `POST /auth/step-up/lock` | | 204，立即清空当前登录的解锁态 |

- 注册、重发验证码、找回密码三个接口无论邮箱是否存在，回应都一样，避免被用来探测邮箱。
- `user` 的形态：`{id, email, role, status, email_verified, created_at, settings}`。
- 口令要求 8 到 128 个字符，不能与邮箱相同。
- 重置链接的形态是 `<public_url>/reset-password#token=<令牌>`。令牌放在片段里，不会随请求发给服务器，也不会出现在来源页里。

### 5.1 高危操作邮箱安全验证（票 26）

云厂商级的二次验证：即使账号密码或登录凭证全部泄漏，操作远程助手、批准权限、创建接入码、修改密码等高危动作都要求当前登录先收一次邮箱验证码并解锁。

- **解锁态绑定当前登录**（`login_sessions.step_up_verified_until`）：换设备、新登录、登出、到期或主动上锁立即失效；refresh 轮换把解锁态原样带到同一登录族的新行，不因续期丢失，也不会被延长。
- **滑动续期**：`unlock_ttl` 默认 30 分钟；每次通过守卫的高危操作把到期时间延长到“现在 + `unlock_ttl`”，且**只延长不缩短**（票 78：记住 N 天后，第一次通过守卫的操作不会把更远的到期缩回 30 分钟）。
- **记住 N 天（票 78，spec 决策 85）**：verify 请求可带 `remember_days`（档位 1/3/7，服务端封顶 7 天），勾选后本次**登录会话内**的解锁到期写“现在 + N×24 小时”——闲置超过 30 分钟不再要求重验；重新登录、换设备、refresh 失效或主动上锁后仍要验证一次（不引入跨登录设备记忆）。账号惩罚锁（连续输错的 30 分钟）期间状态视图照旧不显示已解锁，惩罚锁到期后记住窗口自动恢复有效——旧版 `unlock_ttl` 恰等于惩罚锁时长总能“耗过”，记住 N 天后不能，故在此写明。复用 `step_up_verified_until` 列，无迁移；`/status` 的 `expires_at` 原样反映记住窗口。
- **发码**：`code_ttl` 默认 10 分钟、`resend_cooldown` 默认 60 秒。同一登录重复发码会把上一条未用的验证码作废。验证码只存 Argon2id 散列，明文只出现在邮件里。
- **失败锁定**：账号级累计失败次数（`users.step_up_fail_count`）在 10 分钟滚动窗口内达到 `max_attempts`（默认 5）时，烧毁当前验证码、把 `users.step_up_locked_until` 置为“现在 + `lock_duration`”（默认 30 分钟）、发安全告警邮件，并返回 429 `step_up_locked` + `meta.retry_after`。锁定期间禁止发码与验证；计数与锁定状态落库，服务重启不丢失。到期后自动恢复。
- **受守卫保护的端点**（认证之后、业务处理之前拦截）：
  - `POST /agent/sessions`、`POST /agent/sessions/resume`、`POST /sessions/{id}/messages`
  - `POST /agent/sessions/interject`（票 67；插话的设备签名在电脑上的远程助手验证，与发消息同一道门——服务器只验信封形状）。票 70 起它是给电脑上的对话留话的入口（票 73 起明确定位为“显式留话接口，继续保留”）：收件箱的挂起卡片、提醒详情页、会话详情页的指令页签都走它；原先只要邮箱安全验证的 `POST /sessions/{id}/instructions` 已停用
  - `POST /agent/conversations/{id}/say`（票 73；对话页统一输入框的“统一发话”：服务器按**谁在驱动**选路，请求里的两份设备签名仍由电脑上的远程助手验证，服务器只验信封形状；见 §7.2“统一发话（票 73）”）
  - `POST /agent/proxies/{id}/pair`（票 24 设备配对，复用同一守卫）
  - `POST /tokens`、`POST /auth/change-password`
  - `POST /requests/{id}/decision`：**仅** `type=allow` 与 `type=answer`（批准权限/计划、回答提问后 AI 会继续执行）；`deny` 与 `handback` 永远免拦截。拒绝可以带附言或 `interrupt`，同样不拦。
- **永远免拦截的止损通道**：所有只读接口、拒绝权限（`deny`）、打断/停止会话（`interrupt`/`stop`/`stop-all`）、退出登录，以及验证接口自身。
- **安全降级**：`auth.step_up.enabled` 默认 true；没有可用 SMTP 时装配层把守卫关闭并打 WARN，不把用户锁在门外（status 返回 `required=false`）。

### 5.2 异地登录地区守卫（票 25）

每个账号只保留**一个可信地区**（默认城市级）：登录时先校验口令与账号状态，之后才比对本次登录 IP 的离线归属地。密码错误绝不触发地区检查，也不泄露账号所在城市或锁定态。

- **地区解析**：本地离线 ip2region 数据库（`auth.region_guard.geoip_db`，IPv6 可选 `geoip_db_v6`），零外网请求。比对键按 `granularity` 构造：`city`（默认）= `国家|省份|城市`，`province` = `国家|省份`。库里查不到的公网地址按 `unknown` 处理。
- **放行与记录**：内网/回环地址（`127/8`、`10/8`、`172.16/12`、`192.168/16`、`169.254/16`、`::1`、`fc00::/7`、链路本地）直接放行且**绝不覆盖**可信地区。首次公网登录记录该地区；同一地区直接放行。
- **跨地区登录**：不发令牌，向账号邮箱发 6 位一次性验证码（复用 `email_codes`，`purpose=login_region`；`code_ttl` 默认 10 分钟、`resend_cooldown` 默认 60 秒），并返回 403 `region_verification_required`。挑战令牌是 HMAC 签名的短期令牌（10 分钟），绑定账号、目标地区与登录 IP，成功一次后失效；**验证码永远不会出现在响应里**。
- **验证通过**（`POST /auth/verify-region`，同一事务）：消费验证码、清零失败计数与锁定、**直接替换**可信地区（`unknown` 不写入）、吊销该账号全部其他登录（`revoke_reason=region_changed`）、签发新的登录令牌。邮箱刚刚验证过，新登录同时获得 5.1 的高危操作解锁态，不再重复要码。会发“登录地区已变更，其他设备已下线”通知邮件。
- **失败锁定**：账号级 `users.region_fail_count` 在 10 分钟滚动窗口内达到 `max_attempts`（默认 5）时，烧毁验证码、把 `users.region_locked_until` 置为“现在 + `lock_duration`”（默认 30 分钟）、发安全告警邮件，并返回 429 `region_locked` + `meta.retry_after`。锁定期间登录也返回 429；到期后自动恢复。计数与锁定状态落库，重启不丢失。
- **安全降级**：`auth.region_guard.enabled` 默认 true。未配置 `geoip_db`、数据库加载失败，或没有可用 SMTP 时，装配层把守卫关闭并打 WARN——绝不把用户锁在门外。
- **配置**：`auth.region_guard.{enabled, geoip_db, geoip_db_v6, granularity, code_ttl, resend_cooldown, max_attempts, lock_duration}`。

## 6. API Token 与 hook 配置

| 方法与路径 | 请求 | 回应 |
|---|---|---|
| `POST /tokens` | `{name, purpose?, watch_mode?, event_policy?, stop_hold_seconds?}` | 201，`{id, name, token, created_at}`。`token` 是明文，只在这里出现一次 |
| `GET /tokens` | | 列表，不含明文：`{id, name, public_id, purpose, watch_mode, event_policy, stop_hold_seconds, created_at, last_used_at, revoked_at}` |
| `PATCH /tokens/{id}` | `{watch_mode?, event_policy?, stop_hold_seconds?}` | 更新后的 Token，字段同列表条目 |
| `DELETE /tokens/{id}` | | 204，吊销 |
| `GET /tokens/hook-config` | `?token_id=&extras=` | 模板与说明：`{public_url, note?, events: [{key, label, required}], hooks, timeouts, instructions: {user, project, extras}}` |

- 名称 1 到 64 个字符。每个用户最多 20 个有效的 Token。
- `purpose` 是 Token 用途的封闭词汇（票 01，只增不改）：`hooks`（默认，本机 hook 上报）或 `agent`（远程代理接入，ADR-0013）。前缀都是 `hermes_`，用途区分不换前缀。两类 Token 互斥：`agent` 调 hook 接收接口 403；`hooks` 连代理通道被拒。前端 Tokens 页把 `agent` 显示为“代理”。
- 每个 Token 带值守策略（ADR-0007）：`watch_mode` 默认 `false`；`event_policy` 是四个事件键（`permission-request`、`stop`、`user-prompt-submit`、`session-end`）到 bool 的映射，缺省键视为接入，出现未知键返回 400；`stop_hold_seconds` 范围 15 到 600，默认 300。创建后可随时 `PATCH`，修改立即生效，不需要重启 Claude Code。
- `event_policy` 在回应里总是补齐四个键，缺省视为接入。`PATCH` 里给出的 `event_policy` 是整张映射的替换值。
- `GET /tokens/hook-config` 指定 `token_id` 时核心事件只包含该 Token 接入的，未接入的核心事件不出现在 `hooks` 与 `timeouts` 里；值守开启时 `stop` 的超时是 `stop_hold_seconds` 加 30 秒。`events` 清单始终带出两个附加提醒事件（`stop-failure`、`notification`，`required: false`）：它们不在 event_policy 里，只在 `extras` 参数点名（逗号分隔的路径键）时才写进 `hooks` 与 `timeouts`——模板生成是纯函数，未知键忽略。未指定 `token_id` 时返回全部核心事件，并在 `note` 里说明如何按 Token 过滤。别人的 `token_id` 返回 404。
- 两个附加提醒事件只提醒、不能远程决策：`instructions.extras` 说明这一边界，页面的勾选项默认不选。
- 模板里的 Authorization 值是占位符 `Bearer __TOKEN__`，由页面用创建时拿到的明文替换。服务端不保存明文，所以事后无法再生成带 Token 的配置。
- `instructions` 是两段说明文字，分别告诉用户用户级配置和项目级配置放在哪个文件里，以及项目级配置不要放进可提交的文件。

## 7. 请求与决策

| 方法与路径 | 请求 | 回应 |
|---|---|---|
| `GET /requests` | `?status=pending\|done\|all&kind&tool_name&token_id&session_id&from&to&risk&decision_via&q&page&limit` | 请求列表（带筛选，meta 给 total） |
| `GET /requests/stats` | `?from&to`（RFC3339，缺省近 7 天） | 请求统计 |
| `GET /requests/export.csv` | 同列表的筛选参数 | CSV 下载（attachment） |
| `GET /requests/{id}` | | 请求详情 |
| `POST /requests/{id}/decision` | 见下 | 200，`{status, response_status}`；已结束时 409 `request_not_pending` |
| `GET /notices` | `?page&limit` | 提醒列表 |
| `GET /notices/{id}` | | 提醒详情，条目与列表同形（正文已解密）；非属主 404 |
| `POST /notices/{id}/read` | | 204 |
| `POST /notices/{id}/end` | | 204，结束这次值守等待（让 Claude 本轮停止）；非 turn_finished 的提醒 409 |

- 列表筛选（P2-01）：`status` 取 `pending`（默认，收件箱）、`done`（全部终态）或 `all`；`kind` 是请求类型；`tool_name` 精确匹配；`token_id` 经会话行关联到上报 Token；`session_id` 是会话行 ID；`from`/`to` 是 `created_at` 的闭区间（RFC3339）；`risk=true` 只取 `risk_flags` 非空的行；`decision_via` 取 `web|api|system`；`q` 是 `summary` 的子串匹配（明文 ≤200 字，正文加密，不做全文检索）。全部条件叠加属主隔离。列表条目带 `content_available`：正文超保留期（7 天）被置空后为 `false`，页面据此如实标注“正文已过期清除”。
- `session` 块在列表条目、详情与 `request.created` 事件载荷三处同形（票 02）：`title` 是用户自定义的会话标题（空串表示没有）、`short_key` 是会话标识的末 4 位（子代理行取 `agent_id` 末 4 位，转小写）、`sub_agent` 标记子代理行；`cwd`、`state` 保留。
- 提醒条目（列表与详情同形）带会话摘要块 `session: {id, display_name, short_key, sub_agent, exists}`（票 03）：`display_name` 标题优先（没有标题用项目名）、`short_key` 取会话标识末 4 位、`sub_agent` 标记子代理行；`exists=false` 表示会话行已被到期清理，块里只带 `id`、其余为空值，接口照常 200；`session_id` 保留。`notice.created` 事件载荷的 `session` 块与之同形（摘要视图，不含正文）。

统计回应（键与口径）：

```json
{
  "total": 12, "pending": 2, "decided": 10,
  "by_status": {}, "by_decision_type": {}, "by_decision_via": {},
  "avg_wait_seconds": 42.4, "median_wait_seconds": 30, "wait_samples": 10,
  "timeout_count": 3, "timeout_rate": 0.25,
  "local_handled_count": 2, "local_handled_rate": 0.1666,
  "risk_count": 1, "risk_rate": 0.0833,
  "by_token": [], "by_project": [], "by_tool": [],
  "turn_count": 34, "turn_count_approx": true
}
```

- 等待时长是 `created_at → decided_at`，未决策不计。超时是 `expired`/`denied_timeout` 的占比；本地先处理是 `client_gone` 的占比；比率分母是 `total`。`by_token`/`by_project`/`by_tool` 是按计数降序的分桶数组。
- `turn_count` 是时间范围内 `Stop` 入口事件数的近似轮次（一轮结束对应一次 Stop，压缩继续、异常中断会偏离；入口记录超保留期整行删除），`turn_count_approx` 恒为 `true`，客户端必须如实标注。`meta` 回显 `from`/`to`。

CSV 导出：列固定为 `id, created_at, kind, tool_name, summary, status, decision_type, decision_via, risk_flags, token_name, project, wait_seconds`，不含加密正文；`wait_seconds` 只对已决策的行给 `created_at → decided_at` 的整数秒。防公式注入：以 `= + - @` 开头的单元格加前导单引号；UTF-8 带 BOM；`Content-Disposition: attachment; filename="requests-<日期>.csv"`；最多 10000 行。

请求详情：

```json
{
  "id": "…", "kind": "permission", "status": "pending", "hook_event": "PermissionRequest",
  "tool_name": "Bash", "summary": "npm test",
  "content": {"command": "npm test", "description": "运行测试"},
  "risk_flags": [], "decision": null,
  "session": {"id": "…", "project_name": "hermes", "cwd": "/x/hermes", "state": "waiting",
              "title": "修复登录页", "short_key": "c3d4", "sub_agent": false},
  "token": {"id": "…", "name": "工作笔记本", "purpose": "hooks"},
  "created_at": "…", "wait_until": "…", "seconds_left": 240
}
```

`token.purpose`（票 28）是来源接入码的用途：`agent`=远程助手会话，`hooks`=本机上报；网页只在 `kind=permission` 且 `purpose=agent` 的 pending 请求上显示“本对话内不再询问”。

`content` 对提问类是 `{questions: [...]}`，对计划类是 `{plan: "…"}`。请求结束后 `decision` 给出类型、附言或答案，以及它是从网页还是 API 提交的。详情在代理发过挑战时带可选 `agent_challenge: {proxy_fp, risk, risk_reasons?, tool_use_id, nonce, expires_at, proxy_sig}`（票 24 方向 2）：网页用本地保存的代理公钥验签，失败即禁用批准。票 27 起视图另带 `agent_risk`（`green|yellow|red`）与 `agent_risk_reasons`（代理本机判定，只随 pending 请求的内存挑战存在）；代理原因去重并入现有 `risk_flags`（新增 `out_of_whitelist` / `disallowed_mcp`），红色在网页审批卡与请求详情显示醒目警示。

决策的请求体按请求类型区分：

| 请求类型 | 允许的决策 |
|---|---|
| `permission` | `{type: "allow"}`；`{type: "deny", message?}`；`{type: "deny", interrupt: true, message?}`；`{type: "handback"}`；allow 可带可选 `approval`（票 24，形状校验后原样透传到代理）与可选 `remember_tool: true`（票 28，仅远程会话；见下） |
| `question` | `{type: "answer", answers: {…}}`；`{type: "deny", message?}`；`{type: "handback"}` |
| `plan` | `{type: "allow"}`；`{type: "deny", message?}`；`{type: "handback"}` |

附言最多 2000 个字符。`answers` 的键必须是该请求里的某个问题原文，值必须是该问题里的选项标签，否则整条决策被拒。

**`remember_tool`（票 28，“本对话内不再询问”）**：只允许 `type=allow` + `kind=permission` + 请求来源是远程（agent）会话；任何其他组合返回 `400 validation_failed`（`remember_tool.permission_allow_only` / `remember_tool.agent_only`）。该标记不落库（与 `approval` 同一内存透传方式，零迁移）：请求域在决策落库前暂存、持有调用收尾时取走，放进 `permission.decision.remember_tool`；代理验签（`require_signed` 要求时）通过后记住工具名。

### 7.1 代理通道（远程代理，ADR-0013，票 01）

WebSocket 端点 `GET /api/v1/agent/ws`（`wss://…/api/v1/agent/ws`）。只有 purpose=agent 的 API Token 能连；认证不在 URL 也不在请求头——**首帧认证**：

- 连接建立后 30 秒内首帧必须是 `{type:"auth", token:"hermes_…", proto:1}`；认证前收到的帧一律丢弃。校验失败、超时或用途不对：回 `{type:"auth_error"}` 后以 1008 关闭。成功回 `{type:"auth_ok", agent_id:"<token public_id>"}`。
- 同一 IP 未认证并发连接上限 5，超出的连接在升级前被 429 拒绝。
- 帧 JSON 封闭词汇（只增不改）：代理→服务器 `messages.append`、`messages.delta`、`session.state`、`whitelist.announce`、`permission.request`、`resumable.report`、`dir.report`、`folders.report`、`image.chunk`、`pong`/`ping`/`error`；服务器→代理 `session.start`/`session.resume`/`session.stop`/`session.interrupt`/`message.send`/`session.follow`（票 64 接入跟随：认证通过后按行直写；票 65 起 `POST /agent/sessions/follow` 也会下发）、`permission.decision`、`resumable.query`、`dir.list`、`folders.query`、`pair.request`、`pair.result`、`image.fetch`/`image.ack`/`image.cancel`、`ping` 与错误帧（票 01 打通通道，票 02 接入业务处理，票 03 接入权限转发，票 05b 接入可续开查询，票 07 接入实时流式，票 12 接入子目录列举，票 21 接入对话内停止，票 24 接入设备配对，票 54 接入实时图片，票 58 接入模型切换——服务器→代理新增 `session.set_model`，代理→服务器新增 `session.model_result`，两者只在切换请求与其回应里出现；票 67 接入插话——服务器→代理新增 `instruction.interject`，代理→服务器新增 `instruction.result`，两者只在插话请求与其回应里出现）；代理→服务器另有 `devices.report`（已配对设备清单的只读上报）。
- **帧读上限（票 43，spec 决策 50）**：代理通道的 WS 读上限按认证状态分档——首帧认证前 32 KiB（首帧只有 Token 与协议版本），认证通过后 4 MiB（业务帧是整包的：`messages.append` 一轮/整份回填、列表回报）。代理反过来读服务器帧的上限是 1 MiB。客户端超过读上限时连接按 1009 关闭，服务端日志写明 `read limit`、Token 与上限；代理侧不再发无界帧：`messages.append` 按 256 KiB 序列化预算分帧（单条超预算独占一帧、顺序不变），`resumable.report` 的展示名与摘要同样截断到 120 字。
- `session.state`（代理→服务器）：`{type, seq, session_row_id, claude_session_id, state, reason?}`，state 取封闭词汇 `spawning|running|idle|exited|error`。服务器映射到会话行：spawning/running→`running`、idle→`idle`、exited/error→`ended`（记 ended_at），claude 会话键一并刷新（分叉续开的新 ID 落到目标行）。行不存在回错误帧 `unknown_session`。**退场原因 `reason`（票 75，可选，封闭词只增不改）**：只随 `state=exited` 出现，`reason=idle` 表示一轮结束后空闲到点的自动退场（远程助手配置 `sessions.idle_exit_minutes`，默认 10 分钟；0 关闭）——服务器把行收敛为 `idle`（不记 `ended_at`、不发 `agent.session_ended`，行照常留在“打开着的对话”组），下一条消息走既有的自动续开；缺省与未知 reason 按老语义收敛 `ended`（老代理不带 reason、用户点结束/崩溃的上报均不变）。已被用户/服务器结束的行（prior=ended）不被迟到的空闲退场帧复活（重放帧同样）。**已知限制**：空闲退场后下一条消息会自动续开，付一次 CLI 启动固定成本（init ≈3.5 秒，与记录大小基本无关）与模型往返，续开边际成本实测见 research §13.13。代理连接下线时，该代理 Token 名下未结束的会话被标记 `ended`（web 显示离线，可 resume）；重连后代理重报实际状态纠正。**重连登记处补一次残留对账（票 27）**：同一 Token 的新连接替换旧连接时旧连接的移除不会触发下线回调（比较锚点），因此新连接登记时先把该 Token 名下仍为 running/waiting 的行标 `ended`——随后代理只重报存活会话，活行被写回 running，未重报的行保持 ended，不再残留“无存活进程却仍为 running”。
- 一轮结束提醒（票 06，spec 3 决策 10）：`session.state` 的 `running`/`waiting`→`idle` 迁移会创建一条 `turn_finished` 提醒并**立即通知**（无挂起窗口——web 输入框就是常开续聊通道）；正文取该会话最后一条 `assistant` 消息。`idle`→`idle`、`ended`→`idle` 不提醒：代理重连会重报当前状态（断联时服务器已把未结束会话标成 `ended`），不能因此重复刷提醒。提醒创建是尽力而为，失败只记日志、不影响状态落行。
- `whitelist.announce`（代理→服务器）：`{type, seq, folders:[...], claude_version, paused?, models?, efforts?, default_model?, default_effort?}`，每次连接认证通过后上报。**可选模型（票 58）**：`models` 是 `[{id, label}]`（id 是 `--model` 原样值，`default` = 不带参数；label 是尽力而为的真实模型名），`efforts` 是 `low|medium|high|max` 的子集，`default_model`/`default_effort` 是新对话缺省值（可空）。老代理不带这些键 → 全为空，网页不出下拉、行取值恒空。清单由代理本机配置决定，服务器只登记与展示（离线保留最后已知快照，票 36）；`paused`（票 27）是代理本机急停状态——状态切换（false→true / true→false）时立即重发一次。服务器只登记与展示（本地配置权威），断线即失效（票 36：仅指白名单门禁——`GET /agent/proxies` 的展示快照跨断线保留最后上报）；`GET /agent/proxies` 带出 `paused`，网页助手卡片显示“已暂停”、该助手的对话禁用发送（查看历史、拒绝、停止不受限）。`session.start`/`session.resume` 的白名单校验以当前连接的上报为准，未上报或目录不在其子树内按 409 `agent_offline` 拒绝。**白名单条目 = 目录子树**（票 12，spec 决策 17，取代决策 6 的“精确目录”表述）：一个条目放行“该目录及其全部子目录”——前缀匹配收在分隔符边界上（`C:/work` 放行 `C:/work/demo`，不放行 `C:/work2`），Windows 大小写不敏感（沿用 `SameDir` 的平台语义）；服务器与代理共用同一判定（`UnderWhitelist` 纯函数，两侧对账）。白名单根仍由用户本机配置（本地配置权威），子树放行不跨信任边界。
- `session.start`（服务器→代理）：`{type, seq, session_row_id, claude_session_id, cwd, text, model?, effort?}`，claude_session_id 是服务器预分配的会话键（代理以 `--session-id` 下发）。`model`/`effort` 是票 58 的可选取值（会话行上的值；空 = 代理配置的缺省；`default` = 不带 `--model`），代理据此追加 `--model`/`--effort`。`session.resume`：`{type, seq, session_row_id, claude_session_id, cwd, fork, import_history?, model?, effort?}`——原地续开（同 id）或分叉续开（`--fork-session`，新 ID 经 session.state 落回目标行，ADR-0014）。**接管活跃守卫（票 22，spec 决策 34）**：`fork=false` 的原地续开就是接管路径（有行 hook 源、无行+folder 单线两路同帧）——代理在 spawn 前检查目标 transcript（`~/.claude/projects/<编码目录>/<会话键>.jsonl`，与历史回填同一定位）的修改时间，**60 秒内有写入即拒绝接管**：回错误帧 `session_active_locally`（`received` 帧型，`message` 带面向用户的原因“该会话最近仍有活动，可能正在电脑上运行；确认停止后重试”），不 spawn、不占并发名额，服务器照旧只记日志；transcript 缺失（本机没有该会话的记录）与 `cwd` 缺失不拦——守卫只挡“确实活跃”，不锁死正常续开。`fork=true` 写新文件无并发风险，不检查。窗口常量 `TakeoverActiveWindow = 60s`、判定为纯函数，时钟可注入（`SessionConfig.Now`），阈值两侧行为由注入时钟的用例钉住。`import_history` 是历史回填标记（票 20，spec 决策 32）：目标会话行当前没有任何 agent 消息时置 true——代理据此读取本机 transcript（`~/.claude/projects/<编码目录>/<会话键>.jsonl`），把其中的 user/assistant 历史按原顺序、原 timestamp 经 `messages.append` 回填上传（thinking/tool 内部结构不上传，tool_use/tool_result 沿用一行摘要规则）；回填后与回填内容重复的 replay 用户回显丢弃（防重复），行上已有消息时不再置位（agent 重启重复 resume 不重复回填）。`message.send`：`{type, seq, claude_session_id, session_row_id, cwd, text, model?, effort?}`——cwd 是会话行的权威工作目录（票 10 场景 C）；`model`/`effort` 是会话行当前取值（票 58：代理重启后的自动续开只能从帧里拿到取值）：代理对无存活进程的行（进程已退出/代理重启）据此按原会话原地 `--resume`（fork=false，ADR-0014）自动续开后再投递消息，白名单与并发上限照旧（spec 3 决策 6，本地配置权威）。**单写者的两条守卫（票 64，spec 决策 73）**：(A) 无存活进程的行自动续开前先等本行上一个进程真正退出（事件通道可能先于进程关闭），再过活跃守卫——本机 transcript 最近 60 秒内有写入**且**这笔写入不能归因于远程助手自己刚退出的进程（“结束”之后 60 秒内再发消息不被误拒），才算电脑上的窗口还在写，命中回错误帧 `session_active_locally`（`received=message.send`）不续开；`when_local_active: allow` 照旧放行。(B) 进程存活期间检出本机窗口写入的行（上下文已旧）：下一条空闲时到达的 `message.send` 先过 (A) 的守卫，通过后按票 58 的原地重启（等旧进程退出再 `--resume`，读得到完整记录）把这条消息作为首条输入写出，模型与推理强度沿用当前取值，审计 `follow.relaunch`（`reason=stale_context`/`spawn_failed`）；进行中的消息照旧并入当前轮。cwd 缺失（旧服务器帧）仍回 `unknown_session`。代理侧拒绝回错误帧（`folder_not_allowed`/`session_limit`/`unknown_session` 等；票 27 起错误帧带 `session_row_id` 与 `received`，服务器把拒绝变成用户可见结果，见下）。`session.interrupt`（服务器→代理，票 21，spec 决策 33）：`{type, seq, session_row_id, claude_session_id}`——打断当前生成：代理只发 claude 的 `control_request interrupt`，**不关 stdin**——进程保留，claude 中断当前动作并吐 result（`error_during_execution`），打断痕迹与 result 摘要照常上传，会话回到可继续状态；这是与 `session.stop`（打断+关 stdin=跑完当前轮即退出，web 可 resume）的本质区别。幂等：claude 对空闲进程 Interrupt 无害（重复点击/已 idle 再点安全）；行无存活进程回错误帧 `unknown_session`（服务器只记日志）。
- `session.set_model`（服务器→代理，票 58）：`{type, seq, request_id, session_row_id, claude_session_id?, model, effort, auth?, client_ip?}`——切换下一轮的模型/推理强度。代理走与续开同一入口门（签名 + 急停 + 限流，审计动作 `session.set_model`），按本机清单解析取值：清单外回 `model_not_allowed`（错误帧带 `session_row_id` 与白话 `message`）；通过则记下“下一轮取值”并回 `session.model_result`（`{type, seq, request_id, session_row_id, model, effort}`，本帧只回应 `session.set_model`）。**下一轮生效**：正在跑的轮次完全不碰；会话 idle 时收到下一条 `message.send`，代理关旧进程 stdin、等它真正退出（到点 10 秒 Kill），再以 `--resume <sid> --model X --effort Y` 原地重启并把这条消息作为首条输入——会话对象不删、不上报 `exited`、保留 transcript 行身份与“本对话内不再询问”。重启 spawn 失败回 `spawn_failed`（`received=message.send`）并走原收尾。老代理收到 `session.set_model` 回 `unknown_frame`（水位照常推进），服务器映射成“请先更新远程助手”。
- `instruction.interject`（服务器→代理，票 67，ADR-0018）：`{type, seq, request_id, session_row_id, claude_session_id, text, hook_only?, auth?, client_ip?}`——插话的往返验签。`session_row_id` 是**本机行** ID（代理不认识它也不需要：代理只过入口门、验签、回执，不起进程、不找会话）；`claude_session_id` 是会话键（只给审计对照）；`text` 是服务器收到的原文（首尾已 trim）；`hook_only`（票 69）为真表示只走 hook 通道——本机行值守挂起中（`followup_until` 未到期）时服务器置真：那时 Stop hook 正在等回应，队列一有指令立刻 `followup` 送达，比收件箱更准，不冒收件箱在挂起期间行为未实测的险；老服务器不带此键，代理缺省当假。代理走与 `message.send` 完全相同的入口门（急停、`mode=off`、每小时限额、`require_signed=all` 时验签），签名动作 `instruction.interject`、载荷 `{"session_row_id", "text"}`（键序即此；签名串、容差、nonce 去重与 `message.send` 全部相同），通过后回 `instruction.result`：`{type, seq, request_id, session_row_id, delivered_via?, fallback_reason?}`。票 69 起代理在回执里回答投递去向：`delivered_via=inbox` 表示已把正文写进该会话的收件箱——服务器不经事件认领、直接建 `status=delivered、delivered_via=inbox` 的指令（`delivered_event_id` 为空）；空或缺席（老代理）＝没走收件箱，照票 67 建排队指令；其他非空值按空处理并记 Warn。`fallback_reason` 是封闭词汇，只进服务器日志与审计 Meta：`hook_only`（服务器要求只走 hook）、`no_inbox`（没有条目）、`folder`（条目的 cwd 不在允许的文件夹）、`owned`（本代理对该会话键有存活进程）、`connect_failed`、`write_failed`、`timeout`、`internal`——不含地址、令牌与错误原文。拒绝走既有错误帧（`received="instruction.interject"`，带 `session_row_id`），服务器按本机行 ID 找等待中的 HTTP 请求；同一本机行同时只允许一条插话在途（服务器互斥）。老代理回 `unknown_frame` → 409 “请先更新这台电脑上的远程助手，再插话”。服务器等待上限 15 秒（`agent.interject_timeout`），超时 504 `agent_offline`；**应答通过才入队**——指令挂在本机行上、`on_stop=true`，送达由既有指令通道承担（ADR-0008）。票 69 起“送达”多一条不经事件认领的路：过门后代理可能先经本机收件箱投递（ADR-0018 补充）——收件箱地址与令牌只在那台电脑上（转发 hook 记在本机文件），不进任何帧，服务器与网页永远不知道某台电脑有没有收件箱；投不进去就退回 hook 通道排队。老代理不带 `delivered_via`，服务器按空处理，与票 67 逐字节一致。
- 出站帧两侧都带连接内 seq（从 1 连续递增）：服务器→代理的 seq 由服务器盖章，代理按它做入站指令幂等；重连后两侧序号都重新从 1 起。
- 业务帧带 `seq`（连接内从 1 连续递增）：服务器只处理 `seq` 为上一帧+1 的帧，重复/乱序/跳号按幂等丢弃——重发无害，是断线重连的去重依据。**保活与错误帧也消耗 seq**：代理出站写循环给每一帧（含 `ping`/`pong`/`error`）盖连接内自增序号，服务器对它们静默受理但同样推进水位（票 07：不推进会让紧随其后的 `messages.append` 永久错位被吞）。`session.state` 与 `whitelist.announce` 与其他业务帧同一严格门：重复/乱序/跳号不登记、不落行、不推进水位。
- `messages.append`：`claude_session_id` 是会话行 ID，必须是本 Token 属主的会话。服务端按会话分配服务端 `seq`（每会话单调递增；并发追加撞唯一索引时被跳过或失败的那条会留下缺口）、文本记录级加密落库（`agent_messages`），并发布 `agent.message` 事件（payload 只带 `claude_session_id` 与 `max_seq`，消息内容走 REST 增量拉取）。会话不存在或不属该属主回错误帧 `unknown_session`；角色/内容类型超出封闭词汇回 `invalid_frame`。工具过程摘要按票 11 收紧（spec 决策 16，文本契约只增不改）：`tool_use` 上传 `调用工具 <短工具名>：<一行摘要>`——MCP 工具（`mcp__server__tool`）剥前缀只留工具名，参数按 query/prompt/url/command/path/file 优先级挑最有信息量的一个、其余不上传（非 MCP 工具维持字段平铺）；`tool_result` 只上传一行摘要（~80 字截断，能 parse 成 JSON 数组的折成“N 条结果”式描述，失败回退原文一行化；`is_error` 的“工具出错：”前缀保留）——完整 input 与完整结果不出代理。**消息来源标注 `origin`（票 33，可选字段，封闭词汇只增不改）**：空=实时会话流；`local_window`=接管后被本机旧窗口写入、由代理监视补传的消息。服务器校验词汇（词汇外整帧 `invalid_frame`）并落 `agent_messages.origin` 列，网页据此渲染“本机窗口”徽标。**消息幂等键 `uuid`（票 64，可选字段）**：每条消息可带 `uuid`——1–128 字符、只含 `A-Za-z0-9:#._-`，违规整帧 `invalid_frame`（与 origin 同口径）。取值规则：记录行折算的消息写 `<行uuid>#N`（N 是该行折算出的消息序号，0 起），提示行固定 `hermes:note:local_window`；缺省即旧语义。服务器按（对话、uuid）去重（迁移 00017 的 `source_uuid` 列与唯一索引 `ux_agent_messages_uuid`）：已存在的跳过——不占 `seq`、不发 `agent.message` 事件，整帧都是重复就不发事件（水位照常推进，代理不用重发）。存量行（还没有任何带 uuid 的消息）第一次收到带 uuid 的帧时按内容一对一匹配（role、content_type、text 全等，created_at 相差不超过 60 秒，取最近 600 行解密后比），只此一次，之后按 uuid；被吸收的消息把它的 `uuid` 记到匹配到的那条存量行上，所以代理重启后重传同一段尾部不会重复。撞唯一索引时按 uuid 再查一次：uuid 已在库里才算重复；不在（撞的是序号，消息没有落库）则回错误帧，由代理重发。
- **跟随（票 64，spec 决策 71，取代票 33 的“接管后排他 + 进程退出即停的监视”）**：远程对话持续显示电脑上的窗口对同一会话新写的内容——监视器不再挂在进程上，而是归“跟随条目”所有，从登记起一直轮询到远程助手退出。登记来源两处：spawn（新建/续开/分叉/换模型重启）与服务器在认证通过后按行直写的 `session.follow`——该接入码名下 cwd 非空的每个对话行一帧 `{type, seq, session_row_id, claude_session_id, cwd, import_history?}`（`import_history` = 行上没有任何消息，false 时键省略；`unspawned` = 这条行是只读跟随行、从未起过进程，代理据此不套用退出宽限与观察期，电脑上新写的内容下一拍直接上传；普通行不带；重复收到幂等；依赖缺省或查询失败不发，下次重连再发）。登记校验与 spawn 同一把尺子：`cwd` 必须在允许的文件夹里、会话键只接受 UUID 形态，不合的不登记。轮询沿用 `security.transcript_watch_interval`（默认 5s、0/负数关闭）与观察期 `security.transcript_watch_probation`（票 40 的未知行观察期只在网页这边的进程存活期间及其退出宽限内生效）：半行留到下次补齐、损坏行跳过记日志、`sessionId` 不匹配的行忽略；**外部判定**靠行 uuid——自己子进程产出的行 uuid 已随事件流注册，对不上的 user/assistant 文本行即外部行（行内无 uuid 时退化为整行哈希）。进程存活期间与退出后的 2 分钟宽限内，外部行按票 20 的折算规则上传（只取 user/assistant 文本，thinking/内部结构不上传、tool 折一行摘要；role 随行、原 timestamp、带 `origin=local_window`）并逐条带幂等键 uuid（`<行uuid>#N`）；**宽限期过后没有进程则直传**：新增的 user/assistant 行跳过 uuid 判定、已发提示与观察期直接进上传（内部行、`sessionId` 不符、合成行照旧跳过；打断标记行与同步尾部同一口径不上传）。**同步尾部（断档补齐）**：收到 `session.follow` 时、以及行已有消息时的 spawn（取代“只在 import_history 时回填”）都读记录文件尾部（最近 200 条 / 256 KiB；超出的更早内容不传，也不加提示行），逐条带 uuid 上传——`import_history=true`（行上没有消息，第一次同步）不带 `origin`，否则带 `origin=local_window`；跳过实时路径从不上传的两类行（正文为 `No response requested.` 的合成助手行与打断标记行）。记录文件读取失败时不同步、也不起监视器（从文件头起会把整份记录当成新增），条目保持未同步，下次收到 `session.follow` 再补。每会话首个外部批次先补一条 `role=system` 提示，文案是中性说法（“电脑上的窗口也在继续这条对话，这里会跟着显示它新写的内容”）、uuid 固定 `hermes:note:local_window`——靠服务器的 uuid 去重做到每条对话只出现一次，代理重启不再重复。本地审计：`watch.foreign_write`（每批本机窗口行）、`follow.sync`（每次尾部同步，0 条也记）、`follow.relaunch`（守卫 (B) 的重启）。**方向性限制（已知限制）**：外部行不注入远程 claude 的上下文（CLI 无法向运行中的交互进程注入），旧窗口也看不到远程消息；在网页上聊过后要回电脑上继续，先在那边重新打开该会话（没重开的窗口里打字不检测）。
  - **跟随行（票 65，spec 决策 79 修订）**：“看进展”让本机对话与可续开的电脑上的条目不必接管也能跟随，内容落在一条**跟随行**上（归远程助手接入码，`agent_id` 为空，建行即 `state=ended`、`ended_at=建行时刻`，`view_only=true`）。两种建行方式都经 `POST /agent/sessions/follow`：传 `local_session_id`（本机对话行 ID）时复制本机行的会话键、目录、项目名与标题，`follows_session_id` 指向本机行；传 `session_key`+`cwd`（可续开列表里电脑上的条目）时取请求的键与目录、`project_name=cwd 末段`、标题为空、`follows_session_id` 为空（靠 `view_only` 识别）。所有“这是跟随行”的判定一律看 `view_only`：不进 `GET /sessions`（任何 state）、不进置顶组与“停止全部”（建行即 ended 天然不含），但仍在认证后 `session.follow` 的按 Token 清单里（离线恢复的补齐通道）。同一目标重复调用回同一跟随行、在线时每次重发 `session.follow`（`import_history = 跟随行上没有消息`）；同键在本代理下已有非 `view_only` 的行（票 65 前接管留下的）时不建新行、不改它，直接对它下发并回它的 ID。接管复用跟随行（`takeover` 的原地续开命中它），代理第一次上报非 `ended` 的 `session.state`（`spawning/running/idle`）时先去掉 `view_only`（有 `follows_session_id` 时同时把本机行当前标题抄过来）再落状态，此后它是普通远程对话，`follows_session_id` 保留；`ended` 重报（spawn 失败/退出）不清标记。清理：关联本机行的跟随行不按自己的年龄清理，与原本机行同寿（本机行到期时一并删除消息与行）；没有关联的跟随行按普通规则到期删除（最后一次同步 30 天后），再点“看进展”重新建行并同步尾部；已接管的行回归普通规则。电脑条目的跟随行被清理后再点会得到新行 ID。**自动跟随（票 66 方案 E）**：本机行一经上报且 `cwd` 在某台远程助手最后上报的允许的文件夹内，服务器自动为它建或复用跟随行并下发 `session.follow`（ingest 登记成功后的 `FollowTrigger` 接缝 → `agentserver.AutoFollowFromHook`），用户不必点“看进展”；多个代理覆盖同一文件夹时取在线优先、清单里第一台在线的，多台都在线取清单第一个，都离线则取清单里第一台覆盖的（只建行、不发帧）。已知限制：同一本机行有多个代理建的跟随行时，`GET /sessions/{id}` 的 `follow_session_id` 返回其中任意一条（`FollowRowIDOfLocal`）；页面先打开、跟随行后建成的不会自己刷新详情，要刷新或点一次“看进展”。
  - **插话（票 67，spec 决策 76）**：对一条只读形态的对话（本机行页或只读跟随行页）留一句话，让电脑上的对话接着做——能立即送达的经会话收件箱马上交给它（票 69），否则在一轮结束时带给它（走指令的“下一轮结束”，ADR-0008），不起进程、不占并发名额。定义：页面行是 hooks 用途的本机行，或只读跟随行且同一会话键下有本机行（`GET /sessions/{id}` 的 `interject.enabled=true`）；**指令挂在本机行**（hook 接入码的行，Stop 事件只认领本机行上的指令），不挂在跟随行。没有装 Hermes hook 的电脑条目（同键没有本机行）不能插话：指令只在 hook 事件到达时才有送达时机，`enabled=false`、界面说明原因。门禁经远程助手往返验签（ADR-0018，见 7.1 的 `instruction.interject`），代理离线时不能留话（409 `agent_offline`，输入框保留）。送达状态从指令列表来（`GET /sessions/{本机行}/instructions`，含收件箱下的与插话）：排队中（“留给电脑上的对话，一轮结束时送达”）→ 已送达（`delivered_via`：值守挂起中是 `followup`，否则 `turn_end`；票 69 的立即送达是 `inbox`，不经排队）/ 已撤销 / 已过期；每次状态变化发 `instruction.updated`。**立即送达（票 69，ADR-0018 补充）**：过门后代理可先经 Claude Code 的会话收件箱送达。成立的条件：该会话由 ≥ 2.1.234 的 Claude Code 起（转发 hook 才拿得到收件箱地址与令牌，记在本机 `~/.hermes-agent/inbox/<会话键>.json`）、不在值守挂起中（那时帧带 `hook_only`）、本代理对该会话键没有存活进程（单写者，票 64 决策 73）。写成就是终态：201 直接回 `status=delivered、delivered_via=inbox`，气泡“已立即送达”；`instruction.updated` 随后幂等确认。投不进去（没有条目、版本不够、投递失败、条目的目录已不在允许的文件夹、有存活进程、服务器要求只走 hook）就退回 hook 通道：201 仍是排队指令，气泡按票 67 显示“一轮结束时送达”；退回原因是封闭词 `fallback_reason`（见 7.1），只进服务器日志与审计。**已知限制**：收件箱不应答，“已立即送达”只保证写进了收件箱，模型是否读到只能从会话行为看出；令牌轮换后、下一次 hook 前的投递会静默失效（每次 hook 用当前值覆盖重写）；同一会话键开了两个窗口时投给最后上报的那个；收件箱消息不能替用户批准权限，该弹的权限确认照常弹；代理写进收件箱后、回执没到服务器（连接断开、超时）时网页看不到这条话，此刻在网页重试会把同一句话再投一次（服务器不去重）。值守模式开着时 Stop 挂起（ADR-0007），详情把 `interject.hold_until`（挂起结束时刻）与 `interject.hold_notice_id`（该本机行最新的未结束 turn_finished 提醒）带出来；“结束等待”沿用 `POST /notices/{id}/end`，网页以 `notice.created`/`notice.updated` 触发详情静默重拉。**两条已知限制**：①用户有多个 hooks 接入码时同一会话键有多行本机行，插话挂 `last_event_at` 最新的一行，转发用的若不是它，指令会滞留到那一行下次有 Stop；②接管之后留在本机行上的指令要等用户回电脑上再跑那一轮才带走（`HERMES_AGENT_SESSION` 压掉 hook，网页这边起的进程不上报 Stop；指令 72 小时有效期兜底）——接管后页面 `interject` 为 null，气泡上的“撤销”在接管前可用。
- `messages.delta`（代理→服务器，票 07）：`{type, seq, claude_session_id, stream_id, block_index, text}`，是 claude `stream_event`（spawn 固定 `--include-partial-messages`）里 `content_block_delta` 的 `text_delta` 折算——只转发文本增量，`thinking_delta`（内部推理）与 `input_json_delta`（工具参数增量）不上传，终稿由 `messages.append` 权威落库。`claude_session_id` 是会话行 ID（与 `messages.append` 同语义），`stream_id` 是本轮 `message_start` 事件的 `message.id`，`text` 是增量片段。代理侧按同一 `(stream_id, block_index)` 以约 200ms 窗口或事件边界合帧（轮边界 result 清空累积状态）。服务器做严格 seq 门与属主校验（行不存在/不属属主按 `unknown_session`），**不落库、不发 user_events**，校验通过后发布 `agent.delta` 总线事件透传给前端——增量是易失的实时信号，断线不补发，终稿补全。
- `permission.request`（代理→服务器，票 03，spec 3 决策 7）：`{type, seq, session_row_id, claude_session_id, tool_use_id, tool_name, tool_input}`，是 claude 的 `can_use_tool` 控制帧转发（spawn 固定 `--permission-prompt-tool stdio`）。服务器按属主查会话行后复用现有请求审批域落一条 kind=permission 的请求行（web 收件箱、通知、`wait_seconds` 超时拒绝、决策 REST 全部照旧，零新增 UI），并阻塞等待终态。网页关闭/代理断联不影响等待（断联不提前拒绝）；超时/过期恒为拒绝且**必须回执**。
- `permission.decision`（服务器→代理，票 03）：`{type, session_row_id, claude_session_id, tool_use_id, decision, message?, updated_input?, interrupt?, approval?, remember_tool?}`。决策映射：web 允许（含提问答案/计划同意）→ `decision:"allow"` 且 `updated_input` 原样回填请求里的 input（代理以此写 `control_response`）；拒绝 → `decision:"deny"` 带决策附言（超时未配置附言时回“审批超时”）；拒绝并停止 → deny 另带 `interrupt:true`（代理补发 interrupt 控制帧）。代理离线时决策帧进入按 Token 的补投队列，重连登记后送达——回执不能丢，丢了 claude 会挂死在 `can_use_tool` 上。
  - `remember_tool`（票 28，可选，只随 allow）：用户在网页点了“本对话内不再询问”。代理先跑本机策略门与（要求时）批准验签；通过后把工具名加入**本会话内存集合**并审计 `permission.remembered`，然后照常放行。之后同一会话里该工具的 `can_use_tool`：本机策略门照常先跑（deny / observe / strict / `red: deny` 命中仍直接拒绝），**本机判定为红色时仍然转发审批**；只有黄/绿由代理直接放行（不转发服务器），审计 `permission.auto_allowed`（原因 `remembered`）。集合不落盘，会话进程退出或代理重启即清空；验签失败不记忆、不放行。
- 未知帧类型回 `{type:"error", error:"unknown_frame", received:"<type>"}`，连接保持打开。校验失败回 `error:"invalid_frame"`。`ping`/`pong` 是保活语义：服务器可下发 `ping`，代理回 `pong`，服务器静默处理。**错误帧字段（票 27，只增不改）**：`{type:"error", error:"<code>", received:"<被拒帧型>", session_row_id?:"<被拒指令的会话行 ID>", message?}`——`session_row_id` 让服务器把拒绝路由成用户可见结果。
- 消息增量拉取（登录用户）：`GET /sessions/{id}/messages?after=<seq>&limit=`，`{id}` 是会话行 ID，属主校验，按 `seq` 升序返回解密文本，回应 `{messages:[{id, seq, role, content_type, text, created_at, origin}], has_more}`。`after` 是客户端已有的最大 `seq`（缺省 0），`limit` 缺省 50、上限 200；非属主 404。`origin` 是消息来源标注（票 33）：空=实时会话流；`local_window`=本机旧窗口写入的补传（网页渲染“本机窗口”徽标）。
- `resumable.query`（服务器→代理，票 05b；票 43 起分页）：`{type, seq, request_id, folder, offset?, limit?, subtree?}`；`resumable.report`（代理→服务器）：`{type, seq, request_id, folder, offset?, limit?, total?, subtree?, resumables:[{session_id, folder, display_name, summary, created_at}]}`。`offset`/`limit` 可选：`limit<=0` 表示整份（上限内，兼容旧服务器）；报告回显并带 `total`（扫描到的总数，受上限约束）。`subtree` 可选：缺省/`true` = 查询目录子树，`false` = 只看恰好等于 `folder` 的目录（侧边栏按目录懒加载）；报告原样回显，旧代理忽略它（恒为子树）。代理扫描**查询目录子树**内全部子目录的本地 transcripts（票 13，spec 决策 18）：枚举子目录（深度 ≤4、目录数 ≤1000 防炸，隐藏目录与符号链接不跟进）→ 各自编码名 → `~/.claude/projects/<目录编码>/` 存在才扫该目录下的 `*.jsonl`。回报只读元数据（首条 user 文本摘要约 120 字、创建时间；可选 `sessions-index.json` 的展示名同样截断到 120 字；`folder` 是该 transcript 所在编码目录对应的子目录路径，供前端分组），**不上传 transcript 正文**；最多 500 条、按创建时间倒序、同一 `session_id` 去重。`request_id` 由服务器生成；迟到/未知报告只记日志丢弃（合法 seq 照常推进水位）。`interactive` 不在报告里——服务器按“是否存在 purpose=agent Token 名下的同键会话行”计算。
- `dir.list`/`dir.report`（票 12，spec 决策 17；票 43 起分页）：`dir.list` `{type, seq, request_id, folder, offset?, limit?}`；`dir.report` `{type, seq, request_id, folder, offset?, limit?, total?, dirs:[{name, path}]}`（`offset`/`limit`/`total` 语义同 `resumable`：报告只是请求的那一页）。代理只列举**本地白名单根**（`folder` 必须恰好是根之一，不做子树展开；服务器本该已挡非根目录，本地再验一次，不满足记日志静默丢弃）的直属子目录一层——隐藏目录（`.` 开头）与读不了的条目跳过，按目录名排序；`path` 是完整路径（web 直接用作新建会话的 folder）。与 resumable 同一 `request_id` 关联与超时模式：迟到/未知报告只记日志丢弃（合法 seq 照常推进水位）。
- `folders.query`/`folders.report`（票 43 增补）：`folders.query` `{type, seq, request_id}`；`folders.report` `{type, seq, request_id, folder_infos:[{folder, count}]}`。代理遍历**本地全部白名单根**的子树（与可续开扫描同一枚举与上限：深度 ≤4、目录 ≤1000，隐藏目录与符号链接不跟进），对每个目录只读列举 `~/.claude/projects/<目录编码>/` 下直属 `*.jsonl` 的**文件名计数**（从不读文件内容）；没有会话的目录不上报，按 `folder` 排序。帧大小受上限约束（每个白名单根最坏 ≈150 KB，多根累加；仍远低于认证后 4 MiB 读上限）。与其余报告同一 `request_id` 关联与 seq 幂等。
- **实时图片通道（票 54，ADR-0015，spec 决策 60–64）**：远程对话里的图片在服务器只留一条 `content_type=image` 的占位消息（`agent_messages.text` 记录级加密，不含任何图片字节）；网页要看时经代理通道现取，服务器只转发、不落盘、不缓存。常量是 Go 常量（`services/agentserver/image.go`，不进 YAML），两侧共用单一事实源。
  - 占位 JSON（键序固定）：`{"v":1,"sid":"<记录文件键>","line":"<记录行 uuid>","n":<行内图片块序号，0 起>,"w":<宽>,"h":<高>,"bytes":<解码后字节数>,"type":"<media_type>","sha256":"<解码后字节的 sha256，64 位小写 hex>"}`。`sid` 只允许 `^[A-Za-z0-9-]{1,64}$`（防路径穿越）；整体 ≤1024 字节、封闭字段（加字段必须升 `v`）。`messages.append` 对 `content_type=image` 的消息强制这道防线：超限或解析不过整帧回 `invalid_frame`——图片字节永远不进服务器。
  - `image.fetch`（服务器→代理）：`{type, seq, request_id, session_row_id, claude_session_id, alt_claude_session_id?, cwd, line_id, image_index, sha256?, variant, window}`。`claude_session_id` 是占位里的 `sid`（要读的记录文件），`alt_claude_session_id` 是会话行的 claude 会话键（`sid` 的文件不在时兜底再试一次），`cwd` 是会话行的工作目录（代理取图前照可续开的做法核验它在允许的文件夹内），`sha256` 是占位里解码后字节的 sha256（代理取到后核对，不符回 `image_not_found`），`variant` 取 `preview|original`，`window` 是在途块数上限（缺省 2）。
  - `image.chunk`（代理→服务器）：`{type, seq, request_id, index, data?, media_type?, total_bytes?, last?, error?}`。`data` 是标准 base64、**块内独立补齐**，每块原始 1.5 MiB（编码后恰 2 MiB，低于服务端 4 MiB 读限）；首块带 `media_type`/`total_bytes`（该变体输出的总字节数），末块 `last:true`；`error` 非空即终止失败，封闭词汇：`image_not_found`（文件/行/块不在或 sha256 不符）、`image_too_large`（原图超 25 MiB，代理侧兜底）、`busy`（代理侧并发上限），以及复用代理拒绝词汇 `folder_not_allowed`/`agent_paused`/`mode_off`/`rate_limited`/`invalid_frame`/`internal`。`index` 在 `request_id` 内从 0 连续，不连续按协议错误终止。
  - `image.ack`（服务器→代理）：`{type, seq, request_id, index}`——某块已写给网页后才 ack；窗口内的在途块数有界，服务器不整体缓冲。`image.cancel`（服务器→代理）：`{type, seq, request_id}`——网页断开/服务端超时时中止。分块**不走代理的无界出站队列**（断线即中止、不补发）；服务端超时：首块 15 秒、块间空闲 15 秒、总长 5 分钟；服务端并发每用户 2、每代理 2（先等 1 秒再回 429）。取图只依赖 `cwd`＋记录文件，不依赖内存里的会话——远程助手重启后照样能取。
  - 网页端点 `GET /sessions/{id}/messages/{message_id}/image?variant=preview|original`（见第 8 节）：归属链 404 → 超限 413（不联络代理）→ 离线 409 → 名额 429 → 下发取图。错误块映射：`image_not_found`→404、`image_too_large`→413、`folder_not_allowed`/`agent_paused`/`mode_off`→409、`busy`/`rate_limited`→429、`invalid_frame`/`internal`→500；首块超时 504。响应媒体类型走白名单 `image/png|jpeg|gif|webp|avif|bmp`（其它一律 `application/octet-stream`，不放行 `image/svg+xml`），带 `Cache-Control: no-store`、`X-Content-Type-Options: nosniff`、`Content-Disposition: inline`。

- **安全帧字段与本机策略错误码（票 23，只增不改）**：`session.start`/`session.resume`/`session.stop`/`session.interrupt`/`message.send` 指令帧带可选 `client_ip`（服务器透传 `contextx.IP`，代理按它在本机审计记录“谁发起”）；`permission.request` 帧带可选 `risk`（`green|yellow|red`，代理在本机判定的风险分级——红色判定在本机，不依赖服务器标记）与 `risk_reasons`（原因封闭词汇：`out_of_whitelist`（路径出允许文件夹子树）、`disallowed_mcp`（未显式允许的 MCP 服务器）及 model 的 RiskFlags 词汇）。代理本机策略拒绝的指令回错误帧：`mode_off`（security.mode=off，拒绝一切远程指令）、`agent_paused`（本地急停哨兵激活）、`rate_limited`（代理侧 max_messages_per_hour 滑动窗口超限）——三类错误只回帧（票 27 起错误帧带 `session_row_id`，服务器把拒绝变成用户可见结果，见下）；`session.stop`/`session.interrupt` 是安全操作，永不被这三类拦截。代理侧通道门禁：非本机回环地址拒绝明文 `ws://`（必须 wss）；配置 `server_fingerprint` 时在 WS 升级前校验服务器叶子证书 SHA-256，不匹配即拒。

- **双向本地非对称认证与配对（票 24，security-design §5 B 层，只增不改）**：代理与每个配对设备各自持有 ECDSA P-256 私钥，**服务器不存任何密钥、不参与验签、只转发信封**。
  - 线格式（零歧义）：公钥是 SPKI DER 的标准 base64；签名是 IEEE P1363 裸 64 字节 `r || s` 的标准 base64（浏览器 WebCrypto 原生格式）；`proxy_fp` 是公钥 SPKI DER 的 SHA-256 小写 64 位 hex。
  - `whitelist.announce` 增带可选 `proxy_fp` 与 `require_signed`（`all`（默认，全拦截）| `write_and_approve` | `red_only` | `off`）；`GET /agent/proxies` 原样带出（票 27 起另带 `paused`）。
  - `pair.request`（服务器→代理）：`{type, seq, request_id, device_name, client_pubkey, client_proof}`——服务器从 HTTP 配对端点转发，**配对码不上传**（请求体里没有该字段）。`pair.result`（代理→服务器）：`{type, seq, request_id, ok, device_id, proxy_pubkey, proxy_proof, error?}`，服务器按 `request_id` 投递给等待中的 HTTP 请求，迟到/未知回执丢弃（水位照常推进）。
  - 防中间人：`client_proof = hex(HMAC-SHA256(key=配对码, "pair-client:" + client_pubkey + ":" + proxy_fp))`（常数时间比较）；`proxy_proof = hex(HMAC-SHA256(key=配对码, "pair-proxy:" + proxy_pubkey + ":" + client_pubkey))`。代理在电脑上生成一次性配对串 `hermes-pair:v1:<proxy_fp>:<base64url-128bit-code>`（5 分钟有效，5 次失败锁定）；客户端核对 `sha256(proxy_pubkey) == proxy_fp` 且 proxy_proof 通过才保存。
  - `devices.report`（代理→服务器）：`{type, seq, devices:[{device_id, name, created_at, last_used_at}]}`——连接时与配对成功后各推一次，服务器只登记展示；撤销只能在本机（`hermes-agent --revoke-device <id>`，运行中的代理每次校验重读清单即时生效）。
  - **方向 1（客户端→代理）**：`session.start` / `session.resume` / `message.send` 指令帧可带 `auth{device_id, ts, nonce, sig}`，签 `"hermes-cmd-v1\n" + proxy_fp + "\n" + action + "\n" + sha256(CanonicalJSON(payload)) + "\n" + ts + "\n" + nonce`（payload：start `{cwd,text}`、resume `{cwd,fork,session_id}`、send `{cwd,session_row_id,text}`；票 58 起三者都可在 `model`/`effort` 非空时追加同名键，另新增 `session.set_model` 的 `{session_row_id[, model][, effort]}`——空取值不带键，老客户端签出的字节不变）。代理校验已配对公钥、`|now-ts| ≤ 60s`、120s 滑动窗 nonce 去重与签名。`permission.decision`（仅 `allow`）可带 `approval{device_id, nonce, expires_at, sig}`（票 28 的 `remember_tool` 是独立附加字段，**签名串不变**），签 `"hermes-approve-v1\n" + proxy_fp + "\n" + tool_use_id + "\n" + tool_name + "\n" + sha256(CanonicalJSON(tool_input)) + "\n" + nonce + "\n" + expires_at`；代理用自己留存的 tool_name 与输入哈希验签（服务器偷换参数必败），nonce/expires_at 必须与它发出的挑战一致。`deny`、`session.interrupt`、`session.stop` 永远免签。服务器对 `auth` / `approval` **只验形状**（必填字段），绝不验签。
  - **方向 2（代理→客户端）**：`permission.request` 增带 `nonce`、`expires_at`（约 120s）、`proxy_fp`、`proxy_sig`（`"hermes-permreq-v1\n" + tool_use_id + "\n" + session_row_id + "\n" + tool_name + "\n" + sha256(CanonicalJSON(tool_input)) + "\n" + risk + "\n" + nonce + "\n" + expires_at`）。网页用本地保存的 `proxy_pubkey` 验签；失败即标红“请求未通过电脑签名验证”并禁用批准（拒绝永远可用）。
  - 代理的错误帧新增 `pairing_required`（`require_signed=all` 且尚无已配对设备）、`invalid_signature`（指令验签/防重放/绑定失败）、`invalid_approval`（批准验签失败；代理同时回给 claude 的恒是 deny）。服务器收到后两条时记警告并尽力而为发一条安全提醒。
  - CanonicalJSON：键排序、无多余空白、不转义 HTML（`<>&`），Go 与 TS 各一份实现并有共享测试向量，改动必须两侧同步。

- **代理拒绝的可见反馈（票 27，只增不改）**：代理错误帧统一带 `session_row_id` 与 `received`，服务器按帧型翻译成用户可见结果——服务端只发封闭词汇里的 `code`，白话文案在前端 i18n（按 code 取）。
  - 错误码封闭词汇（只增不改）：`pairing_required`、`invalid_signature`、`invalid_approval`、`agent_paused`、`mode_off`、`rate_limited`、`session_limit`、`folder_not_allowed`、`session_active_locally`、`unknown_session`、`spawn_failed`、`internal`、`model_not_allowed`（票 58：取值不在这台电脑的清单里；词汇外的错误码归入 `internal`）。
  - 被拒帧型是 `session.start` / `session.resume` 且该行仍为 `running`：服务器把行标 `ended`（记 `ended_at`），并发布 `agent.session_rejected`（payload `{claude_session_id, code}`，`claude_session_id` 是会话行 ID）。
  - 被拒帧型是 `message.send`：发布 `agent.message_rejected`（payload `{claude_session_id, code}`）——不落消息行、不改会话状态。网页把仍等待回执的回显从“发送中”切到“未送达：<原因>”。票 64 起 `session_active_locally` 也经这条路径出现——自动续开前的活跃守卫命中（见 7.1 的 `message.send` 两条守卫）。
  - 两个事件与 `agent.message` 同一模式：落 `user_events`（长轮询按游标权威读取）并经进程内总线唤醒，不新增 REST 轮询。
  - 本机策略就地拒绝（deny 规则 / observe 只读 / 红色禁止）与批准验签失败还会经 `messages.append` 追加上传一条 `role=system` 说明：`本机安全策略已拒绝：<工具名>（<原因标签>）` / `批准未通过本机签名验证，已拒绝：<工具名>` —远程对话里看得懂工具为什么没执行（文本契约只增不改）。

### 7.2 远程会话入口（票 05b，spec 3.11）

四个登录态端点（浏览器用 Access Token；代理侧仍用 WS 首帧 Token）。`agent_id` 一律是代理 Token 的 `public_id`（与 `auth_ok` 的 `agent_id` 一致）。

| 方法与路径 | 请求 | 回应 |
|---|---|---|
| `GET /agent/proxies` | | `[{agent_id, name, online, folders, running_sessions, proxy_fp, require_signed, paused, models, efforts, default_model, default_effort}]`（票 24 增带 proxy_fp/require_signed，票 27 增带 paused，票 58 增带模型清单/推理强度/缺省值：`models:[{id,label}]`、`efforts:[...]`；最后上报的快照，离线保留、从未上报为 `[]`/空串）。只列未吊销未过期的 purpose=agent Token；`folders`/`proxy_fp`/`require_signed`/`paused` 是代理最后上报的快照（票 36：离线保留最后已知值，网页签名态跨断线稳定；从未上报为 `[]`/空串），`running_sessions` 是该 Token 名下 `state=running` 且未结束的会话数（票 16：空闲 idle 不算“运行中”）。无代理返回 `[]`；不依赖代理在线 |
| `POST /agent/sessions` | `{agent_id, folder, text, model?, effort?, auth?}` | 200 `{claude_session_id}`。校验归属（404）、文本（去空白后必填且 ≤9000 字符）、代理在线与目录白名单（409 `agent_offline`）。票 58：`model`（≤128，字符集 `A-Za-z0-9._:@[]-`，字母数字开头；`default` 合法）与 `effort`（`low|medium|high|max`）语法错误 400；不在该助手当前上报清单里 → 409 `conflict`（老代理没有清单时提示先更新远程助手）。取值落会话行并进 `session.start` 帧。服务端预分配 UUID 会话键并落会话行，经代理通道下发 `session.start`；下发失败把新行标 `ended` 并回 409，不留孤儿行 |
| `GET /agent/resumable` | `?agent_id=&folder=&offset=&limit=&subtree=` | 无 `offset`/`limit` 参数时回旧数组 `[{session_id, display_name, summary, created_at, interactive, folder, conversation_id}]`（未刷新的旧前端照常工作）；给了任一参数回对象 `{items, total, offset, limit, stale, scanned_at}`（`offset` 默认 0，`limit` 默认 50、夹在 1..200；`items` 形态同旧数组再加 `conversation_id`）。票 68 起每条增 `conversation_id`（string\|null）：这个会话键在本助手下对应对话的规范行 ID（按 7.2“统一对话”的归属规则），没有对话时为 null——即“只在电脑上”的条目；不再剔除 hook 用途有行的键（`dropHookOwned` 退役）。分页回应另带 `stale`（布尔）与 `scanned_at`（RFC3339）：代理在线时 `stale=false`、`scanned_at` 是本次扫描时刻。**代理离线**：有该（助手、目录、subtree）最后一次成功扫描快照时回 200、`stale=true`、`scanned_at` 是那次时刻；没有快照仍回 409 `agent_offline`。快照只存服务器内存（按 `tokenID\|folder\|subtree\|offset\|limit` 键存最近 20 页，离线请求只有参数完全一致时才回放、否则按无快照 409；撤销接入码即清该令牌的快照；离线回放前用该令牌最后上报的白名单再确认目录仍在允许范围内；服务重启即清——已知限制：重启后离线代理的目录没有扫描结果，列表只剩服务器行）。旧数组形态不带 `stale`/`scanned_at`。`subtree=0/false` 只要恰好等于 `folder` 的目录（默认子树）。校验归属（404）、在线与白名单（409 `agent_offline`），经 WS 下发 `resumable.query` 并等待 `resumable.report`（票 13，票 43 分页）；等待上限 10 秒，超时回 504 `agent_offline`（代理未响应）。`created_at`/`folder` 可能为空串（旧代理缺 `folder`）；旧代理的报告不带 `total` 时按本页条数回填。`folders.query`（目录索引）不变 |
| `GET /agent/conversations` | `?agent_id=&folder=&subtree=&open=&page=&limit=` | 统一对话列表（票 68，ADR-0017）：`{items: [Conversation], total, page, limit}`，按 `updated_at` 倒序（并列按 `id`）。门槛：登录（不要邮箱安全验证，与 `GET /sessions` 的列表一致）；`agent_id` 是代理 Token 的 `public_id`（必填）。查询参数、回应字段、归属规则与排序分页见下文“统一对话（票 68）” |
| `GET /agent/dirs` | `?agent_id=&folder=&offset=&limit=` | 无分页参数时回旧数组 `[{name, path}]`（票 12）；给参数回 `{items, total, offset, limit}`（与可续开列表同一默认值/上限）。校验链与可续开查询完全一致（归属 404、在线 409 `agent_offline`），但 `folder` 必须恰好是上报白名单根之一（子树内但非根的目录 409——列举的语义就是“根下第一层”，根判定用子树语义的上界）。经 WS 下发 `dir.list` 并等待 `dir.report`（等待上限与可续开查询一致），超时回 504 `agent_offline`；迟到/未知报告按 `request_id` 丢弃，等待表项在超时与投递两条路径都清理 |
| `GET /agent/folders` | `?agent_id=` | `[{folder, count}]`（票 43 增补）：目录索引，每个有本地 transcript 的目录及其直属会话数（只数文件名）。校验归属（404）、在线（409 `agent_offline`），经 WS 下发 `folders.query` 并等待 `folders.report`（同一等待上限），超时 504 `agent_offline` |
| `POST /agent/proxies/{id}/pair` | `{device_name, client_pubkey, client_proof}` | 200 `{device_id, proxy_pubkey, proxy_proof}`（票 24）。校验归属（404）与在线（409 `agent_offline`）；服务器把请求经 WS 转发为 `pair.request` 并等待 `pair.result`（上限 15 秒，超时 504）。**配对码不上传**：`client_proof` 由网页用配对串里的配对码本地算出。证明不正确/无有效配对码/已锁定回 409（文案区分原因）。 |
| `GET /agent/proxies/{id}/devices` | | `[{device_id, name, created_at, last_used_at}]`（票 24）：该助手最近一次 `devices.report` 的只读清单；归属 404。撤销只能在该电脑上执行。 |
| `POST /agent/sessions/stop-all` | | 200 `{stopped}`（票 23）：给当前用户名下全部活跃（running/waiting/idle）且 source=agent 的会话逐一下发 `session.stop`，`stopped` 是代理在线并成功送达的条数（离线代理的行已由下线回调标 ended，不计入）。安全操作：不受每用户限流约束 |
| `POST /agent/sessions/resume` | `{agent_id, session_id, fork, folder?, mode?, model?, effort?, auth?}` | 200 `{claude_session_id}`。票 58：`model`/`effort` 可选；缺省沿用目标行已有取值（既有行）或空（新行），显式取值同样做语法（400）与当前清单（409 `conflict`）预检。续开模式两档（票 19/方案 C，spec 决策 31）：`mode=fork`（默认）分叉续开——源行允许绑定 hooks Token（只要求属于当前用户）；源行不存在（可续开扫描出的“从未被 Hermes 记录”的终端会话，票 19）时用 `folder`（扫描结果的归属目录）补 cwd，folder 须过该代理白名单子树校验（否则 409 `agent_offline`），缺 folder 且无源行 404 既有文案——新建目标行（占临时 UUID）后下发带 `fork` 的 `session.resume`，分叉出的新键经 `session.state` 落回。`mode=takeover` 原地接管（frame.fork=false，单线历史）：代理托管行原地续开（按属主 + 该代理 Token + `session_key` 找行；`state=running` 回 409 `conflict`）；终端会话接管建 `session_key=源会话键` 的新目标行（无行+folder+takeover 同路，目标行键直接用源会话键）。`mode` 缺省按旧 `fork` 布尔回退归一（`fork=true` 视同 `mode=fork`、`false` 视同 `mode=takeover`），未知值 400 `validation_failed`。下发失败同样标目标行 `ended` 并回 409 |
| `POST /agent/sessions/follow` | `{agent_id, local_session_id?}` 或 `{agent_id, session_key?, cwd?}`（二选一） | 200 `{follow_session_id, online}`（票 65 只读跟随；票 68 起界面不再叫“看进展”，点开电脑上的条目或“在网页上继续”时调用）：建/复用只读跟随行并走 `session.follow`，不起进程、不占并发名额、不过 60 秒守卫。两种定位都给或都不给 400 `validation_failed`；代理不属当前用户或本机行不属当前用户 404；`local_session_id` 指向非本机对话（Token 用途不是 hooks）、会话键非 UUID、`cwd` 为空 409 `conflict`；在线但目录不在当前上报白名单 409 `agent_offline`；离线照建跟随行、不发帧、回 `online:false`（恢复在线后由连接时的 follow 清单补齐）。幂等：同一目标重复调用回同一 `follow_session_id`，在线时每次重发 `session.follow`。门槛：邮箱安全验证，不需要配对设备签名；与建会话/续开同组每用户限流 |
| `POST /agent/sessions/interject` | `{session_id, agent_id, text, auth?}` | 201，指令对象（与指令列表条目同形）。插话（票 67，ADR-0018）：给只读形态的对话留一句话，经在线远程助手往返验签后才入队（帧见 7.1），指令挂在本机行、`on_stop=true`。票 69 起 201 可能直接是终态：代理写进了会话收件箱时 `status=delivered`、`delivered_via=inbox`、`delivered_at` 非空（不经事件认领）；其余形态与票 67 相同——排队指令，送达走 hook 通道。正文为空或超 9000 字符、`auth` 形状不全 400 `validation_failed`；未通过电脑的验证（`pairing_required`/`invalid_signature`）403 `forbidden`“没有通过电脑的验证，请重新配对后再试”；行或代理不属当前用户 404；已接管的代理行（view_only=false）：网页进程在驱动（running/waiting）时 409 `conflict`”这条对话由网页这边在跑，直接发消息即可”；没在驱动（idle/ended）且同键有本机主行时照常解析到本机行（票 68 审查第 13 条）；只读跟随行同键没有本机行、或本机行的 hooks 接入码已删除 409 `conflict`“这台电脑还没装 Hermes 的 hook，留的话送不到电脑上的对话”；同一行已有插话在途 409 `conflict`；目录不在允许的文件夹 409 `agent_offline`；`agent_paused`/`mode_off` 409 白话；老代理 409 `conflict`“请先更新这台电脑上的远程助手，再插话”；代理离线 409 `agent_offline`；15 秒无应答 504 `agent_offline`“电脑没有回应，请稍后再试”。门槛：邮箱安全验证 + 设备签名经电脑验证（ADR-0018）；与建会话/续开/看进展/发消息同组每用户限流。票 73 起定位为**显式留话接口，继续保留**：票 70 的三处入口（收件箱挂起卡片、提醒详情页、会话详情页指令页签）的语义就是“给电脑上的对话留一条指令”，继续走它；对话页的统一输入框改走下面的 `POST /agent/conversations/{id}/say` |
| `POST /agent/conversations/{id}/say` | `{text, model?, effort?, local_session_id?, send_auth?, interject_auth?}` | 200 `{route, instruction}`（票 73，ADR-0020）。统一发话：对话页只有一个输入框，服务器按**谁在驱动**选路（网页直写、网页自动续开、收件箱立即送达、排队指令），只把对应那份签名放进既有帧；回应 `route` 是事后结果，不预先承诺立即送达。见下文“统一发话（票 73）” |

**回应键名是前端已提交的契约**：`claude_session_id` 的值实际是**会话行 ID**（分叉时是新行 ID），前端按它拼 `/sessions/{id}` 跳转；不要按字段名把它当成 claude 的 UUID 会话键。

**每用户限流（票 23）**：`POST /agent/sessions`、`POST /agent/sessions/resume`、`POST /agent/sessions/follow`、`POST /agent/sessions/interject`（票 67）、`POST /sessions/{id}/messages`、`POST /agent/conversations/{id}/say`（票 73）六个"发起动作"入口按登录用户共享一个令牌桶（服务器配置 `agent.rate_limit_per_minute`，默认 60/分钟，`agent.rate_limit_burst` 默认 20；0 = 关闭），超限回 `429 rate_limited` 并带 `meta.retry_after`。打断、停止、停止全部是安全操作，不限流。`GET /agent/conversations`、`GET /agent/resumable` 是读接口，不进这个桶。

`interactive=true` 表示终端交互会话，续开默认分叉（ADR-0014）；`false` 表示代理托管会话，可原地 `--resume`（会话键不变）。可续开列表里电脑上的条目（含 `interactive=true` 的终端会话）票 65 起也可只读跟随：调 `POST /agent/sessions/follow` 传 `session_key` + `cwd`，进入只读页面，不必先接管或分叉（票 68 起点开列表里的电脑条目即调用）。两档语义见上表（票 19 方案 C）：分叉=新会话键、与原会话互不同步（安全默认）；接管=原地续用源会话键、单线历史，接管后用户须保证电脑上不再并行续开同一会话（web 侧确认弹窗醒目写明该风险）。票 22（spec 决策 34）起这层保证落到两处：**确认弹窗**必须含两条——①确认电脑上该会话的 Claude（含本地交互窗口）已完全停止，避免两边同时写入损坏记录；②接管后本机聊过的内容会进入远程对话的上下文；**代理侧硬守卫**——接管下发后代理检查目标 transcript 的 mtime，60 秒内有写入即回错误帧 `session_active_locally` 拒绝 spawn（服务器只记日志，见 7.1 的 `session.resume`），分叉不受影响。

**统一对话（票 68，ADR-0017）**：同属主、同会话键的行在读取层归并成一条对话，存储不动、没有数据库迁移。一条对话由三部分组成：①**网页行**（0 或 1 条，按助手）：该助手接入码名下 `agent_id` 为空的行（跟随行 `view_only=true` 或接管/网页开的行 `view_only=false`）；②**本机行**（0 条或多条）：hooks 用途、`agent_id` 为空的行，规范本机行取 `last_event_at` 最新的一条；③**电脑上的记录**（0 或 1 条）：只存在于远程助手的扫描结果里，不是行。子代理行（`agent_id` 非空）是独立的对话，不参与归并。规范行 ID 优先取网页行 ID，没有网页行时取本机行 ID。

- **`GET /agent/conversations`**：查询参数 `agent_id`（必填）、`folder`（可选，目录）、`subtree`（可选，默认 0：只取 `cwd` 恰好等于 `folder` 的）、`open`（可选，=1 只取“打开着的”：网页行 `ended_at` 为空且状态 running/waiting/idle）、`page`、`limit`（默认 50、上限 100）。按 `updated_at` 倒序（并列按 `id`）。归属规则：网页行 = 该助手 Token 名下 `agent_id=''` 的全部行（含 `view_only`）；本机行 = 被这些网页行的 `follows_session_id` 指向的，加上“没有任何跟随行且目录在该助手最后上报的允许文件夹内”的本机行（多个助手都覆盖时归 Token 清单里第一个覆盖的，与 `pickFollowAgent` 同序）；票 65 之前已经接管、同会话键已有该助手网页行但没有跟随行指向的本机行，按同会话键归到该网页行。本接口**不发起扫描**，也不回“是否在电脑上还有记录”与第一句话摘要——这两项由前端用 `GET /agent/resumable` 的结果按 `conversation_id` 回填。回应条目：

```json
{
  "id": "<规范行 ID：网页行优先，否则本机行>",
  "session_key": "<会话键>",
  "cwd": "...", "project_name": "...", "title": "...", "display_name": "...",
  "last_prompt": "<最近一条用户提问（已规范化），没有为空串>", "short_key": "...", "sub_agent": false,
  "web_session_id": "<网页行 ID>|null",
  "local_session_id": "<本机行 ID>|null",
  "view_only": false,
  "state": "running|waiting|idle|ended",
  "pending_requests": 0,
  "driver": {
    "state": "local_running|local_waiting|web_running|none",
    "agent_online": true,
    "updated_at": "RFC3339"
  },
  "created_at": "RFC3339"
}
```

`id`、`session_key`、`cwd`、`title`、`display_name`、`short_key`、`sub_agent`、`state`、`pending_requests`、`created_at` 的取值与 `GET /sessions` 的同名条目一致（`sessionView`），取**规范行**的；`state` 是规范行校正后的值（前端不再靠它判断输入框，只用于置顶组与颜色）。

`last_prompt`（票 72，string，可为空串）：该对话**网页行**在 `agent_messages` 里最近一条真实用户文本消息（`role=user`、`content_type=text`；工具结果的“工具结果：/工具出错：”摘要与空白正文不算，按 `seq` 倒序取）的明文。规范化：换行与连续空白收成单个空格、去掉插话送达的固定说明前缀（`用户通过 Hermes 补充了以下指令，请当作用户本人的要求继续执行：` 与紧随换行）只留用户原话、超 120 个字符（按 rune）截断加 `…`。没有网页行（只有本机行）、尚未同步消息或没有用户消息时为空串（不是 null）；查询失败也降级为空串，不影响列表返回。界面上的对话名字显示优先级：显式标题（`/rename` 过的 `title`）→ `last_prompt` → 原回退（侧栏用 `GET /agent/resumable` 扫描带回的第一句话摘要，再没有叫“未命名对话”；页头与详情用 `display_name` 的项目名）。

- **谁在驱动（`driver`）**：服务器用同一个纯函数算列表与详情。`local_running`（电脑上在跑）：本机行校正后状态是 running 或 waiting（等你确认也算在跑，审批卡另显示），或没有本机行但 60 秒内有 `origin=local_window` 消息（推断）；`local_waiting`（电脑上在等你回话）：本机行 `followup_until` 晚于当前时刻（值守挂起中）；`web_running`（网页上在跑）：网页行存在、`view_only=false`、`ended_at` 为空且状态是 running 或 waiting；`none`（没在跑）：以上都不是（网页行 idle 也算没在跑——一轮结束后空闲到点进程会自动退场（票 75），行上已没有进程、不占并发名额，下一条消息自动续开；行仍在“打开着的对话”组里，可结束）。同时成立时按 `web_running` > `local_waiting` > `local_running` > `none` 取一个。代理离线时网页行已被标 ended，所以不会出现 `web_running`；本机行状态与代理无关，照常；`agent_online=false` 另给，页面据此禁用统一输入框并说明（票 73 前是按形态禁用“在网页上继续”与“留话”）。`updated_at` 取本机行 `last_event_at`、网页行 `last_event_at`、最近一条 `local_window` 消息时间三者的最大值（“没在跑”后面跟它）。**已知限制**：电脑上的窗口被强行关掉时不会有 Stop 事件，本机行会停在 running，状态词要等下一次事件或过期清理才纠正；本票不加超时臆测。**感知时延**：装了 Hermes hook 的对话，一轮结束（Stop）秒级反映到网页（Stop → idle → `session.updated`）；没装 hook 的对话没有 Stop 可用，“没在跑”要等本地窗口静默满 60 秒才出现——想秒级感知就装 hook（`hermes-agent --hooks add`，票 66/69）。

- **`GET /sessions/{id}` 的 `conversation` 块**：见第 8 节。

**统一发话（票 73，ADR-0020）**：对话页只有一个输入框（一个发送键、不能发时一行小提示），“在电脑上继续”“复制一份继续”移到页头“⋯”菜单；输入的话由服务器按**谁在驱动**选路，走哪条路以回应里的 `route` 为准，界面在消息上标注。新增 `POST /agent/conversations/{id}/say`，只增不改：`POST /agent/sessions/interject` 仍是显式留话接口（票 70 三处入口继续走它），`POST /sessions/{id}/messages` 仍是直接发接口，帧与代理零改动，没有数据库迁移。

- **门槛与路径**：Access Token 登录 + 邮箱安全验证（与插话/发消息同一道门）；与建会话/续开/看进展/插话/发消息共享每用户“发起动作”令牌桶（见上面限流段）。路径里的 `{id}` 是这条对话的**任一成员行 ID**（规范行 ID 优先），服务器按 `ConversationOf` 解析。
- **请求体**：`{text, model?, effort?, local_session_id?, send_auth?, interject_auth?}`。`text` 首尾 trim 后 1 到 9000 字符；`model`/`effort` 取值语法同 `message.send`；`local_session_id` 是前端从 `conversation.local_session_id` 拿到的本机行 ID（没有则不带）；`send_auth` / `interject_auth` 形状同 `CommandAuth`（`device_id/ts/nonce/sig`，`ts` 为正整数、其余非空），都可省略。未知键忽略。
- **回应**：200 `{route, instruction}`。`route` 是封闭词汇（只增不改），`instruction` 在 `inbox`/`queued` 时是指令对象（与 `GET /sessions/{本机行}/instructions` 条目、`POST /agent/sessions/interject` 的 201 同形：`{id, body, status, created_via, on_stop, on_prompt, created_at, delivered_at, delivered_via}`），`web_direct`/`web_resume` 时为 `null`。不新建数据库列、不改既有响应。前端解析时缺失/未知的 `route` 降级为空串（不显示标注），不抛错。
- **route 枚举与选路优先级**（与 `ConversationOf` 的 `driver.state` 同一套，服务器不另写判定）：

| `driver.state` | 条件 | `route` | 实际通道 | 用哪份签名 | `instruction` |
|---|---|---|---|---|---|
| `web_running` | 网页行在线在跑 | `web_direct` | `message.send` 直写网页行 | `send_auth` | `null` |
| `local_waiting` | 有本机行，值守挂起中 | `queued` | `instruction.interject`（`hook_only=true`）→ 建排队指令 | `interject_auth` | 排队指令 |
| `local_running` | 有本机行，代理写进收件箱 | `inbox` | `instruction.interject`（`hook_only=false`）→ 代理回 `delivered_via=inbox` → 建已送达指令 | `interject_auth` | 已送达指令（`status=delivered, delivered_via=inbox`） |
| `local_running` | 有本机行，代理回退（任一 `fallback_reason`） | `queued` | 同上往返，但建 `on_stop` 排队指令 | `interject_auth` | 排队指令 |
| `local_running` | 没有本机行（只由 60 秒内的本机窗口写入推断） | `web_resume` | `message.send` → 代理自动续开（60 秒守卫） | `send_auth` | `null` |
| `none` | 都没在跑，有网页行 | `web_resume` | `message.send` → 代理自动续开/起进程 | `send_auth` | `null` |
| 任意 | `agent_id` 为空 | — | 409 `conflict`（无可用助手） | — | — |
| 任意 | 代理离线 | — | 409 `agent_offline` | — | — |

  - `local_running` 里 `inbox` 与 `queued` 的区分只看代理回执（`delivered_via=inbox` 建已送达，其余按空处理）；网页端发送前不显示“会立即送达”。
  - `web_resume` 要求这条对话已有网页行（`web_session_id` 非空）；没有时前端先走既有 `POST /agent/sessions/follow` 建/取跟随行，服务器在仍没有网页行时回 409 `conflict`（不给没有签名的消息凭空建行）。
  - 指令路径继续复用同本机行的在途互斥；网页路径无在途互斥，由代理队列保序。

- **两份签名与 `local_session_id`**：一份请求里同时带两份签名（能带就都带），服务器选路后只把对应那份放进对应帧、丢弃另一份。前端拿到的最新详情可能比服务器状态慢半拍，若只按自己猜的形态签一份，服务器选了另一条路就会缺签名被代理拒绝；两份都带 = 一次往返。两份都由既有载荷构造、不新造签名：`send_auth` 签动作 `message.send`、载荷 `{cwd, session_row_id: 网页行 ID, text[, model][, effort]}`；`interject_auth` 签动作 `instruction.interject`、载荷 `{session_row_id: 本机行 ID, text}`。两份各自独立 `device_id/ts/nonce/sig`；未配对且助手不要求签名时按现状不带 `auth`，需要签名时前端按现状禁用发送并提示配对。**服务器仍只验信封形状、不验签**（ADR-0013、ADR-0018），提供的每份 auth 形状不全回 400；选到网页路径时 `message.send` 帧带 `send_auth`，选到指令路径时 `instruction.interject` 帧带 `interject_auth`，另一份不进帧、不进日志。需要的签名没带时服务器不额外拦，由代理按自己的 `require_signed` 档位拒绝（指令路径映射 403 `forbidden`；网页路径走 `agent.message_rejected` 事件，前端回显标“未送达：原因 + 重发”）。
  - **本机行绑定校验**：选到指令路径时，请求里给的 `local_session_id` 必须等于服务器解析出的本机行（同一会话键下最新的 hooks 主行）；不等回 409 `conflict`（这条对话刚更新过，请重新发送），前端刷新详情、保留草稿。不带 `local_session_id` 的调用方按服务器解析出的本机行为准（与旧插话接口同一规则）。
  - **网页行绑定**：`send_auth` 绑定的行 ID 必须等于 `ConversationOf` 的 `web_session_id`；服务器只往该网页行发，不会把签名挪到别的行。
- **错误码**（与既有对齐，无新错误码）：

| HTTP | `code` | 触发 |
|---|---|---|
| 400 | `validation_failed` | `text` 空/超 9000；`model`/`effort` 语法错；任一提供的 auth 形状不全 |
| 401 | `unauthorized` / `email_not_verified` 等 | 鉴权链 |
| 403 | `step_up_required` | 邮箱安全验证未解锁 |
| 403 | `forbidden` | 指令路径代理回 `pairing_required` / `invalid_signature` |
| 404 | `not_found` | 行不存在或不属当前用户 |
| 409 | `conflict` | `agent_id` 为空；同一本机行已有插话在途；`local_session_id` 与解析出的本机行不等；网页路径没有网页行；`model`/`effort` 与网页行当前值不一致；代理回 `unknown_frame`（请先更新远程助手）、`agent_paused`、`mode_off` |
| 409 | `agent_offline` | 代理离线/白名单未就绪/目录不在允许的文件夹 |
| 429 | `rate_limited` | 服务器每用户桶或代理 `rate_limited` |
| 504 | `agent_offline` | 指令往返超过 15 秒（“电脑没有回应，请稍后再试”） |
| 500 | `internal` | 其他内部错误 |

- **消息流与标注的数据来源**：不新增存储流，路由历史留在消息本来就落的那条流里。
  - 指令路径（`inbox`/`queued`）：消息就是挂在本机行上的指令行，经 `GET /sessions/{本机行}/instructions` 回到页面；标注由既有 `status` + `delivered_via` 派生（排队中；已立即送达；已送达：一轮结束/追问窗口带走；已撤销/已过期）。回应里的 `instruction` 立即并入气泡列表，随后 `instruction.updated` 原地更新。**刷新或重开页面后仍在**（指令行持久）。
  - 网页路径（`web_direct`/`web_resume`）：消息就是 `message.send` 后由代理回传落库的用户消息；`route` 只写进本次页面的回显副本，对账后回显仍顶替持久化行渲染，所以本次会话内标注一直在。标注文案：`web_direct`“网页这边正在跑，已发过去”、`web_resume`“网页这边接着跑了”；`inbox`/`queued` 沿用既有插话气泡文案。
  - 发送失败与重发：异步拒绝（60 秒守卫 `session_active_locally` 等）沿用 `agent.message_rejected` → 回显标“未送达：原因 + 重发”，重发重新走统一发话（按当时状态重新选路）；同步失败（400/403/409/504）toast 服务端白话、回显标失败、草稿保留；指令路径失败不建指令。
- **已知限制**：网页路径（`web_direct`/`web_resume`）的 `route` 标注刷新页面后不保留。服务器不存这条路由元数据，前端也不从“存在一条用户消息”反推——首轮回填、本机窗口消息、旧版本发出的消息都会被误标。指令路径的标注持久（指令行）。此外状态判定有已知时延（见上面“谁在驱动”）：选错时由代理侧兜底（收件箱投不进去退回排队；60 秒守卫拒绝后未送达可重发）。
- **兼容**：新前端 + 旧服务端（详情没有 `conversation` 块时）走旧的两个接口，拿不到 `route` 就不显示路由标注；旧前端/外部客户端/脚本继续调旧接口，行为不变。代理不透明：帧不变，老代理照常处理 `message.send` 与 `instruction.interject`（更老的、不认识后者的代理回 `unknown_frame` → 409 提示先更新远程助手；没有收件箱的代理回执不带 `delivered_via` → 服务器建排队指令、`route=queued`）。

## 8. 会话与指令

| 方法与路径 | 请求 | 回应 |
|---|---|---|
| `GET /sessions` | `?state=&page&limit` | 会话列表（条目含 `title`：用户自定义的会话标题，空串表示没有；票 58 另含 `effort`，推理强度原样值，空 = 不指定；票 65 起任何 `state` 都不含只读跟随行；票 68 起仍返回未归并的行，统一对话见 §7.2 的 `GET /agent/conversations`） |
| `GET /sessions/{id}` | | 会话详情，含排队中的指令数；票 65 起另含 `view_only`（布尔，缺省 false）与 `follow_session_id`（string\|null，仅本机行：其跟随行 ID，没有或代理行为 null）；票 67 起另含 `interject` 块——`{enabled, local_session_id, state, hold_until, hold_notice_id}`，`enabled=true` 当且仅当页面行是本机行（其 hooks 接入码仍有效）或只读跟随行且同键有 hooks 接入码仍有效的本机行——接入码已删除的本机行与没有 hook 的电脑条目一样不可插话，插话块解析或挂起提醒查询出错时也降级为 `enabled=false`（详情照常返回）；`local_session_id` 是插话挂靠的本机行 ID（跟随行页面据此取指令列表与“结束等待”）；`state` 是本机行校正后的状态（running/waiting/idle/ended，说明文案按它分档）；`hold_until` 只在值守挂起中（followup_until 未到期）给出；`hold_notice_id` 是“结束等待”要用的提醒 ID。代理行（view_only=false）：网页进程在驱动（running/waiting）时整块为 null（直接发消息即可）；没在驱动（idle/ended）且同键有本机主行时按那台本机行给出（与只读跟随行一致；票 68 审查第 13 条）；enabled=false 时其余字段为 null。票 68 起另含 `conversation` 块——`{id, agent_id, web_session_id, local_session_id, last_prompt, row_ids, driver}`：`id` 是规范行 ID，传任一成员行 ID 都得到同一份块，`id` 与请求的行不同时前端 `replace` 到 `/chat/{conversation.id}`；`agent_id` 是对话所属助手的 `public_id`（有网页行取网页行的接入码；没有网页行按目录被哪台助手的允许文件夹覆盖来定，多个都覆盖取 Token 清单里第一个；都没有才是 null）；`last_prompt` 是该对话网页行最近一条用户提问的规范化正文（票 72，string，可为空串；取值、规范化与显示优先级同 §7.2 统一对话）；`row_ids` 是全部成员行 ID（页面按这个集合匹配事件与审批卡）；`driver` 同 §7.2”谁在驱动”。`conversation` 对任何存在的会话行都非 null（子代理行是它自己）。已知限制：同一会话键在两个远程助手下各有网页行时，各自列表列自己的网页行（罕见；规范行 ID 依赖入口）。既有的 `view_only`、`follow_session_id`、`interject` 三个字段照旧 |
| `GET /sessions/{id}/events` | `?page&limit` | 事件时间线，只含元数据 |
| `GET /sessions/{id}/messages/{message_id}/image` | `?variant=preview\|original` | 取一张实时图片（票 54，ADR-0015，spec 决策 60–64）：`content_type=image` 的占位消息按定位向在线远程助手现取，服务器边收边写、不落盘。`preview`（缺省）是电脑上现缩的长边 ≤1600 预览，`original` 是记录里的原字节（超 25MiB 上限 413 `payload_too_large`，不联络代理）。会话未知或不属当前用户、消息不在或图已不在电脑上 404；远程助手离线或文件夹不在允许范围 409 `agent_offline`；并发名额满 429 `rate_limited`（`retry_after=1`）；代理未响应 504 `agent_offline`。响应按媒体类型白名单输出（不放行 SVG），带 `no-store` 与 `nosniff`；门槛同会话读取（未验证邮箱 403 `step_up_required`） |
| `GET /sessions/{id}/instructions` | | 指令列表：`{id, body, status, created_via, on_stop, on_prompt, created_at, delivered_at, delivered_via}`。含插话与收件箱下的指令（含票 70 之前经旧接口下的指令），网页的插话气泡取自这里（票 67：传本机行 ID）。`delivered_via` 的取值：`turn_end`（一轮结束带走）、`followup`（追问窗口带走）、`prompt_submit`（下次本地提交提示词时附带——票 70 之前经旧接口下的 `on_prompt` 指令会用它）、`inbox`（票 69：插话写进了会话收件箱，直接标送达，不经事件认领） |
| `POST /sessions/{id}/messages` | `{text, model?, effort?, auth?}` | 204。给远程会话（source=agent）发一条消息（票 02，spec 3.5）；票 73 起它仍是**直接发接口**（老前端、API 客户端与旧服务端降级分支照常用它；对话页的统一输入框改走 §7.2 的 `POST /agent/conversations/{id}/say`）：属主校验后经代理通道下发（代理在线才受理），新消息由代理回传落库后经 `agent.message` 事件驱动增量拉取；回合中发送并入当前轮（steering）。会话未知或不属当前用户 404；非代理会话（只读跟随行除外）或代理离线 409 `agent_offline`。票 68 起只读跟随行（`view_only=true`）也可以发消息：第一条消息会让远程助手起进程（自动原地续开），仍过代理侧的 60 秒守卫；只用 API 的客户端也能如此，效果等同接管（起进程），与网页行为一致。票 58：`model`/`effort` 是网页签名用的行上当前取值——服务器把**行上**的值放进 `message.send` 帧；请求体带了但与行不一致 → 409 `conflict`“这个对话的模型刚切换过，请重新发送” |
| `POST /sessions/{id}/model` | `{model?, effort?, auth?}` | 200 = `GET /sessions/{id}` 同形详情（已更新）。切换远程会话（source=agent）的模型/推理强度（票 58，spec 决策 66）：下一轮生效，不打断正在跑的轮次。取值语法同 §7.2（400）；会话未知/不属当前用户 404；代理离线、取值不在当前清单、同一行已有切换在途、只读跟随行（`view_only=true`；没有进程的行切换模型无意义）409；服务器同步等代理 `session.model_result`（上限 10 秒），超时 504 `agent_offline`；代理错误帧映射：`model_not_allowed` → 409 `conflict`、`unknown_frame` → 409 `conflict`“请先更新这台电脑上的远程助手，再切换模型”、`pairing_required`/`invalid_signature` → 403 `forbidden`、`agent_paused`/`mode_off` 沿用既有 409 白话。与发消息同组每用户限流 |
| `POST /sessions/{id}/interrupt` | | 204。打断远程会话（source=agent）的当前生成（票 21，spec 决策 33）：校验链与发送端点完全一致（会话未知或不属当前用户 404、非代理会话或代理离线 409 `agent_offline`），经代理通道下发 `session.interrupt`——只 Interrupt 不关 stdin，进程保留、会话回到可继续状态；claude 吐出的 result 照常落库，状态经轮次事件收敛回已完成（web 输入区发送键恢复）。幂等：已 idle 再点无害 |
| `POST /sessions/{id}/stop` | | 204。结束远程会话（source=agent）的进程（票 60，spec 决策 67）：校验链与打断端点完全一致（会话未知或不属当前用户 404、非代理会话或代理离线 409 `agent_offline`），经代理通道下发 `session.stop`——代理 Interrupt 并关 stdin，进程在当前轮结束后退出、行收敛"已结束"、释放并发名额；之后给该对话发消息会自动重新打开。与打断同一待遇的止损通道：免邮箱安全验证、不限流、不要求指令签名，未配对的设备同样能结束。幂等：行上没有存活进程（远程助手重启留下的空闲行）时，代理按已结束上报 `session.state: exited`（行 ID 与会话键用帧里的值），不再回 `unknown_session` 错误，行照常收敛 |
| `POST /sessions/{id}/instructions` | | **票 70 起不再提供**：路由已撤销，调用回 404 `not_found`（带不带凭证都一样）。给电脑上的对话留话一律走 §7.2 的 `POST /agent/sessions/interject`——门槛与发消息相同（配对设备签名经远程助手验证，再加邮箱安全验证），只用接口的客户端必须先配对设备，远程助手离线时不能下指令。指令只按"下一轮结束"送达；"下次提交提示词时附带"（`on_prompt`）不再有创建入口，队列与送达逻辑保留，已有的这类指令照常显示与送达 |
| `DELETE /instructions/{id}` | | 204，只对排队中的指令有效 |

指令正文最多 9000 个字符。

会话条目（列表与详情同形）带短标识三元组（票 02，spec 4.1）：`display_name` 是展示名——标题优先（用户在 Claude Code 里 `/rename` 过才有），没有标题回退项目名；`short_key` 是会话标识的末 4 位（主会话取 `session_key`、子代理行取 `agent_id`，转小写，不足 4 位取全长）；`sub_agent` 标记子代理行（子代理是独立的会话行）。短标识只给人对照，分组与跳转一律用会话行 ID。

条目与详情另带 `session_key`（票 15，spec 决策 21）：claude 会话键。web 工作台对所有来源的会话开放（`/chat/{行ID}`，票 15 起不再按来源 gate）：代理会话直接收发；hook 会话的消息流呈现过程痕迹（`GET /requests?session_id={行ID}&kind=permission&status=done`），composer 位置是“分叉续开”卡——主按钮按 `session_key` 调 `POST /agent/sessions/resume`（fork=true，ADR-0014：终端会话原地续开有并发写风险，默认分叉成代理托管的新会话），成功后跳 `/chat/{新行ID}`；票 19 方案 C 起卡上另有次级动作“接管原对话”（确认弹窗醒目写明并发写风险后以 `mode=takeover` 调用，服务端建 `session_key=源会话键` 的单线目标行）。票 65 起 hook 会话（有本机行的本机对话）另可点“看进展”：调 `POST /agent/sessions/follow` 以 `local_session_id` 建/复用只读跟随行并让它显示在同一页面（消息走跟随行，界面仍是一条对话）。票 68 起所有对话用同一种对话页、一个输入框：不再有“分叉续开”卡与“看进展”按钮；票 73 起输入框不再按“谁在驱动”分形态，统一由服务器选路（`POST /agent/conversations/{id}/say`，见 §7.2“统一发话（票 73）”与 `conversation.driver`），“复制一份继续”和“在电脑上继续”移到对话页头部的“⋯”菜单。

**一条对话由哪几行组成（票 68，取代票 22 的“双行血统”语义）**：服务器把同属主、同会话键的行在读取层归并成一条对话，存储不动、没有数据库迁移（归并规则与接口见 §7.2“统一对话”）。一条对话由三部分组成：①**网页行**（0 或 1 条，按助手）：该助手接入码名下 `agent_id` 为空的行——跟随行（`view_only=true`）或接管/网页开的行（`view_only=false`）；②**本机行**（0 条或多条）：hooks 用途、`agent_id` 为空的行，规范本机行取 `last_event_at` 最新的一条；③**电脑上的记录**（0 或 1 条）：只存在于远程助手的扫描结果里，不是行。规范行 ID 优先取网页行 ID，没有网页行时取本机行 ID。子代理行（`agent_id` 非空）是独立的对话，不参与归并，照旧单独成行。接管的目标行 `session_key` 与源行相同，接管后不再出现第二行，也不再有“已接管”标记；本机再跑该会话，hook 事件记在本机行，网页这边的消息记在网页行，页面按一条对话呈现。数据落点不变：消息只挂网页行（电脑窗口写的内容经跟随落在网页行，带 `origin=local_window`）；入口记录只有本机行；请求（审批卡）两边都可能有，页面按成员行 ID 集合取；指令与插话挂在本机行，详情继续给 `interject.local_session_id`；提醒、审计照旧；事件流不改写，事件带的是成员行 ID，页面按 `conversation.row_ids` 集合匹配；`/chat/{行ID}` 任一成员行 ID 都能打开，页面加载后跳到规范 ID。代理 spawn 的 claude 继承本机 hook 配置：接管/续开的会话每轮结束同样触发 hook 通道（上报 Hook 事件），上述分流保证两边互不污染（行为不改，只在此说明）。

条目与详情另带 `source`（票 02）：`agent`（远程代理会话）或 `hook`（本机上报，缺省）。票 15 起它只用于列表的“远程”标记与工作台 composer 形态（代理会话=输入框，hook 会话=分叉续开卡），不再 gate 对话入口；票 68 起输入框不再按 `source` 区分，票 73 起按服务器选路（统一发话）决定走哪条通道，`source` 仍保留在回应里（列表的“远程”标记照旧，老客户端照常可用）；详情页没有对话页签，头部“打开对话”跳 `/chat/{行ID}`（有 `conversation` 时用规范 ID）（spec 决策 22）。条目与详情另带 `pending_requests`（票 06，spec 4.4）：该会话、该属主仍处 `pending` 的请求行数——不含终态、不含他人、不含值守等待中的提醒（那是“可以继续”，不是“必须处理”），没有就是 0。`state` 是读视图层校正后的值：有 pending 请求就是 `waiting`；`ended_at` 非空就是 `ended`；存的是 `waiting` 但已无 pending 就是 `running`；其余照存值。校正只影响回应，不改库里的状态机，也不发 `session.updated`。`state` 查询参数仍按存值过滤。

## 9. 事件流

| 方法与路径 | 请求 | 回应 |
|---|---|---|
| `GET /events` | `?cursor=<seq>&wait=<秒，默认 25>` | `{events: [{seq, type, ref_id, payload, created_at}], cursor}` |

事件类型：

| `type` | `payload` |
|---|---|
| `request.created` | 请求的摘要视图 |
| `request.updated` | 请求的摘要视图，状态或剩余时间有变化 |
| `notice.created` | 提醒的摘要视图 |
| `notice.updated` | 提醒的摘要视图（与 `notice.created` 同形，不含正文）：标记已读成功或值守挂起结束（到点、指令续做、对端断开、用户点结束）各发一条，载荷带当前 `read_at` / `hold_ended_at` 与 `session` 块；重复标记（幂等未改行）不发（票 08，spec 4.7） |
| `session.updated` | 会话的摘要视图 |
| `instruction.updated` | 指令对象 |
| `agent.message` | `{claude_session_id, max_seq}`（票 01，ADR-0013）：远程代理会话有新消息落库的轻量信号，只带会话与最大服务端 seq，消息内容按 `GET /sessions/{id}/messages?after=` 增量拉取。消息落库并提交后，服务端经进程内总线唤醒该用户等待中的长轮询（票 64）：跟随上传的本机窗口消息没有流式增量顺带唤醒，不唤醒的话要等这一轮 25 秒的长轮询到期才到网页 |
| `agent.delta` | `{claude_session_id, stream_id, block_index, text}`（票 07）：远程代理会话的实时流式增量（逐字到达的流式气泡）。**bus-only 事件，不落库**：条目不带 `seq`、不推进游标、不参与断线续传（重连不补发，终稿由 `agent.message` 权威补全）；`claude_session_id` 与 `agent.message` 同口径（会话行 ID），前端按 `(stream_id, block_index)` 累积片段，终稿到达后清空流式气泡 |
| `agent.message_rejected` | `{claude_session_id, code}`（票 27）：远程助手拒绝了 `message.send`。票 64 起 `session_active_locally` 配 `received=message.send`（自动续开的活跃守卫）也走这里；服务器落 `user_events` 并发总线唤醒；网页把仍等待回执的回显标“未送达：<原因>”（code 白名单见 7.1），不落消息行、不改会话状态 |
| `agent.session_rejected` | `{claude_session_id, code}`（票 27）：远程助手拒绝了 `session.start` / `session.resume`。票 64 起 `session_active_locally` 配 `received=session.resume`（接管/自动续开的活跃守卫）也走这里；服务器已把该会话行标 `ended`；网页收敛状态徽标并提示原因 |
| `agent.session_ended` | `{claude_session_id}`（票 35）：服务端主动结束——代理连接下线时服务器把该接入码名下未结束的行标 `ended`（写库语义见 7.1 离线），对每条被结束的行发布一条；`claude_session_id` 是会话行 ID，与 `agent.session_rejected` 同形但**不带 `code`**（不是拒绝语义）。打开中的网页据此静默重拉详情与列表，收敛“已结束”；无活动行不发任何事件 |

没有新事件时最多等待 `wait` 秒，然后返回空列表和原游标。每个用户最多同时挂 3 个长轮询，超出的请求立即返回空列表。

`agent.delta` 是透传旁路（票 07）：不占 `user_events` 的 seq 序列，等待中的长轮询经进程内事件总线立即收到（本地链路 ≤300ms 量级），到达即交付——同一 `wait` 窗口内的多个 delta 可能分属多次回应；挂起间隙到达的增量不补发（终稿会补全）。前端对 `agent.delta` 不做 seq 去重。

**事件带的是成员行 ID（票 68）**：事件流不改写。页面用详情里的 `conversation.row_ids` 按集合匹配：`agent.message`/`agent.session_ended`/`agent.session_rejected` 的 `ref_id`、`agent.message_rejected` 的 `claude_session_id`、`notice.created` 与 `request.*` 载荷里的 `session.id`，任一在集合里就算这条对话的事件。成员行集合来自详情；详情未加载完成时事件到达不触发重拉（与现状一致）。

## 10. 设置与浏览器推送

| 方法与路径 | 请求 | 回应 |
|---|---|---|
| `GET /settings` | | 用户设置，含通知渠道开关、`notify_hourly_cap` 与等待参数 |
| `PATCH /settings` | 设置的部分字段 | 更新后的设置，逐项校验取值范围 |
| `GET /push/vapid-key` | | `{public_key}`，没有配置时 404 |
| `POST /push/subscriptions` | `{endpoint, keys: {p256dh, auth}}` | 201 |
| `DELETE /push/subscriptions` | `{endpoint}` | 204 |

`notify_hourly_cap` 是每渠道每小时的通知上限，范围 10 到 200，默认 30，由通知分发器读取。`presence_seconds` 已随 ADR-0007 移除：`GET` 不再返回，`PATCH` 传入即 400 `validation_failed`。

`turn_notice_idle_minutes`（票 14）是一轮结束提醒的在场阈值：远程会话每轮结束（running/waiting→idle）时，服务端取该会话最后一条 `role=user` 的消息时间作“本轮开始”，距现在超过该分钟数（用户可能已离开）才创建收件箱提醒+通知；不超过则抑制（不建行、不发通知；对话内“本轮结束”system 行不受影响）。范围 0 到 1440，默认 10，`0 = 每轮都提醒`。判定失败路径（无 user 消息、查询失败）一律照常提醒（宁多勿漏）。hook 会话的 Stop 提醒链路不受该设置影响。

## 11. 管理员

以下接口只有管理员可用，普通用户得到 403。

| 方法与路径 | 请求 | 回应 |
|---|---|---|
| `GET /admin/users` | `?q=&status=&page&limit` | 用户列表：`{id, email, role, status, created_at, last_login_at}` |
| `PATCH /admin/users/{id}` | `{status: "active"\|"disabled"}` | 更新后的用户 |
| `POST /admin/users/{id}/reset-email` | | 202。给该用户发一封重置邮件 |
| `PATCH /admin/users/{id}/quota` | `{max_tokens?, max_holds?}` | 更新后的额度 |
| `GET /admin/settings`、`PATCH /admin/settings` | `{registration_mode: "open"\|"closed"}` | 系统设置 |
| `GET /admin/audit` | `?action=&page&limit` | 审计记录，只有 `action`、`target_type`、`target_id`、`ip`、`created_at`，不含 `meta` |
| `GET /admin/stats` | | 用户数、请求数、当前挂起数的汇总 |

v1 只实现 `open` 和 `closed` 两种取值，`invite` 为以后的版本保留。

命令行：

```
hermes admin user add --email <邮箱> --role admin [--password-stdin]
hermes admin user list
hermes admin user set-status --email <邮箱> --status active|disabled
```

`hermes admin user add` 创建的用户直接是已验证状态。

## 12. 健康检查

| 方法与路径 | 回应 |
|---|---|
| `GET /healthz` | 200，进程存活 |
| `GET /readyz` | 数据库可达且迁移是最新的返回 200，否则 503 |

这两个路径不带 `/api.md` 第 1 节声明的 `/api/v1` 前缀。

## 13. 首次初始化

管理员不存在时（库里没有 `role=admin` 的用户），服务提供一次性初始化：启动日志打印初始化码与配置页地址，配置页凭码创建首个管理员、设置注册方式、填写 SMTP。初始化完成后这两个接口永久关闭，提交恒回 409；命令行 `hermes admin user add` 保留，仍可创建已验证用户。

| 方法与路径 | 请求 | 回应 |
|---|---|---|
| `GET /setup/status` | | 未初始化：`{initialized:false, registration_mode_default, smtp:{configured,host,port,username,from,encryption}}`；已初始化：`{initialized:true}` |
| `POST /setup` | `{code,email,password,registration_mode,smtp?}` | 201：`{access_token,refresh_token,user}` |

- 初始化码：未初始化时每次启动生成 8 位无易混字符的随机码（`crypto/rand`），只打印在启动日志；可用配置 `setup.code`（环境变量 `HERMES_SETUP_CODE`）固定。初始化成功后码作废，之后不再打印。
- `registration_mode` 只接受 `open` 与 `closed`（与第 11 节一致）。
- `smtp` 可省略；字段也可省略，缺项回退配置文件里的 `mail.smtp`。口令只进不出：`GET /setup/status` 永远不回传口令。
- 提交成功后创建的用户是已验证的 `admin`，并按 `registration_mode` 写系统设置；带 `smtp` 时持久化为运行时覆盖，之后注册验证码邮件与通知分发都优先使用覆盖值。
- 错误：码错误 403 `invalid_setup_code`（常数时间比较，每个地址每分钟最多 10 次，超出 429 `rate_limited`）；已初始化 409 `already_initialized`；邮箱、口令、注册方式或 SMTP 取值不合法 400 `validation_failed`。
