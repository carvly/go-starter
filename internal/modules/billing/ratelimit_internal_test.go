package billing

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"

	"app.local/internal/platform/httpserver"
)

// 取消订单和兑换码按用户各自计数：取消用光额度后，同一用户兑换码照常可用。
func TestPerUserLimitsAreIndependent(t *testing.T) {
	m := &Module{logger: slog.New(slog.DiscardHandler)}
	cancel, redeem := m.perUser("billing_cancel_user", 1), m.perUser("billing_redeem_user", 1)
	call := func(mw echo.MiddlewareFunc) int {
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		httpserver.SetUserSession(c, httpserver.UserSession{UserID: "u1"})
		if err := mw(func(c *echo.Context) error { return c.NoContent(http.StatusOK) })(c); err != nil {
			if code := echo.StatusCode(err); code != 0 {
				return code
			}
			t.Fatal(err)
		}
		return rec.Code
	}
	if call(cancel) != http.StatusOK || call(cancel) != http.StatusTooManyRequests {
		t.Fatal("取消超过额度后限流")
	}
	if call(redeem) != http.StatusOK {
		t.Fatal("兑换码不受取消的额度影响")
	}
}
