package model

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxTTLSeconds is the maximum allowed TTL (7 days).
	MaxTTLSeconds uint32 = 604800
	// MaxTXTChunkLen is the maximum length of a single DNS TXT character-string.
	MaxTXTChunkLen = 255
)

var (
	// ErrNotFound indicates a requested domain was not found.
	ErrNotFound = errors.New("domain not found")
	// ErrConflict indicates a domain with the same normalized name already exists.
	ErrConflict = errors.New("domain already exists")
	// ErrValidation indicates invalid domain, record, or settings input.
	ErrValidation = errors.New("validation error")
)

// RecordType represents a supported DNS resource record type.
type RecordType string

const (
	RecordTypeA     RecordType = "A"
	RecordTypeAAAA  RecordType = "AAAA"
	RecordTypeCNAME RecordType = "CNAME"
	RecordTypeTXT   RecordType = "TXT"
	RecordTypeMX    RecordType = "MX"
	RecordTypeNS    RecordType = "NS"
	RecordTypeSRV   RecordType = "SRV"
	RecordTypePTR   RecordType = "PTR"
)

var supportedRecordTypes = []RecordType{
	RecordTypeA,
	RecordTypeAAAA,
	RecordTypeCNAME,
	RecordTypeTXT,
	RecordTypeMX,
	RecordTypeNS,
	RecordTypeSRV,
	RecordTypePTR,
}

// ValidRecordTypes returns a copy of all supported DNS record types.
func ValidRecordTypes() []RecordType {
	out := make([]RecordType, len(supportedRecordTypes))
	copy(out, supportedRecordTypes)
	return out
}

// IsValid reports whether the record type is supported.
func (t RecordType) IsValid() bool {
	switch t {
	case RecordTypeA, RecordTypeAAAA, RecordTypeCNAME, RecordTypeTXT,
		RecordTypeMX, RecordTypeNS, RecordTypeSRV, RecordTypePTR:
		return true
	default:
		return false
	}
}

// DNSRecord represents a single DNS record configured under a domain zone.
type DNSRecord struct {
	ID       string     `json:"id"`
	Host     string     `json:"host,omitempty"`
	Type     RecordType `json:"type"`
	Value    string     `json:"value"`
	TTL      uint32     `json:"ttl"`
	Priority uint16     `json:"priority,omitempty"`
	Weight   uint16     `json:"weight,omitempty"`
	Port     uint16     `json:"port,omitempty"`
}

// Domain represents a configured domain name and its DNS records.
type Domain struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Enabled   bool        `json:"enabled"`
	Notes     string      `json:"notes,omitempty"`
	Records   []DNSRecord `json:"records"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
}

// UpstreamSettings configures forwarding for unknown domains.
type UpstreamSettings struct {
	Enabled bool   `json:"enabled"`
	Address string `json:"address"`
}

// StoreData represents the JSON persistence schema.
type StoreData struct {
	Domains  []Domain          `json:"domains"`
	Upstream *UpstreamSettings `json:"upstream,omitempty"`
}

// LookupRecord is a flattened DNS answer returned by the lookup API.
type LookupRecord struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	TTL   uint32 `json:"ttl"`
	Value string `json:"value"`
}

// LookupResponse represents the result of a live DNS lookup test.
type LookupResponse struct {
	QueryName     string         `json:"query_name"`
	QueryType     string         `json:"query_type"`
	Rcode         string         `json:"rcode"`
	Authoritative bool           `json:"authoritative"`
	Forwarded     bool           `json:"forwarded"`
	Answers       []LookupRecord `json:"answers"`
}

// HealthResponse describes the running server status.
type HealthResponse struct {
	Status          string `json:"status"`
	DNSAddr         string `json:"dns_addr"`
	DomainsCount    int    `json:"domains_count"`
	UpstreamEnabled bool   `json:"upstream_enabled"`
	UpstreamAddr    string `json:"upstream_addr"`
}

// NewID generates a random 16-hex-character identifier.
func NewID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// NormalizeDomainName trims whitespace, lowercases, and strips trailing dots.
func NormalizeDomainName(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	return strings.TrimRight(n, ".")
}

// NormalizeRecordHost normalizes a record's host relative to its zone domainName.
// Blank or "@" represents the zone apex ("@"). If the user supplies the full FQDN
// (e.g. "dl.example.com" inside "example.com"), the zone suffix is stripped.
func NormalizeRecordHost(host, domainName string) string {
	zone := NormalizeDomainName(domainName)
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "@" {
		return "@"
	}
	h = strings.TrimRight(h, ".")
	if h == "" {
		return "@"
	}
	if zone != "" {
		if h == zone {
			return "@"
		}
		suffix := "." + zone
		if strings.HasSuffix(h, suffix) {
			rel := strings.TrimSuffix(h, suffix)
			if rel == "" {
				return "@"
			}
			return rel
		}
	}
	return h
}

// ValidateRecordHost validates a normalized record host relative to domainName.
func ValidateRecordHost(host, domainName string) error {
	if host == "@" || host == "*" {
		if domainName != "" && len(host)+1+len(domainName) > 253 && host != "@" {
			return fmt.Errorf("%w: resolved domain name exceeds 253 characters", ErrValidation)
		}
		return nil
	}
	if err := ValidateDomainName(host, true); err != nil {
		return fmt.Errorf("%w: invalid host %q: %v", ErrValidation, host, err)
	}
	if domainName != "" && len(host)+1+len(domainName) > 253 {
		return fmt.Errorf("%w: resolved name %q exceeds 253 characters", ErrValidation, host+"."+domainName)
	}
	return nil
}

// RecordFQDN returns the fully normalized domain name for a record host inside a zone.
func RecordFQDN(host, domainName string) string {
	zone := NormalizeDomainName(domainName)
	h := NormalizeRecordHost(host, zone)
	if h == "@" {
		return zone
	}
	if zone == "" {
		return h
	}
	return h + "." + zone
}

// ValidateDomainName validates a DNS name with optional single leading wildcard (*.).
// Underscores are allowed in labels to support SRV/TXT records (e.g. _http._tcp.example.local).
func ValidateDomainName(name string, allowWildcard bool) error {
	if name == "" {
		return fmt.Errorf("%w: domain name is required", ErrValidation)
	}
	if len(name) > 253 {
		return fmt.Errorf("%w: domain name exceeds 253 characters", ErrValidation)
	}

	labels := strings.Split(name, ".")
	for i, label := range labels {
		if label == "" {
			return fmt.Errorf("%w: domain name contains empty label", ErrValidation)
		}
		if label == "*" {
			if !allowWildcard || i != 0 || len(labels) < 2 {
				return fmt.Errorf("%w: wildcard '*' is only allowed as the leading label (e.g. *.example.local)", ErrValidation)
			}
			continue
		}
		if strings.Contains(label, "*") {
			return fmt.Errorf("%w: invalid wildcard label %q", ErrValidation, label)
		}
		if len(label) > 63 {
			return fmt.Errorf("%w: label %q exceeds 63 characters", ErrValidation, label)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("%w: label %q cannot start or end with '-'", ErrValidation, label)
		}
		for _, ch := range label {
			isAlphaNum := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
			if !isAlphaNum && ch != '-' && ch != '_' {
				return fmt.Errorf("%w: label %q contains invalid character %q", ErrValidation, label, ch)
			}
		}
	}
	return nil
}

// ValidateRecord normalizes and validates a single DNS record.
func ValidateRecord(rec *DNSRecord, defaultTTL uint32) error {
	rec.Type = RecordType(strings.ToUpper(strings.TrimSpace(string(rec.Type))))
	if !rec.Type.IsValid() {
		return fmt.Errorf("%w: unsupported record type %q", ErrValidation, rec.Type)
	}
	rec.Value = strings.TrimSpace(rec.Value)

	if rec.TTL == 0 {
		if defaultTTL == 0 {
			defaultTTL = 300
		}
		rec.TTL = defaultTTL
	}
	if rec.TTL > MaxTTLSeconds {
		return fmt.Errorf("%w: TTL %d exceeds maximum %d seconds", ErrValidation, rec.TTL, MaxTTLSeconds)
	}

	switch rec.Type {
	case RecordTypeA:
		addr, err := netip.ParseAddr(rec.Value)
		if err != nil || !addr.Is4() {
			return fmt.Errorf("%w: invalid IPv4 address %q for A record", ErrValidation, rec.Value)
		}
		rec.Value = addr.String()

	case RecordTypeAAAA:
		addr, err := netip.ParseAddr(rec.Value)
		if err != nil || !addr.Is6() || addr.Is4In6() {
			return fmt.Errorf("%w: invalid IPv6 address %q for AAAA record", ErrValidation, rec.Value)
		}
		rec.Value = addr.String()

	case RecordTypeCNAME, RecordTypeNS, RecordTypePTR:
		target := NormalizeDomainName(rec.Value)
		if err := ValidateDomainName(target, false); err != nil {
			return fmt.Errorf("%w: invalid %s target %q", ErrValidation, rec.Type, rec.Value)
		}
		rec.Value = target

	case RecordTypeMX:
		if rec.Value == "." {
			return nil
		}
		target := NormalizeDomainName(rec.Value)
		if err := ValidateDomainName(target, false); err != nil {
			return fmt.Errorf("%w: invalid MX target %q", ErrValidation, rec.Value)
		}
		rec.Value = target

	case RecordTypeSRV:
		if rec.Value == "." {
			return nil
		}
		target := NormalizeDomainName(rec.Value)
		if err := ValidateDomainName(target, false); err != nil {
			return fmt.Errorf("%w: invalid SRV target %q", ErrValidation, rec.Value)
		}
		rec.Value = target

	case RecordTypeTXT:
		if rec.Value == "" {
			return fmt.Errorf("%w: TXT record value cannot be empty", ErrValidation)
		}
	}

	return nil
}

// ValidateDomain normalizes and validates a domain zone and all its records.
func ValidateDomain(d *Domain, defaultTTL uint32) error {
	d.Name = NormalizeDomainName(d.Name)
	if strings.Contains(d.Name, "*") {
		return fmt.Errorf("%w: zone name cannot contain wildcards; add a record with host '*' instead", ErrValidation)
	}
	if err := ValidateDomainName(d.Name, false); err != nil {
		return err
	}
	d.Notes = strings.TrimSpace(d.Notes)

	totalByHost := make(map[string]int)
	cnameByHost := make(map[string]int)

	for i := range d.Records {
		d.Records[i].Host = NormalizeRecordHost(d.Records[i].Host, d.Name)
		if err := ValidateRecordHost(d.Records[i].Host, d.Name); err != nil {
			return fmt.Errorf("record %d (%s): %w", i+1, d.Records[i].Type, err)
		}
		if err := ValidateRecord(&d.Records[i], defaultTTL); err != nil {
			return fmt.Errorf("record %d (%s): %w", i+1, d.Records[i].Type, err)
		}
		if d.Records[i].ID == "" {
			d.Records[i].ID = NewID()
		}
		host := d.Records[i].Host
		totalByHost[host]++
		if d.Records[i].Type == RecordTypeCNAME {
			cnameByHost[host]++
		}
	}

	for host, cnames := range cnameByHost {
		if cnames > 1 {
			return fmt.Errorf("%w: only one CNAME record is allowed for host %q", ErrValidation, host)
		}
		if cnames == 1 && totalByHost[host] > 1 {
			return fmt.Errorf("%w: CNAME record cannot coexist with other records for host %q", ErrValidation, host)
		}
	}

	return nil
}

// ValidateUpstream validates upstream DNS forwarding configuration.
func ValidateUpstream(u UpstreamSettings) error {
	if !u.Enabled {
		return nil
	}
	addr := strings.TrimSpace(u.Address)
	if addr == "" {
		return fmt.Errorf("%w: upstream DNS address is required when forwarding is enabled", ErrValidation)
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%w: upstream address must be host:port (e.g. 1.1.1.1:53)", ErrValidation)
	}
	if strings.TrimSpace(host) == "" {
		return fmt.Errorf("%w: upstream host cannot be empty", ErrValidation)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("%w: upstream port must be between 1 and 65535", ErrValidation)
	}
	return nil
}

// SplitTXT divides a TXT string into chunks of at most MaxTXTChunkLen bytes.
func SplitTXT(s string) []string {
	if len(s) == 0 {
		return []string{""}
	}
	var chunks []string
	for len(s) > MaxTXTChunkLen {
		chunks = append(chunks, s[:MaxTXTChunkLen])
		s = s[MaxTXTChunkLen:]
	}
	chunks = append(chunks, s)
	return chunks
}

// CloneDomain returns a deep copy of a Domain so callers cannot mutate store state.
func CloneDomain(d Domain) Domain {
	out := d
	if d.Records != nil {
		out.Records = make([]DNSRecord, len(d.Records))
		copy(out.Records, d.Records)
	} else {
		out.Records = []DNSRecord{}
	}
	return out
}
