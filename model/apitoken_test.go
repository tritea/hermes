package model_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

func TestValidateAPITokenName(t *testing.T) {
	tests := []struct {
		name      string
		given     string
		wantField string
		wantRule  string
		wantEmpty bool
	}{
		{"空名称", "", "name", "min", false},
		{"1 个字符合法", "a", "", "", true},
		{"64 个字符合法", strings.Repeat("中", 64), "", "", true},
		{"65 个字符超限", strings.Repeat("中", 65), "name", "max", false},
		{"65 个 ASCII 超限", strings.Repeat("a", 65), "name", "max", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			issues := model.ValidateAPITokenName(tc.given)
			if tc.wantEmpty {
				assert.Empty(t, issues)
				return
			}
			require.Len(t, issues, 1)
			assert.Equal(t, tc.wantField, issues[0].Field)
			assert.Equal(t, tc.wantRule, issues[0].Rule)
		})
	}
}
