package panel

import (
	"github.com/gin-gonic/gin"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowserSessionTransport(t *testing.T) {
	db := testDB(t)
	user := model.User{Email: "browser", Enabled: true, Role: model.RoleUser}
	mustCreate(t, db, &user)
	app := &App{auth: NewAuth(randHex(32), db)}
	token, err := app.auth.Issue(&user, sessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = httptest.NewRequest("POST", "https://panel.example/api/auth/login", nil)
	ctx.Request.Header.Set("X-Panel-Session", "login")
	marker := app.sessionResponse(ctx, token)
	cookies := w.Result().Cookies()
	if !strings.HasPrefix(marker, "cookie:") || len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("invalid browser session response")
	}
	router := gin.New()
	router.GET("/api/user/me", app.auth.Middleware(), func(c *gin.Context) { c.Status(http.StatusOK) })
	for header, want := range map[string]int{marker: 200, "": 401, "cookie:stale": 401} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/user/me", nil)
		req.AddCookie(cookies[0])
		req.Header.Set("X-Panel-Session", header)
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("got %d, want %d", rec.Code, want)
		}
	}
}
