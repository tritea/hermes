# 11: 工作结束与追问窗口

**What to build:** 一轮工作结束（Stop）时：在电脑前或后台任务未完不发提醒直接放行；不在电脑前则产生提醒（带 Claude 最后一条回复）并把调用多挂 60 秒作为追问窗口，窗口内指令直接送达续做，续做后的那次结束（`stop_hook_active` 为真）不再开窗口。会话状态机（running、waiting、idle、ended）随事件流转。

**Blocked by:** 10.

**Status:** ready-for-agent

- [ ] 注入时钟与假渠道：不在电脑前时提醒产生、内容含 `last_assistant_message`；在电脑前或 `background_tasks` 非空时不产生（三种情形表驱动）
- [ ] 追问窗口内提交指令：Stop 回应 block 加固定说明加正文；窗口结束回 `{}`（`Clock.Advance` 测试）
- [ ] 续做后的 Stop（`stop_hook_active: true`）不再开窗口、不发提醒；队列此时有指令仍然带上续做
- [ ] Stop 带的 `session_crons` 一并纳入“后台任务未完”判断（原型实测有此字段）
- [ ] 会话状态随事件流转正确：收到权限请求 waiting、结束后 idle、SessionEnd 记录时间点但标识复用时回到 running
- [ ] 提醒列表接口与已读标记；提醒正文 4000 字符截断
