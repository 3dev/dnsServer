package service

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/miekg/dns"

	"github.com/3dev/dnsServer/model"
)

const maxCNAMEDepth = 8

// DomainRepository defines persistence operations required by DNSService.
type DomainRepository interface {
	ListDomains(ctx context.Context) ([]model.Domain, error)
	GetDomainByID(ctx context.Context, id string) (model.Domain, error)
	LookupRecordsByFQDN(ctx context.Context, normalizedFQDN string) ([]model.DNSRecord, bool)
	IsEmptyNonTerminal(ctx context.Context, normalizedFQDN string) bool
	CreateDomain(ctx context.Context, domain model.Domain) (model.Domain, error)
	UpdateDomain(ctx context.Context, domain model.Domain) (model.Domain, error)
	DeleteDomain(ctx context.Context, id string) error
	GetUpstream(ctx context.Context) (*model.UpstreamSettings, error)
	SaveUpstream(ctx context.Context, settings model.UpstreamSettings) error
}

// UpstreamForwarder sends DNS queries to an upstream resolver.
type UpstreamForwarder interface {
	Exchange(ctx context.Context, req *dns.Msg, address string) (*dns.Msg, error)
}

// DNSUpstreamForwarder implements UpstreamForwarder using UDP with TCP fallback on truncation.
type DNSUpstreamForwarder struct {
	Timeout time.Duration
}

// Exchange forwards req to address using UDP and retries over TCP if truncated.
func (f *DNSUpstreamForwarder) Exchange(ctx context.Context, req *dns.Msg, address string) (*dns.Msg, error) {
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	udpClient := &dns.Client{Net: "udp", Timeout: timeout}
	resp, _, err := udpClient.ExchangeContext(ctx, req, address)
	if err != nil {
		return nil, fmt.Errorf("upstream udp exchange %s: %w", address, err)
	}
	if resp != nil && resp.Truncated {
		tcpClient := &dns.Client{Net: "tcp", Timeout: timeout}
		tcpResp, _, tcpErr := tcpClient.ExchangeContext(ctx, req, address)
		if tcpErr != nil {
			return nil, fmt.Errorf("upstream tcp exchange %s: %w", address, tcpErr)
		}
		return tcpResp, nil
	}
	return resp, nil
}

// DNSService implements domain management and DNS query resolution.
type DNSService struct {
	repo            DomainRepository
	forwarder       UpstreamForwarder
	defaultUpstream model.UpstreamSettings
	defaultTTL      uint32
	logger          *slog.Logger
}

// NewDNSService constructs a DNSService with the given dependencies.
func NewDNSService(
	repo DomainRepository,
	forwarder UpstreamForwarder,
	defaultUpstream model.UpstreamSettings,
	defaultTTL uint32,
	logger *slog.Logger,
) *DNSService {
	if forwarder == nil {
		forwarder = &DNSUpstreamForwarder{Timeout: 5 * time.Second}
	}
	if defaultTTL == 0 {
		defaultTTL = 300
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &DNSService{
		repo:            repo,
		forwarder:       forwarder,
		defaultUpstream: defaultUpstream,
		defaultTTL:      defaultTTL,
		logger:          logger,
	}
}

// ListDomains returns configured domains, optionally filtered by a case-insensitive substring query.
func (s *DNSService) ListDomains(ctx context.Context, query string) ([]model.Domain, error) {
	domains, err := s.repo.ListDomains(ctx)
	if err != nil {
		return nil, fmt.Errorf("list domains: %w", err)
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return domains, nil
	}
	filtered := make([]model.Domain, 0, len(domains))
	for _, d := range domains {
		if domainMatchesFilter(d, q) {
			filtered = append(filtered, d)
		}
	}
	return filtered, nil
}

func domainMatchesFilter(d model.Domain, q string) bool {
	if strings.Contains(strings.ToLower(d.Name), q) || strings.Contains(strings.ToLower(d.Notes), q) {
		return true
	}
	for _, r := range d.Records {
		fqdn := model.RecordFQDN(r.Host, d.Name)
		if strings.Contains(strings.ToLower(r.Host), q) ||
			strings.Contains(strings.ToLower(fqdn), q) ||
			strings.Contains(strings.ToLower(string(r.Type)), q) ||
			strings.Contains(strings.ToLower(r.Value), q) {
			return true
		}
	}
	return false
}

// GetDomain retrieves a single domain by ID.
func (s *DNSService) GetDomain(ctx context.Context, id string) (model.Domain, error) {
	d, err := s.repo.GetDomainByID(ctx, id)
	if err != nil {
		return model.Domain{}, fmt.Errorf("get domain: %w", err)
	}
	return d, nil
}

// CreateDomain validates and stores a new domain.
func (s *DNSService) CreateDomain(ctx context.Context, domain model.Domain) (model.Domain, error) {
	if err := model.ValidateDomain(&domain, s.defaultTTL); err != nil {
		return model.Domain{}, err
	}
	now := time.Now().UTC()
	domain.ID = model.NewID()
	domain.CreatedAt = now
	domain.UpdatedAt = now

	created, err := s.repo.CreateDomain(ctx, domain)
	if err != nil {
		return model.Domain{}, fmt.Errorf("create domain: %w", err)
	}
	s.logger.InfoContext(ctx, "domain created", "id", created.ID, "name", created.Name, "records", len(created.Records))
	return created, nil
}

// UpdateDomain validates and updates an existing domain while preserving ID and CreatedAt.
func (s *DNSService) UpdateDomain(ctx context.Context, id string, domain model.Domain) (model.Domain, error) {
	existing, err := s.repo.GetDomainByID(ctx, id)
	if err != nil {
		return model.Domain{}, fmt.Errorf("get existing domain: %w", err)
	}
	if err := model.ValidateDomain(&domain, s.defaultTTL); err != nil {
		return model.Domain{}, err
	}
	domain.ID = existing.ID
	domain.CreatedAt = existing.CreatedAt
	domain.UpdatedAt = time.Now().UTC()

	updated, err := s.repo.UpdateDomain(ctx, domain)
	if err != nil {
		return model.Domain{}, fmt.Errorf("update domain: %w", err)
	}
	s.logger.InfoContext(ctx, "domain updated", "id", updated.ID, "name", updated.Name, "records", len(updated.Records))
	return updated, nil
}

// DeleteDomain deletes a domain by ID.
func (s *DNSService) DeleteDomain(ctx context.Context, id string) error {
	if err := s.repo.DeleteDomain(ctx, id); err != nil {
		return fmt.Errorf("delete domain: %w", err)
	}
	s.logger.InfoContext(ctx, "domain deleted", "id", id)
	return nil
}

// GetUpstreamSettings returns the active upstream forwarding configuration.
func (s *DNSService) GetUpstreamSettings(ctx context.Context) (model.UpstreamSettings, error) {
	override, err := s.repo.GetUpstream(ctx)
	if err != nil {
		return model.UpstreamSettings{}, fmt.Errorf("get upstream settings: %w", err)
	}
	if override != nil {
		return *override, nil
	}
	return s.defaultUpstream, nil
}

// UpdateUpstreamSettings validates and persists upstream forwarding configuration.
func (s *DNSService) UpdateUpstreamSettings(ctx context.Context, settings model.UpstreamSettings) (model.UpstreamSettings, error) {
	settings.Address = strings.TrimSpace(settings.Address)
	if err := model.ValidateUpstream(settings); err != nil {
		return model.UpstreamSettings{}, err
	}
	if err := s.repo.SaveUpstream(ctx, settings); err != nil {
		return model.UpstreamSettings{}, fmt.Errorf("save upstream settings: %w", err)
	}
	s.logger.InfoContext(ctx, "upstream settings updated", "enabled", settings.Enabled, "address", settings.Address)
	return settings, nil
}

// ResolveMessage resolves a DNS message against local records and optionally forwards unknowns upstream.
func (s *DNSService) ResolveMessage(ctx context.Context, req *dns.Msg) *dns.Msg {
	resp := new(dns.Msg)
	resp.SetReply(req)

	upstream, err := s.GetUpstreamSettings(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to load upstream settings", "error", err)
		upstream = s.defaultUpstream
	}
	resp.RecursionAvailable = upstream.Enabled

	if len(req.Question) == 0 {
		resp.Rcode = dns.RcodeFormatError
		return resp
	}

	q := req.Question[0]
	normName := model.NormalizeDomainName(q.Name)

	records, matched, emptyNonTerminal := s.findLocalRecords(ctx, normName)
	if !matched {
		if !upstream.Enabled {
			resp.Authoritative = true
			resp.Rcode = dns.RcodeNameError
			return resp
		}
		return s.forwardQuery(ctx, req, resp, upstream.Address)
	}

	resp.Authoritative = true
	resp.Rcode = dns.RcodeSuccess
	if emptyNonTerminal {
		return resp
	}

	answers, cnameTarget := buildAnswers(dns.Fqdn(q.Name), q.Qtype, records)
	resp.Answer = append(resp.Answer, answers...)

	if q.Qtype != dns.TypeCNAME && q.Qtype != dns.TypeANY && cnameTarget != "" {
		chased, ok := s.chaseCNAME(ctx, cnameTarget, q.Qtype, upstream)
		resp.Answer = append(resp.Answer, chased...)
		if !ok && len(chased) == 0 && !upstream.Enabled {
			resp.Rcode = dns.RcodeSuccess
		}
	}

	return resp
}

// Lookup runs a live resolution test for the embedded web UI.
func (s *DNSService) Lookup(ctx context.Context, name, recordType string) (model.LookupResponse, error) {
	normName := model.NormalizeDomainName(name)
	if err := model.ValidateDomainName(normName, false); err != nil {
		return model.LookupResponse{}, err
	}
	rt := strings.ToUpper(strings.TrimSpace(recordType))
	if rt == "" {
		rt = "A"
	}
	qtype, ok := dns.StringToType[rt]
	if !ok {
		return model.LookupResponse{}, fmt.Errorf("%w: unsupported lookup type %q", model.ErrValidation, rt)
	}

	req := new(dns.Msg)
	req.SetQuestion(dns.Fqdn(normName), qtype)
	req.RecursionDesired = true

	resp := s.ResolveMessage(ctx, req)
	_, localMatch, _ := s.findLocalRecords(ctx, normName)

	answers := make([]model.LookupRecord, 0, len(resp.Answer))
	for _, rr := range resp.Answer {
		answers = append(answers, formatLookupRecord(rr))
	}

	return model.LookupResponse{
		QueryName:     normName,
		QueryType:     rt,
		Rcode:         dns.RcodeToString[resp.Rcode],
		Authoritative: resp.Authoritative,
		Forwarded:     !localMatch && resp.RecursionAvailable,
		Answers:       answers,
	}, nil
}

func (s *DNSService) findLocalRecords(ctx context.Context, normName string) ([]model.DNSRecord, bool, bool) {
	if normName == "" {
		return nil, false, false
	}
	if recs, ok := s.repo.LookupRecordsByFQDN(ctx, normName); ok {
		return recs, true, false
	}
	// RFC 4592: empty non-terminals stop wildcard matching and return NODATA.
	if s.repo.IsEmptyNonTerminal(ctx, normName) {
		return nil, true, true
	}

	// Wildcard lookup from most specific to least specific.
	// Note: *.example.com matches foo.example.com and a.foo.example.com, never example.com apex.
	rest := normName
	for {
		idx := strings.IndexByte(rest, '.')
		if idx < 0 {
			return nil, false, false
		}
		rest = rest[idx+1:]
		if rest == "" {
			return nil, false, false
		}
		wildcard := "*." + rest
		if recs, ok := s.repo.LookupRecordsByFQDN(ctx, wildcard); ok {
			return recs, true, false
		}
	}
}

func (s *DNSService) forwardQuery(ctx context.Context, req *dns.Msg, resp *dns.Msg, address string) *dns.Msg {
	fwdReq := req.Copy()
	fwdResp, err := s.forwarder.Exchange(ctx, fwdReq, address)
	if err != nil {
		s.logger.WarnContext(ctx, "upstream query failed", "upstream", address, "error", err)
		resp.Rcode = dns.RcodeServerFailure
		return resp
	}
	if fwdResp == nil {
		resp.Rcode = dns.RcodeServerFailure
		return resp
	}
	resp.Rcode = fwdResp.Rcode
	resp.Authoritative = fwdResp.Authoritative
	resp.RecursionAvailable = fwdResp.RecursionAvailable
	resp.Truncated = fwdResp.Truncated
	resp.Answer = fwdResp.Answer
	resp.Ns = fwdResp.Ns
	resp.Extra = fwdResp.Extra
	return resp
}

func (s *DNSService) chaseCNAME(ctx context.Context, target string, qtype uint16, upstream model.UpstreamSettings) ([]dns.RR, bool) {
	visited := make(map[string]struct{})
	current := model.NormalizeDomainName(target)
	var out []dns.RR

	for depth := 0; depth < maxCNAMEDepth; depth++ {
		if current == "" {
			return out, true
		}
		if _, seen := visited[current]; seen {
			s.logger.WarnContext(ctx, "CNAME loop detected", "target", current)
			return out, false
		}
		visited[current] = struct{}{}

		recs, ok, emptyNT := s.findLocalRecords(ctx, current)
		if !ok {
			if !upstream.Enabled {
				return out, false
			}
			fwdReq := new(dns.Msg)
			fwdReq.SetQuestion(dns.Fqdn(current), qtype)
			fwdReq.RecursionDesired = true
			fwdResp, err := s.forwarder.Exchange(ctx, fwdReq, upstream.Address)
			if err != nil || fwdResp == nil {
				return out, false
			}
			out = append(out, fwdResp.Answer...)
			return out, true
		}
		if emptyNT {
			return out, true
		}

		answers, nextCNAME := buildAnswers(dns.Fqdn(current), qtype, recs)
		out = append(out, answers...)
		if nextCNAME == "" {
			return out, true
		}
		current = model.NormalizeDomainName(nextCNAME)
	}
	return out, false
}

func buildAnswers(qname string, qtype uint16, records []model.DNSRecord) ([]dns.RR, string) {
	var answers []dns.RR
	var cnameTarget string

	for _, rec := range records {
		if rec.Type == model.RecordTypeCNAME {
			cnameTarget = rec.Value
		}
		if qtype != dns.TypeANY && recordTypeToQtype(rec.Type) != qtype {
			continue
		}
		if rr := buildRR(qname, rec); rr != nil {
			answers = append(answers, rr)
		}
	}

	// If no direct answers matched and this domain is a CNAME, return the CNAME RR.
	if len(answers) == 0 && cnameTarget != "" && qtype != dns.TypeANY {
		for _, rec := range records {
			if rec.Type == model.RecordTypeCNAME {
				if rr := buildRR(qname, rec); rr != nil {
					answers = append(answers, rr)
				}
				break
			}
		}
	}

	return answers, cnameTarget
}

func recordTypeToQtype(rt model.RecordType) uint16 {
	switch rt {
	case model.RecordTypeA:
		return dns.TypeA
	case model.RecordTypeAAAA:
		return dns.TypeAAAA
	case model.RecordTypeCNAME:
		return dns.TypeCNAME
	case model.RecordTypeTXT:
		return dns.TypeTXT
	case model.RecordTypeMX:
		return dns.TypeMX
	case model.RecordTypeNS:
		return dns.TypeNS
	case model.RecordTypeSRV:
		return dns.TypeSRV
	case model.RecordTypePTR:
		return dns.TypePTR
	default:
		return dns.TypeNone
	}
}

func buildRR(fqdn string, rec model.DNSRecord) dns.RR {
	hdr := dns.RR_Header{
		Name:   fqdn,
		Rrtype: recordTypeToQtype(rec.Type),
		Class:  dns.ClassINET,
		Ttl:    rec.TTL,
	}

	switch rec.Type {
	case model.RecordTypeA:
		ip := net.ParseIP(rec.Value).To4()
		if ip == nil {
			return nil
		}
		return &dns.A{Hdr: hdr, A: ip}
	case model.RecordTypeAAAA:
		ip := net.ParseIP(rec.Value).To16()
		if ip == nil {
			return nil
		}
		return &dns.AAAA{Hdr: hdr, AAAA: ip}
	case model.RecordTypeCNAME:
		return &dns.CNAME{Hdr: hdr, Target: dns.Fqdn(rec.Value)}
	case model.RecordTypeTXT:
		return &dns.TXT{Hdr: hdr, Txt: model.SplitTXT(rec.Value)}
	case model.RecordTypeMX:
		mxTarget := "."
		if rec.Value != "." {
			mxTarget = dns.Fqdn(rec.Value)
		}
		return &dns.MX{Hdr: hdr, Preference: rec.Priority, Mx: mxTarget}
	case model.RecordTypeNS:
		return &dns.NS{Hdr: hdr, Ns: dns.Fqdn(rec.Value)}
	case model.RecordTypeSRV:
		srvTarget := "."
		if rec.Value != "." {
			srvTarget = dns.Fqdn(rec.Value)
		}
		return &dns.SRV{
			Hdr:      hdr,
			Priority: rec.Priority,
			Weight:   rec.Weight,
			Port:     rec.Port,
			Target:   srvTarget,
		}
	case model.RecordTypePTR:
		return &dns.PTR{Hdr: hdr, Ptr: dns.Fqdn(rec.Value)}
	default:
		return nil
	}
}

func formatLookupRecord(rr dns.RR) model.LookupRecord {
	hdr := rr.Header()
	val := strings.TrimPrefix(rr.String(), hdr.String())
	return model.LookupRecord{
		Name:  model.NormalizeDomainName(hdr.Name),
		Type:  dns.TypeToString[hdr.Rrtype],
		TTL:   hdr.Ttl,
		Value: strings.TrimSpace(val),
	}
}
