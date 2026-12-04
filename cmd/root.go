// Package cmd 是 cobra 命令行：serve、migrate、admin。
// 三个子命令共用同一份配置装载逻辑。
package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"git.podcode.net/podcode/hermes/pkg/config"
)

// configPath 是 --config 的值，默认 etc/config.yaml；
// 默认文件不存在不报错（容器里只用环境变量）。
var configPath string

// NewRootCmd 组装根命令。
func NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "hermes",
		Short:         "Hermes：把本机 Claude Code 的 hook 接到远程审批服务",
		SilenceUsage:  true, // 出错时不再倾倒用法，错误信息已足够
		SilenceErrors: true, // 错误由 Execute 统一打印，避免重复两行
	}
	root.PersistentFlags().StringVar(&configPath, "config", "etc/config.yaml", "配置文件路径")
	root.AddCommand(newServeCmd(), newMigrateCmd(), newAdminCmd(), newReencryptCmd())
	return root
}

// Execute 运行命令行；出错时向 stderr 写错误并以非 0 退出。
func Execute() {
	if err := NewRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "hermes:", err)
		os.Exit(1)
	}
}

// loadConfig 装载配置：显式传入的 --config 必须存在；
// 默认路径只在文件实际存在时读取，否则退回环境变量与默认值。
func loadConfig(cmd *cobra.Command) (*config.Config, error) {
	if cmd.Flags().Changed("config") {
		return config.Load(configPath)
	}
	if _, err := os.Stat(configPath); err == nil {
		return config.Load(configPath)
	}
	return config.Load("")
}
