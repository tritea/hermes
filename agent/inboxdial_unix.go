//go:build unix

// 收件箱连接的类 Unix 实现（票 69）：Claude Code 的收件箱是 Unix 域套接字
// （research §13.5），net.DialTimeout 带连接预算。
package main

import "net"

// DialInbox 连接域套接字；错误原样返回（调用方只取"超时/其他"的判定，
// 原文不出本进程——错误里只有套接字地址，不外传）。
func (pipeOrUnixDialer) DialInbox(addr string) (inboxConn, error) {
	return net.DialTimeout("unix", addr, inboxDialBudget)
}
