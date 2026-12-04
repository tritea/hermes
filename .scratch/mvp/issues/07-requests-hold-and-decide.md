# 07: 请求与等待（主干）

**What to build:** 权限请求（含提问、计划审批的 PermissionRequest）到达时创建请求并挂起这次调用：通知延迟 15 秒、最长等 5 分钟（都可配），期间用户从接口提交决策就写回对应回应，超时不带回决定、可选超时拒绝。本地先处理时（同会话下一个入口事件到达），旧请求标为“对端已处理”，迟到的决策被拒。先到先得。挂起数按 Token、用户、全局三层设上限，超限立即回空回应。

**Blocked by:** 06.

**Status:** ready-for-agent

- [ ] 上报 PermissionRequest → 提交 allow → hook 调用收到 `{"decision":{"behavior":"allow"}}`，黑盒测试全链路
- [ ] deny 带附言、deny 加 interrupt、handback 三种决策的回应形态与 `api.md` 第 4 节一致
- [ ] 注入时钟：等待窗口结束回 `{}`（请求 `expired`）；开启超时拒绝则回 deny 加预设附言（`denied_timeout`）
- [ ] 本地已处理判定：挂起期间同会话收到 Stop 或 UserPromptSubmit，旧请求转 `client_gone`，迟到的决策 409 `request_not_pending`（原型实测：本地选允许时调用不取消，不依赖断连）
- [ ] 对端断开（上下文取消）记 `client_gone`，绝不记已应用
- [ ] 同会话先答先得：第二个决策 409；错误路径绝不返回 allow
- [ ] 挂起上限三层生效：超限回 `{}`，入口记录标 `shed`，Claude Code 回到本地弹窗
- [ ] 非属主读请求、用 API Token 提交决策都被拒
