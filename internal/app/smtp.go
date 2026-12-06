package app

import (
	"context"
	"errors"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/mail"
	adminrepo "git.podcode.net/podcode/hermes/repository/admin"
	"git.podcode.net/podcode/hermes/repository/codec"
)

// smtpOverrideReader 把 system_settings 里的 SMTP 覆盖适配成 pkg/mail
// 的 OverrideReader：读设置行、解密口令、还原成 SMTPConfig。
// 没有设置行按“没有覆盖”处理，发信回退到配置。
type smtpOverrideReader struct {
	admins *adminrepo.Store
	codec  *codec.Codec
}

// SMTPOverride 读取并解码 SMTP 覆盖（api.md 第 13 节）。
func (r *smtpOverrideReader) SMTPOverride(ctx context.Context) (mail.SMTPConfig, bool, error) {
	row, err := r.admins.GetSystemSetting(ctx, model.SystemSettingKeySMTP)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return mail.SMTPConfig{}, false, nil
		}
		return mail.SMTPConfig{}, false, err
	}
	if row == nil {
		return mail.SMTPConfig{}, false, nil
	}
	return mail.SMTPOverrideFromSetting(row.Value, r.codec)
}
