package db

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/3dev/dnsServer/model"
)

func TestNewJSONFileStore_ErrorsAndEmpty(t *testing.T) {
	_, err := NewJSONFileStore("")
	require.Error(t, err)

	tmpDir := t.TempDir()
	emptyPath := filepath.Join(tmpDir, "empty.json")
	require.NoError(t, os.WriteFile(emptyPath, nil, 0o600))
	store, err := NewJSONFileStore(emptyPath)
	require.NoError(t, err)
	domains, err := store.ListDomains(context.Background())
	require.NoError(t, err)
	assert.Empty(t, domains)

	corruptPath := filepath.Join(tmpDir, "corrupt.json")
	require.NoError(t, os.WriteFile(corruptPath, []byte("{not-json"), 0o600))
	_, err = NewJSONFileStore(corruptPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse store file")

	// Passing a directory as store path causes a read error.
	_, err = NewJSONFileStore(tmpDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read store file")
}

func TestJSONFileStore_CRUDAndReload(t *testing.T) {
	ctx := context.Background()
	storePath := filepath.Join(t.TempDir(), "nested", "records.json")
	store, err := NewJSONFileStore(storePath)
	require.NoError(t, err)

	now := time.Now().UTC().Truncate(time.Second)
	d1 := model.Domain{
		ID:        "id-1",
		Name:      "b.local",
		Enabled:   true,
		Records:   []model.DNSRecord{{ID: "r1", Type: model.RecordTypeA, Value: "10.0.0.2", TTL: 300}},
		CreatedAt: now,
		UpdatedAt: now,
	}
	d2 := model.Domain{
		ID:        "id-2",
		Name:      "a.local",
		Enabled:   true,
		Records:   []model.DNSRecord{{ID: "r2", Type: model.RecordTypeTXT, Value: "ok", TTL: 60}},
		CreatedAt: now,
		UpdatedAt: now,
	}

	created1, err := store.CreateDomain(ctx, d1)
	require.NoError(t, err)
	assert.Equal(t, "b.local", created1.Name)
	// Mutating returned copy must not affect stored state.
	created1.Records[0].Value = "mutated"

	_, err = store.CreateDomain(ctx, d2)
	require.NoError(t, err)

	// Duplicate name conflicts.
	_, err = store.CreateDomain(ctx, model.Domain{ID: "id-3", Name: "b.local"})
	require.ErrorIs(t, err, model.ErrConflict)

	list, err := store.ListDomains(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "a.local", list[0].Name)
	assert.Equal(t, "b.local", list[1].Name)
	assert.Equal(t, "10.0.0.2", list[1].Records[0].Value)

	got, err := store.GetDomainByID(ctx, "id-1")
	require.NoError(t, err)
	assert.Equal(t, "b.local", got.Name)

	_, err = store.GetDomainByID(ctx, "missing")
	require.ErrorIs(t, err, model.ErrNotFound)

	byName, ok := store.GetDomainByName(ctx, "b.local")
	require.True(t, ok)
	assert.Equal(t, "id-1", byName.ID)
	_, ok = store.GetDomainByName(ctx, "missing.local")
	assert.False(t, ok)

	// Update rename & conflict.
	d1.Name = "a.local"
	_, err = store.UpdateDomain(ctx, d1)
	require.ErrorIs(t, err, model.ErrConflict)

	_, err = store.UpdateDomain(ctx, model.Domain{ID: "missing", Name: "x.local"})
	require.ErrorIs(t, err, model.ErrNotFound)

	d1.Name = "c.local"
	d1.Records[0].Value = "10.0.0.3"
	updated, err := store.UpdateDomain(ctx, d1)
	require.NoError(t, err)
	assert.Equal(t, "c.local", updated.Name)
	_, ok = store.GetDomainByName(ctx, "b.local")
	assert.False(t, ok)
	_, ok = store.GetDomainByName(ctx, "c.local")
	assert.True(t, ok)

	// Save upstream settings.
	up, err := store.GetUpstream(ctx)
	require.NoError(t, err)
	assert.Nil(t, up)

	require.NoError(t, store.SaveUpstream(ctx, model.UpstreamSettings{Enabled: true, Address: "9.9.9.9:53"}))

	// Reload in a brand new store instance.
	reloaded, err := NewJSONFileStore(storePath)
	require.NoError(t, err)
	reloadedDomains, err := reloaded.ListDomains(ctx)
	require.NoError(t, err)
	require.Len(t, reloadedDomains, 2)
	assert.Equal(t, "10.0.0.3", reloadedDomains[1].Records[0].Value)

	reloadedUp, err := reloaded.GetUpstream(ctx)
	require.NoError(t, err)
	require.NotNil(t, reloadedUp)
	assert.Equal(t, "9.9.9.9:53", reloadedUp.Address)

	// Delete & missing delete.
	require.NoError(t, reloaded.DeleteDomain(ctx, "id-2"))
	require.ErrorIs(t, reloaded.DeleteDomain(ctx, "id-2"), model.ErrNotFound)

	finalList, err := reloaded.ListDomains(ctx)
	require.NoError(t, err)
	require.Len(t, finalList, 1)
	assert.Equal(t, "c.local", finalList[0].Name)
}

func TestJSONFileStore_PersistFailureRollsBack(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	// Make storePath point to an existing directory so os.Rename fails.
	badPath := filepath.Join(tmpDir, "dir-target")
	require.NoError(t, os.Mkdir(badPath, 0o750))

	store := &JSONFileStore{
		path:          badPath,
		domainsByID:   make(map[string]model.Domain),
		domainsByName: make(map[string]string),
	}

	_, err := store.CreateDomain(ctx, model.Domain{ID: "id-1", Name: "fail.local"})
	require.Error(t, err)
	_, ok := store.GetDomainByName(ctx, "fail.local")
	assert.False(t, ok)

	// Pre-populate state to verify Update, Delete, SaveUpstream rollback on failure.
	store.domainsByID["id-2"] = model.Domain{ID: "id-2", Name: "orig.local"}
	store.domainsByName["orig.local"] = "id-2"

	_, err = store.UpdateDomain(ctx, model.Domain{ID: "id-2", Name: "renamed.local"})
	require.Error(t, err)
	_, ok = store.GetDomainByName(ctx, "orig.local")
	assert.True(t, ok)
	_, ok = store.GetDomainByName(ctx, "renamed.local")
	assert.False(t, ok)

	err = store.DeleteDomain(ctx, "id-2")
	require.Error(t, err)
	_, ok = store.GetDomainByName(ctx, "orig.local")
	assert.True(t, ok)

	err = store.SaveUpstream(ctx, model.UpstreamSettings{Enabled: true, Address: "1.1.1.1:53"})
	require.Error(t, err)
	up, err := store.GetUpstream(ctx)
	require.NoError(t, err)
	assert.Nil(t, up)
}

func TestJSONFileStore_CanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	store, err := NewJSONFileStore(filepath.Join(t.TempDir(), "records.json"))
	require.NoError(t, err)

	_, err = store.ListDomains(ctx)
	require.ErrorIs(t, err, context.Canceled)
	_, err = store.GetDomainByID(ctx, "id")
	require.ErrorIs(t, err, context.Canceled)
	_, err = store.CreateDomain(ctx, model.Domain{})
	require.ErrorIs(t, err, context.Canceled)
	_, err = store.UpdateDomain(ctx, model.Domain{})
	require.ErrorIs(t, err, context.Canceled)
	err = store.DeleteDomain(ctx, "id")
	require.ErrorIs(t, err, context.Canceled)
	_, err = store.GetUpstream(ctx)
	require.ErrorIs(t, err, context.Canceled)
	err = store.SaveUpstream(ctx, model.UpstreamSettings{})
	require.ErrorIs(t, err, context.Canceled)
}

func TestJSONFileStore_FQDNIndexAndNonTerminals(t *testing.T) {
	ctx := context.Background()
	storePath := filepath.Join(t.TempDir(), "records.json")
	store, err := NewJSONFileStore(storePath)
	require.NoError(t, err)

	_, err = store.CreateDomain(ctx, model.Domain{
		ID:      "z1",
		Name:    "example.com",
		Enabled: true,
		Records: []model.DNSRecord{
			{ID: "r1", Host: "@", Type: model.RecordTypeA, Value: "10.0.0.1", TTL: 300},
			{ID: "r2", Host: "dl", Type: model.RecordTypeA, Value: "10.0.9.1", TTL: 300},
			{ID: "r3", Host: "api.dev", Type: model.RecordTypeA, Value: "10.0.1.1", TTL: 300},
			{ID: "r4", Host: "*", Type: model.RecordTypeA, Value: "10.0.0.99", TTL: 300},
			{ID: "r5", Host: "*.staging", Type: model.RecordTypeA, Value: "10.0.2.99", TTL: 300},
		},
	})
	require.NoError(t, err)

	// Sub-zone overrides parent zone for shared FQDN.
	_, err = store.CreateDomain(ctx, model.Domain{
		ID:      "z2",
		Name:    "dl.example.com",
		Enabled: true,
		Records: []model.DNSRecord{
			{ID: "r6", Host: "@", Type: model.RecordTypeA, Value: "10.9.9.9", TTL: 60},
		},
	})
	require.NoError(t, err)

	// Disabled domain must not enter index.
	_, err = store.CreateDomain(ctx, model.Domain{
		ID:      "z3",
		Name:    "disabled.local",
		Enabled: false,
		Records: []model.DNSRecord{
			{ID: "r7", Host: "@", Type: model.RecordTypeA, Value: "10.8.8.8", TTL: 60},
		},
	})
	require.NoError(t, err)

	recs, ok := store.LookupRecordsByFQDN(ctx, "example.com")
	require.True(t, ok)
	assert.Equal(t, "10.0.0.1", recs[0].Value)
	recs[0].Value = "mutated"
	recs2, _ := store.LookupRecordsByFQDN(ctx, "example.com")
	assert.Equal(t, "10.0.0.1", recs2[0].Value)

	// Sub-zone won.
	dlRecs, ok := store.LookupRecordsByFQDN(ctx, "dl.example.com")
	require.True(t, ok)
	assert.Equal(t, "10.9.9.9", dlRecs[0].Value)

	_, ok = store.LookupRecordsByFQDN(ctx, "*.example.com")
	assert.True(t, ok)
	_, ok = store.LookupRecordsByFQDN(ctx, "*.staging.example.com")
	assert.True(t, ok)
	_, ok = store.LookupRecordsByFQDN(ctx, "disabled.local")
	assert.False(t, ok)

	// Empty non-terminals exist for dev.example.com and staging.example.com, not for example.com or api.dev.example.com.
	assert.True(t, store.IsEmptyNonTerminal(ctx, "dev.example.com"))
	assert.True(t, store.IsEmptyNonTerminal(ctx, "staging.example.com"))
	assert.False(t, store.IsEmptyNonTerminal(ctx, "example.com"))
	assert.False(t, store.IsEmptyNonTerminal(ctx, "api.dev.example.com"))

	// Delete sub-zone restores parent zone's dl.example.com record.
	require.NoError(t, store.DeleteDomain(ctx, "z2"))
	dlAfter, ok := store.LookupRecordsByFQDN(ctx, "dl.example.com")
	require.True(t, ok)
	assert.Equal(t, "10.0.9.1", dlAfter[0].Value)

	// Reload from disk preserves index and normalizes legacy empty host to "@".
	reloaded, err := NewJSONFileStore(storePath)
	require.NoError(t, err)
	assert.True(t, reloaded.IsEmptyNonTerminal(ctx, "dev.example.com"))
	_, ok = reloaded.LookupRecordsByFQDN(ctx, "dl.example.com")
	assert.True(t, ok)
}

func TestJSONFileStore_ConcurrentAccess(t *testing.T) {
	ctx := context.Background()
	store, err := NewJSONFileStore(filepath.Join(t.TempDir(), "records.json"))
	require.NoError(t, err)

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(2)
		id := model.NewID()
		name := "host-" + id + ".local"
		go func() {
			defer wg.Done()
			_, _ = store.CreateDomain(ctx, model.Domain{ID: id, Name: name, Enabled: true})
		}()
		go func() {
			defer wg.Done()
			_, _ = store.ListDomains(ctx)
			_, _ = store.GetDomainByName(ctx, name)
		}()
	}
	wg.Wait()
}
