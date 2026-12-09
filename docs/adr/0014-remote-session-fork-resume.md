# 远程会话：本地代理托管 claude 子进程，交互会话分叉续开

远程代理让 web 成为 Claude Code 的“另一个驱动”：代理在用户电脑上按白名单目录 spawn `claude -p --input-format stream-json --output-format stream-json`，把消息流上报服务器、把 web 的输入注入 stdin，工具权限经 `--permission-prompt-tool stdio` 控制协议转发到现有请求审批流。会话数据复用 claude_sessions（session_key=会话 ID）+ 新表 agent_messages，通知/审批/收件箱零新增机制。

**续开语义**是这里最容易被误用的点：session transcript 在代理本机（~/.claude/projects/<目录编码>/<会话ID>.jsonl），跨机器续开不可能；跨目录续开（2.1.91）失败。web 的“可续开”列表来自代理对白名单目录下本地 transcripts 的扫描，分两类：

- **代理创建的会话**：单驱动（web 是唯一输入方），原地 `--resume`（会话 ID 不变）。
- **终端交互会话**：可能仍被本地终端持有——原地续开就是两个进程写同一 transcript。一律 `--resume <sid> --fork-session` **分叉**：从分叉点复制出新会话 ID，web 在分叉上继续；本地原会话不受影响。**分叉后两边各自演进、互不同步**（分叉点前上下文共享）。

## 考虑过的方案

- **原地续开一切**：接受与本地终端并发写坏 transcript 的风险——数据损坏不可逆。
- **不列交互会话**：用户“本地做一半、远程接着做”的核心诉求落空。
- **跨机器共享 transcripts**（同步盘）：超出单机代理模型，延后。

## 后果

- web 续开交互会话 = 新建一条 claude_sessions 行（分叉的新 ID），列表里与原会话并存。
- 代理扫描 transcripts 只读元数据（首条消息摘要/时间/目录），白名单目录之外不扫描；列出的会话一旦被 web 分叉续开，其后续内容自然经代理上报（分叉会话是代理托管会话）。
- 服务器永远无法命令代理访问白名单外目录；`bypassPermissions` 不允许由服务器下发（权限走审批流 + 超时拒绝）。
