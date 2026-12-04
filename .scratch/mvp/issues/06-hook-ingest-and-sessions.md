# 06: hook 接收与会话登记

**What to build:** 把生成配置里的四个事件接进服务：PermissionRequest、Stop、UserPromptSubmit、SessionEnd。会话按 Token 加会话标识登记，同一会话标识复用不新建；没有 SessionStart，会话从首个入口事件出现。本地提交提示词更新“最近本地活动”。其它事件（包括 PreToolUse、SessionStart）只回空回应，不处理、不存储。鉴权之前的请求体上限生效。

**Blocked by:** 05.

**Status:** ready-for-agent

- [ ] 四个事件各有一个用真实 Claude Code 载荷形态的测试样例（从 `.scratch/spike/spike-log-run1.jsonl` 取），到达后回 200，入口记录、会话登记正确
- [ ] 会话唯一键（Token、会话标识）；退出再开会话标识复用时沿用同一会话（原型实测）
- [ ] UserPromptSubmit 更新会话的最近本地活动时间；SessionEnd 记录时间点但会话不进入终态
- [ ] PreToolUse、SessionStart、Notification 等未知事件：200 加空回应，不落库
- [ ] 请求体超过 256 KiB 在鉴权之前返回 413（`tech-doc.md` 里 Content-Length 预检的坑）
- [ ] 畸形 JSON、缺 session_id：200 加空回应，入口记录标为 failed
- [ ] hook 载荷编解码是纯函数，表驱动测试；回应只能出现 `api.md` 第 4 节列出的形态（编解码测试断言封闭性）
