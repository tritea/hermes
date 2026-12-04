package app

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewLogger_LevelsAndFormats(t *testing.T) {
	cases := []struct {
		name   string
		level  string
		format string
		wantOK bool
	}{
		{"json_debug", "debug", "json", true},
		{"text_info", "info", "text", true},
		{"json_warn", "warn", "json", true},
		{"json_error", "error", "json", true},
		{"empty_format_defaults_json", "info", "", true},
		{"bad_level", "loud", "json", false},
		{"bad_format", "info", "csv", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			log, err := NewLogger(tc.level, tc.format)
			if !tc.wantOK {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, log)
		})
	}
}

func TestNewLogger_JSONOutputCarriesLevel(t *testing.T) {
	var buf bytes.Buffer
	log, err := newHandler("json", &buf, &slog.HandlerOptions{})
	require.NoError(t, err)
	log.Info("hello", "k", "v")
	var entry map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &entry))
	assert.Equal(t, "INFO", entry["level"])
	assert.Equal(t, "hello", entry["msg"])
	assert.Equal(t, "v", entry["k"])
}
