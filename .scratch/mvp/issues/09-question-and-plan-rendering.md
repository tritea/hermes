# 09: 提问与计划审批

**What to build:** 提问类请求按问题和选项渲染（单选按钮、多选复选框），用户选择后提交答案；答案映射“问题原文 → 选项标签”，多选逗号连接；answers 为空或含非法键时整条决策被拒。计划类请求显示计划全文和批准按钮。原型的教训要继承：点选状态在重渲染后不丢，页面发送的 answers 必须非空。

**Blocked by:** 08.

**Status:** ready-for-agent

- [ ] 提问类详情按 `tool_input.questions` 渲染；`answers` 提交后 hook 收到带 `updatedInput` 的 PermissionRequest 形态回应（继承原型结论：只走 PermissionRequest 路径）
- [ ] `answers` 键与请求里的问题原文逐一对应、值必须是选项标签，否则 400（表驱动测试）
- [ ] 多选提交逗号连接的标签；空 answers 被服务端拒绝，页面也不允许提交
- [ ] 计划类详情显示全文；批准后 hook 收到带原始 `tool_input` 的 allow 回应
- [ ] PreToolUse 到达时回空回应，随后 PermissionRequest 承接（用原型记录的时序写测试：交回后 PermissionRequest 在几十毫秒内到达，视为正常路径）
- [ ] Vitest 覆盖选择与提交；answers 封闭性在服务端表驱动测试
