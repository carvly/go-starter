// Package httpapi 是 file 的前台接入层：Bind → Validate → 调 Service → 序列化，不含业务规则。
package httpapi

import (
	"net/http"

	"github.com/labstack/echo/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"app.local/internal/modules/file/domain"
	"app.local/internal/modules/file/httpapi/oapi"
	"app.local/internal/platform/httpserver"
)

type Handler struct {
	service *domain.Service
}

var _ oapi.ServerInterface = (*Handler)(nil)

func NewHandler(s *domain.Service) *Handler { return &Handler{service: s} }

func owner(c *echo.Context) (domain.Owner, error) {
	s, err := httpserver.UserSessionFrom(c)
	if err != nil {
		return domain.Owner{}, err
	}
	return domain.Owner{Kind: domain.OwnerUser, ID: s.UserID}, nil
}

func (h *Handler) CreateFileUpload(c *echo.Context) error {
	var body oapi.CreateFileUploadRequest
	if err := c.Bind(&body); err != nil {
		return err
	}
	if err := c.Validate(&body); err != nil {
		return err
	}
	o, err := owner(c)
	if err != nil {
		return err
	}
	in := domain.UploadRequest{Owner: o, Purpose: body.Purpose, ContentType: body.ContentType, Size: body.Size}
	if body.Filename != nil {
		in.Filename = *body.Filename
	}
	up, err := h.service.CreateUpload(c.Request().Context(), in)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, oapi.FileUpload{
		FileId: up.File.ID, Upload: oapi.FileUploadForm{Url: up.URL, Fields: up.Fields}, ExpiresAt: up.ExpiresAt,
	})
}

func (h *Handler) CompleteFileUpload(c *echo.Context, id openapi_types.UUID) error {
	o, err := owner(c)
	if err != nil {
		return err
	}
	f, err := h.service.Complete(c.Request().Context(), o, id.String())
	if err != nil {
		return err
	}
	out := oapi.File{Id: f.ID, Purpose: f.Purpose, Status: string(f.Status), Mime: f.MIME, Size: f.Size}
	if u := h.service.PublicURL(f); u != "" {
		out.Url = &u
	}
	return c.JSON(http.StatusOK, out)
}
