// 本地急停（票 23，security-design §5 A 层）：本机哨兵文件一建，代理拒绝
// 一切远程指令（start/resume/send 回 agent_paused）并打断运行中的会话；
// 哨兵一删恢复放行。`hermes-agent --pause` / `--resume` 管理哨兵——急停
// 永远免拦截（设计原则 5：随时一键停）。
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// agentConfigDirName 是本机状态目录名（审计与急停哨兵的缺省根）。
const agentConfigDirName = ".hermes-agent"

// DefaultPauseFile 是急停哨兵的缺省路径（CLI 默认）。
func DefaultPauseFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".hermes-agent", "paused")
	}
	return filepath.Join(home, agentConfigDirName, "paused")
}

// DefaultAuditLogPath 是本机审计文件的缺省路径（CLI 默认）。
func DefaultAuditLogPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".hermes-agent", "audit.jsonl")
	}
	return filepath.Join(home, agentConfigDirName, "audit.jsonl")
}

// CreatePauseFile 创建急停哨兵文件（父目录一并建；0600）。
func CreatePauseFile(path string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("failed to create pause dir: %w", err)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("failed to create pause file %s: %w", path, err)
	}
	return f.Close()
}

// RemovePauseFile 清除急停哨兵；文件不存在不算错误（幂等）。
func RemovePauseFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to remove pause file %s: %w", path, err)
	}
	return nil
}

// PauseActive 报告急停是否激活（哨兵存在即激活；空路径=未配置=不激活）。
func PauseActive(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

// DefaultIdentityFile 是本机身份密钥的缺省路径（票 24，CLI 默认）。
func DefaultIdentityFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".hermes-agent", "agent_identity.key")
	}
	return filepath.Join(home, agentConfigDirName, "agent_identity.key")
}

// DefaultPairedDevicesFile 是已配对设备清单的缺省路径（票 24，CLI 默认）。
func DefaultPairedDevicesFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".hermes-agent", "paired_devices.json")
	}
	return filepath.Join(home, agentConfigDirName, "paired_devices.json")
}

// DefaultPairSessionFile 是一次性配对会话的缺省路径（票 24，CLI 默认）。
func DefaultPairSessionFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".hermes-agent", "pair_session.json")
	}
	return filepath.Join(home, agentConfigDirName, "pair_session.json")
}

// DefaultHooksTokenFile 是 hooks 用途接入码文件的缺省路径（票 66，0600）。
func DefaultHooksTokenFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".hermes-agent", "hooks_token")
	}
	return filepath.Join(home, agentConfigDirName, "hooks_token")
}

// DefaultHooksChoiceFile 是第一次启动询问的选择记录缺省路径（票 66，0600）。
func DefaultHooksChoiceFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".hermes-agent", "hooks_setup.json")
	}
	return filepath.Join(home, agentConfigDirName, "hooks_setup.json")
}

// DefaultHooksBackupDir 是设置文件备份目录的缺省路径（票 66，0700）。
func DefaultHooksBackupDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".hermes-agent", "backups")
	}
	return filepath.Join(home, agentConfigDirName, "backups")
}

// DefaultRunLockDir 是运行锁目录的缺省路径（票 69，0700）：远程助手主进程
// 持有 `locks/<配置路径哈希>.lock`，转发 hook 与 --hooks status 探测它判断
// 远程助手是否在运行。
func DefaultRunLockDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".hermes-agent", "locks")
	}
	return filepath.Join(home, agentConfigDirName, "locks")
}

// DefaultInboxDir 是会话收件箱索引目录的缺省路径（票 69，0700）：转发 hook
// 把每个会话的收件箱地址与令牌写进 `inbox/<会话键>.json`（0600），远程助手
// 主进程投递插话时读。地址与令牌不出这台电脑。
func DefaultInboxDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".hermes-agent", "inbox")
	}
	return filepath.Join(home, agentConfigDirName, "inbox")
}
