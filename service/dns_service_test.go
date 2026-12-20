package service

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/3dev/dnsServer/model"
)

type mockDomainRepo struct {
	mock.Mock
}

func (m *mockDomainRepo) ListDomains(ctx context.Context) ([]model.Domain, error) {
	args := m.Called(ctx)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]model.Domain), args.Error(1)
}

func (m *mockDomainRepo) GetDomainByID(ctx context.Context, id string) (model.Domain, error) {
	args := m.Called(ctx, id)
	return args.Get(0).(model.Domain), args.Error(1)
}

func (m *mockDomainRepo) LookupRecordsByFQDN(ctx context.Context, normalizedFQDN string) ([]model.DNSRecord, bool) {
	args := m.Called(ctx, normalizedFQDN)
	if args.Get(0) == nil {
		return nil, args.Bool(1)
	}
	return args.Get(0).([]model.DNSRecord), args.Bool(1)
}

func (m *mockDomainRepo) IsEmptyNonTerminal(ctx context.Context, normalizedFQDN string) bool {
	args := m.Called(ctx, normalizedFQDN)
	return args.Bool(0)
}

func (m *mockDomainRepo) CreateDomain(ctx context.Context, domain model.Domain) (model.Domain, error) {
	args := m.Called(ctx, domain)
	return args.Get(0).(model.Domain), args.Error(1)
}

func (m *mockDomainRepo) UpdateDomain(ctx context.Context, domain model.Domain) (model.Domain, error) {
	args := m.Called(ctx, domain)
	return args.Get(0).(model.Domain), args.Error(1)
}

func (m *mockDomainRepo) DeleteDomain(ctx context.Context, id string) error {
	args := m.Called(ctx, id)
	return args.Error(0)
}

func (m *mockDomainRepo) GetUpstream(ctx context.Context) (*model.UpstreamSettings, error) {
	args := m.Called(ctx)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*model.UpstreamSettings), args.Error(1)
}

func (m *mockDomainRepo) SaveUpstream(ctx context.Context, settings model.UpstreamSettings) error {
	args := m.Called(ctx, settings)
	return args.Error(0)
}

type mockForwarder struct {
	mock.Mock
}

func (m *mockForwarder) Exchange(ctx context.Context, req *dns.Msg, address string) (*dns.Msg, error) {
	args := m.Called(ctx, req, address)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*dns.Msg), args.Error(1)
}

func newQuery(name string, qtype uint16) *dns.Msg {
	m := new(dns.Msg)
	m.SetQuestion(dns.Fqdn(name), qtype)
	m.RecursionDesired = true
	return m
}

func TestDNSService_CRUD(t *testing.T) {
	ctx := context.Background()

	t.Run("list and filter", func(t *testing.T) {
		repo := new(mockDomainRepo)
		repo.On("ListDomains", ctx).Return([]model.Domain{
			{ID: "1", Name: "example.com", Notes: "main", Records: []model.DNSRecord{{Host: "dl", Type: model.RecordTypeA, Value: "10.0.9.1"}}},
			{ID: "2", Name: "web.local", Notes: "frontend", Records: []model.DNSRecord{{Host: "@", Type: model.RecordTypeTXT, Value: "hello"}}},
		}, nil)

		svc := NewDNSService(repo, nil, model.UpstreamSettings{Enabled: true, Address: "1.1.1.1:53"}, 0, nil)
		all, err := svc.ListDomains(ctx, "")
		require.NoError(t, err)
		assert.Len(t, all, 2)

		filtered, err := svc.ListDomains(ctx, "10.0.9")
		require.NoError(t, err)
		require.Len(t, filtered, 1)
		assert.Equal(t, "example.com", filtered[0].Name)

		filteredHost, err := svc.ListDomains(ctx, "dl.example.com")
		require.NoError(t, err)
		require.Len(t, filteredHost, 1)
		assert.Equal(t, "example.com", filteredHost[0].Name)

		filteredNotes, err := svc.ListDomains(ctx, "front")
		require.NoError(t, err)
		require.Len(t, filteredNotes, 1)
		assert.Equal(t, "web.local", filteredNotes[0].Name)
	})

	t.Run("list repo error", func(t *testing.T) {
		repo := new(mockDomainRepo)
		repo.On("ListDomains", ctx).Return(nil, errors.New("boom"))
		svc := NewDNSService(repo, nil, model.UpstreamSettings{}, 300, nil)
		_, err := svc.ListDomains(ctx, "")
		require.Error(t, err)
	})

	t.Run("get create update delete", func(t *testing.T) {
		repo := new(mockDomainRepo)
		svc := NewDNSService(repo, nil, model.UpstreamSettings{Enabled: true, Address: "1.1.1.1:53"}, 300, nil)

		in := model.Domain{
			Name:    "App.Local.",
			Enabled: true,
			Records: []model.DNSRecord{{Type: model.RecordTypeA, Value: "192.168.1.5"}},
		}
		repo.On("CreateDomain", ctx, mock.MatchedBy(func(d model.Domain) bool {
			return d.Name == "app.local" && d.ID != "" && d.Records[0].TTL == 300
		})).Return(model.Domain{ID: "d1", Name: "app.local", Enabled: true, Records: in.Records}, nil).Once()

		created, err := svc.CreateDomain(ctx, in)
		require.NoError(t, err)
		assert.Equal(t, "d1", created.ID)

		// Validation error on create.
		_, err = svc.CreateDomain(ctx, model.Domain{Name: "bad..local"})
		require.ErrorIs(t, err, model.ErrValidation)

		repo.On("GetDomainByID", ctx, "d1").Return(created, nil).Once()
		repo.On("UpdateDomain", ctx, mock.MatchedBy(func(d model.Domain) bool {
			return d.ID == "d1" && d.Name == "app.local" && d.Notes == "updated"
		})).Return(model.Domain{ID: "d1", Name: "app.local", Notes: "updated"}, nil).Once()

		updated, err := svc.UpdateDomain(ctx, "d1", model.Domain{Name: "app.local", Notes: "updated"})
		require.NoError(t, err)
		assert.Equal(t, "updated", updated.Notes)

		repo.On("GetDomainByID", ctx, "d1").Return(updated, nil).Once()
		fetched, err := svc.GetDomain(ctx, "d1")
		require.NoError(t, err)
		assert.Equal(t, "d1", fetched.ID)

		repo.On("GetDomainByID", ctx, "missing").Return(model.Domain{}, model.ErrNotFound).Once()
		_, err = svc.GetDomain(ctx, "missing")
		require.ErrorIs(t, err, model.ErrNotFound)

		repo.On("GetDomainByID", ctx, "missing").Return(model.Domain{}, model.ErrNotFound).Once()
		_, err = svc.UpdateDomain(ctx, "missing", model.Domain{Name: "a.local"})
		require.ErrorIs(t, err, model.ErrNotFound)

		repo.On("GetDomainByID", ctx, "d1").Return(created, nil).Once()
		_, err = svc.UpdateDomain(ctx, "d1", model.Domain{Name: "bad..local"})
		require.ErrorIs(t, err, model.ErrValidation)

		repo.On("DeleteDomain", ctx, "d1").Return(nil).Once()
		require.NoError(t, svc.DeleteDomain(ctx, "d1"))

		repo.On("DeleteDomain", ctx, "missing").Return(model.ErrNotFound).Once()
		require.ErrorIs(t, svc.DeleteDomain(ctx, "missing"), model.ErrNotFound)

		repo.AssertExpectations(t)
	})

	t.Run("upstream settings", func(t *testing.T) {
		repo := new(mockDomainRepo)
		defUp := model.UpstreamSettings{Enabled: true, Address: "1.1.1.1:53"}
		svc := NewDNSService(repo, nil, defUp, 300, nil)

		repo.On("GetUpstream", ctx).Return(nil, nil).Once()
		got, err := svc.GetUpstreamSettings(ctx)
		require.NoError(t, err)
		assert.Equal(t, defUp, got)

		override := &model.UpstreamSettings{Enabled: false, Address: ""}
		repo.On("GetUpstream", ctx).Return(override, nil).Once()
		got, err = svc.GetUpstreamSettings(ctx)
		require.NoError(t, err)
		assert.False(t, got.Enabled)

		_, err = svc.UpdateUpstreamSettings(ctx, model.UpstreamSettings{Enabled: true, Address: "bad"})
		require.ErrorIs(t, err, model.ErrValidation)

		newUp := model.UpstreamSettings{Enabled: true, Address: "8.8.8.8:53"}
		repo.On("SaveUpstream", ctx, newUp).Return(nil).Once()
		saved, err := svc.UpdateUpstreamSettings(ctx, newUp)
		require.NoError(t, err)
		assert.Equal(t, newUp, saved)

		repo.AssertExpectations(t)
	})
}

func TestDNSService_ResolveAllRecordTypes(t *testing.T) {
	ctx := context.Background()
	repo := new(mockDomainRepo)
	longTXT := strings.Repeat("x", 260)

	records := []model.DNSRecord{
		{Host: "@", Type: model.RecordTypeA, Value: "192.0.2.10", TTL: 60},
		{Host: "@", Type: model.RecordTypeAAAA, Value: "2001:db8::10", TTL: 120},
		{Host: "@", Type: model.RecordTypeTXT, Value: longTXT, TTL: 180},
		{Host: "@", Type: model.RecordTypeMX, Value: "mail.example.local", Priority: 10, TTL: 240},
		{Host: "@", Type: model.RecordTypeMX, Value: ".", Priority: 0, TTL: 240},
		{Host: "@", Type: model.RecordTypeNS, Value: "ns1.example.local", TTL: 300},
		{Host: "@", Type: model.RecordTypeSRV, Value: "svc.example.local", Priority: 10, Weight: 5, Port: 8443, TTL: 300},
		{Host: "@", Type: model.RecordTypeSRV, Value: ".", Priority: 0, Weight: 0, Port: 0, TTL: 300},
		{Host: "@", Type: model.RecordTypePTR, Value: "host.example.local", TTL: 300},
	}

	repo.On("GetUpstream", ctx).Return(&model.UpstreamSettings{Enabled: false}, nil)
	repo.On("LookupRecordsByFQDN", ctx, "example.local").Return(records, true)
	repo.On("IsEmptyNonTerminal", ctx, mock.Anything).Return(false)

	svc := NewDNSService(repo, new(mockForwarder), model.UpstreamSettings{Enabled: false}, 300, nil)

	tests := []struct {
		name      string
		qtype     uint16
		wantCount int
		check     func(t *testing.T, answers []dns.RR)
	}{
		{
			name:      "A",
			qtype:     dns.TypeA,
			wantCount: 1,
			check: func(t *testing.T, answers []dns.RR) {
				assert.Equal(t, "192.0.2.10", answers[0].(*dns.A).A.String())
			},
		},
		{
			name:      "AAAA",
			qtype:     dns.TypeAAAA,
			wantCount: 1,
			check: func(t *testing.T, answers []dns.RR) {
				assert.Equal(t, "2001:db8::10", answers[0].(*dns.AAAA).AAAA.String())
			},
		},
		{
			name:      "TXT chunked",
			qtype:     dns.TypeTXT,
			wantCount: 1,
			check: func(t *testing.T, answers []dns.RR) {
				chunks := answers[0].(*dns.TXT).Txt
				assert.Len(t, chunks, 2)
				assert.Equal(t, longTXT, strings.Join(chunks, ""))
			},
		},
		{
			name:      "MX",
			qtype:     dns.TypeMX,
			wantCount: 2,
			check: func(t *testing.T, answers []dns.RR) {
				assert.Equal(t, "mail.example.local.", answers[0].(*dns.MX).Mx)
				assert.Equal(t, ".", answers[1].(*dns.MX).Mx)
			},
		},
		{
			name:      "NS",
			qtype:     dns.TypeNS,
			wantCount: 1,
			check: func(t *testing.T, answers []dns.RR) {
				assert.Equal(t, "ns1.example.local.", answers[0].(*dns.NS).Ns)
			},
		},
		{
			name:      "SRV",
			qtype:     dns.TypeSRV,
			wantCount: 2,
			check: func(t *testing.T, answers []dns.RR) {
				srv := answers[0].(*dns.SRV)
				assert.Equal(t, uint16(8443), srv.Port)
				assert.Equal(t, "svc.example.local.", srv.Target)
				assert.Equal(t, ".", answers[1].(*dns.SRV).Target)
			},
		},
		{
			name:      "PTR",
			qtype:     dns.TypePTR,
			wantCount: 1,
			check: func(t *testing.T, answers []dns.RR) {
				assert.Equal(t, "host.example.local.", answers[0].(*dns.PTR).Ptr)
			},
		},
		{
			name:      "ANY",
			qtype:     dns.TypeANY,
			wantCount: 9,
		},
		{
			name:      "NODATA for missing type",
			qtype:     dns.TypeCAA,
			wantCount: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := svc.ResolveMessage(ctx, newQuery("example.local", tc.qtype))
			assert.Equal(t, dns.RcodeSuccess, resp.Rcode)
			assert.True(t, resp.Authoritative)
			require.Len(t, resp.Answer, tc.wantCount)
			if tc.check != nil {
				tc.check(t, resp.Answer)
			}
		})
	}
}

func TestDNSService_HostWildcardAndEmptyNonTerminal(t *testing.T) {
	ctx := context.Background()
	repo := new(mockDomainRepo)
	repo.On("GetUpstream", ctx).Return(&model.UpstreamSettings{Enabled: false}, nil)

	repo.On("LookupRecordsByFQDN", ctx, "dl.example.com").Return([]model.DNSRecord{
		{Host: "dl", Type: model.RecordTypeA, Value: "10.0.9.1", TTL: 60},
	}, true)
	repo.On("LookupRecordsByFQDN", ctx, "a.sub.example.local").Return(nil, false)
	repo.On("IsEmptyNonTerminal", ctx, "a.sub.example.local").Return(false)
	repo.On("LookupRecordsByFQDN", ctx, "*.sub.example.local").Return([]model.DNSRecord{
		{Host: "*.sub", Type: model.RecordTypeA, Value: "10.1.1.1", TTL: 60},
	}, true)
	// Empty non-terminal blocks wildcard matching.
	repo.On("LookupRecordsByFQDN", ctx, "sub.example.local").Return(nil, false)
	repo.On("IsEmptyNonTerminal", ctx, "sub.example.local").Return(true)

	repo.On("LookupRecordsByFQDN", ctx, "example.local").Return(nil, false)
	repo.On("IsEmptyNonTerminal", ctx, "example.local").Return(false)
	repo.On("LookupRecordsByFQDN", ctx, "*.local").Return(nil, false)
	repo.On("LookupRecordsByFQDN", ctx, "disabled.local").Return(nil, false)
	repo.On("IsEmptyNonTerminal", ctx, "disabled.local").Return(false)

	svc := NewDNSService(repo, new(mockForwarder), model.UpstreamSettings{Enabled: false}, 300, nil)

	// Empty question -> FORMERR.
	emptyResp := svc.ResolveMessage(ctx, new(dns.Msg))
	assert.Equal(t, dns.RcodeFormatError, emptyResp.Rcode)

	// Host record dl.example.com -> 10.0.9.1.
	dlResp := svc.ResolveMessage(ctx, newQuery("dl.example.com", dns.TypeA))
	assert.Equal(t, dns.RcodeSuccess, dlResp.Rcode)
	assert.True(t, dlResp.Authoritative)
	require.Len(t, dlResp.Answer, 1)
	assert.Equal(t, "dl.example.com.", dlResp.Answer[0].Header().Name)
	assert.Equal(t, "10.0.9.1", dlResp.Answer[0].(*dns.A).A.String())

	// Most-specific wildcard wins.
	resp := svc.ResolveMessage(ctx, newQuery("a.sub.example.local", dns.TypeA))
	assert.Equal(t, dns.RcodeSuccess, resp.Rcode)
	require.Len(t, resp.Answer, 1)
	assert.Equal(t, "a.sub.example.local.", resp.Answer[0].Header().Name)
	assert.Equal(t, "10.1.1.1", resp.Answer[0].(*dns.A).A.String())

	// Empty non-terminal returns authoritative NODATA instead of falling through to wildcard/NXDOMAIN.
	entResp := svc.ResolveMessage(ctx, newQuery("sub.example.local", dns.TypeA))
	assert.Equal(t, dns.RcodeSuccess, entResp.Rcode)
	assert.True(t, entResp.Authoritative)
	assert.Empty(t, entResp.Answer)

	// Apex does not match wildcard.
	apexResp := svc.ResolveMessage(ctx, newQuery("example.local", dns.TypeA))
	assert.Equal(t, dns.RcodeNameError, apexResp.Rcode)

	// Missing/disabled domain -> NXDOMAIN when upstream disabled.
	disResp := svc.ResolveMessage(ctx, newQuery("disabled.local", dns.TypeA))
	assert.Equal(t, dns.RcodeNameError, disResp.Rcode)
	assert.True(t, disResp.Authoritative)
}

func TestDNSService_CNAMEChasingAndForwarding(t *testing.T) {
	ctx := context.Background()

	t.Run("local CNAME chain", func(t *testing.T) {
		repo := new(mockDomainRepo)
		repo.On("GetUpstream", ctx).Return(&model.UpstreamSettings{Enabled: false}, nil)
		repo.On("LookupRecordsByFQDN", ctx, "www.example.com").Return([]model.DNSRecord{
			{Host: "www", Type: model.RecordTypeCNAME, Value: "dl.example.com", TTL: 60},
		}, true)
		repo.On("LookupRecordsByFQDN", ctx, "dl.example.com").Return([]model.DNSRecord{
			{Host: "dl", Type: model.RecordTypeA, Value: "10.0.9.1", TTL: 60},
		}, true)

		svc := NewDNSService(repo, new(mockForwarder), model.UpstreamSettings{}, 300, nil)
		resp := svc.ResolveMessage(ctx, newQuery("www.example.com", dns.TypeA))
		assert.Equal(t, dns.RcodeSuccess, resp.Rcode)
		require.Len(t, resp.Answer, 2)
		assert.Equal(t, dns.TypeCNAME, resp.Answer[0].Header().Rrtype)
		assert.Equal(t, dns.TypeA, resp.Answer[1].Header().Rrtype)
		assert.Equal(t, "10.0.9.1", resp.Answer[1].(*dns.A).A.String())
	})

	t.Run("CNAME loop terminates", func(t *testing.T) {
		repo := new(mockDomainRepo)
		repo.On("GetUpstream", ctx).Return(&model.UpstreamSettings{Enabled: false}, nil)
		repo.On("LookupRecordsByFQDN", ctx, "a.local").Return([]model.DNSRecord{
			{Host: "a", Type: model.RecordTypeCNAME, Value: "b.local", TTL: 60},
		}, true)
		repo.On("LookupRecordsByFQDN", ctx, "b.local").Return([]model.DNSRecord{
			{Host: "b", Type: model.RecordTypeCNAME, Value: "a.local", TTL: 60},
		}, true)

		svc := NewDNSService(repo, new(mockForwarder), model.UpstreamSettings{}, 300, nil)
		resp := svc.ResolveMessage(ctx, newQuery("a.local", dns.TypeA))
		assert.Equal(t, dns.RcodeSuccess, resp.Rcode)
		assert.NotEmpty(t, resp.Answer)
	})

	t.Run("CNAME chased upstream", func(t *testing.T) {
		repo := new(mockDomainRepo)
		fwd := new(mockForwarder)
		repo.On("GetUpstream", ctx).Return(&model.UpstreamSettings{Enabled: true, Address: "1.1.1.1:53"}, nil)
		repo.On("LookupRecordsByFQDN", ctx, "ext.local").Return([]model.DNSRecord{
			{Host: "ext", Type: model.RecordTypeCNAME, Value: "example.com", TTL: 60},
		}, true)
		repo.On("LookupRecordsByFQDN", ctx, "example.com").Return(nil, false)
		repo.On("IsEmptyNonTerminal", ctx, "example.com").Return(false)
		repo.On("LookupRecordsByFQDN", ctx, "*.com").Return(nil, false)

		upResp := new(dns.Msg)
		upResp.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: "example.com.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 100},
			A:   net.ParseIP("93.184.216.34").To4(),
		}}
		fwd.On("Exchange", ctx, mock.AnythingOfType("*dns.Msg"), "1.1.1.1:53").Return(upResp, nil).Once()

		svc := NewDNSService(repo, fwd, model.UpstreamSettings{}, 300, nil)
		resp := svc.ResolveMessage(ctx, newQuery("ext.local", dns.TypeA))
		require.Len(t, resp.Answer, 2)
		assert.Equal(t, "93.184.216.34", resp.Answer[1].(*dns.A).A.String())
		fwd.AssertExpectations(t)
	})

	t.Run("unknown forwarded upstream success and failure", func(t *testing.T) {
		repo := new(mockDomainRepo)
		fwd := new(mockForwarder)
		repo.On("GetUpstream", ctx).Return(&model.UpstreamSettings{Enabled: true, Address: "1.1.1.1:53"}, nil)
		repo.On("LookupRecordsByFQDN", ctx, mock.Anything).Return(nil, false)
		repo.On("IsEmptyNonTerminal", ctx, mock.Anything).Return(false)

		upResp := new(dns.Msg)
		upResp.Rcode = dns.RcodeSuccess
		upResp.RecursionAvailable = true
		upResp.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: "example.com.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 120},
			A:   net.ParseIP("93.184.216.34").To4(),
		}}
		fwd.On("Exchange", ctx, mock.AnythingOfType("*dns.Msg"), "1.1.1.1:53").Return(upResp, nil).Once()

		svc := NewDNSService(repo, fwd, model.UpstreamSettings{}, 300, nil)
		lookup, err := svc.Lookup(ctx, "example.com", "A")
		require.NoError(t, err)
		assert.True(t, lookup.Forwarded)
		assert.Equal(t, "NOERROR", lookup.Rcode)
		require.Len(t, lookup.Answers, 1)
		assert.Equal(t, "93.184.216.34", lookup.Answers[0].Value)

		// Upstream error -> SERVFAIL.
		fwd.On("Exchange", ctx, mock.AnythingOfType("*dns.Msg"), "1.1.1.1:53").Return(nil, errors.New("timeout")).Once()
		errResp := svc.ResolveMessage(ctx, newQuery("fail.com", dns.TypeA))
		assert.Equal(t, dns.RcodeServerFailure, errResp.Rcode)

		// Invalid lookup inputs.
		_, err = svc.Lookup(ctx, "bad..name", "A")
		require.ErrorIs(t, err, model.ErrValidation)
		_, err = svc.Lookup(ctx, "example.com", "BOGUS")
		require.ErrorIs(t, err, model.ErrValidation)
	})
}

func TestDNSUpstreamForwarder_UDPAndTCPRetry(t *testing.T) {
	ctx := context.Background()
	mux := dns.NewServeMux()
	mux.HandleFunc(".", func(w dns.ResponseWriter, r *dns.Msg) {
		resp := new(dns.Msg)
		resp.SetReply(r)
		if w.LocalAddr().Network() == "udp" {
			resp.Truncated = true
		} else {
			resp.Answer = []dns.RR{&dns.A{
				Hdr: dns.RR_Header{Name: r.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A:   net.ParseIP("127.0.0.1").To4(),
			}}
		}
		_ = w.WriteMsg(resp)
	})

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := pc.LocalAddr().String()
	ln, err := net.Listen("tcp", addr)
	require.NoError(t, err)

	udpSrv := &dns.Server{PacketConn: pc, Handler: mux}
	tcpSrv := &dns.Server{Listener: ln, Handler: mux}
	go func() { _ = udpSrv.ActivateAndServe() }()
	go func() { _ = tcpSrv.ActivateAndServe() }()
	t.Cleanup(func() {
		_ = udpSrv.Shutdown()
		_ = tcpSrv.Shutdown()
	})

	fwd := &DNSUpstreamForwarder{}
	resp, err := fwd.Exchange(ctx, newQuery("test.local", dns.TypeA), addr)
	require.NoError(t, err)
	require.Len(t, resp.Answer, 1)
	assert.Equal(t, "127.0.0.1", resp.Answer[0].(*dns.A).A.String())
}
