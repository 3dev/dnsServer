package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dnsapi "github.com/3dev/dnsServer/api/dns"
	"github.com/3dev/dnsServer/config"
	"github.com/3dev/dnsServer/db"
	"github.com/3dev/dnsServer/model"
	"github.com/3dev/dnsServer/service"
)

func TestRootCmd_RunAndServe(t *testing.T) {
	t.Run("bare root command runs server with flags", func(t *testing.T) {
		var got *config.Config
		cmd := NewRootCmd(func(_ context.Context, cfg *config.Config) error {
			got = cfg
			return nil
		})
		cmd.SetArgs([]string{
			"--dns-addr", "127.0.0.1:15353",
			"--http-addr", "127.0.0.1:18080",
			"--upstream-enabled=false",
			"--log-level", "debug",
		})
		require.NoError(t, cmd.ExecuteContext(context.Background()))
		require.NotNil(t, got)
		assert.Equal(t, "127.0.0.1:15353", got.DNSAddr)
		assert.Equal(t, "127.0.0.1:18080", got.HTTPAddr)
		assert.False(t, got.UpstreamEnabled)
		assert.Equal(t, "debug", got.LogLevel)
	})

	t.Run("serve subcommand runs server", func(t *testing.T) {
		var called bool
		cmd := NewRootCmd(func(_ context.Context, cfg *config.Config) error {
			called = true
			assert.Equal(t, uint32(120), cfg.DefaultTTL)
			return nil
		})
		cmd.SetArgs([]string{"serve", "--default-ttl", "120"})
		require.NoError(t, cmd.ExecuteContext(context.Background()))
		assert.True(t, called)
	})

	t.Run("missing explicit config file returns error", func(t *testing.T) {
		cmd := NewRootCmd(func(_ context.Context, _ *config.Config) error {
			return nil
		})
		cmd.SetArgs([]string{"serve", "--config", filepath.Join(t.TempDir(), "missing.yaml")})
		require.Error(t, cmd.ExecuteContext(context.Background()))
	})
}

func TestRootCmd_ConfigAndVersion(t *testing.T) {
	var cfgBuf bytes.Buffer
	cmd := NewRootCmd(func(_ context.Context, _ *config.Config) error { return nil })
	cmd.SetOut(&cfgBuf)
	cmd.SetArgs([]string{"config", "--dns-addr", ":5399", "--log-format", "json"})
	require.NoError(t, cmd.ExecuteContext(context.Background()))

	var parsed config.Config
	require.NoError(t, json.Unmarshal(cfgBuf.Bytes(), &parsed))
	assert.Equal(t, ":5399", parsed.DNSAddr)
	assert.Equal(t, "json", parsed.LogFormat)

	var verBuf bytes.Buffer
	vCmd := NewRootCmd(func(_ context.Context, _ *config.Config) error { return nil })
	vCmd.SetOut(&verBuf)
	vCmd.SetArgs([]string{"version"})
	require.NoError(t, vCmd.ExecuteContext(context.Background()))
	assert.Contains(t, verBuf.String(), "dnsServer ")
}

func TestRootCmd_LookupSubcommand(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store, err := db.NewJSONFileStore(filepath.Join(t.TempDir(), "records.json"))
	require.NoError(t, err)
	svc := service.NewDNSService(store, nil, model.UpstreamSettings{Enabled: false}, 300, nil)
	_, err = svc.CreateDomain(ctx, model.Domain{
		Name:    "example.com",
		Enabled: true,
		Records: []model.DNSRecord{
			{Host: "dl", Type: model.RecordTypeA, Value: "10.0.9.1", TTL: 60},
		},
	})
	require.NoError(t, err)

	srv := dnsapi.NewServer("127.0.0.1:0", svc, nil)
	require.NoError(t, srv.Start(ctx))
	addr := srv.UDPAddr().String()

	t.Run("udp hit", func(t *testing.T) {
		var buf bytes.Buffer
		cmd := NewRootCmd(func(_ context.Context, _ *config.Config) error { return nil })
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"lookup", "dl.example.com", "--server", addr})
		require.NoError(t, cmd.ExecuteContext(ctx))
		assert.Contains(t, buf.String(), "NOERROR (authoritative=true)")
		assert.Contains(t, buf.String(), "10.0.9.1")
	})

	t.Run("tcp explicit type", func(t *testing.T) {
		var buf bytes.Buffer
		cmd := NewRootCmd(func(_ context.Context, _ *config.Config) error { return nil })
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"lookup", "dl.example.com", "A", "--server", addr, "--tcp"})
		require.NoError(t, cmd.ExecuteContext(ctx))
		assert.Contains(t, buf.String(), "(tcp)")
		assert.Contains(t, buf.String(), "10.0.9.1")
	})

	t.Run("no answers prints none", func(t *testing.T) {
		var buf bytes.Buffer
		cmd := NewRootCmd(func(_ context.Context, _ *config.Config) error { return nil })
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"lookup", "missing.example.com", "A", "--server", addr})
		require.NoError(t, cmd.ExecuteContext(ctx))
		assert.Contains(t, buf.String(), "NXDOMAIN")
		assert.Contains(t, buf.String(), "(none)")
	})

	t.Run("invalid record type and domain", func(t *testing.T) {
		cmd := NewRootCmd(func(_ context.Context, _ *config.Config) error { return nil })
		cmd.SetArgs([]string{"lookup", "example.com", "BOGUS", "--server", addr})
		require.ErrorIs(t, cmd.ExecuteContext(ctx), model.ErrValidation)

		cmd2 := NewRootCmd(func(_ context.Context, _ *config.Config) error { return nil })
		cmd2.SetArgs([]string{"lookup", "bad..name", "--server", addr})
		require.ErrorIs(t, cmd2.ExecuteContext(ctx), model.ErrValidation)
	})
}

func TestDefaultLookupTarget(t *testing.T) {
	assert.Equal(t, "127.0.0.1:5353", defaultLookupTarget(":5353"))
	assert.Equal(t, "127.0.0.1:5354", defaultLookupTarget("0.0.0.0:5354"))
	assert.Equal(t, "[::1]:5353", defaultLookupTarget("[::]:5353"))
	assert.Equal(t, "10.0.0.5:53", defaultLookupTarget("10.0.0.5:53"))
	assert.Equal(t, "127.0.0.1:5353", defaultLookupTarget("invalid"))
}
