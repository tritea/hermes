# P2-02: 新事件提醒（StopFailure 与 Notification）

**What to build:** 补两个"静默卡死"盲区，都只提醒、不决策：(a) 一轮因 API 报错结束（StopFailure）；(b) 本机出现不触发 PermissionRequest 的确认弹窗（Notification，仅处理 permission_prompt 类型）。同时把 UserPromptSubmit 载荷里的 session_title（若有）存到会话并在列表展示。

**Blocked by:** None.

**Status:** ready-for-human

- [x] hook-config 生成器加两个可选事件（stop-failure、notification），默认**不勾选**（非必需）
- [x] Ingest 分支：StopFailure → 提醒 kind `turn_failed`（正文=错误类型/最后回复截断）；Notification 仅处理 `notification_type=permission_prompt`：该会话已有 pending 请求时不重复，没有才建 kind `permission_prompt_seen` 提醒（"本机有确认在等，Hermes 无法代答"）；两者都走通知渠道，值守开关开启时与 Stop 同等对待（通知不再延迟宽限）
- [x] 其它 Notification 类型（idle_prompt 等）按未知事件回空（现状不变）
- [x] UserPromptSubmit 载荷多解码 `session_title`（若有）存会话行；会话列表/详情/多机总览展示标题（无则回退项目名）
- [x] 提醒卡片按 kind 区分文案与图标；`notice.created` 事件与通知文案按类型分派
- [x] 测试：两类事件的黑盒矩阵（有/无 pending、值守开/关）、未知 Notification 类型回空、session_title 存取；`go test -race` 全绿
- [x] 迁移：无新表（提醒 kind 为已有列取值；会话加 title 列则需迁移 00007，仅当现表无该列）

注意：StopFailure 的 hook 超时建议 30 秒（事件即回空，不做挂起）；hook-config 页面说明这两个事件**只提醒、不能远程决策**。

## Comments

- 2026-12-06（P2-02 实现）：两个附加提醒事件不在 Token 的 `event_policy` 里（封闭键集合不变），ingest 对它们不做接入策略过滤——"接入"由生成的 hook 配置表达。hook-config 新增 `extras` 查询参数（逗号分隔路径键）：`events` 清单始终带出两个附加事件（`required: false`，页面的勾选项，默认不选），`extras` 点名的才写进 `hooks`/`timeouts`（stop-failure 超时 30 秒、notification 10 秒）；`instructions.extras` 是"只提醒、不能远程决策"的说明。permission_prompt 的 pending 去重查在 ingest 的"本地先处理判定"之前分派（否则挂着的请求会先被 S1 过期，去重失真）；去重查询是只读仓储 `repository/pendingrequest`（独立于请求域写入仓储，避免与请求历史工作流冲突），查询不可用时按"没有 pending"处理（宁多提醒不漏提醒）。StopFailure 与值守开关无关：任何取值都建 `turn_failed`、立即入队通知、会话置 idle、回 `{}`。提醒邮件主题按 kind 分派（新增两个主题常量），推送仍只带标题。迁移 00007 给 `claude_sessions` 加 `title` 列（快照模式，只向前）。