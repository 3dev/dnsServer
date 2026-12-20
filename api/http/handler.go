package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/3dev/dnsServer/model"
)

// DomainManager defines the service operations required by the HTTP handlers.
type DomainManager interface {
	ListDomains(ctx context.Context, query string) ([]model.Domain, error)
	GetDomain(ctx context.Context, id string) (model.Domain, error)
	CreateDomain(ctx context.Context, domain model.Domain) (model.Domain, error)
	UpdateDomain(ctx context.Context, id string, domain model.Domain) (model.Domain, error)
	DeleteDomain(ctx context.Context, id string) error
	GetUpstreamSettings(ctx context.Context) (model.UpstreamSettings, error)
	UpdateUpstreamSettings(ctx context.Context, settings model.UpstreamSettings) (model.UpstreamSettings, error)
	Lookup(ctx context.Context, name, recordType string) (model.LookupResponse, error)
}

// Handler serves REST API endpoints and the embedded web UI.
type Handler struct {
	svc     DomainManager
	dnsAddr string
}

// NewHandler creates a new HTTP Handler.
func NewHandler(svc DomainManager, dnsAddr string) *Handler {
	return &Handler{
		svc:     svc,
		dnsAddr: dnsAddr,
	}
}

// RegisterRoutes mounts API routes and embedded static web assets on e.
func (h *Handler) RegisterRoutes(e *echo.Echo, assets fs.FS) error {
	api := e.Group("/api/v1")
	api.GET("/health", h.Health)
	api.GET("/domains", h.ListDomains)
	api.GET("/domains/:id", h.GetDomain)
	api.POST("/domains", h.CreateDomain)
	api.PUT("/domains/:id", h.UpdateDomain)
	api.DELETE("/domains/:id", h.DeleteDomain)
	api.GET("/settings/upstream", h.GetUpstream)
	api.PUT("/settings/upstream", h.UpdateUpstream)
	api.GET("/lookup", h.Lookup)

	if assets == nil {
		var err error
		assets, err = WebAssetsFS()
		if err != nil {
			return fmt.Errorf("load embedded web assets: %w", err)
		}
	}

	e.FileFS("/", "index.html", assets)
	e.FileFS("/styles.css", "styles.css", assets)
	e.FileFS("/app.js", "app.js", assets)
	return nil
}

// Health reports server status, configured DNS address, domain count, and upstream mode.
func (h *Handler) Health(c *echo.Context) error {
	ctx := c.Request().Context()
	domains, err := h.svc.ListDomains(ctx, "")
	if err != nil {
		return mapError(err)
	}
	up, err := h.svc.GetUpstreamSettings(ctx)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(http.StatusOK, model.HealthResponse{
		Status:          "ok",
		DNSAddr:         h.dnsAddr,
		DomainsCount:    len(domains),
		UpstreamEnabled: up.Enabled,
		UpstreamAddr:    up.Address,
	})
}

// ListDomains returns all domains, optionally filtered by query param "q".
func (h *Handler) ListDomains(c *echo.Context) error {
	q, _ := echo.QueryParamOr[string](c, "q", "")
	domains, err := h.svc.ListDomains(c.Request().Context(), q)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(http.StatusOK, domains)
}

// GetDomain returns a single domain by ID.
func (h *Handler) GetDomain(c *echo.Context) error {
	id, err := echo.PathParam[string](c, "id")
	if err != nil || id == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid domain id")
	}
	domain, err := h.svc.GetDomain(c.Request().Context(), id)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(http.StatusOK, domain)
}

// CreateDomain validates and stores a new domain.
func (h *Handler) CreateDomain(c *echo.Context) error {
	var req model.Domain
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid JSON payload")
	}
	created, err := h.svc.CreateDomain(c.Request().Context(), req)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(http.StatusCreated, created)
}

// UpdateDomain updates an existing domain.
func (h *Handler) UpdateDomain(c *echo.Context) error {
	id, err := echo.PathParam[string](c, "id")
	if err != nil || id == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid domain id")
	}
	var req model.Domain
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid JSON payload")
	}
	updated, err := h.svc.UpdateDomain(c.Request().Context(), id, req)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(http.StatusOK, updated)
}

// DeleteDomain deletes a domain by ID.
func (h *Handler) DeleteDomain(c *echo.Context) error {
	id, err := echo.PathParam[string](c, "id")
	if err != nil || id == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid domain id")
	}
	if err := h.svc.DeleteDomain(c.Request().Context(), id); err != nil {
		return mapError(err)
	}
	return c.NoContent(http.StatusNoContent)
}

// GetUpstream returns current upstream DNS forwarding settings.
func (h *Handler) GetUpstream(c *echo.Context) error {
	settings, err := h.svc.GetUpstreamSettings(c.Request().Context())
	if err != nil {
		return mapError(err)
	}
	return c.JSON(http.StatusOK, settings)
}

// UpdateUpstream validates and persists upstream DNS forwarding settings.
func (h *Handler) UpdateUpstream(c *echo.Context) error {
	var req model.UpstreamSettings
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid JSON payload")
	}
	updated, err := h.svc.UpdateUpstreamSettings(c.Request().Context(), req)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(http.StatusOK, updated)
}

// Lookup runs a live DNS query for the requested name and record type.
func (h *Handler) Lookup(c *echo.Context) error {
	name, _ := echo.QueryParamOr[string](c, "name", "")
	recordType, _ := echo.QueryParamOr[string](c, "type", "A")
	resp, err := h.svc.Lookup(c.Request().Context(), name, recordType)
	if err != nil {
		return mapError(err)
	}
	return c.JSON(http.StatusOK, resp)
}

func mapError(err error) error {
	switch {
	case errors.Is(err, model.ErrValidation):
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	case errors.Is(err, model.ErrNotFound):
		return echo.NewHTTPError(http.StatusNotFound, err.Error())
	case errors.Is(err, model.ErrConflict):
		return echo.NewHTTPError(http.StatusConflict, err.Error())
	default:
		return echo.NewHTTPError(http.StatusInternalServerError, "internal server error")
	}
}
