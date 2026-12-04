// admin：管理员维护命令（api.md 第 11 节的命令行）：
// hermes admin user add|list|set-status。用户管理走 services/account，
// 与 HTTP 接口同一份业务规则。
package cmd

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"git.podcode.net/podcode/hermes/internal/app"
	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	servicesadmin "git.podcode.net/podcode/hermes/services/admin"
)

// newAdminCmd 组装 admin 命令树。
func newAdminCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "admin",
		Short: "管理员维护命令（用户管理等）",
	}
	user := &cobra.Command{
		Use:   "user",
		Short: "用户管理：add、list、set-status",
	}
	user.AddCommand(
		newAdminUserAddCmd(),
		newAdminUserListCmd(),
		newAdminUserSetStatusCmd(),
	)
	cmd.AddCommand(user)
	return cmd
}

// withServices 装载配置、打开数据库并确认迁移最新，然后装配服务执行 fn。
// 命令行与黑盒测试缝共用这一条路径。
func withServices(ctx context.Context, cmd *cobra.Command, fn func(*app.Services) error) error {
	cfg, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	return withServicesCmd(ctx, cfg, fn)
}

// AddAdminUser 以命令行同一条业务路径创建一个已验证的引导用户。
// 黑盒测试缝（internal/testkit）用它打开注册；cobra 命令负责参数与 IO。
func AddAdminUser(ctx context.Context, cfg *config.Config, email, password, role string) error {
	return withServicesCmd(ctx, cfg, func(services *app.Services) error {
		_, err := services.Account.CreateVerifiedUser(ctx, email, password, role)
		return err
	})
}

// withServicesCmd 打开数据库并确认迁移最新，然后装配服务执行 fn。
// 配置由调用方装载：cobra 入口经 loadConfig，测试缝直接传配置。
func withServicesCmd(ctx context.Context, cfg *config.Config, fn func(*app.Services) error) error {
	logger, err := app.NewLogger(cfg.Log.Level, cfg.Log.Format)
	if err != nil {
		return err
	}
	db, err := database.Open(cfg.Database.Driver, cfg.Database.DSN)
	if err != nil {
		return err
	}
	defer func() { _ = closeGorm(db) }()
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	provider, err := migrate.NewProvider(cfg.Database.Driver, sqlDB)
	if err != nil {
		return err
	}
	if err := migrate.EnsureUpToDate(ctx, provider); err != nil {
		return err
	}
	services, err := app.BuildServices(cfg, db, app.Deps{Log: logger})
	if err != nil {
		return err
	}
	return fn(services)
}

// readPasswordFromStdin 读入口令并去掉行尾换行。空口令按错误处理。
func readPasswordFromStdin(in io.Reader) (string, error) {
	raw, err := io.ReadAll(in)
	if err != nil {
		return "", fmt.Errorf("failed to read password from stdin: %w", err)
	}
	password := strings.TrimRight(string(raw), "\r\n")
	if password == "" {
		return "", fmt.Errorf("口令为空：请从标准输入提供一行口令（--password-stdin）")
	}
	return password, nil
}

// newAdminUserAddCmd 创建用户：hermes admin user add --email <邮箱> --role admin|user [--password-stdin]。
func newAdminUserAddCmd() *cobra.Command {
	var email, role string
	var passwordStdin bool
	add := &cobra.Command{
		Use:   "add",
		Short: "创建一个已验证的用户（口令从标准输入读入）",
		RunE: func(c *cobra.Command, args []string) error {
			return withServices(c.Context(), c, func(services *app.Services) error {
				if !passwordStdin {
					return fmt.Errorf("必须用 --password-stdin 从标准输入提供口令")
				}
				password, err := readPasswordFromStdin(c.InOrStdin())
				if err != nil {
					return err
				}
				user, err := services.Account.CreateVerifiedUser(c.Context(), email, password, role)
				if err != nil {
					return err
				}
				fmt.Fprintf(c.OutOrStdout(), "已创建用户 %s（角色 %s，状态 active）\n", user.Email, user.Role)
				return nil
			})
		},
	}
	add.Flags().StringVar(&email, "email", "", "用户邮箱")
	add.Flags().StringVar(&role, "role", model.UserRoleUser, "角色：user 或 admin")
	add.Flags().BoolVar(&passwordStdin, "password-stdin", false, "从标准输入读入口令")
	_ = add.MarkFlagRequired("email")
	return add
}

// newAdminUserListCmd 列出用户。
func newAdminUserListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "列出全部用户",
		RunE: func(c *cobra.Command, args []string) error {
			return withServices(c.Context(), c, func(services *app.Services) error {
				users, err := services.Account.ListUsers(c.Context())
				if err != nil {
					return err
				}
				w := tabwriter.NewWriter(c.OutOrStdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintln(w, "ID\tEMAIL\tROLE\tSTATUS\tCREATED_AT")
				for _, u := range users {
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", u.ID, u.Email, u.Role, u.Status,
						u.CreatedAt.UTC().Format(time.RFC3339))
				}
				return w.Flush()
			})
		},
	}
}

// newAdminUserSetStatusCmd 启停用户：hermes admin user set-status --email <邮箱> --status active|disabled。
// 业务规则与 HTTP 管理接口同走 services/admin：不能停用最后一个 active
// 管理员，停用级联收走登录、Token 与挂起调用。operator 为空表示命令行：
// 没有“自己”可停，其余守卫照常。
func newAdminUserSetStatusCmd() *cobra.Command {
	var email, status string
	set := &cobra.Command{
		Use:   "set-status",
		Short: "启用或停用用户",
		RunE: func(c *cobra.Command, args []string) error {
			return withServices(c.Context(), c, func(services *app.Services) error {
				target, err := services.Admin.FindUserByEmail(c.Context(), email)
				if err != nil {
					return err
				}
				updated, err := services.Admin.SetUserStatus(c.Context(), "", target.ID,
					servicesadmin.SetStatusInput{Status: status, Via: "cli"})
				if err != nil {
					return err
				}
				fmt.Fprintf(c.OutOrStdout(), "已更新 %s 的状态为 %s\n", updated.Email, updated.Status)
				return nil
			})
		},
	}
	set.Flags().StringVar(&email, "email", "", "用户邮箱")
	set.Flags().StringVar(&status, "status", "", "目标状态：active 或 disabled")
	_ = set.MarkFlagRequired("email")
	_ = set.MarkFlagRequired("status")
	return set
}
