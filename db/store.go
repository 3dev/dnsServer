package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/3dev/dnsServer/model"
)

// JSONFileStore persists DNS domains and upstream settings in a local JSON file
// with atomic temp-file writes and derived in-memory FQDN indexes for fast DNS lookups.
type JSONFileStore struct {
	path          string
	mu            sync.RWMutex
	domainsByID   map[string]model.Domain
	domainsByName map[string]string
	recordsByFQDN map[string][]model.DNSRecord
	nonTerminals  map[string]struct{}
	upstream      *model.UpstreamSettings
}

// NewJSONFileStore opens or initializes a JSONFileStore at path.
func NewJSONFileStore(path string) (*JSONFileStore, error) {
	if path == "" {
		return nil, fmt.Errorf("store path is required")
	}
	s := &JSONFileStore{
		path:          path,
		domainsByID:   make(map[string]model.Domain),
		domainsByName: make(map[string]string),
		recordsByFQDN: make(map[string][]model.DNSRecord),
		nonTerminals:  make(map[string]struct{}),
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *JSONFileStore) load() error {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read store file %q: %w", s.path, err)
	}
	if len(raw) == 0 {
		return nil
	}

	var data model.StoreData
	if err := json.Unmarshal(raw, &data); err != nil {
		return fmt.Errorf("parse store file %q: %w", s.path, err)
	}

	for _, d := range data.Domains {
		norm := model.NormalizeDomainName(d.Name)
		d.Name = norm
		for i := range d.Records {
			d.Records[i].Host = model.NormalizeRecordHost(d.Records[i].Host, norm)
		}
		cloned := model.CloneDomain(d)
		s.domainsByID[cloned.ID] = cloned
		s.domainsByName[norm] = cloned.ID
	}
	if data.Upstream != nil {
		u := *data.Upstream
		s.upstream = &u
	}
	s.rebuildIndexLocked()
	return nil
}

// rebuildIndexLocked builds recordsByFQDN and RFC 4592 empty non-terminal indexes
// across all enabled domains. More specific sub-zones override parent zones when
// both define records for the same FQDN.
func (s *JSONFileStore) rebuildIndexLocked() {
	enabled := make([]model.Domain, 0, len(s.domainsByID))
	for _, d := range s.domainsByID {
		if d.Enabled {
			enabled = append(enabled, d)
		}
	}
	sort.Slice(enabled, func(i, j int) bool {
		if len(enabled[i].Name) != len(enabled[j].Name) {
			return len(enabled[i].Name) < len(enabled[j].Name)
		}
		return enabled[i].Name < enabled[j].Name
	})

	recordsByFQDN := make(map[string][]model.DNSRecord)
	nonTerminals := make(map[string]struct{})

	for _, d := range enabled {
		zoneRecords := make(map[string][]model.DNSRecord)
		for _, rec := range d.Records {
			fqdn := model.RecordFQDN(rec.Host, d.Name)
			zoneRecords[fqdn] = append(zoneRecords[fqdn], rec)
		}
		for fqdn, recs := range zoneRecords {
			recordsByFQDN[fqdn] = recs
			// Track intermediate labels strictly between fqdn and zone apex as non-terminals.
			curr := fqdn
			for {
				idx := strings.IndexByte(curr, '.')
				if idx < 0 {
					break
				}
				curr = curr[idx+1:]
				if curr == d.Name || !strings.HasSuffix(curr, "."+d.Name) {
					break
				}
				nonTerminals[curr] = struct{}{}
			}
		}
	}

	for fqdn := range recordsByFQDN {
		delete(nonTerminals, fqdn)
	}

	s.recordsByFQDN = recordsByFQDN
	s.nonTerminals = nonTerminals
}

func (s *JSONFileStore) persistLocked() error {
	domains := s.sortedDomainsLocked()
	var up *model.UpstreamSettings
	if s.upstream != nil {
		u := *s.upstream
		up = &u
	}
	payload, err := json.MarshalIndent(model.StoreData{
		Domains:  domains,
		Upstream: up,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal store data: %w", err)
	}

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create store directory %q: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".records-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp store file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp store file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp store file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp store file: %w", err)
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		return fmt.Errorf("replace store file %q: %w", s.path, err)
	}
	cleanup = false
	return nil
}

func (s *JSONFileStore) sortedDomainsLocked() []model.Domain {
	out := make([]model.Domain, 0, len(s.domainsByID))
	for _, d := range s.domainsByID {
		out = append(out, model.CloneDomain(d))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

// ListDomains returns all domains sorted ascending by Name.
func (s *JSONFileStore) ListDomains(ctx context.Context) ([]model.Domain, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sortedDomainsLocked(), nil
}

// GetDomainByID fetches a domain by its unique ID.
func (s *JSONFileStore) GetDomainByID(ctx context.Context, id string) (model.Domain, error) {
	if err := ctx.Err(); err != nil {
		return model.Domain{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.domainsByID[id]
	if !ok {
		return model.Domain{}, fmt.Errorf("%w: %s", model.ErrNotFound, id)
	}
	return model.CloneDomain(d), nil
}

// GetDomainByName performs an O(1) read-locked lookup by normalized domain name.
func (s *JSONFileStore) GetDomainByName(_ context.Context, normalizedName string) (model.Domain, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.domainsByName[normalizedName]
	if !ok {
		return model.Domain{}, false
	}
	d, ok := s.domainsByID[id]
	if !ok {
		return model.Domain{}, false
	}
	return model.CloneDomain(d), true
}

// LookupRecordsByFQDN returns a copy of all enabled records matching normalizedFQDN.
func (s *JSONFileStore) LookupRecordsByFQDN(_ context.Context, normalizedFQDN string) ([]model.DNSRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	recs, ok := s.recordsByFQDN[normalizedFQDN]
	if !ok || len(recs) == 0 {
		return nil, false
	}
	out := make([]model.DNSRecord, len(recs))
	copy(out, recs)
	return out, true
}

// IsEmptyNonTerminal reports whether normalizedFQDN is an RFC 4592 empty non-terminal
// (an ancestor of an existing record without direct records of its own).
func (s *JSONFileStore) IsEmptyNonTerminal(_ context.Context, normalizedFQDN string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.nonTerminals[normalizedFQDN]
	return ok
}

// CreateDomain inserts a new domain and persists it atomically.
func (s *JSONFileStore) CreateDomain(ctx context.Context, domain model.Domain) (model.Domain, error) {
	if err := ctx.Err(); err != nil {
		return model.Domain{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.domainsByName[domain.Name]; exists {
		return model.Domain{}, fmt.Errorf("%w: %s", model.ErrConflict, domain.Name)
	}

	cloned := model.CloneDomain(domain)
	s.domainsByID[cloned.ID] = cloned
	s.domainsByName[cloned.Name] = cloned.ID

	if err := s.persistLocked(); err != nil {
		delete(s.domainsByID, cloned.ID)
		delete(s.domainsByName, cloned.Name)
		return model.Domain{}, fmt.Errorf("persist new domain %q: %w", cloned.Name, err)
	}
	s.rebuildIndexLocked()
	return model.CloneDomain(cloned), nil
}

// UpdateDomain replaces an existing domain and persists it atomically.
func (s *JSONFileStore) UpdateDomain(ctx context.Context, domain model.Domain) (model.Domain, error) {
	if err := ctx.Err(); err != nil {
		return model.Domain{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	prev, exists := s.domainsByID[domain.ID]
	if !exists {
		return model.Domain{}, fmt.Errorf("%w: %s", model.ErrNotFound, domain.ID)
	}
	if otherID, nameTaken := s.domainsByName[domain.Name]; nameTaken && otherID != domain.ID {
		return model.Domain{}, fmt.Errorf("%w: %s", model.ErrConflict, domain.Name)
	}

	cloned := model.CloneDomain(domain)
	if prev.Name != cloned.Name {
		delete(s.domainsByName, prev.Name)
	}
	s.domainsByID[cloned.ID] = cloned
	s.domainsByName[cloned.Name] = cloned.ID

	if err := s.persistLocked(); err != nil {
		s.domainsByID[prev.ID] = prev
		if prev.Name != cloned.Name {
			delete(s.domainsByName, cloned.Name)
		}
		s.domainsByName[prev.Name] = prev.ID
		return model.Domain{}, fmt.Errorf("persist updated domain %q: %w", cloned.Name, err)
	}
	s.rebuildIndexLocked()
	return model.CloneDomain(cloned), nil
}

// DeleteDomain removes a domain by ID and persists the change atomically.
func (s *JSONFileStore) DeleteDomain(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	prev, exists := s.domainsByID[id]
	if !exists {
		return fmt.Errorf("%w: %s", model.ErrNotFound, id)
	}

	delete(s.domainsByID, id)
	delete(s.domainsByName, prev.Name)

	if err := s.persistLocked(); err != nil {
		s.domainsByID[id] = prev
		s.domainsByName[prev.Name] = id
		return fmt.Errorf("persist deleted domain %q: %w", prev.Name, err)
	}
	s.rebuildIndexLocked()
	return nil
}

// GetUpstream returns the persisted upstream settings override, or nil if unset.
func (s *JSONFileStore) GetUpstream(ctx context.Context) (*model.UpstreamSettings, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.upstream == nil {
		return nil, nil
	}
	u := *s.upstream
	return &u, nil
}

// SaveUpstream persists upstream settings atomically.
func (s *JSONFileStore) SaveUpstream(ctx context.Context, settings model.UpstreamSettings) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	prev := s.upstream
	u := settings
	s.upstream = &u

	if err := s.persistLocked(); err != nil {
		s.upstream = prev
		return fmt.Errorf("persist upstream settings: %w", err)
	}
	return nil
}
