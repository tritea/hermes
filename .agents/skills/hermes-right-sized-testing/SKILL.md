---
name: hermes-right-sized-testing
description: Hermes 的测试尺度——写测试、决定跑哪些测试、遇到既有用例失败时查：确定性单测钉行为、只跑受影响范围、全量留到最后跑一次、已知会抖的用例。
---

# 测试要准，不要过度

跑一次全量套件要几分钟到几十分钟。开发期反复跑全量，时间都花在等测试和修脚手架上。

## 写测试

- 行为用确定性的单元测试钉死：白盒直连、桩进程、注入时钟。概率性的竞态用单测复现，不靠 E2E 去撞。
- 修 bug 先立一个能稳定复现的最小测试，再修。
- 先写会失败的用例，再实现到通过。
- 断言要能区分"读到一半"和"真的不对"。测试与产品行为不符时，改错了的那一方，并在汇报里写明改了哪边。

## 跑测试

- 开发期只跑本次改动涉及的用例：`go test -run 'X' ./pkg/`、`npx vitest run <spec>`，几秒出结果。
- 一轮改动结束，涉及的包各跑一次。
- 全量套件与 E2E 留到最后统一跑一次（见 `hermes-ticket-workflow` 第 5 步）。
- Go 的 `-race` 套件与前端 vitest 分开跑；浏览器验证进行时不跑 Go 全包——并发会让两者都抖。
- 同样的代码上已经通过的段不重跑，用现成证据（日志、截图、接口返回）定位问题。

## 已知会抖的既有用例

满载时偶发超时，单跑通过即算通过：`services/agentserver` 的 `TestReconnect_StaleRunningSessionsReconciled`、`agent` 的 `TestSendLive_DisconnectFailsWithoutQueueing`（它等连接指针清空后立刻直写，重连恰好插在两者之间时直写会成功；2026-12-20 记）。其余失败都按真失败处理。`transports/http` 的 `TestAgentPermission_TimeoutDeniesWithReceipt` 曾列在这里，2026-12-20 查明是等待窗口的计时器登记晚于待审批行落库造成的时序竞态（不是负载问题），已修，再失败按真失败处理。

## E2E 的判读

E2E 绿不代表界面对。跑完看截图，并与接口返回核对；环境与脚手架见 `.agents/skills/hermes-local-e2e/SKILL.md`。
