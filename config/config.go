package config

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

var flagToConfigKey = map[string]string{
	"dns-addr":         "dns_addr",
	"http-addr":        "http_addr",
	"data-file":        "data_file",
	"upstream-enabled": "upstream_enabled",
	"upstream-addr":    "upstream_addr",
	"default-ttl":      "default_ttl",
	"log-level":        "log_level",
	"log-format":       "log_format",
}

// Config holds strongly typed application configuration loaded via Viper.
type Config struct {
	DNSAddr         string `mapstructure:"dns_addr"`
	HTTPAddr        string `mapstructure:"http_addr"`
	DataFile        string `mapstructure:"data_file"`
	UpstreamEnabled bool   `mapstructure:"upstream_enabled"`
	UpstreamAddr    string `mapstructure:"upstream_addr"`
	DefaultTTL      uint32 `mapstructure:"default_ttl"`
	LogLevel        string `mapstructure:"log_level"`
	LogFormat       string `mapstructure:"log_format"`
}

// Load reads configuration from defaults, YAML config file, and environment variables.
// When configPath is empty, it looks for config/config.yaml and ignores a missing file.
func Load(configPath string) (*Config, error) {
	return LoadWithFlags(configPath, nil)
}

// LoadWithFlags reads configuration with strict precedence:
// CLI flags > environment variables > YAML config file > defaults.
func LoadWithFlags(configPath string, flags *pflag.FlagSet) (*Config, error) {
	v := viper.New()

	v.SetDefault("dns_addr", ":5353")
	v.SetDefault("http_addr", ":8080")
	v.SetDefault("data_file", "./data/records.json")
	v.SetDefault("upstream_enabled", true)
	v.SetDefault("upstream_addr", "1.1.1.1:53")
	v.SetDefault("default_ttl", 300)
	v.SetDefault("log_level", "info")
	v.SetDefault("log_format", "text")

	v.AutomaticEnv()
	for _, key := range []string{
		"dns_addr",
		"http_addr",
		"data_file",
		"upstream_enabled",
		"upstream_addr",
		"default_ttl",
		"log_level",
		"log_format",
	} {
		if err := v.BindEnv(key, strings.ToUpper(key)); err != nil {
			return nil, fmt.Errorf("bind env %s: %w", key, err)
		}
	}

	if flags != nil {
		for flagName, key := range flagToConfigKey {
			if f := flags.Lookup(flagName); f != nil {
				if err := v.BindPFlag(key, f); err != nil {
					return nil, fmt.Errorf("bind flag %s: %w", flagName, err)
				}
			}
		}
	}

	if configPath != "" {
		v.SetConfigFile(configPath)
		if err := v.ReadInConfig(); err != nil {
			return nil, fmt.Errorf("read config file %q: %w", configPath, err)
		}
	} else {
		v.SetConfigName("config")
		v.SetConfigType("yaml")
		v.AddConfigPath("./config")
		v.AddConfigPath(".")
		if err := v.ReadInConfig(); err != nil {
			var notFound viper.ConfigFileNotFoundError
			if !errors.As(err, &notFound) {
				return nil, fmt.Errorf("read default config: %w", err)
			}
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}
	if cfg.DefaultTTL == 0 {
		cfg.DefaultTTL = 300
	}

	return &cfg, nil
}

// NewLogger creates a structured slog.Logger configured from cfg.
func NewLogger(cfg *Config, w io.Writer) *slog.Logger {
	if w == nil {
		w = os.Stdout
	}
	var level slog.Level
	switch strings.ToLower(strings.TrimSpace(cfg.LogLevel)) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}

	opts := &slog.HandlerOptions{Level: level}
	if strings.EqualFold(strings.TrimSpace(cfg.LogFormat), "json") {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}
