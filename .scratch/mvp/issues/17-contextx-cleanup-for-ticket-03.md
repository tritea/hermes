# 17: 票 03 的请求元数据改走 context（小清理）

**What to build:** 确立约定：IP、User-Agent 等请求元数据在传输层之上任何地方都不得作为函数参数（服务方法、跨服务辅助方法一律从 context 读），由 transports 放进 context（`pkg/contextx` 类型化存取）。票 04 已把 Refresh/Logout/ChangePassword/IssueLogin 等签名改完；本票收尾票 03 的 account/auth（register/resend/verify/forgot、Login 若仍有残留），并补上"值为空时按未知处理、限流用共享桶键"的测试。

**Blocked by:** 04.

**Status:** ready-for-agent

- [ ] `pkg/contextx` 类型化存取：WithIP/IP、WithUserAgent/UserAgent；只有 transports 与 testkit 写入
- [ ] 票 03 的 account/auth 服务方法签名改掉，行为不变（全部既有测试在签名调整后照常通过）
- [ ] IP 为空时限流退化为共享桶键，有测试
- [ ] 审计行里的 IP/浏览器标识改从 ctx 取，来源不变
- [ ] `go vet`、`gofmt`、`go test -race` 全绿，覆盖率不低于 80%
