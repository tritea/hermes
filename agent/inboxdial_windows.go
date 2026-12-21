//go:build windows

// 收件箱连接的 Windows 实现（票 69）：标准库 os 对 `\\.\pipe\` 路径走
// CreateFile（research §13.11 第 5 条；os.OpenFile 打开命名管道的 deadline
// 与消息模式行为留待本地端到端复核，不行就改 syscall.CreateFile——同为
// 标准库）。管道忙（所有实例都在服务别的客户端）时按 Windows 的惯例重试，
// 预算 inboxDialBudget。
package main

import (
	"errors"
	"os"
	"time"
)

// DialInbox 打开命名管道（双向读写）。ERROR_PIPE_BUSY 重试到预算耗尽；其他
// 错误原样返回（调用方只取"超时/其他"的判定，原文不出本进程——错误里只有
// 管道地址，不外传）。
func (pipeOrUnixDialer) DialInbox(addr string) (inboxConn, error) {
	deadline := time.Now().Add(inboxDialBudget)
	for {
		f, err := os.OpenFile(addr, os.O_RDWR, 0)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, win32ErrorPipeBusy) || time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(20 * time.Millisecond)
	}
}
