// vapid：浏览器推送（Web Push）的 VAPID 密钥工具。gen 生成一对
// base64url 密钥，输出可直接粘贴进 config.yaml 的 webpush 段
// （tech-doc 4.14：vapid_public_key / vapid_private_key / vapid_subject）。
// 密钥只与配置它的部署绑定：换一对后所有浏览器订阅都要重新登记
// （deploy.md 的 webpush.vapid_* 行）。
package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"git.podcode.net/podcode/hermes/pkg/webpush"
)

// defaultVAPIDSubject 是输出的占位联系方式：推送服务要求 mailto: 开头，
// 部署时用 --subject 换成自己的邮箱。
const defaultVAPIDSubject = "mailto:admin@example.com"

func newVapidCmd() *cobra.Command {
	vapid := &cobra.Command{
		Use:   "vapid",
		Short: "浏览器推送的 VAPID 密钥工具",
	}

	var subject string
	gen := &cobra.Command{
		Use:   "gen",
		Short: "生成一对 VAPID 密钥并输出可粘贴的配置",
		RunE: func(c *cobra.Command, _ []string) error {
			privateKey, publicKey, err := webpush.GenerateVAPIDKeys()
			if err != nil {
				return fmt.Errorf("failed to generate VAPID keys: %w", err)
			}
			fmt.Fprintf(c.OutOrStdout(),
				"webpush:\n"+
					"  vapid_public_key: %q\n"+
					"  vapid_private_key: %q\n"+
					"  vapid_subject: %q\n",
				publicKey, privateKey, subject)
			return nil
		},
	}
	gen.Flags().StringVar(&subject, "subject", defaultVAPIDSubject, "推送服务要求的联系方式（mailto: 开头）")
	vapid.AddCommand(gen)
	return vapid
}
