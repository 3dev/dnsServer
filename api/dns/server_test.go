package dnsapi

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/3dev/dnsServer/db"
	"github.com/3dev/dnsServer/model"
	"github.com/3dev/dnsServer/service"
)

type mockResolver struct {
	mock.Mock
	fn func(ctx context.Context, req *dns.Msg) *dns.Msg
}

func (m *mockResolver) ResolveMessage(ctx context.Context, req *dns.Msg) *dns.Msg {
	if m.fn != nil {
		m.Called(ctx, req)
		return m.fn(ctx, req)
	}
	args := m.Called(ctx, req)
	if args.Get(0) == nil {
		return nil
	}
	return args.Get(0).(*dns.Msg)
}

func TestServer_UnitUDPAndTCP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resolver := &mockResolver{
		fn: func(_ context.Context, req *dns.Msg) *dns.Msg {
			resp := new(dns.Msg)
			resp.SetReply(req)
			resp.Authoritative = true
			resp.Answer = []dns.RR{&dns.A{
				Hdr: dns.RR_Header{Name: req.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A:   net.ParseIP("127.0.0.42").To4(),
			}}
			return resp
		},
	}
	resolver.On("ResolveMessage", mock.Anything, mock.MatchedBy(func(req *dns.Msg) bool {
		return len(req.Question) == 1 && req.Question[0].Name == "hello.local."
	})).Return(nil)

	srv := NewServer("127.0.0.1:0", resolver, nil)
	require.NoError(t, srv.Start(ctx))
	require.NotNil(t, srv.UDPAddr())
	require.NotNil(t, srv.TCPAddr())

	for _, proto := range []string{"udp", "tcp"} {
		t.Run(proto, func(t *testing.T) {
			client := &dns.Client{Net: proto, Timeout: 2 * time.Second}
			req := new(dns.Msg)
			req.SetQuestion("hello.local.", dns.TypeA)
			resp, _, err := client.Exchange(req, srv.UDPAddr().String())
			require.NoError(t, err)
			assert.Equal(t, dns.RcodeSuccess, resp.Rcode)
			require.Len(t, resp.Answer, 1)
			assert.Equal(t, "127.0.0.42", resp.Answer[0].(*dns.A).A.String())
		})
	}

	require.NoError(t, srv.Shutdown(context.Background()))
	// Calling Shutdown twice is a safe no-op.
	require.NoError(t, srv.Shutdown(context.Background()))
}

func TestServer_NilResponseReturnsServFail(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resolver := new(mockResolver)
	resolver.On("ResolveMessage", mock.Anything, mock.Anything).Return(nil)

	srv := NewServer("127.0.0.1:0", resolver, nil)
	require.NoError(t, srv.Start(ctx))

	client := &dns.Client{Net: "udp", Timeout: 2 * time.Second}
	req := new(dns.Msg)
	req.SetQuestion("broken.local.", dns.TypeA)
	resp, _, err := client.Exchange(req, srv.UDPAddr().String())
	require.NoError(t, err)
	assert.Equal(t, dns.RcodeServerFailure, resp.Rcode)
}

func TestServer_InvalidAddr(t *testing.T) {
	srv := NewServer("invalid-addr-no-port", new(mockResolver), nil)
	err := srv.Start(context.Background())
	require.Error(t, err)
}

func TestServer_LiveSaveImmediatelyResolves(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store, err := db.NewJSONFileStore(filepath.Join(t.TempDir(), "records.json"))
	require.NoError(t, err)
	svc := service.NewDNSService(store, nil, model.UpstreamSettings{Enabled: false}, 300, nil)
	srv := NewServer("127.0.0.1:0", svc, nil)
	require.NoError(t, srv.Start(ctx))
	addr := srv.UDPAddr().String()

	client := &dns.Client{Net: "udp", Timeout: 2 * time.Second}
	query := func(name string, qtype uint16) *dns.Msg {
		req := new(dns.Msg)
		req.SetQuestion(dns.Fqdn(name), qtype)
		resp, _, qErr := client.Exchange(req, addr)
		require.NoError(t, qErr)
		return resp
	}

	// Initially NXDOMAIN.
	assert.Equal(t, dns.RcodeNameError, query("dl.example.com", dns.TypeA).Rcode)

	// Save zone example.com with apex, host "dl", CNAME "www", and wildcard "*".
	created, err := svc.CreateDomain(ctx, model.Domain{
		Name:    "example.com",
		Enabled: true,
		Records: []model.DNSRecord{
			{Host: "@", Type: model.RecordTypeA, Value: "10.0.0.1", TTL: 45},
			{Host: "dl", Type: model.RecordTypeA, Value: "10.0.9.1", TTL: 45},
			{Host: "www", Type: model.RecordTypeCNAME, Value: "dl.example.com", TTL: 45},
			{Host: "*", Type: model.RecordTypeA, Value: "10.0.0.99", TTL: 45},
		},
	})
	require.NoError(t, err)

	// Apex resolves.
	apexResp := query("example.com", dns.TypeA)
	assert.Equal(t, dns.RcodeSuccess, apexResp.Rcode)
	require.Len(t, apexResp.Answer, 1)
	assert.Equal(t, "10.0.0.1", apexResp.Answer[0].(*dns.A).A.String())

	// Host "dl" resolves dl.example.com -> 10.0.9.1 immediately.
	dlResp := query("dl.example.com", dns.TypeA)
	assert.Equal(t, dns.RcodeSuccess, dlResp.Rcode)
	require.Len(t, dlResp.Answer, 1)
	assert.Equal(t, "10.0.9.1", dlResp.Answer[0].(*dns.A).A.String())
	assert.Equal(t, uint32(45), dlResp.Answer[0].Header().Ttl)

	// CNAME "www" chains to dl.example.com -> 10.0.9.1.
	wwwResp := query("www.example.com", dns.TypeA)
	assert.Equal(t, dns.RcodeSuccess, wwwResp.Rcode)
	require.Len(t, wwwResp.Answer, 2)
	assert.Equal(t, dns.TypeCNAME, wwwResp.Answer[0].Header().Rrtype)
	assert.Equal(t, "10.0.9.1", wwwResp.Answer[1].(*dns.A).A.String())

	// Wildcard "*" catches random.example.com.
	wildResp := query("random.example.com", dns.TypeA)
	require.Len(t, wildResp.Answer, 1)
	assert.Equal(t, "10.0.0.99", wildResp.Answer[0].(*dns.A).A.String())

	// Updating host "dl" immediately takes effect.
	created.Records[1].Value = "10.0.9.42"
	_, err = svc.UpdateDomain(ctx, created.ID, created)
	require.NoError(t, err)

	dlResp2 := query("dl.example.com", dns.TypeA)
	require.Len(t, dlResp2.Answer, 1)
	assert.Equal(t, "10.0.9.42", dlResp2.Answer[0].(*dns.A).A.String())
}
