// models 段的用例（票 58）：YAML 缺省与显式空序列的区分、启动校验、
// 标签解析矩阵（环境 > 用户 settings > 管理级 settings > 别名）、清单构建、
// 取值解析与参数组装。全部纯逻辑，不碰网络与真实 HOME。
package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// TestModelsConfig_YAMLAbsentVsExplicitEmpty 钉住 yaml.v3 的语义（plan
// §2.1）：整段不写 = 内置默认；tiers: [] / efforts: [] 显式写空 = 没有。
func TestModelsConfig_YAMLAbsentVsExplicitEmpty(t *testing.T) {
	var absent Config
	require.NoError(t, yaml.Unmarshal([]byte("server: x\n"), &absent))
	assert.Nil(t, absent.Models.Tiers, "没写 models 段：指针为 nil")
	assert.Nil(t, absent.Models.Efforts)
	assert.Nil(t, absent.Models.IncludeDefault)
	res := absent.Models.Resolved()
	assert.Equal(t, defaultModelTiers, res.tiers())
	assert.Equal(t, agentserver.EffortLevels, res.efforts())
	assert.False(t, res.includeDefault(), "缺省清单不含 default 项（网页的“默认”不依赖它）")

	var empty Config
	require.NoError(t, yaml.Unmarshal([]byte("models:\n  tiers: []\n  efforts: []\n"), &empty))
	require.NotNil(t, empty.Models.Tiers, "显式 [] 应解成非 nil 空切片")
	require.NotNil(t, empty.Models.Efforts)
	assert.Empty(t, empty.Models.Resolved().tiers())
	assert.Empty(t, empty.Models.Resolved().efforts())

	var off Config
	require.NoError(t, yaml.Unmarshal([]byte("models:\n  include_default: false\n"), &off))
	require.NotNil(t, off.Models.IncludeDefault)
	assert.False(t, off.Models.Resolved().includeDefault())
}

func TestValidateModels(t *testing.T) {
	slice := func(v ...string) *[]string { return &v }
	yes, no := true, false
	cases := []struct {
		name    string
		cfg     ModelsConfig
		wantErr bool
	}{
		{name: "zero value builtin defaults", cfg: ModelsConfig{}},
		{
			name: "custom valid",
			cfg:  ModelsConfig{Custom: []CustomModel{{ID: "claude-opus-4-5-20251101", Label: "Opus 4.5"}}},
		},
		{name: "tier bad syntax", cfg: ModelsConfig{Tiers: slice("Sonnet")}, wantErr: true},
		{name: "tier duplicate", cfg: ModelsConfig{Tiers: slice("sonnet", "sonnet")}, wantErr: true},
		{name: "effort outside vocabulary", cfg: ModelsConfig{Efforts: slice("low", "extreme")}, wantErr: true},
		{name: "effort duplicate", cfg: ModelsConfig{Efforts: slice("low", "low")}, wantErr: true},
		{name: "default effort not allowed", cfg: ModelsConfig{DefaultEffort: "max", Efforts: slice("low")}, wantErr: true},
		{name: "default model not in list", cfg: ModelsConfig{Default: "opus", Tiers: slice("sonnet")}, wantErr: true},
		{
			name:    "default without include_default",
			cfg:     ModelsConfig{Default: agentserver.ModelDefault, IncludeDefault: &no},
			wantErr: true,
		},
		{
			name: "default explicitly allowed",
			cfg:  ModelsConfig{Default: "sonnet"},
		},
		{name: "custom invalid start", cfg: ModelsConfig{Custom: []CustomModel{{ID: "-bad"}}}, wantErr: true},
		{name: "custom collision tier", cfg: ModelsConfig{Custom: []CustomModel{{ID: "sonnet"}}}, wantErr: true},
		{name: "custom collision default", cfg: ModelsConfig{Custom: []CustomModel{{ID: "default"}}}, wantErr: true},
		{name: "custom duplicate", cfg: ModelsConfig{Custom: []CustomModel{{ID: "x"}, {ID: "x"}}}, wantErr: true},
		{
			name:    "custom label too long",
			cfg:     ModelsConfig{Custom: []CustomModel{{ID: "x", Label: string(make([]rune, 61))}}},
			wantErr: true,
		},
		{
			name: "include default false is valid without default",
			cfg:  ModelsConfig{IncludeDefault: &no},
		},
		{
			name: "include default true valid",
			cfg:  ModelsConfig{IncludeDefault: &yes},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateModels(tc.cfg)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestResolveTierLabelPrecedence(t *testing.T) {
	sources := modelLabelSources{
		Env: []string{"ANTHROPIC_DEFAULT_SONNET_MODEL=env-sonnet"},
		User: settingsFile{Env: map[string]string{
			"ANTHROPIC_DEFAULT_SONNET_MODEL": "user-sonnet",
			"ANTHROPIC_DEFAULT_OPUS_MODEL":   "user-opus",
		}},
		Managed: settingsFile{Env: map[string]string{
			"ANTHROPIC_DEFAULT_OPUS_MODEL":  "managed-opus",
			"ANTHROPIC_DEFAULT_HAIKU_MODEL": "managed-haiku",
		}},
	}
	assert.Equal(t, "env-sonnet", resolveTierLabel("sonnet", sources), "环境优先")
	assert.Equal(t, "user-opus", resolveTierLabel("opus", sources), "用户 settings 次之")
	assert.Equal(t, "managed-haiku", resolveTierLabel("haiku", sources), "管理级 settings 再次")
	assert.Equal(t, "unknown-tier", resolveTierLabel("unknown-tier", sources), "都没有回退别名")
}

func TestResolveTierLabelWindowsCaseInsensitive(t *testing.T) {
	sources := modelLabelSources{
		Env:  []string{"anthropic_default_sonnet_model=lower-sonnet"},
		Fold: true,
	}
	assert.Equal(t, "lower-sonnet", resolveTierLabel("sonnet", sources))
}

func TestResolveDefaultModelLabelPrecedence(t *testing.T) {
	cases := []struct {
		name    string
		sources modelLabelSources
		want    string
	}{
		{name: "env", sources: modelLabelSources{
			Env:  []string{"ANTHROPIC_MODEL=env-model"},
			User: settingsFile{Env: map[string]string{"ANTHROPIC_MODEL": "user-env"}, Model: "user-model"},
		}, want: "env-model"},
		{name: "user env", sources: modelLabelSources{
			User:    settingsFile{Env: map[string]string{"ANTHROPIC_MODEL": "user-env"}, Model: "user-model"},
			Managed: settingsFile{Env: map[string]string{"ANTHROPIC_MODEL": "managed-env"}},
		}, want: "user-env"},
		{name: "managed env", sources: modelLabelSources{
			User:    settingsFile{Model: "user-model"},
			Managed: settingsFile{Env: map[string]string{"ANTHROPIC_MODEL": "managed-env"}, Model: "managed-model"},
		}, want: "managed-env"},
		{name: "user model key", sources: modelLabelSources{
			User:    settingsFile{Model: "user-model"},
			Managed: settingsFile{Model: "managed-model"},
		}, want: "user-model"},
		{name: "managed model key", sources: modelLabelSources{
			Managed: settingsFile{Model: "managed-model"},
		}, want: "managed-model"},
		{name: "nothing", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, resolveDefaultModelLabel(tc.sources))
		})
	}
}

func TestOfferedModels(t *testing.T) {
	yes := true
	cfg := ModelsConfig{
		IncludeDefault: &yes,
		Tiers:          &[]string{"sonnet", "opus"},
		Efforts:        &[]string{"low", "high"},
		Custom:         []CustomModel{{ID: "custom-1", Label: "自定义一"}, {ID: "custom-2"}},
	}
	sources := modelLabelSources{
		Env:  []string{"ANTHROPIC_DEFAULT_SONNET_MODEL=claude-sonnet-real"},
		User: settingsFile{Model: "claude-default-real"},
	}
	got := cfg.offeredModels(sources)
	require.Len(t, got, 5)
	assert.Equal(t, agentserver.OfferedModel{ID: "default", Label: "默认（当前：claude-default-real）"}, got[0])
	assert.Equal(t, agentserver.OfferedModel{ID: "sonnet", Label: "claude-sonnet-real"}, got[1])
	assert.Equal(t, agentserver.OfferedModel{ID: "opus", Label: "opus"}, got[2])
	assert.Equal(t, agentserver.OfferedModel{ID: "custom-1", Label: "自定义一"}, got[3])
	assert.Equal(t, agentserver.OfferedModel{ID: "custom-2", Label: "custom-2"}, got[4])

	no := false
	cfg.IncludeDefault = &no
	cfg.Tiers = &[]string{}
	cfg.Custom = nil
	assert.Empty(t, cfg.offeredModels(sources))

	// 缺省配置不出现 default 项（网页的“默认”选项不依赖清单）。
	def := ModelsConfig{}.offeredModels(sources)
	require.Len(t, def, 3)
	assert.Equal(t, "haiku", def[0].ID, "缺省清单从档位开始，没有 default 项")
	assert.Equal(t, "sonnet", def[1].ID)
	assert.Equal(t, "opus", def[2].ID)
}

func TestResolveModelChoice(t *testing.T) {
	no := false
	cases := []struct {
		name        string
		models      ModelsConfig
		frameModel  string
		frameEffort string
		wantModel   string
		wantEffort  string
		wantErr     bool
	}{
		{name: "empty uses default choice", models: ModelsConfig{}, wantModel: "default"},
		{name: "configured default", models: ModelsConfig{Default: "sonnet"}, wantModel: "sonnet"},
		{name: "configured default effort", models: ModelsConfig{DefaultEffort: "high"}, wantModel: "default", wantEffort: "high"},
		{name: "tier accepted", models: ModelsConfig{}, frameModel: "opus", wantModel: "opus"},
		{name: "custom accepted", models: ModelsConfig{Custom: []CustomModel{{ID: "my-model"}}}, frameModel: "my-model", wantModel: "my-model"},
		{name: "unknown model rejected", models: ModelsConfig{}, frameModel: "gpt-9", wantErr: true},
		{name: "default rejected when disabled", models: ModelsConfig{IncludeDefault: &no}, frameModel: "default", wantErr: true},
		{name: "legacy empty frame allowed even when default disabled", models: ModelsConfig{IncludeDefault: &no}, wantModel: "default"},
		{name: "unknown effort rejected", models: ModelsConfig{}, frameEffort: "maximal", wantErr: true},
		{name: "effort accepted", models: ModelsConfig{}, frameModel: "sonnet", frameEffort: "low", wantModel: "sonnet", wantEffort: "low"},
		{name: "frame overrides configured default", models: ModelsConfig{Default: "sonnet", DefaultEffort: "low"}, frameModel: "haiku", frameEffort: "max", wantModel: "haiku", wantEffort: "max"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newTestManager(t, func(c *SessionConfig) { c.Models = tc.models })
			model, effort, err := m.resolveModelChoice(tc.frameModel, tc.frameEffort)
			if tc.wantErr {
				require.Error(t, err)
				assert.ErrorIs(t, err, errModelNotAllowed)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantModel, model)
			assert.Equal(t, tc.wantEffort, effort)
		})
	}
}

func TestModelArgs(t *testing.T) {
	cases := []struct {
		name   string
		model  string
		effort string
		want   []string
	}{
		{name: "empty", want: nil},
		{name: "default", model: "default", want: nil},
		{name: "model only", model: "sonnet", want: []string{"--model", "sonnet"}},
		{name: "effort only", effort: "high", want: []string{"--effort", "high"}},
		{name: "both", model: "claude-opus-4-5", effort: "max", want: []string{"--model", "claude-opus-4-5", "--effort", "max"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, modelArgs(tc.model, tc.effort))
		})
	}
}
