// Package cmd 是 cobra 命令行：serve、migrate、admin、reencrypt、vapid。
// 三个子命令共用同一份配置装载逻辑。
package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"git.podcode.net/podcode/hermes/pkg/config"
)

// configPath 是 --config 的值，默认 etc/config.yaml。
// 容器部署（compose/k8s）通常显式传 --config /config/config.yaml；
// 默认路径的查找顺序见 loadConfig：容器常见路径也在候选里。
var configPath string

// defaultConfigPaths 是不传 --config 时的候选查找列表（按序第一个存在的生效）：
// etc/config.yaml 是源码运行的惯例位置；/config/config.yaml 与 /data/config.yaml
// 是 ConfigMap / 数据卷挂载的惯例位置。
var defaultConfigPaths = []string{"etc/config.yaml", "/config/config.yaml", "/data/config.yaml"}

// NewRootCmd 组装根命令。
func NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "hermes",
		Short:         "Hermes：把本机 Claude Code 的 hook 接到远程审批服务",
		SilenceUsage:  true, // 出错时不再倾倒用法，错误信息已足够
		SilenceErrors: true, // 错误由 Execute 统一打印，避免重复两行
	}
	root.PersistentFlags().StringVar(&configPath, "config", "", "配置文件路径（默认按 etc/config.yaml、/config/config.yaml、/data/config.yaml 顺序查找）")
	root.AddCommand(newServeCmd(), newMigrateCmd(), newAdminCmd(), newReencryptCmd(), newVapidCmd())
	return root
}

// Execute 运行命令行；出错时向 stderr 写错误并以非 0 退出。
func Execute() {
	if err := NewRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "hermes:", err)
		os.Exit(1)
	}
}

// loadConfig 装载配置：显式传入的 --config 必须存在（写错路径直接报错，
// 不静默吞掉）；未传入时按 defaultConfigPaths 顺序取第一个存在的文件；
// 一个都不存在则退回环境变量与默认值。
func loadConfig(cmd *cobra.Command) (*config.Config, error) {
	if cmd.Flags().Changed("config") {
		return config.Load(configPath)
	}
	for _, p := range defaultConfigPaths {
		if _, err := os.Stat(p); err == nil {
			return config.Load(p)
		}
	}
	return config.Load("")
}
