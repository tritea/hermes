# ADR-0016：切换模型/推理强度在下一轮开始时原地重启进程

- 票：58（spec 决策 66）；相关 ADR-0013、0014、0003。
- 日期：2026-12-19。

## 背景

Claude Code 进程在轮次之间常驻（`agent/session.go` 的 idle 直接写 stdin）。CLI 2.1.91 没有已核实的“进程内换模型”stdin 控制帧（只有 `interrupt`/`can_use_tool` 应答）；`--model`/`--effort` 只在 spawn 时生效。用户要求已有对话切换模型时不打断正在跑的轮次、下一轮生效。

## 决定

- `session.set_model` 只把“下一轮取值”记在会话对象上并立即回应答（`session.model_result`），**不**在收到时重启。
- 下一条 `message.send` 到达且会话 idle 时：关旧进程 stdin，**等 `cmd.Wait()` 返回**（事件通道先关闭的那条路径可能在进程仍存活时进收尾），再以 `--resume <sid> --model X --effort Y` spawn 新进程，并把这条消息作为首条输入写出。会话对象不删、不上报 `exited`；`known`、`sentPrompts`、队列与“本对话内不再询问”保留，与旧进程绑定的状态复位。
- 旧进程关 stdin 后 10 秒仍不退出就看门狗 `Kill`（可能留半行，transcript 监视器本就容忍半行）。
- 重启 spawn 失败：审计 + 回 `spawn_failed`（`received=message.send`），随后走原正常收尾（删会话、上报 `exited`）；行上的取值不变，用户可重发或再切换。
- `session.stop` 命中待重启会话时清掉重启计划，走原退出路径。

## 代价

- 下一轮多付一次 claude 启动（约 1–3 秒，与自动续开相同）；用户不再发消息时不付。
- 标签（“真实模型名”）是尽力而为：项目级 settings 与 CLI 内置映射不可查询，行为由 `--model`/`--effort` 参数值决定。

## 单写者

重启路径不过 `handleResume` 的 60 秒 mtime 守卫：会话一直在代理手里，写者就是刚被自己关掉的那个进程。单写者由“先等旧进程 `Wait()` 再 spawn”保证；新进程仍是同一行的唯一写者。