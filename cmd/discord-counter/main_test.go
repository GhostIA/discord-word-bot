package main

import (
	"io"
	"testing"

	"github.com/hashicorp/go-hclog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewLogger(t *testing.T) {
	tests := []struct {
		name  string
		level string
		want  hclog.Level
	}{
		{name: "debug", level: "debug", want: hclog.Debug},
		{name: "empty falls back to info", level: "", want: hclog.Info},
		{name: "unknown falls back to info", level: "loud", want: hclog.Info},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := newLogger(tt.level, io.Discard)
			require.NotNil(t, log)
			assert.Equal(t, tt.want, log.GetLevel())
		})
	}
}

func TestRootCmdFlags(t *testing.T) {
	cmd := newRootCmd()
	require.NoError(t, cmd.ParseFlags([]string{"--config", "custom.yaml", "-w", "hello"}))

	path, err := cmd.Flags().GetString("config")
	require.NoError(t, err)
	assert.Equal(t, "custom.yaml", path)

	word, err := cmd.Flags().GetString("word")
	require.NoError(t, err)
	assert.Equal(t, "hello", word)

	assert.Nil(t, cmd.Flags().Lookup("token"), "the token must not be accepted as an argument")
}
