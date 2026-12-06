package config_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/config"
)

// utf8BOM 是 Windows 编辑器保存 UTF-8 文件时写在文件头的字节顺序标记；
// 不剥掉的话 YAML 解析器认不出第一个键，所有必填项会一起报缺。
const utf8BOM = "\xEF\xBB\xBF"

// missingAuthYAML 缺 auth 段：其余必填项齐全，唯独 auth.jwt_secret 缺失。
// 用来验证 BOM 不会掩盖“缺键”这条校验路径。
var missingAuthYAML = `server:
  public_url: "https://hermes.test"
mail:
  smtp:
    host: "smtp.test"
    port: 587
    from: "Hermes <no-reply@hermes.test>"
    encryption: starttls
crypto:
  active_key: "k1"
  master_keys:
    k1: "` + testMasterKey + `"
registration:
  mode: open
`

// TestLoad_UTF8BOM Windows 编辑器保存的配置常带 UTF-8 BOM：
// 带与不带必须解析出完全相同的配置；缺必填项时也要照样报那个键。
func TestLoad_UTF8BOM(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr string // 期望错误信息里出现的关键片段；空串表示必须解析成功
	}{
		{
			name: "no_bom_regression",
			body: validYAML(),
		},
		{
			name: "with_bom",
			body: utf8BOM + validYAML(),
		},
		{
			name:    "with_bom_missing_required_key",
			body:    utf8BOM + missingAuthYAML,
			wantErr: "auth.jwt_secret",
		},
		{
			name:    "invalid_yaml_keeps_read_error_prefix",
			body:    "server: [unclosed",
			wantErr: "failed to read config",
		},
	}
	loaded := map[string]*config.Config{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.Load(writeConfigFile(t, tc.body))
			if tc.wantErr != "" {
				require.Error(t, err, "这份内容必须报错")
				assert.Contains(t, err.Error(), tc.wantErr, "错误信息应包含 %q", tc.wantErr)
				return
			}
			require.NoError(t, err, "这份内容必须解析成功")
			assert.Equal(t, "https://hermes.test", cfg.Server.PublicURL)
			assert.Equal(t, fileSecret, cfg.Auth.JWTSecret)
			loaded[tc.name] = cfg
		})
	}
	// 带 BOM 与不带 BOM 的同一份配置必须解析出完全相同的结果。
	require.NotNil(t, loaded["no_bom_regression"])
	require.NotNil(t, loaded["with_bom"])
	assert.Equal(t, loaded["no_bom_regression"], loaded["with_bom"],
		"UTF-8 BOM 不应影响解析结果")
}

// TestLoad_MissingFile_ErrorIsActionable 文件不存在时报得直白：带上路径，
// 以 "config file not found" 开头，并提示检查 ConfigMap 挂载（k3s 最常见的坑）。
// 注意：测试名不能含 “ConfigMap”——t.TempDir() 用测试名建目录，
// 会把断言的片段混进路径里，让断言变成恒真。
// TestLoad_SetupCodeFromEnv：setup.code 是可选项，环境变量
// HERMES_SETUP_CODE 能覆盖它（首次初始化码的固定入口）。
func TestLoad_SetupCodeFromEnv(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("HERMES_SETUP_CODE", "AB12CD34")
	cfg, err := config.Load("")
	require.NoError(t, err)
	assert.Equal(t, "AB12CD34", cfg.Setup.Code)
}

func TestLoad_MissingFile_ErrorIsActionable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent", "config.yaml")
	_, err := config.Load(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), path, "错误信息应包含配置路径")
	assert.Contains(t, err.Error(), "config file not found", "错误信息应以 config file not found 开头")
	assert.Contains(t, err.Error(), "ConfigMap", "应提示检查 ConfigMap 挂载")
	assert.Contains(t, err.Error(), "挂载是否就绪", "应提示 ConfigMap 挂载是否就绪")
}
