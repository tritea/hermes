//go:build windows

// 运行锁的 Windows 实现（票 69，research §13.11 F 实测）：共享模式 0 的
// CreateFile 是独占打开——第二个打开者得到 ERROR_SHARING_VIOLATION。句柄
// 默认不可继承（sa == nil），远程助手被 taskkill /F 后锁立刻失效，它起的
// claude 子进程不会让"运行中"的判断失真。
package main

import (
	"errors"
	"io"
	"syscall"
)

// Win32 错误码（标准库 syscall 只带一小部分，缺的在这里按官方值定义）：
// 32 = ERROR_SHARING_VIOLATION（文件被以不兼容的共享模式占用），
// 231 = ERROR_PIPE_BUSY（命名管道的所有实例都忙，收件箱连接的重试用）。
const (
	win32ErrorSharingViolation syscall.Errno = 32
	win32ErrorPipeBusy         syscall.Errno = 231
)

// acquireLockFile 独占打开锁文件（OPEN_ALWAYS：不存在则建；内容恒空）。
// 共享冲突按 errLockBusy 返回（探测与获取共用一个哨兵）；其余错误原样
// 返回（错误里只有锁文件路径——哈希文件名，不含配置路径原文）。
func acquireLockFile(path string) (io.Closer, error) {
	handle, err := openRunLock(path)
	if err != nil {
		if errors.Is(err, win32ErrorSharingViolation) {
			return nil, errLockBusy
		}
		return nil, err
	}
	return runLockHandle(handle), nil
}

// probeLockFile 用与获取相同的打开方式探测：共享冲突 = 在运行；成功 = 没在
// 运行（随即关掉自己的句柄）；其余错误 = 判断不出。
func probeLockFile(path string) LockState {
	handle, err := openRunLock(path)
	if err != nil {
		if errors.Is(err, win32ErrorSharingViolation) {
			return LockHeld
		}
		return LockUnknown
	}
	_ = syscall.CloseHandle(handle)
	return LockFree
}

// openRunLock 是两种打开共用的 CreateFile 调用：读+写访问、共享模式 0、
// OPEN_ALWAYS、普通属性；安全属性 nil（句柄不可被子进程继承）。
func openRunLock(path string) (syscall.Handle, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return syscall.CreateFile(p,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		0, // 共享模式 0：独占
		nil,
		syscall.OPEN_ALWAYS,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0)
}

// runLockHandle 把 syscall.Handle 包成 io.Closer。
type runLockHandle syscall.Handle

func (h runLockHandle) Close() error {
	return syscall.CloseHandle(syscall.Handle(h))
}
