package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/3dev/dnsServer/model"
)

type mockDomainManager struct {
	mock.Mock
}

func (m *mockDomainManager) ListDomains(ctx context.Context, query string) ([]model.Domain, error) {
	args := m.Called(ctx, query)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).([]model.Domain), args.Error(1)
}

func (m *mockDomainManager) GetDomain(ctx context.Context, id string) (model.Domain, error) {
	args := m.Called(ctx, id)
	return args.Get(0).(model.Domain), args.Error(1)
}

func (m *mockDomainManager) CreateDomain(ctx context.Context, domain model.Domain) (model.Domain, error) {
	args := m.Called(ctx, domain)
	return args.Get(0).(model.Domain), args.Error(1)
}

func (m *mockDomainManager) UpdateDomain(ctx context.Context, id string, domain model.Domain) (model.Domain, error) {
	args := m.Called(ctx, id, domain)
	return args.Get(0).(model.Domain), args.Error(1)
}

func (m *mockDomainManager) DeleteDomain(ctx context.Context, id string) error {
	args := m.Called(ctx, id)
	return args.Error(0)
}

func (m *mockDomainManager) GetUpstreamSettings(ctx context.Context) (model.UpstreamSettings, error) {
	args := m.Called(ctx)
	return args.Get(0).(model.UpstreamSettings), args.Error(1)
}

func (m *mockDomainManager) UpdateUpstreamSettings(ctx context.Context, settings model.UpstreamSettings) (model.UpstreamSettings, error) {
	args := m.Called(ctx, settings)
	return args.Get(0).(model.UpstreamSettings), args.Error(1)
}

func (m *mockDomainManager) Lookup(ctx context.Context, name, recordType string) (model.LookupResponse, error) {
	args := m.Called(ctx, name, recordType)
	return args.Get(0).(model.LookupResponse), args.Error(1)
}

func newTestServer(t *testing.T, mgr DomainManager) *echo.Echo {
	t.Helper()
	e := echo.New()
	h := NewHandler(mgr, ":5353")
	require.NoError(t, h.RegisterRoutes(e, nil))
	return e
}

func TestHandler_Endpoints(t *testing.T) {
	t.Run("health", func(t *testing.T) {
		mgr := new(mockDomainManager)
		mgr.On("ListDomains", mock.Anything, "").Return([]model.Domain{{ID: "1"}}, nil).Once()
		mgr.On("GetUpstreamSettings", mock.Anything).Return(model.UpstreamSettings{Enabled: true, Address: "1.1.1.1:53"}, nil).Once()

		e := newTestServer(t, mgr)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
		assert.Equal(t, http.StatusOK, rec.Code)

		var out model.HealthResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		assert.Equal(t, "ok", out.Status)
		assert.Equal(t, 1, out.DomainsCount)
		assert.Equal(t, ":5353", out.DNSAddr)
		assert.True(t, out.UpstreamEnabled)
	})

	t.Run("health errors", func(t *testing.T) {
		mgr := new(mockDomainManager)
		mgr.On("ListDomains", mock.Anything, "").Return(nil, errors.New("boom")).Once()
		e := newTestServer(t, mgr)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
		assert.Equal(t, http.StatusInternalServerError, rec.Code)

		mgr2 := new(mockDomainManager)
		mgr2.On("ListDomains", mock.Anything, "").Return([]model.Domain{}, nil).Once()
		mgr2.On("GetUpstreamSettings", mock.Anything).Return(model.UpstreamSettings{}, errors.New("boom")).Once()
		e2 := newTestServer(t, mgr2)
		rec2 := httptest.NewRecorder()
		e2.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
		assert.Equal(t, http.StatusInternalServerError, rec2.Code)
	})

	t.Run("list domains", func(t *testing.T) {
		mgr := new(mockDomainManager)
		mgr.On("ListDomains", mock.Anything, "app").Return([]model.Domain{{ID: "1", Name: "app.local"}}, nil).Once()
		e := newTestServer(t, mgr)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/domains?q=app", nil))
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "app.local")
	})

	t.Run("get domain and 404", func(t *testing.T) {
		mgr := new(mockDomainManager)
		mgr.On("GetDomain", mock.Anything, "id1").Return(model.Domain{ID: "id1", Name: "app.local"}, nil).Once()
		mgr.On("GetDomain", mock.Anything, "missing").Return(model.Domain{}, model.ErrNotFound).Once()

		e := newTestServer(t, mgr)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/domains/id1", nil))
		assert.Equal(t, http.StatusOK, rec.Code)

		rec404 := httptest.NewRecorder()
		e.ServeHTTP(rec404, httptest.NewRequest(http.MethodGet, "/api/v1/domains/missing", nil))
		assert.Equal(t, http.StatusNotFound, rec404.Code)
	})

	t.Run("create domain statuses", func(t *testing.T) {
		mgr := new(mockDomainManager)
		mgr.On("CreateDomain", mock.Anything, mock.MatchedBy(func(d model.Domain) bool {
			return d.Name == "example.com" && len(d.Records) == 1 && d.Records[0].Host == "dl"
		})).Return(model.Domain{ID: "1", Name: "example.com", Records: []model.DNSRecord{{Host: "dl", Type: model.RecordTypeA, Value: "10.0.9.1"}}}, nil).Once()
		e := newTestServer(t, mgr)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/domains", bytes.NewBufferString(`{"name":"example.com","enabled":true,"records":[{"host":"dl","type":"A","value":"10.0.9.1","ttl":300}]}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusCreated, rec.Code)

		// Invalid JSON -> 400.
		badReq := httptest.NewRequest(http.MethodPost, "/api/v1/domains", bytes.NewBufferString(`{bad`))
		badReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		badRec := httptest.NewRecorder()
		e.ServeHTTP(badRec, badReq)
		assert.Equal(t, http.StatusBadRequest, badRec.Code)

		// Conflict -> 409.
		mgr.On("CreateDomain", mock.Anything, mock.AnythingOfType("model.Domain")).Return(model.Domain{}, model.ErrConflict).Once()
		cReq := httptest.NewRequest(http.MethodPost, "/api/v1/domains", bytes.NewBufferString(`{"name":"a.local"}`))
		cReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		cRec := httptest.NewRecorder()
		e.ServeHTTP(cRec, cReq)
		assert.Equal(t, http.StatusConflict, cRec.Code)
	})

	t.Run("update domain", func(t *testing.T) {
		mgr := new(mockDomainManager)
		mgr.On("UpdateDomain", mock.Anything, "id1", mock.MatchedBy(func(d model.Domain) bool {
			return d.Name == "example.com" && len(d.Records) == 1 && d.Records[0].Host == "dl"
		})).Return(model.Domain{ID: "id1", Name: "example.com"}, nil).Once()
		e := newTestServer(t, mgr)

		req := httptest.NewRequest(http.MethodPut, "/api/v1/domains/id1", bytes.NewBufferString(`{"name":"example.com","records":[{"host":"dl","type":"A","value":"10.0.9.2"}]}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)

		badReq := httptest.NewRequest(http.MethodPut, "/api/v1/domains/id1", bytes.NewBufferString(`{bad`))
		badReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		badRec := httptest.NewRecorder()
		e.ServeHTTP(badRec, badReq)
		assert.Equal(t, http.StatusBadRequest, badRec.Code)

		mgr.On("UpdateDomain", mock.Anything, "id1", mock.AnythingOfType("model.Domain")).Return(model.Domain{}, model.ErrValidation).Once()
		vReq := httptest.NewRequest(http.MethodPut, "/api/v1/domains/id1", bytes.NewBufferString(`{"name":"bad.."}`))
		vReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		vRec := httptest.NewRecorder()
		e.ServeHTTP(vRec, vReq)
		assert.Equal(t, http.StatusBadRequest, vRec.Code)
	})

	t.Run("delete domain", func(t *testing.T) {
		mgr := new(mockDomainManager)
		mgr.On("DeleteDomain", mock.Anything, "id1").Return(nil).Once()
		mgr.On("DeleteDomain", mock.Anything, "missing").Return(model.ErrNotFound).Once()
		e := newTestServer(t, mgr)

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/domains/id1", nil))
		assert.Equal(t, http.StatusNoContent, rec.Code)

		rec404 := httptest.NewRecorder()
		e.ServeHTTP(rec404, httptest.NewRequest(http.MethodDelete, "/api/v1/domains/missing", nil))
		assert.Equal(t, http.StatusNotFound, rec404.Code)
	})

	t.Run("upstream settings", func(t *testing.T) {
		mgr := new(mockDomainManager)
		mgr.On("GetUpstreamSettings", mock.Anything).Return(model.UpstreamSettings{Enabled: true, Address: "1.1.1.1:53"}, nil).Once()
		mgr.On("UpdateUpstreamSettings", mock.Anything, model.UpstreamSettings{Enabled: false, Address: ""}).
			Return(model.UpstreamSettings{Enabled: false, Address: ""}, nil).Once()
		e := newTestServer(t, mgr)

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/settings/upstream", nil))
		assert.Equal(t, http.StatusOK, rec.Code)

		putReq := httptest.NewRequest(http.MethodPut, "/api/v1/settings/upstream", bytes.NewBufferString(`{"enabled":false,"address":""}`))
		putReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		putRec := httptest.NewRecorder()
		e.ServeHTTP(putRec, putReq)
		assert.Equal(t, http.StatusOK, putRec.Code)

		badReq := httptest.NewRequest(http.MethodPut, "/api/v1/settings/upstream", bytes.NewBufferString(`{bad`))
		badReq.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		badRec := httptest.NewRecorder()
		e.ServeHTTP(badRec, badReq)
		assert.Equal(t, http.StatusBadRequest, badRec.Code)
	})

	t.Run("lookup", func(t *testing.T) {
		mgr := new(mockDomainManager)
		mgr.On("Lookup", mock.Anything, "app.local", "A").Return(model.LookupResponse{
			QueryName:     "app.local",
			QueryType:     "A",
			Rcode:         "NOERROR",
			Authoritative: true,
			Answers:       []model.LookupRecord{{Name: "app.local", Type: "A", TTL: 300, Value: "127.0.0.1"}},
		}, nil).Once()
		mgr.On("Lookup", mock.Anything, "", "A").Return(model.LookupResponse{}, model.ErrValidation).Once()

		e := newTestServer(t, mgr)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/lookup?name=app.local&type=A", nil))
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "127.0.0.1")

		badRec := httptest.NewRecorder()
		e.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, "/api/v1/lookup", nil))
		assert.Equal(t, http.StatusBadRequest, badRec.Code)
	})
}

func TestHandler_EmbeddedWebAssets(t *testing.T) {
	e := newTestServer(t, new(mockDomainManager))

	for _, tc := range []struct {
		path     string
		contains string
	}{
		{path: "/", contains: "Local DNS Manager"},
		{path: "/", contains: "theme-toggle-btn"},
		{path: "/styles.css", contains: "color-scheme: light dark"},
		{path: "/styles.css", contains: `meta[name="color-scheme"][content="dark"]`},
		{path: "/app.js", contains: "/api/v1/domains"},
		{path: "/app.js", contains: "color-scheme"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Contains(t, rec.Body.String(), tc.contains)
		})
	}
}
