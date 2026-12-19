---
name: hermes-local-e2e
description: Hermes 本地端到端测试环境——起停环境、写 Playwright 验证脚本、排查 E2E 失败、换机器重建时查：启动顺序、脚本约定、踩过的坑（PWA 旧前端、代理启动、邮箱验证解锁、transcript 误匹配）。
---

# 本地 E2E 环境

全部放在 git-ignored 的 `test-dir/`：测试密钥、Token、口令、邮件内容都在里面。读其中的脚本学用法；写进回复、日志、提交的值一律用占位值。它不进 docker 构建上下文。

## 启动顺序

1. 构建前端并编进二进制：`cd frontend && npm run build`，然后 `go build -o test-dir/hermes.exe .`（`web/dist` 由 embed 嵌入）。
2. 服务端：`./test-dir/hermes.exe serve --config test-dir/config.test.yaml`，监听 127.0.0.1:18080。
3. 邮件收件箱：`python test-dir/smtp_sink.py`——验证码邮件落到 `test-dir/smtp_inbox.txt`。
4. 代理：`./test-dir/agent.exe --token "$(cat test-dir/agent-token.txt)" …`，环境变量 `CLAUDE_CODE_GIT_BASH_PATH` 指向 Git 的 `bash.exe`。

本机的启停脚本是 `test-dir/e2e_env.ps1 -Action stop|build|start|status|logs|stop-agent|restart-server`。环境只经它启停；结束时用 `status` 确认没有残留的代理与 claude 子进程。

## 写验证脚本

- Python Playwright，`launch_persistent_context('test-dir/pw-profile')`——登录态与 IndexedDB 里的设备配对都在这个 profile 里，保留它。
- 只测受改动影响的那一小段，写成能单独执行的小脚本；会话与文件都放在测试工作区 `test-dir/workspace` 里。
- 开头先确认被测页面是当前构建：Service Worker 会用预缓存的旧 `index.html` 应答导航，部署后第一页仍是旧前端。断言页面加载的 `assets/index-*.js` 与 `web/dist/index.html` 引用的一致。
- 验证前先过邮箱验证：点"发送"之后读收件箱里**新写到**的那个码（旧码会误判）。
- 每一步存一张截图（`test-dir/ui-<编号>-<名字>.png`），跑完用 Read 看图。
- 长等待用 Bash 的 `run_in_background` 等完成通知。Monitor 工具需要用户批准，无人时会卡住整条流水线。

## 坑

- **代理起不来、会话直接 ended**：Windows 上没带 `CLAUDE_CODE_GIT_BASH_PATH`，claude 子进程半秒内退出。
- **停代理**：先按 PID 停它的 claude 子进程，再停代理。直接杀代理会留下 claude 孤儿，孤儿跑完触发 Stop hook，把已结束的会话行翻回空闲。
- **找 transcript**：限定到测试工作区对应的 project 目录。宽匹配会命中编排会话自己的 transcript 并往里追加行。
- **核对消息明文**：库里的正文是加密的。登录拿 `data.access_token`，走本地 API `GET /api/v1/sessions/{id}/messages`。
- **PowerShell 5.1 的 `-File`**：脚本文件必须纯 ASCII。bash 双引号里的 `$_` 会先被 shell 展开。
- **弹窗是否关闭**：用 `is_visible()` 判断，`count()==0` 会误判。

## 换机器重建

`test-dir/` 不随仓库走。在新机器上：把 `etc/config.example.yaml`、`etc/agent.example.yaml` 复制到 `test-dir/` 并填测试用的值（SMTP 指向本地收件箱、监听 127.0.0.1:18080、允许的文件夹指向 `test-dir/workspace`）；按上面的顺序构建二进制；写一个把收到的邮件追加到文本文件的本地 SMTP 收件箱；在界面上建测试用户和一个 agent 用途的接入码，Token 存进 `test-dir/agent-token.txt`；最后按上面列出的动作重建 `e2e_env.ps1`。
