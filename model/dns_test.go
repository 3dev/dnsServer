package model

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidRecordTypes(t *testing.T) {
	types := ValidRecordTypes()
	assert.Len(t, types, 8)
	for _, rt := range types {
		assert.True(t, rt.IsValid(), "expected %s to be valid", rt)
	}
	assert.False(t, RecordType("CAA").IsValid())
	// Mutating returned slice must not affect package slice.
	types[0] = "INVALID"
	assert.Equal(t, RecordTypeA, ValidRecordTypes()[0])
}

func TestNormalizeDomainName(t *testing.T) {
	assert.Equal(t, "example.local", NormalizeDomainName("  Example.LOCAL. "))
	assert.Equal(t, "*.example.local", NormalizeDomainName("*.EXAMPLE.LOCAL..."))
	assert.Equal(t, "", NormalizeDomainName("   "))
}

func TestValidateDomainName(t *testing.T) {
	tests := []struct {
		name          string
		domain        string
		allowWildcard bool
		wantErr       bool
	}{
		{name: "simple", domain: "example.local", allowWildcard: true},
		{name: "subdomain", domain: "api.v1.example.local", allowWildcard: false},
		{name: "underscore srv", domain: "_http._tcp.example.local", allowWildcard: false},
		{name: "wildcard allowed", domain: "*.example.local", allowWildcard: true},
		{name: "wildcard disallowed", domain: "*.example.local", allowWildcard: false, wantErr: true},
		{name: "bare wildcard", domain: "*", allowWildcard: true, wantErr: true},
		{name: "mid wildcard", domain: "a.*.example.local", allowWildcard: true, wantErr: true},
		{name: "partial wildcard", domain: "sub*.example.local", allowWildcard: true, wantErr: true},
		{name: "empty", domain: "", allowWildcard: true, wantErr: true},
		{name: "empty label", domain: "a..b.local", allowWildcard: true, wantErr: true},
		{name: "leading hyphen", domain: "-bad.local", allowWildcard: true, wantErr: true},
		{name: "trailing hyphen", domain: "bad-.local", allowWildcard: true, wantErr: true},
		{name: "invalid char", domain: "bad space.local", allowWildcard: true, wantErr: true},
		{name: "label too long", domain: strings.Repeat("a", 64) + ".local", allowWildcard: true, wantErr: true},
		{name: "name too long", domain: strings.Repeat("a.", 127) + "a", allowWildcard: true, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateDomainName(tc.domain, tc.allowWildcard)
			if tc.wantErr {
				require.Error(t, err)
				assert.True(t, errors.Is(err, ErrValidation))
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestValidateRecord(t *testing.T) {
	tests := []struct {
		name      string
		rec       DNSRecord
		wantValue string
		wantTTL   uint32
		wantErr   bool
	}{
		{name: "valid A default ttl", rec: DNSRecord{Type: "a", Value: " 192.168.1.10 "}, wantValue: "192.168.1.10", wantTTL: 300},
		{name: "invalid A ipv6", rec: DNSRecord{Type: RecordTypeA, Value: "::1"}, wantErr: true},
		{name: "valid AAAA", rec: DNSRecord{Type: RecordTypeAAAA, Value: "2001:db8::1", TTL: 60}, wantValue: "2001:db8::1", wantTTL: 60},
		{name: "invalid AAAA ipv4-mapped", rec: DNSRecord{Type: RecordTypeAAAA, Value: "::ffff:192.0.2.1"}, wantErr: true},
		{name: "valid CNAME", rec: DNSRecord{Type: RecordTypeCNAME, Value: "Target.Example.Local."}, wantValue: "target.example.local", wantTTL: 300},
		{name: "invalid CNAME wildcard", rec: DNSRecord{Type: RecordTypeCNAME, Value: "*.example.local"}, wantErr: true},
		{name: "valid NS", rec: DNSRecord{Type: RecordTypeNS, Value: "ns1.example.local."}, wantValue: "ns1.example.local", wantTTL: 300},
		{name: "invalid NS", rec: DNSRecord{Type: RecordTypeNS, Value: ""}, wantErr: true},
		{name: "valid PTR", rec: DNSRecord{Type: RecordTypePTR, Value: "host.example.local."}, wantValue: "host.example.local", wantTTL: 300},
		{name: "invalid PTR", rec: DNSRecord{Type: RecordTypePTR, Value: "bad..host"}, wantErr: true},
		{name: "valid MX", rec: DNSRecord{Type: RecordTypeMX, Value: "Mail.Example.Local.", Priority: 10}, wantValue: "mail.example.local", wantTTL: 300},
		{name: "valid null MX", rec: DNSRecord{Type: RecordTypeMX, Value: "."}, wantValue: ".", wantTTL: 300},
		{name: "invalid MX", rec: DNSRecord{Type: RecordTypeMX, Value: "*.mail.local"}, wantErr: true},
		{name: "valid SRV", rec: DNSRecord{Type: RecordTypeSRV, Value: "Svc.Example.Local.", Priority: 10, Weight: 5, Port: 8080}, wantValue: "svc.example.local", wantTTL: 300},
		{name: "valid null SRV", rec: DNSRecord{Type: RecordTypeSRV, Value: "."}, wantValue: ".", wantTTL: 300},
		{name: "invalid SRV", rec: DNSRecord{Type: RecordTypeSRV, Value: "bad host"}, wantErr: true},
		{name: "valid TXT", rec: DNSRecord{Type: RecordTypeTXT, Value: "v=spf1 -all"}, wantValue: "v=spf1 -all", wantTTL: 300},
		{name: "empty TXT", rec: DNSRecord{Type: RecordTypeTXT, Value: "   "}, wantErr: true},
		{name: "unsupported type", rec: DNSRecord{Type: "CAA", Value: "0 issue letsencrypt.org"}, wantErr: true},
		{name: "ttl too large", rec: DNSRecord{Type: RecordTypeA, Value: "1.2.3.4", TTL: MaxTTLSeconds + 1}, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := tc.rec
			err := ValidateRecord(&rec, 0)
			if tc.wantErr {
				require.Error(t, err)
				assert.True(t, errors.Is(err, ErrValidation))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantValue, rec.Value)
			assert.Equal(t, tc.wantTTL, rec.TTL)
		})
	}
}

func TestNormalizeRecordHostAndFQDN(t *testing.T) {
	tests := []struct {
		name   string
		host   string
		domain string
		wantH  string
		wantF  string
	}{
		{name: "blank apex", host: "", domain: "example.com", wantH: "@", wantF: "example.com"},
		{name: "at apex", host: " @ ", domain: "example.com", wantH: "@", wantF: "example.com"},
		{name: "trailing dot only", host: ".", domain: "example.com", wantH: "@", wantF: "example.com"},
		{name: "full apex name", host: "Example.COM.", domain: "example.com", wantH: "@", wantF: "example.com"},
		{name: "simple host", host: " DL ", domain: "example.com", wantH: "dl", wantF: "dl.example.com"},
		{name: "multi-level host", host: "api.v1", domain: "example.com", wantH: "api.v1", wantF: "api.v1.example.com"},
		{name: "full fqdn stripped", host: "dl.example.com.", domain: "example.com", wantH: "dl", wantF: "dl.example.com"},
		{name: "wildcard root", host: "*", domain: "example.com", wantH: "*", wantF: "*.example.com"},
		{name: "wildcard sub", host: "*.dev", domain: "example.com", wantH: "*.dev", wantF: "*.dev.example.com"},
		{name: "underscore srv", host: "_http._tcp", domain: "example.com", wantH: "_http._tcp", wantF: "_http._tcp.example.com"},
		{name: "empty domain", host: "dl", domain: "", wantH: "dl", wantF: "dl"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantH, NormalizeRecordHost(tc.host, tc.domain))
			assert.Equal(t, tc.wantF, RecordFQDN(tc.host, tc.domain))
		})
	}
}

func TestValidateRecordHost(t *testing.T) {
	tests := []struct {
		name    string
		host    string
		domain  string
		wantErr bool
	}{
		{name: "apex", host: "@", domain: "example.com"},
		{name: "wildcard root", host: "*", domain: "example.com"},
		{name: "simple host", host: "dl", domain: "example.com"},
		{name: "multi-level", host: "a.b.c", domain: "example.com"},
		{name: "wildcard sub", host: "*.dev", domain: "example.com"},
		{name: "underscore", host: "_dmarc", domain: "example.com"},
		{name: "leading hyphen", host: "-bad", domain: "example.com", wantErr: true},
		{name: "trailing hyphen", host: "bad-", domain: "example.com", wantErr: true},
		{name: "mid wildcard", host: "a.*.dev", domain: "example.com", wantErr: true},
		{name: "partial wildcard", host: "dl*", domain: "example.com", wantErr: true},
		{name: "invalid char", host: "bad host", domain: "example.com", wantErr: true},
		{name: "combined exceeds 253", host: strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + "." + strings.Repeat("c", 60) + "." + strings.Repeat("d", 60), domain: "example.com", wantErr: true},
		{name: "wildcard combined exceeds 253", host: "*", domain: strings.Repeat("a.", 126) + "ab", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateRecordHost(tc.host, tc.domain)
			if tc.wantErr {
				require.ErrorIs(t, err, ErrValidation)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestValidateDomain(t *testing.T) {
	t.Run("normalizes host and assigns record IDs", func(t *testing.T) {
		d := Domain{
			Name:    " Example.COM. ",
			Notes:   "  main zone ",
			Enabled: true,
			Records: []DNSRecord{
				{Type: RecordTypeA, Value: "10.0.0.1"},
				{Host: "DL", Type: RecordTypeA, Value: "10.0.9.1"},
				{Host: "www", Type: RecordTypeCNAME, Value: "dl.example.com."},
				{Host: "mail.example.com", Type: RecordTypeTXT, Value: "hello"},
			},
		}
		require.NoError(t, ValidateDomain(&d, 120))
		assert.Equal(t, "example.com", d.Name)
		assert.Equal(t, "main zone", d.Notes)
		assert.Equal(t, "@", d.Records[0].Host)
		assert.Equal(t, "dl", d.Records[1].Host)
		assert.Equal(t, "www", d.Records[2].Host)
		assert.Equal(t, "mail", d.Records[3].Host)
		assert.NotEmpty(t, d.Records[0].ID)
		assert.Equal(t, uint32(120), d.Records[0].TTL)
	})

	t.Run("rejects wildcard zone name", func(t *testing.T) {
		d := Domain{Name: "*.example.com"}
		err := ValidateDomain(&d, 300)
		require.ErrorIs(t, err, ErrValidation)
		assert.Contains(t, err.Error(), "host '*'")
	})

	t.Run("rejects invalid record host", func(t *testing.T) {
		d := Domain{
			Name: "example.com",
			Records: []DNSRecord{
				{Host: "-bad", Type: RecordTypeA, Value: "10.0.0.1"},
			},
		}
		require.ErrorIs(t, ValidateDomain(&d, 300), ErrValidation)
	})

	t.Run("rejects multiple CNAME on same host", func(t *testing.T) {
		d := Domain{
			Name: "example.com",
			Records: []DNSRecord{
				{Host: "www", Type: RecordTypeCNAME, Value: "a.example.com"},
				{Host: "www", Type: RecordTypeCNAME, Value: "b.example.com"},
			},
		}
		err := ValidateDomain(&d, 300)
		require.ErrorIs(t, err, ErrValidation)
		assert.Contains(t, err.Error(), "only one CNAME")
	})

	t.Run("rejects CNAME with other record on same host", func(t *testing.T) {
		d := Domain{
			Name: "example.com",
			Records: []DNSRecord{
				{Host: "www", Type: RecordTypeCNAME, Value: "a.example.com"},
				{Host: "www", Type: RecordTypeA, Value: "127.0.0.1"},
			},
		}
		err := ValidateDomain(&d, 300)
		require.ErrorIs(t, err, ErrValidation)
		assert.Contains(t, err.Error(), "cannot coexist")
	})

	t.Run("allows CNAME on one host and A on another host", func(t *testing.T) {
		d := Domain{
			Name: "example.com",
			Records: []DNSRecord{
				{Host: "@", Type: RecordTypeA, Value: "10.0.0.1"},
				{Host: "dl", Type: RecordTypeA, Value: "10.0.9.1"},
				{Host: "www", Type: RecordTypeCNAME, Value: "dl.example.com"},
			},
		}
		require.NoError(t, ValidateDomain(&d, 300))
	})

	t.Run("invalid record bubbles up", func(t *testing.T) {
		d := Domain{
			Name: "bad.local",
			Records: []DNSRecord{
				{Type: RecordTypeA, Value: "not-an-ip"},
			},
		}
		require.ErrorIs(t, ValidateDomain(&d, 300), ErrValidation)
	})

	t.Run("invalid domain name", func(t *testing.T) {
		d := Domain{Name: "bad..local"}
		require.ErrorIs(t, ValidateDomain(&d, 300), ErrValidation)
	})
}

func TestValidateUpstream(t *testing.T) {
	tests := []struct {
		name     string
		settings UpstreamSettings
		wantErr  bool
	}{
		{name: "disabled allows empty", settings: UpstreamSettings{Enabled: false, Address: ""}},
		{name: "valid ipv4", settings: UpstreamSettings{Enabled: true, Address: "1.1.1.1:53"}},
		{name: "valid ipv6", settings: UpstreamSettings{Enabled: true, Address: "[2606:4700:4700::1111]:53"}},
		{name: "empty address", settings: UpstreamSettings{Enabled: true, Address: "  "}, wantErr: true},
		{name: "missing port", settings: UpstreamSettings{Enabled: true, Address: "1.1.1.1"}, wantErr: true},
		{name: "empty host", settings: UpstreamSettings{Enabled: true, Address: ":53"}, wantErr: true},
		{name: "invalid port", settings: UpstreamSettings{Enabled: true, Address: "1.1.1.1:70000"}, wantErr: true},
		{name: "zero port", settings: UpstreamSettings{Enabled: true, Address: "1.1.1.1:0"}, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateUpstream(tc.settings)
			if tc.wantErr {
				require.ErrorIs(t, err, ErrValidation)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestSplitTXT(t *testing.T) {
	assert.Equal(t, []string{""}, SplitTXT(""))
	assert.Equal(t, []string{"short"}, SplitTXT("short"))
	long := strings.Repeat("a", 255) + strings.Repeat("b", 10)
	chunks := SplitTXT(long)
	require.Len(t, chunks, 2)
	assert.Len(t, chunks[0], 255)
	assert.Equal(t, "bbbbbbbbbb", chunks[1])
}

func TestCloneDomain_NilRecords(t *testing.T) {
	c := CloneDomain(Domain{ID: "1", Name: "a.local"})
	assert.NotNil(t, c.Records)
	assert.Empty(t, c.Records)
}
