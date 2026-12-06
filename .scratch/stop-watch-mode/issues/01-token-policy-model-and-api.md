# 01: Token 值守策略模型、迁移与接口

**What to build:** 每个 API Token 带值守策略：值守开关、逐事件接入开关、挂起时长。创建后可修改（立即生效）。Token 列表与详情返回这些字段；hook 配置生成只包含"接入"的事件。设置表新增通知节流上限，移除"在电脑前"设置。

**Blocked by:** None.

**Status:** ready-for-agent

- [ ] 迁移 00004（按 ADR-0003 的模型快照模式）：api_tokens 加 `watch_mode`（bool，默认 false）、`event_policy`（JSON 文本，事件→bool，缺省视为全部接入）、`stop_hold_seconds`（int，默认 60）；user_settings 加 `notify_hourly_cap`（int，默认 30）
- [ ] 模型与校验：时长 15–600 秒、节流 10–200；event_policy 只接受四个事件键（permission-request、stop、user-prompt-submit、session-end），未知键拒绝
- [ ] `GET /tokens` 与详情返回 `watch_mode`、`event_policy`、`stop_hold_seconds`；新增 `PATCH /tokens/{id}` 部分更新这三个字段（属主校验，hermes_ Token 403）
- [ ] `POST /tokens` 创建时接受可选策略，缺省：watch_mode=false、全事件接入、60 秒
- [ ] hook-config 生成只包含接入的事件；未接入的事件不出现在模板里
- [ ] 设置接口去掉 `presence_seconds`（PATCH 传入时报校验错误）；新增 `notify_hourly_cap` 并生效于通知分发节流
- [ ] 测试：迁移往返（SQLite）、PATCH 校验矩阵、hook-config 按事件过滤、节流取值生效；`go test -race` 全绿