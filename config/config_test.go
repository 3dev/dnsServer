package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoad_Defaults(t *testing.T) {
	// Run from a temp dir where no config.yaml exists.
	origDir, err := os.Getwd()
	require.NoError(t, err)
	tmpDir := t.TempDir()
	require.NoError(t, os.Chdir(tmpDir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, ":5353", cfg.DNSAddr)
	assert.Equal(t, ":8080", cfg.HTTPAddr)
	assert.Equal(t, "./data/records.json", cfg.DataFile)
	assert.True(t, cfg.UpstreamEnabled)
	assert.Equal(t, "1.1.1.1:53", cfg.UpstreamAddr)
	assert.Equal(t, uint32(300), cfg.DefaultTTL)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.Equal(t, "text", cfg.LogFormat)
}

func TestLoad_FromYAMLAndEnvOverride(t *testing.T) {
	tmpDir := t.TempDir()
	cfgFile := filepath.Join(tmpDir, "config.yaml")
	content := []byte(`
dns_addr: "127.0.0.1:1053"
http_addr: "127.0.0.1:9090"
data_file: "/tmp/custom.json"
upstream_enabled: false
upstream_addr: "8.8.8.8:53"
default_ttl: 0
log_level: "debug"
log_format: "json"
`)
	require.NoError(t, os.WriteFile(cfgFile, content, 0o600))

	t.Setenv("DNS_ADDR", "127.0.0.1:2053")
	t.Setenv("UPSTREAM_ENABLED", "true")

	cfg, err := Load(cfgFile)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:2053", cfg.DNSAddr)
	assert.Equal(t, "127.0.0.1:9090", cfg.HTTPAddr)
	assert.Equal(t, "/tmp/custom.json", cfg.DataFile)
	assert.True(t, cfg.UpstreamEnabled)
	assert.Equal(t, "8.8.8.8:53", cfg.UpstreamAddr)
	assert.Equal(t, uint32(300), cfg.DefaultTTL) // zero falls back to 300
	assert.Equal(t, "debug", cfg.LogLevel)
	assert.Equal(t, "json", cfg.LogFormat)
}

func TestLoad_Errors(t *testing.T) {
	t.Run("missing explicit file", func(t *testing.T) {
		_, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read config file")
	})

	t.Run("invalid yaml", func(t *testing.T) {
		tmpDir := t.TempDir()
		cfgFile := filepath.Join(tmpDir, "bad.yaml")
		require.NoError(t, os.WriteFile(cfgFile, []byte("dns_addr: [unclosed"), 0o600))

		_, err := Load(cfgFile)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read config file")
	})

	t.Run("invalid default yaml", func(t *testing.T) {
		origDir, err := os.Getwd()
		require.NoError(t, err)
		tmpDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "config.yaml"), []byte("dns_addr: [unclosed"), 0o600))
		require.NoError(t, os.Chdir(tmpDir))
		t.Cleanup(func() { _ = os.Chdir(origDir) })

		_, err = Load("")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read default config")
	})
}

func TestLoadWithFlags_Precedence(t *testing.T) {
	tmpDir := t.TempDir()
	cfgFile := filepath.Join(tmpDir, "config.yaml")
	content := []byte(`
dns_addr: "127.0.0.1:1053"
http_addr: "127.0.0.1:9090"
upstream_enabled: true
default_ttl: 600
`)
	require.NoError(t, os.WriteFile(cfgFile, content, 0o600))

	t.Setenv("DNS_ADDR", "127.0.0.1:2053")
	t.Setenv("LOG_LEVEL", "warn")

	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	fs.String("dns-addr", ":5353", "")
	fs.String("http-addr", ":8080", "")
	fs.String("data-file", "./data/records.json", "")
	fs.Bool("upstream-enabled", true, "")
	fs.String("upstream-addr", "1.1.1.1:53", "")
	fs.Uint32("default-ttl", 300, "")
	fs.String("log-level", "info", "")
	fs.String("log-format", "text", "")

	// Only explicitly set --dns-addr and --upstream-enabled=false; leave the rest unchanged.
	require.NoError(t, fs.Parse([]string{"--dns-addr=127.0.0.1:3053", "--upstream-enabled=false"}))

	cfg, err := LoadWithFlags(cfgFile, fs)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:3053", cfg.DNSAddr)      // flag overrides env and YAML
	assert.False(t, cfg.UpstreamEnabled)                 // explicit false flag overrides YAML
	assert.Equal(t, "127.0.0.1:9090", cfg.HTTPAddr)      // unchanged flag does not override YAML
	assert.Equal(t, uint32(600), cfg.DefaultTTL)         // unchanged flag does not override YAML
	assert.Equal(t, "warn", cfg.LogLevel)                // unchanged flag does not override env
	assert.Equal(t, "./data/records.json", cfg.DataFile) // default when unset everywhere
}

func TestLoad_DefaultConfigFileInRepo(t *testing.T) {
	cfg, err := Load("config.yaml")
	require.NoError(t, err)
	assert.NotEmpty(t, cfg.DNSAddr)
	assert.NotEmpty(t, cfg.HTTPAddr)
}

func TestNewLogger(t *testing.T) {
	tests := []struct {
		name       string
		level      string
		format     string
		expectDbg  bool
		expectJSON bool
	}{
		{name: "debug json", level: "debug", format: "json", expectDbg: true, expectJSON: true},
		{name: "info text", level: "info", format: "text", expectDbg: false, expectJSON: false},
		{name: "warn text", level: "warn", format: "text", expectDbg: false, expectJSON: false},
		{name: "error json", level: "error", format: "json", expectDbg: false, expectJSON: true},
		{name: "unknown defaults info", level: "verbose", format: "", expectDbg: false, expectJSON: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := NewLogger(&Config{LogLevel: tc.level, LogFormat: tc.format}, &buf)
			logger.Debug("dbg-msg")
			if tc.expectDbg {
				assert.Contains(t, buf.String(), "dbg-msg")
			} else {
				assert.Empty(t, buf.String())
			}

			buf.Reset()
			logger.Error("err-msg", "k", "v")
			if tc.expectJSON {
				var parsed map[string]any
				require.NoError(t, json.Unmarshal(buf.Bytes(), &parsed))
				assert.Equal(t, "err-msg", parsed["msg"])
				assert.Equal(t, "v", parsed["k"])
			} else {
				assert.Contains(t, buf.String(), "msg=err-msg")
			}
		})
	}

	t.Run("nil writer uses stdout", func(t *testing.T) {
		logger := NewLogger(&Config{}, nil)
		assert.NotNil(t, logger)
	})
}
