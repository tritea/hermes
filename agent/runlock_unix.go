//go:build unix

// 运行锁的类 Unix 实现（票 69）：os.OpenFile(O_CREATE|O_RDWR) 打开后
// Flock(LOCK_EX|LOCK_NB)——第二次加锁得到 EWOULDBLOCK。Go 的 os.OpenFile
// 默认带 O_CLOEXEC，子进程继承不到（按文档；本机没法实测，research
// §13.11 F），远程助手崩溃后锁由内核随文件描述符关闭释放。
package main

import (
	"errors"
	"io"
	"os"
	"syscall"
)

// acquireLockFile 打开并对锁文件加非阻塞独占锁。锁忙按 errLockBusy 返回；
// 其余错误原样返回（错误里只有锁文件路径——哈希文件名，不含配置路径原文）。
func acquireLockFile(path string) (io.Closer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errLockBusy
		}
		return nil, err
	}
	return f, nil
}

// probeLockFile 用与获取相同的打开+加锁方式探测：锁忙 = 在运行；加锁成功 =
// 没在运行（解锁并关掉自己的句柄）；其余错误 = 判断不出。
func probeLockFile(path string) LockState {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return LockUnknown
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return LockHeld
		}
		return LockUnknown
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return LockFree
}
