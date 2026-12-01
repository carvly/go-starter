package adminapi

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"app.local/internal/kit/page"
	"app.local/internal/modules/billing/adminapi/oapi"
	"app.local/internal/modules/billing/domain"
	"app.local/internal/platform/httpserver"
)

func (h *Handler) ListBillingOrders(c *echo.Context, params oapi.ListBillingOrdersParams) error {
	p, err := httpserver.PageRequest(params.Page, params.Size)
	if err != nil {
		return err
	}
	sort := ""
	if params.Sort != nil {
		sort = string(*params.Sort)
	}
	s, err := page.ParseSort(sort, page.Sort{Field: "created_at", Desc: true}, domain.OrderSortFields...)
	if err != nil {
		return err
	}
	f := domain.OrderFilter{OrderNumber: value(params.OrderNumber), ChannelTxnID: value(params.ChannelTxnId), CreatedAtFrom: params.CreatedAtFrom, CreatedAtTo: params.CreatedAtTo}
	if params.UserId != nil {
		f.UserID = params.UserId.String()
	}
	if params.ProductId != nil {
		f.ProductID = params.ProductId.String()
	}
	if params.Channel != nil && *params.Channel != "" {
		f.Channel = []string{*params.Channel}
	}
	for _, v := range value(params.Status) {
		f.Status = append(f.Status, domain.OrderStatus(v))
	}
	for _, v := range value(params.Kind) {
		f.Kind = append(f.Kind, domain.OrderKind(v))
	}
	r, err := h.service.ListOrders(c.Request().Context(), f, s, p)
	if err != nil {
		return err
	}
	resp := oapi.BillingOrderPage{Items: make([]oapi.BillingOrder, 0, len(r.Items)), Total: r.Total, TotalCapped: r.TotalCapped}
	for _, v := range r.Items {
		resp.Items = append(resp.Items, toOrder(v))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) GetBillingOrder(c *echo.Context, id oapi.ID) error {
	d, err := h.service.OrderDetail(c.Request().Context(), id.String())
	if err != nil {
		return err
	}
	resp := oapi.BillingOrderDetail{
		Order: toOrder(d.Order), Segments: make([]oapi.BillingSegment, 0, len(d.Segments)),
		Allowances: make([]oapi.BillingAllowance, 0, len(d.Allowances)), Buckets: make([]oapi.BillingBucket, 0, len(d.Buckets)),
		Refunds: make([]oapi.BillingRefund, 0, len(d.Refunds)), Upgrades: make([]oapi.BillingOrderUpgrade, 0, len(d.Upgrades)),
		Dependents: make([]oapi.BillingOrderUpgrade, 0, len(d.Dependents)), Issues: make([]oapi.BillingIssue, 0, len(d.Issues)),
		Notifications: make([]oapi.BillingNotification, 0, len(d.Notifications)), ReclaimLogs: make([]oapi.BillingReclaimLog, 0, len(d.ReclaimLogs)),
	}
	for _, v := range d.Segments {
		resp.Segments = append(resp.Segments, toSegment(v))
	}
	for _, v := range d.Allowances {
		resp.Allowances = append(resp.Allowances, toAllowance(v))
	}
	for _, v := range d.Buckets {
		resp.Buckets = append(resp.Buckets, toBucket(v))
	}
	for _, v := range d.Refunds {
		resp.Refunds = append(resp.Refunds, toRefund(v))
	}
	for _, v := range d.Upgrades {
		resp.Upgrades = append(resp.Upgrades, toUpgrade(v))
	}
	for _, v := range d.Dependents {
		resp.Dependents = append(resp.Dependents, toUpgrade(v))
	}
	for _, v := range d.Issues {
		resp.Issues = append(resp.Issues, toIssue(v))
	}
	for _, v := range d.Notifications {
		resp.Notifications = append(resp.Notifications, toNotification(v))
	}
	for _, v := range d.ReclaimLogs {
		resp.ReclaimLogs = append(resp.ReclaimLogs, toReclaimLog(v))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) SyncBillingOrder(c *echo.Context, id oapi.ID) error {
	if err := h.service.RequestOrderSync(c.Request().Context(), id.String()); err != nil {
		return err
	}
	return c.NoContent(http.StatusAccepted)
}

func (h *Handler) CreateBillingRefund(c *echo.Context, id oapi.ID, params oapi.CreateBillingRefundParams) error {
	var req oapi.BillingRefundCreateRequest
	if err := c.Bind(&req); err != nil {
		return err
	}
	if err := c.Validate(req); err != nil {
		return err
	}
	staff, err := httpserver.StaffSessionFrom(c)
	if err != nil {
		return err
	}
	r, err := h.service.RefundOrder(c.Request().Context(), domain.RefundInput{
		OrderID: id.String(), AmountCents: value(req.AmountCents), Reason: req.Reason, Note: value(req.Note),
		StaffID: staff.StaffID, IdempotencyKey: string(params.IdempotencyKey),
	})
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toRefund(r))
}

func (h *Handler) ListBillingRefunds(c *echo.Context, params oapi.ListBillingRefundsParams) error {
	p, err := httpserver.PageRequest(params.Page, params.Size)
	if err != nil {
		return err
	}
	sort := ""
	if params.Sort != nil {
		sort = string(*params.Sort)
	}
	s, err := page.ParseSort(sort, page.Sort{Field: "created_at", Desc: true}, domain.RefundSortFields...)
	if err != nil {
		return err
	}
	f := domain.RefundFilter{CreatedAtFrom: params.CreatedAtFrom, CreatedAtTo: params.CreatedAtTo}
	if params.UserId != nil {
		f.UserID = params.UserId.String()
	}
	if params.OrderId != nil {
		f.OrderID = params.OrderId.String()
	}
	if params.Channel != nil && *params.Channel != "" {
		f.Channel = []string{*params.Channel}
	}
	for _, v := range value(params.Status) {
		f.Status = append(f.Status, domain.RefundStatus(v))
	}
	r, err := h.service.ListRefunds(c.Request().Context(), f, s, p)
	if err != nil {
		return err
	}
	resp := oapi.BillingRefundPage{Items: make([]oapi.BillingRefund, 0, len(r.Items)), Total: r.Total, TotalCapped: r.TotalCapped}
	for _, v := range r.Items {
		resp.Items = append(resp.Items, toRefund(v))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) GetBillingRefund(c *echo.Context, id oapi.ID) error {
	d, err := h.service.RefundDetail(c.Request().Context(), id.String())
	if err != nil {
		return err
	}
	resp := oapi.BillingRefundDetail{Refund: toRefund(d.Refund), ReclaimLogs: make([]oapi.BillingReclaimLog, 0, len(d.ReclaimLogs))}
	for _, v := range d.ReclaimLogs {
		resp.ReclaimLogs = append(resp.ReclaimLogs, toReclaimLog(v))
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) SyncBillingRefund(c *echo.Context, id oapi.ID) error {
	if err := h.service.SyncRefund(c.Request().Context(), id.String()); err != nil {
		return err
	}
	return c.NoContent(http.StatusAccepted)
}
