package admin

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xray"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func NewManagedProxyHandler(admin service.AdminService, x *service.XrayService) *ProxyHandler {
	h := NewProxyHandler(admin)
	h.xray = x
	return h
}

func xrayResponse(c *gin.Context, data any, err error) {
	switch {
	case err == nil:
		response.Success(c, data)
	case errors.Is(err, service.ErrXrayKey), errors.Is(err, service.ErrXraySource):
		response.BadRequest(c, err.Error())
	default:
		response.Error(c, 500, "Xray operation failed")
	}
}

func (h *ProxyHandler) ImportXray(c *gin.Context) {
	var req struct {
		AllowUnverified bool   `json:"allow_unverified_anytls"`
		Links           string `json:"links"`
		Source          string `json:"source"`
		Name            string `json:"name"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, xray.MaxBytes)
	if c.ShouldBindJSON(&req) != nil {
		response.BadRequest(c, "Invalid Xray import")
		return
	}
	data, err := h.xray.ImportWithOptions(c.Request.Context(), req.Links, req.Source, req.Name, 0, req.AllowUnverified)
	xrayResponse(c, data, err)
}

func (h *ProxyHandler) XraySubscriptions(c *gin.Context) {
	data, err := h.xray.Subscriptions(c.Request.Context())
	xrayResponse(c, data, err)
}

func (h *ProxyHandler) XraySubscription(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("subscription"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid subscription ID")
		return
	}
	if c.Request.Method == http.MethodDelete {
		xrayResponse(c, true, h.xray.Unsubscribe(c.Request.Context(), id))
		return
	}
	data, err := h.xray.Refresh(c.Request.Context(), id)
	xrayResponse(c, data, err)
}
