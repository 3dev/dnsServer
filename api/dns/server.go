package dnsapi

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"

	"github.com/miekg/dns"
)

// Resolver handles DNS message resolution (implemented by *service.DNSService).
type Resolver interface {
	ResolveMessage(ctx context.Context, req *dns.Msg) *dns.Msg
}

// Server serves DNS queries over both UDP and TCP.
type Server struct {
	addr     string
	resolver Resolver
	logger   *slog.Logger

	mu      sync.Mutex
	udpSrv  *dns.Server
	tcpSrv  *dns.Server
	udpAddr net.Addr
	tcpAddr net.Addr
}

// NewServer constructs a DNS Server listening on addr.
func NewServer(addr string, resolver Resolver, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		addr:     addr,
		resolver: resolver,
		logger:   logger,
	}
}

// UDPAddr returns the bound UDP listener address after Start succeeds.
func (s *Server) UDPAddr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.udpAddr
}

// TCPAddr returns the bound TCP listener address after Start succeeds.
func (s *Server) TCPAddr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tcpAddr
}

// Start binds UDP and TCP sockets and begins serving DNS requests in background goroutines.
// It shuts both listeners down cleanly when ctx is canceled or Shutdown is called.
func (s *Server) Start(ctx context.Context) error {
	pc, err := net.ListenPacket("udp", s.addr)
	if err != nil {
		return fmt.Errorf("listen udp %s: %w", s.addr, err)
	}
	ln, err := net.Listen("tcp", pc.LocalAddr().String())
	if err != nil {
		_ = pc.Close()
		return fmt.Errorf("listen tcp %s: %w", pc.LocalAddr().String(), err)
	}

	mux := dns.NewServeMux()
	mux.HandleFunc(".", func(w dns.ResponseWriter, r *dns.Msg) {
		s.handleQuery(ctx, w, r)
	})

	udpSrv := &dns.Server{PacketConn: pc, Handler: mux}
	tcpSrv := &dns.Server{Listener: ln, Handler: mux}

	s.mu.Lock()
	s.udpSrv = udpSrv
	s.tcpSrv = tcpSrv
	s.udpAddr = pc.LocalAddr()
	s.tcpAddr = ln.Addr()
	s.mu.Unlock()

	go func() {
		if err := udpSrv.ActivateAndServe(); err != nil {
			s.logger.DebugContext(ctx, "udp dns server stopped", "error", err)
		}
	}()
	go func() {
		if err := tcpSrv.ActivateAndServe(); err != nil {
			s.logger.DebugContext(ctx, "tcp dns server stopped", "error", err)
		}
	}()

	go func() {
		<-ctx.Done()
		_ = s.Shutdown(context.Background())
	}()

	s.logger.InfoContext(ctx, "dns server started", "udp", pc.LocalAddr().String(), "tcp", ln.Addr().String())
	return nil
}

// Shutdown gracefully stops both UDP and TCP listeners.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	udpSrv := s.udpSrv
	tcpSrv := s.tcpSrv
	s.udpSrv = nil
	s.tcpSrv = nil
	s.mu.Unlock()

	var firstErr error
	if udpSrv != nil {
		if err := udpSrv.ShutdownContext(ctx); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("shutdown udp dns server: %w", err)
		}
	}
	if tcpSrv != nil {
		if err := tcpSrv.ShutdownContext(ctx); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("shutdown tcp dns server: %w", err)
		}
	}
	return firstErr
}

func (s *Server) handleQuery(ctx context.Context, w dns.ResponseWriter, r *dns.Msg) {
	resp := s.resolver.ResolveMessage(ctx, r)
	if resp == nil {
		resp = new(dns.Msg)
		resp.SetReply(r)
		resp.Rcode = dns.RcodeServerFailure
	}

	if err := w.WriteMsg(resp); err != nil {
		s.logger.WarnContext(ctx, "failed to write dns response", "client", w.RemoteAddr().String(), "error", err)
	}

	qname, qtype := "", ""
	if len(r.Question) > 0 {
		qname = r.Question[0].Name
		qtype = dns.TypeToString[r.Question[0].Qtype]
	}
	s.logger.DebugContext(
		ctx,
		"dns query handled",
		"client", w.RemoteAddr().String(),
		"proto", w.LocalAddr().Network(),
		"name", qname,
		"type", qtype,
		"rcode", dns.RcodeToString[resp.Rcode],
		"answers", len(resp.Answer),
	)
}
