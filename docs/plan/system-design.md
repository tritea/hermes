# Hermes 系统设计
> 读者：实现者与维护者。接续 `architecture.md`，给出数据模型、状态机、核心流程、规则和默认值。接口的请求与响应形态见 `api.md`。
## 1. 数据模型
所有表都有 `id`（UUIDv7 字符串）和 `created_at`，时间一律 UTC。下表只列其它字段。标 🔒 的字段按记录加密后存储。
### 1.1 用户、登录与凭证
**users**
| 字段 | 说明 |
|---|---|
| `email` | 小写，唯一 |
| `password_hash` | Argon2id 编码串 |
| `role` | `user` 或 `admin` |
| `status` | `pending` 待验证、`active`、`disabled` |
| `email_verified_at` | 验证通过的时间 |
| `quota_max_tokens`、`quota_max_holds` | 该用户的 Token 数上限和同时挂起上限，空表示用默认值 |
| `updated_at` | |
**email_codes**（邮箱验证码）：`user_id`、`code_hash`（Argon2id）、`attempts`、`expires_at`、`consumed_at`。
**password_resets**：`user_id`、`token_hash`（唯一）、`expires_at`、`consumed_at`、`created_ip`。
**login_sessions**（登录）：`user_id`、`family_id`、`refresh_hash`（唯一）、`user_agent`、`ip`、`last_seen_at`、`expires_at`、`revoked_at`、`revoke_reason`。
**api_tokens**
| 字段 | 说明 |
|---|---|
| `user_id`、`name` | 属主与名称 |
| `public_id` | 唯一。Token 明文中间那一段，用于查找 |
| `secret_hash` | secret 的 SHA-256 |
| `purpose` | `hooks`，为以后的其它用途预留 |
| `watch_mode` | 值守开关，默认 `false`（ADR-0007） |
| `event_policy` | 逐事件接入开关，JSON 文本（事件路径键到 bool），缺省键视为接入 |
| `stop_hold_seconds` | 值守开启时一轮工作结束最多挂起的秒数，默认 300，范围 15 到 600 |
| `last_used_at`、`last_used_ip` | 最近使用情况 |
| `revoked_at`、`expires_at` | 吊销时间，过期时间（可空） |
Token 明文形态是 `hermes_<public_id>_<secret>`：`public_id` 有 12 个 base64url 字符，`secret` 有 40 个。校验时按 `public_id` 查到记录，再比较 `secret` 的散列。
### 1.2 会话与事件
**claude_sessions**
| 字段 | 说明 |
|---|---|
| `user_id`、`api_token_id` | 属主与上报它的 Token |
| `session_key` | Claude Code 的会话标识 |
| `agent_id` | 子代理才有，否则为空串 |
| `cwd`、`project_name`、`model`、`permission_mode` | 来自 Hook 事件，`project_name` 取 `cwd` 最后一级 |
| `state` | `running`、`waiting`、`idle`、`ended` |
| `last_local_prompt_at`、`last_event_at` | 最近一次本地提交提示词的时间、最近一次收到事件的时间 |
| `followup_until` | 追问窗口的截止时间，可空 |
| `first_seen_at`、`ended_at` | |
唯一约束是 (`api_token_id`, `session_key`, `agent_id`)。

**对话的读模型（票 68，ADR-0017）**：两类行在库里仍分开存，不改表、不迁移。同属主、同会话键的行在读取层归并成一条**对话**：**网页行**（0 或 1 条，按助手）是该助手接入码名下 `agent_id` 为空的 `claude_sessions` 行（跟随行 `view_only=true` 或接管/网页开的行 `view_only=false`）；**本机行**（0 条或多条）是 hooks 用途、`agent_id` 为空的行，规范本机行取 `last_event_at` 最新的一条；**电脑上的记录**（0 或 1 条）只存在于远程助手的扫描结果里，不是行。规范行 ID 优先取网页行 ID，没有网页行时取本机行 ID；子代理行（`agent_id` 非空）是独立的对话，不参与归并。本机行归属哪个助手：先看跟随行（`follows_session_id` 指向它），没有跟随行时按目录归给允许的文件夹覆盖它的第一个助手；票 65 之前已经接管、没有跟随行指向的存量对话按同会话键归到已有网页行的助手。消息只挂网页行；入口记录、指令、审计挂本机行；请求（审批卡）两边都可能挂，页面按成员行 ID 集合取；`GET /sessions` 仍返回未归并的行。
**requests**
| 字段 | 说明 |
|---|---|
| `user_id`、`claude_session_id` | 属主与会话 |
| `kind` | `permission`、`question`、`plan` |
| `status`、`hook_event` | 状态和触发它的 Hook 事件名 |
| `tool_name`、`summary` | 工具名，以及不超过 200 字符的纯文本摘要 |
| 🔒`content` | 完整的工具输入。提问类是问题与选项，计划类是计划全文 |
| `risk_flags` | JSON 数组，命中的高风险写法 |
| `grace_until`、`wait_until` | 通知可以发出的最早时间，等待窗口的截止时间 |
| `decided_at`、`decision_type` | 决策时间与类型 |
| 🔒`decision_message`、🔒`answers` | 附言与答案 |
| `responded_at`、`response_status` | 回应是否写出：`sent`、`client_gone`、`none` |
**notices**：`user_id`、`claude_session_id`、`kind`（`turn_finished`）、`title`、🔒`body`（Claude 最后一条回复，最多 4000 字符）、`read_at`。
**instructions**
| 字段 | 说明 |
|---|---|
| `user_id`、`claude_session_id` | 属主与会话 |
| 🔒`body`、`body_len` | 正文与长度 |
| `status`、`created_via` | `queued`、`delivered`、`expired`、`cancelled`；`web` 或 `api` |
| `expires_at` | 有效期 |
| `delivered_at`、`delivered_via`、`delivered_event_id` | 送达时间，由追问窗口、工作结束还是提交提示词带走，以及是哪次入口记录 |
插话（票 67）是 `on_stop` 指令的一种来源：网页经 `POST /agent/sessions/interject` 发起，经在线远程助手往返验签（ADR-0018）后才入队，`created_via=web`、服务器审计 Meta 记 `via=interject`；指令挂在 hook 接入码的本机行上，Stop 事件只认领本机行上的队列。票 69 起另有一条不经事件认领的送达边：代理过门后先把正文写进该会话的本机收件箱（地址与令牌只在那台电脑上，ADR-0018 补充），回执 `delivered_via=inbox` 时服务器直接以 `status=delivered` 建行、只发一条 `instruction.updated`；投不进去退回 hook 通道照旧排队。远程助手没在运行时转发 hook 不上报（运行锁判活，ADR-0019），指令只是排队等它下次运行。票 73（统一发话，ADR-0020）起，对话页统一输入框发的话由服务器按**谁在驱动**选路：选到电脑路径（电脑上在跑或在等你回话、有本机行）时，也经同一段 `instruction.interject` 往返验签后入队/立即送达，指令挂在同一本机行上，审计沿用 `instruction.created`；选到网页路径（网页上在跑或没在跑）时走 `message.send`，不建指令。
**hook_events**（入口记录，只存元数据）：`user_id`、`api_token_id`、`claude_session_id`、`event`、`outcome`（`received`（到达时先落库，结束时 finalize 为最终值）、`held`、`passed`、`rejected`、`unhandled`、`shed`、`failed`）、`http_status`、`latency_ms`、`request_id`。
**user_events**（每个用户的事件流，供长轮询）：`user_id`、`seq`（每个用户各自递增）、`type`、`ref_id`、`payload`（JSON，不含敏感内容）、`created_at`。主键是 (`user_id`, `seq`)。
### 1.3 通知、审计与设置
**notification_outbox**：`user_id`、`channel`（`email`、`push`）、`kind`、`ref_type`、`ref_id`、`not_before`、`status`（`pending`、`sent`、`failed`、`cancelled`）、`attempts`、`last_error`、`sent_at`。
**push_subscriptions**：`user_id`、`endpoint`（唯一）、`p256dh`、`auth`、`last_success_at`、`disabled_at`。
**user_settings**（`user_id` 为主键）：`notify_email`、`notify_push`、`notify_hourly_cap`、`grace_seconds`、`wait_seconds`、`presence_seconds`、`followup_seconds`、`deny_on_timeout`、`deny_message`、`instruction_ttl_hours`、`locale`、`updated_at`。`presence_seconds` 已停止使用（ADR-0007），列保留。
**audit_log**：`user_id`（操作者，系统动作为空）、`ip`、`action`、`target_type`、`target_id`、`meta`（JSON）、`created_at`。
**system_settings**：`key`（主键）、`value`（JSON）、`updated_at`、`updated_by`。v1 只有 `registration_mode` 一项。
### 1.4 保留期
| 数据 | 保留 |
|---|---|
| `requests`、`notices` 的加密内容 | 默认 7 天。到期把内容置空，保留元数据 |
| `hook_events`、`user_events` | 7 天 |
| 已结束或长期不活跃的会话 | 30 天 |
| `audit_log` | 180 天 |
| `login_sessions`、`email_codes`、`password_resets`、`notification_outbox` | 过期即删 |
## 2. 状态机
### 2.1 请求
```
pending ──▶ approved          同意
        ──▶ denied            拒绝，可附言
        ──▶ denied_interrupt  拒绝并停止
        ──▶ answered          提问或计划得到答案
        ──▶ handed_back       交回本地
        ──▶ expired           等待窗口结束，没有开启超时拒绝
        ──▶ denied_timeout    等待窗口结束，开启了超时拒绝
        ──▶ client_gone       等待期间对端取消了调用
        ──▶ abandoned         Hermes 因服务重启或用户被停用而不再等待的请求
```
- 只有 `pending` 能接受决策。转换用带状态条件的更新完成，影响行数为 0 就返回冲突。
- 终态不可再变。正常到期的请求由持有它的那次调用自己转成 `expired` 或 `denied_timeout`。清理任务每分钟检查一次，只把 `wait_until` 已过去超过 2 分钟却仍为 `pending` 的请求标为 `abandoned`，不会抢在正常的到期处理前面。
- `response_status` 只有 `sent` 表示回应已经交给 Claude Code。服务端无法确认它是否被采用。
| 终态 | 回给 Claude Code 的内容 |
|---|---|
| `approved` | 同意 |
| `denied` | 拒绝，带附言 |
| `denied_interrupt` | 拒绝并停止 |
| `denied_timeout` | 拒绝，带用户预设的话 |
| `answered` | 允许，并带上答案 |
| `handed_back`、`expired`、`client_gone` | 不带回决定 |
| `abandoned` | 不带回决定，也没有调用可以回应 |
### 2.2 指令
```
queued ──▶ delivered   被某次事件带走
       ──▶ cancelled   用户撤销
       ──▶ expired     会话结束，或超过有效期
```
同一会话内按创建顺序送达。一次带走尽可能多的排队指令，总长度不超过上限，放不下的留到下一次。票 69 起插话多一条直达边：`queued ──▶ delivered`（经会话收件箱，`delivered_via=inbox`，不经事件认领）。
### 2.3 会话状态
| 状态 | 含义 |
|---|---|
| `running` | 最近收到权限、提问或提交提示词事件，且没有结束 |
| `waiting` | 有 `pending` 的请求 |
| `idle` | 一轮工作结束，且不在追问窗口内 |
| `ended` | 收到会话结束事件，或超过 30 天不活跃 |

会话列表与详情的 `state` 在读视图层按事实校正（票 06）：有 pending 请求就是 `waiting`、`ended_at` 非空就是 `ended`、存值 `waiting` 且已无 pending 就是 `running`，其余照存值——校正只影响回应，不改库里的状态机，也不发事件（决策热路径不回写状态、SessionEnd 只记时间点，读端点按同一份事实给出可信状态）。

**两套状态机（票 68）**：同一列 `state` 对两类行含义不同。本机行的 `running`/`waiting`/`idle` 由 hook 事件推进（UserPromptSubmit→running、PermissionRequest→waiting、Stop/StopFailure→idle，SessionEnd 只记 `ended_at`），表示电脑上的窗口在干什么；网页行的 `running`/`idle`/`ended` 由远程助手上报的 `session.state` 推进（spawning/running→running、idle→idle、exited/error→ended；代理下线把未结束的行标 `ended`），表示网页这边的进程在干什么；票 75 起 `exited` 带 `reason=idle`（空闲自动退场，进程短进程化）收敛为 `idle` 而不是 `ended`——不写 `ended_at`，行留在“打开着的对话”组。读取层把两行各自校正后的状态合成**谁在驱动**：电脑上在跑（`local_running`）、电脑上在等你回话（`local_waiting`，值守挂起中）、网页上在跑（`web_running`）、没在跑（`none`），同时成立时按 `web_running` > `local_waiting` > `local_running` > `none` 取一个；判定细节与已知限制见 `api.md` §7.2。
### 2.4 用户状态
`pending` 在验证码验证通过后变为 `active`。管理员可以在 `active` 与 `disabled` 之间切换。被停用的用户不能登录，其 API Token 立即失效。停用用户时，该用户正在挂起的调用立即回空回应，对应的请求转入 `abandoned`。
## 3. 核心流程
### 3.1 权限请求
1. 收到 PermissionRequest 事件，登记会话。
2. 检查挂起上限。超限就不创建请求，立即回空回应，并在入口记录里标为 `shed`。
3. 创建 `pending` 的请求，会话进入 `waiting`。`grace_until` 是当前时间加通知延迟，`wait_until` 是当前时间加等待窗口。立即往用户事件流发一条“请求已创建”。
4. 写一条通知出站记录，`not_before` 等于 `grace_until`。到期时分发器发现请求已不是 `pending`，就取消这条通知。
5. 等待三件事中最早的一件：决策到达、到达 `wait_until`、对端取消调用。
6. 按结果转换状态并构造回应。
### 3.2 提问与计划审批
与 3.1 相同，另有一处不同：
- 提问和计划审批与权限确认同路径：PermissionRequest 一律创建请求并等待远程答复（原型实测：本地确认界面与挂起的调用本来就同时存在；在 PreToolUse 上交回后 15 毫秒内 PermissionRequest 就到达）。“在电脑前”的判断只影响一轮工作结束是否产生提醒（3.3）。
- 远程答复是答案时，回应里带上 Claude Code 传来的原始工具输入，再加上 `answers` 字段。
### 3.3 一轮工作结束
```
收到 Stop 事件
├─ stop_hook_active 为真（这次结束紧接在带指令续做之后）
│    └─ 队列里有指令就带上并续做，否则回空回应
├─ 队列里有指令
│    └─ 带上并续做，不再开追问窗口
├─ 用户在电脑前，或 background_tasks 非空（只是暂停等后台任务）
│    └─ 回空回应，不发提醒
└─ 其它
     ├─ 创建提醒 turn_finished，带最后一条回复，发通知
     ├─ 会话进入追问窗口，时长 followup_seconds
     ├─ 等待：有指令到达，或窗口结束
     └─ 有指令就带上并续做，否则回空回应
```
“带上并续做”的回应是：阻止结束，理由是服务端加的固定说明加上指令正文。
### 3.4 本地提交提示词
1. 把会话的 `last_local_prompt_at` 更新为当前时间。
2. 取出排队指令，按顺序合并，总长度不超过上限。
3. 有指令就作为附加上下文带上，并把它们标为已送达；没有就回空回应。
4. 立即返回，不做任何等待。
### 3.5 提交指令
用户提交指令时，如果该会话正处于追问窗口内，就立即把它交给那次等待中的调用并标为已送达；否则入队。
### 3.6 长轮询
1. 客户端带上 `cursor`（上次拿到的 `seq`，首次为 0）和 `wait`（不超过 25 秒）。
2. 先查数据库里 `seq` 大于 `cursor` 的事件，有就立即返回。
3. 没有就订阅该用户的事件总线，再查一次数据库，防止漏掉两次操作之间的事件，然后等待事件到达或超时。
4. 返回事件列表和新的 `cursor`。每个用户最多同时挂 3 个长轮询。
### 3.7 登录、续期与重放
- 登录成功时创建一条登录记录和一个新的登录族。
- 登录时，如果该用户近 30 天内没有相同浏览器标识的登录记录，就视为新设备，发邮件提醒。
- 续期时按散列查 refresh token。查不到就拒绝。查到但已吊销，说明是被重放的旧 token：吊销整个登录族，并发邮件提醒。查到且有效，就签发新的 Access Token 和 refresh token，旧的 refresh token 作废，过期时间重新计算。
- 每次校验 Access Token，都检查它所属的登录没有被吊销、用户仍然有效。
- 修改密码时吊销该用户除当前登录以外的全部登录。重置密码时吊销全部登录。refresh token 被重放时吊销那个登录族。
### 3.8 启动
1. 加载并校验配置。
2. 打开数据库，检查迁移状态。有未执行的迁移就报错退出，并提示执行 `hermes migrate`。
3. 把遗留的 `pending` 请求标为 `abandoned`。
4. 启动通知分发和到期清理。
5. 监听 HTTP，就绪探针通过。
## 4. 规则与算法
**在电脑前。** 会话的 `last_local_prompt_at` 距今不超过 `presence_seconds`，就算在电脑前。没有记录算不在。这只是体验上的判断。
**高风险写法。** 对 Bash 类请求的命令文本和编辑类请求的路径做一组固定的正则匹配。命中与否只用于界面提示，不改变处理流程。初始清单是：递归删除、强制推送、跳过钩子提交、把下载内容直接交给 shell、写入 `.ssh`、`.gnupg`、`.claude/settings.json`、`.env`，以及使用 `sudo`。
**记录级加密。** 明文用 AES-256-GCM 加密。每条记录随机生成 32 字节的盐，用 HKDF-SHA256 从主密钥和盐派生出记录密钥。派生时的上下文信息是表名、字段名、记录 ID 和属主 ID，所以密文不能被挪到别的记录上。存储内容依次是：密钥编号、盐、12 字节的 GCM 随机数、密文。配置里可以有多个密钥，加密只用当前激活的那个，解密按密钥编号选择。轮换密钥就是增加新密钥并激活，旧数据读到时可以再加密，或者由维护命令批量处理。
**Token 与口令。** API Token 的 secret 用 SHA-256 散列后比较，secret 本身有 240 位随机性。口令用 Argon2id，参数是内存 64 MiB、迭代 1 次、并行 4 路，同时计算的请求限制为 4 个。验证码和重置令牌都是一次性的，验证码另有限制尝试次数。
**事件序号。** 每个用户的 `seq` 从一个按用户保存的计数器分配。分配和写入事件在同一个事务里完成，保证按用户严格递增。
**挂起上限。** 按 Token、按用户、全局三层计数都在进程内。任何一层超限都走“不带回决定”。
**客户端地址。** 只有当直连对端属于配置里的可信代理时，才采用它传来的转发头里的地址。否则用直连对端的地址。
**通知节流。** 每个用户每个渠道每小时最多 30 条。超出就丢弃并写审计。
**限流阈值。** 注册每个地址每小时 5 次。重发验证码每个邮箱间隔 60 秒、每天 5 次。找回密码每个地址每小时 5 次，每个邮箱每小时 3 次。hook 接收接口每个 Token 每分钟 120 次。决策每个用户每分钟 60 次。
**管理员。** 管理员同时也是普通用户，拥有自己的 API Token、会话等数据，对自己数据的管理方式与普通用户完全相同。管理员不能停用自己，也不能停用最后一个状态为 `active` 的管理员。
**审计动作。** 固定为下面这些，新增动作时要同时更新本表：
- 用户：`user.register`、`user.verify_email`、`user.disabled`、`user.enabled`
- 登录：`auth.login`、`auth.login_failed`、`auth.logout`、`auth.session_revoked`、`auth.password_changed`、`auth.password_reset_requested`、`auth.password_reset`、`auth.refresh_reuse`
- Token：`token.created`、`token.revoked`
- 请求与指令：`request.decided`、`request.timed_out`、`instruction.created`、`instruction.delivered`、`instruction.cancelled`。`instruction.created` 自票 67（插话）起写入：`target_type=claude_session`（插话是插话挂靠的会话行）、`target_id` 是本机行 ID、`meta` 记 `via=interject` 与代理公开 ID——服务器侧此前从没有代码写过这个动作；票 73 统一发话选到指令路径时沿用这条审计，选到网页路径时指令不经过服务器，审计仍在代理的 `message.send`。`claude_session` 也是 `target_type` 的取值之一（用户动作的目标是它名下的一条会话行）。电脑上的远程助手另有本机审计（不进这张表）：票 69 起记 `instruction.deliver`——插话的收件箱投递尝试，记走的是收件箱还是退回 hook 通道及原因，不含地址、令牌与正文。
- 设置与管理：`settings.updated`、`admin.registration_mode_changed`、`admin.quota_changed`、`admin.reset_email_sent`
- 系统：`notification.suppressed`
## 5. 配置项
配置文件是 YAML。环境变量以 `HERMES_` 为前缀覆盖，层级用下划线连接，例如 `HERMES_AUTH_JWT_SECRET`。
| 键 | 说明 | 默认 |
|---|---|---|
| `server.host`、`server.port` | 监听地址 | `0.0.0.0`、`8080` |
| `server.public_url` | 对外访问地址，用于邮件和推送里的链接 | 必填 |
| `server.trusted_proxies` | 可信代理的地址段列表 | 空 |
| `database.driver` | `sqlite` 或 `postgres` | `sqlite` |
| `database.dsn` | SQLite 文件路径，或 PostgreSQL 连接串 | `data/hermes.db` |
| `auth.jwt_secret` | Access Token 的签名密钥 | 必填，至少 32 字节 |
| `auth.access_ttl`、`auth.refresh_ttl` | 两种 token 的有效期 | `2h`、`720h` |
| `mail.smtp.*` | 主机、端口、账号、口令、发件人、加密方式 | 无 |
| `crypto.master_keys`、`crypto.active_key` | 加密密钥表与当前密钥的编号 | 必填 |
| `registration.mode` | 注册方式的初始值：`open` 或 `closed` | `open` |
| `hooks.*` | 第 6 节里的默认值与上限 | 见第 6 节 |
| `hooks.max_body_bytes` | hook 请求体上限 | `262144` |
| `webpush.vapid_*` | 浏览器推送的密钥与联系人 | 可选 |
| `log.level`、`log.format` | 日志 | `info`、`json` |
启动时校验：签名密钥和主密钥存在且长度足够；SMTP 必须配置，因为注册必须通过邮件验证码；`public_url` 是带 HTTPS 的绝对地址。
## 6. 默认值与上限
| 参数 | 默认 | 取值范围 |
|---|---|---|
| 通知延迟 `grace_seconds` | 15 | 0 到 120 |
| 等待窗口 `wait_seconds` | 300 | 10 到 540 |
| 在电脑前 `presence_seconds` | 已移除（ADR-0007） | — |
| 追问窗口 `followup_seconds` | 60 | 0 到 300 |
| 指令有效期 | 72 小时 | 1 到 720 小时 |
| 同时挂起的调用 | 每个 Token 10、每个用户 30、全局 2000 | 管理员可以下调单个用户的额度 |
| hook 请求体 | 256 KiB | |
| 其它接口请求体 | 64 KiB | |
| 单条指令 | 正文 9000 字符 | 连同固定说明不超过 10000 |
| 提醒正文 | 4000 字符 | |
| 请求摘要 | 200 字符 | |
| 邮箱验证码 | 6 位，30 分钟有效，最多 5 次尝试 | 重发间隔 60 秒，每天 5 次 |
| 重置链接 | 30 分钟有效，一次性 | |
| 登录失败 | 15 分钟内 5 次后开始延迟，每次翻倍，最长 15 分钟 | 按用户与地址分别计数 |
| 长轮询 | 最长 25 秒，每个用户同时 3 个 | |
| 每个用户的 API Token | 20 个 | |
| 通知节流 `notify_hourly_cap` | 每个渠道每小时 30 条 | 10 到 200 |
`grace_seconds`、`wait_seconds`、`followup_seconds`、`instruction_ttl_hours` 与 `notify_hourly_cap` 用户可以在设置里调整。
## 7. 前端设计
**技术。** Vue 3、Vite、TypeScript、Pinia、vue-router、Vant 4、vue-i18n。样式用 SCSS tokens。`vite-plugin-pwa` 把构建产物处理成可安装的应用。
**页面。**
| 路由 | 内容 |
|---|---|
| `/login`、`/register`、`/verify`、/forgot`、`/reset-password` | 登录、注册、输入验证码、申请重置、设置新密码 |
| `/` 收件箱 | 待处理的请求和最近的提醒，点开是详情与决策 |
| `/sessions`、`/sessions/:id` | 会话列表；单个会话的指令队列、送达记录、事件时间线 |
| `/tokens`、`/tokens/new`、`/tokens/:id/done` | Token 列表；创建；创建成功后的一次性页面 |
| `/settings` | 通知渠道、等待参数、语言、修改密码、登录记录 |
| `/admin` | 用户、注册方式、审计日志，仅管理员可见 |
**对话列表与对话页（票 68）。** 侧栏取消“本机对话”页签，只有一个对话列表（按助手 → 文件夹成树），每条对话一行并显示**谁在驱动**的状态词；电脑上的条目与服务器行按 `conversation_id` 合并，不再另起第二行、也没有“已接管”标记。所有对话共用同一种对话页（`/chat/{行ID}`，任一成员行 ID 打开后跳到规范 ID）。票 73（统一输入框 + 服务器选路 + 头部菜单）起输入区只有一个输入框、一个发送键（运行中保留停止图标钮），不能发时禁用并在上方给一行小提示，不再按“谁在驱动”换输入组件、占位文案、按钮或长说明；发送走 `POST /agent/conversations/{id}/say`，服务器按**谁在驱动**选路，回应 `route` 决定消息级标注（指令路径的标注随指令行持久，网页路径的标注写在本次回显上、刷新后不保留）。“在电脑上继续”（网页上在跑时）与“复制一份继续”移到对话页头部的“⋯”菜单；列表里的动作面板撤掉，事件按对话的成员行集合匹配。
**请求详情。** 工具输入用等宽字体、纯文本、可折叠地完整显示，不截断。Bash 请求把命令和 Claude 给的描述分开显示，描述明确标注为模型所写。显示来源 Token 的名称、工作目录，以及请求已经等待了多久。命中高风险写法时红色提示。
**决策操作。** 同意分两步：第一次点击让按钮变成“确认同意”，再次点击才提交，几秒不操作就复位。拒绝一键提交。拒绝并附言、拒绝并停止、交回本地是三个独立的按钮。同意不放在拒绝旁边，也不是默认焦点。提问类请求按问题和选项渲染，选中后提交答案。计划类请求显示计划全文。
**登录态。** Access Token 和 refresh token 存在 localStorage，所有请求都带 Authorization 头。收到 401 时自动续期一次再重试，多个请求同时遇到 401 时只续期一次。
**实时。** 一个全局的长轮询循环。页面不可见或离线时暂停，出错时退避。收到事件后更新 Pinia 里的收件箱和会话状态。
**浏览器推送。** 用户在设置页点击开启：登记 Service Worker，向推送服务订阅，把订阅交给服务端。浏览器推送的消息只含标题与来源元数据（接入名、项目名、短标识，票 07；spec 4.6）：请求类标题是工具名、正文是“接入 · 项目 · 短标识”；提醒类标题按类型取固定文案、正文同格式，深链直达提醒详情。Service Worker 的 tag 按载荷 url 派生，不同条目的推送各占一条、不再互相顶掉。点击后打开对应的请求或提醒详情。
**安全约束。** 全站不使用 `v-html`，唯一例外是提醒详情正文：markdown 经 marked 解析 + DOMPurify 白名单消毒后才渲染（白名单无 script/iframe/img/事件属性，链接强制 _blank+noopener），位置与绑定值由源码扫描测试钉死（`security/__tests__/sourceScan.spec.ts`）。响应头带严格的内容安全策略。不从第三方加载任何脚本。
