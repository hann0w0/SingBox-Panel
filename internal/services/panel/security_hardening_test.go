package panel

import (
	"bytes"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func TestRequestIDMiddlewareAddsResponseHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(requestIDMiddleware())
	router.GET("/health", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health", nil))
	if recorder.Code != http.StatusNoContent || recorder.Header().Get("X-Request-ID") == "" {
		t.Fatalf("status=%d request-id=%q", recorder.Code, recorder.Header().Get("X-Request-ID"))
	}
}

func TestClientIPTrustsOnlyLocalProxy(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		realIP     string
		cfIP       string
		forwarded  string
		want       string
	}{
		{
			name: "public peer cannot forge forwarding headers", remoteAddr: "203.0.113.10:1234",
			realIP: "198.51.100.20", cfIP: "198.51.100.21", forwarded: "198.51.100.22", want: "203.0.113.10",
		},
		{
			name: "spoofed Cloudflare header is ignored behind local proxy", remoteAddr: "127.0.0.1:4321",
			realIP: "198.51.100.20", cfIP: "198.51.100.99", want: "198.51.100.20",
		},
		{
			name: "loopback reverse proxy supplies real IP", remoteAddr: "127.0.0.1:4321",
			realIP: "198.51.100.20", want: "198.51.100.20",
		},
		{
			name: "private proxy supplies real IP", remoteAddr: "172.18.0.1:4321",
			realIP: "198.51.100.20", want: "198.51.100.20",
		},
		{
			name: "invalid real IP falls back to proxy peer", remoteAddr: "127.0.0.1:4321",
			realIP: "not-an-ip", want: "127.0.0.1",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
			c.Request.RemoteAddr = tc.remoteAddr
			c.Request.Header.Set("X-Real-IP", tc.realIP)
			c.Request.Header.Set("CF-Connecting-IP", tc.cfIP)
			c.Request.Header.Set("X-Forwarded-For", tc.forwarded)
			if got := clientIP(c); got != tc.want {
				t.Fatalf("clientIP() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBindJSONRejectsOversizedBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/json", func(c *gin.Context) {
		var payload map[string]any
		if bindJSON(c, &payload) {
			c.Status(http.StatusNoContent)
		}
	})
	body := `{"value":"` + strings.Repeat("x", int(maxJSONRequestBytes)) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/json", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
}

func TestPanelHTTPServerHasResourceTimeouts(t *testing.T) {
	srv := newPanelHTTPServer("127.0.0.1:0", http.NotFoundHandler())
	if srv.ReadHeaderTimeout != panelReadHeaderTimeout || srv.ReadTimeout != panelReadTimeout || srv.IdleTimeout != panelIdleTimeout {
		t.Fatalf("timeouts = read-header %s read %s idle %s", srv.ReadHeaderTimeout, srv.ReadTimeout, srv.IdleTimeout)
	}
	if srv.MaxHeaderBytes != 1<<20 {
		t.Fatalf("MaxHeaderBytes = %d", srv.MaxHeaderBytes)
	}
}

func TestSecurityHeadersAndCORSAreScopedToPanelOrigin(t *testing.T) {
	r := gin.New()
	r.Use(securityHeadersMiddleware("https://panel.example.com"), corsMiddleware("https://panel.example.com", "production"))
	r.GET("/", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	allowed := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Origin", "https://panel.example.com")
	r.ServeHTTP(allowed, req)
	if allowed.Code != http.StatusNoContent || allowed.Header().Get("Access-Control-Allow-Origin") != "https://panel.example.com" {
		t.Fatalf("allowed origin response = %d, headers=%v", allowed.Code, allowed.Header())
	}
	for _, name := range []string{"Content-Security-Policy", "Strict-Transport-Security", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy"} {
		if allowed.Header().Get(name) == "" {
			t.Fatalf("missing security header %s", name)
		}
	}

	denied := httptest.NewRecorder()
	deniedReq := httptest.NewRequest(http.MethodOptions, "/", nil)
	deniedReq.Header.Set("Origin", "https://evil.example")
	r.ServeHTTP(denied, deniedReq)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("denied origin status = %d, want 403", denied.Code)
	}
}

func TestSubscriptionLogSkipper(t *testing.T) {
	prefix := "/api/sub/"
	if !subscriptionRequestPath("/api/sub/secret-token", prefix) {
		t.Fatal("subscription path was not recognized")
	}
	if subscriptionRequestPath("/api/subscriptions", prefix) {
		t.Fatal("unrelated API path was recognized as a subscription token")
	}

	var logs bytes.Buffer
	r := gin.New()
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{
		Output: &logs,
		Skip: func(c *gin.Context) bool {
			return subscriptionRequestPath(c.Request.URL.Path, prefix)
		},
	}))
	r.GET("/*path", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, path := range []string{"/api/sub/secret-token", "/api/health"} {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}
	if strings.Contains(logs.String(), "secret-token") {
		t.Fatalf("subscription token leaked into request log: %s", logs.String())
	}
	if !strings.Contains(logs.String(), "/api/health") {
		t.Fatalf("ordinary request was not logged: %s", logs.String())
	}
}

func TestDatabaseLoggerRedactsQueryParameters(t *testing.T) {
	const token = "subscription-token-must-not-appear"
	var logs bytes.Buffer
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "security.db")), &gorm.Config{
		Logger: newDatabaseLogger(log.New(&logs, "", 0), gormlogger.Warn),
	})
	if err != nil {
		t.Fatal(err)
	}
	var ignored []map[string]any
	err = db.Raw("SELECT * FROM missing_table WHERE sub_token = ?", token).Scan(&ignored).Error
	if err == nil {
		t.Fatal("query unexpectedly succeeded")
	}
	if logs.Len() == 0 {
		t.Fatal("failing query was not logged")
	}
	if strings.Contains(logs.String(), token) {
		t.Fatalf("database query parameter leaked into log: %s", logs.String())
	}
}

func TestSQLiteDatabaseAndJournalsAreOwnerOnly(t *testing.T) {
	database := filepath.Join(t.TempDir(), "panel.db")
	for _, path := range []string{database, database + "-wal", database + "-shm"} {
		if err := os.WriteFile(path, []byte("test"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := protectSQLiteFiles(database); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{database, database + "-wal", database + "-shm"} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("%s mode = %o, want 600", filepath.Base(path), got)
		}
	}
}

func TestSubscriptionLogSkipperNormalizesSlashesAndNoDirListingFS(t *testing.T) {
	prefix := "/api/sub/"
	for _, raw := range []string{"/api/sub//secret-token", "//api/sub/secret-token", "/api//sub/secret-token"} {
		if !subscriptionRequestPath(raw, prefix) {
			t.Fatalf("expected %q to be recognized as subscription path", raw)
		}
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte("console.log(1)"), 0o600); err != nil {
		t.Fatal(err)
	}
	fsys := noDirListingFS{fs: http.Dir(dir)}
	if _, err := fsys.Open("/"); !os.IsNotExist(err) {
		t.Fatalf("expected directory open to return ErrNotExist, got %v", err)
	}
	f, err := fsys.Open("/app.js")
	if err != nil {
		t.Fatalf("regular file open failed: %v", err)
	}
	_ = f.Close()
}

func TestAuthMiddlewareAndLoginReturn503OnDBFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	passHash, err := hashPassword("Str0ngPass!23")
	if err != nil {
		t.Fatal(err)
	}
	admin := model.User{Email: "admin503", Password: passHash, Role: model.RoleAdmin, Enabled: true, SubToken: "s503", ProxyToken: "p503"}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	auth := NewAuth("0123456789abcdef0123456789abcdef", db)
	tok, err := auth.Issue(&admin, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	app := &App{db: db, auth: auth, login: newLoginGuard()}

	// Close the DB to simulate a transient outage.
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	_ = sqlDB.Close()

	r := gin.New()
	r.GET("/protected", auth.Middleware(), func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/login", app.handleLogin)

	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("middleware status on DB failure = %d, want 503", w.Code)
	}

	loginReq := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{"username":"admin503","password":"Str0ngPass!23"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	lw := httptest.NewRecorder()
	r.ServeHTTP(lw, loginReq)
	if lw.Code != http.StatusServiceUnavailable {
		t.Fatalf("login status on DB failure = %d, want 503", lw.Code)
	}
	if len(app.login.entries) != 0 {
		t.Fatalf("DB failure must not record login rate-limit entries: %+v", app.login.entries)
	}
}

func TestSpecialUseSubscriptionIPBlocks6to4AndIPv4Compatible(t *testing.T) {
	for _, raw := range []string{"192.88.99.1", "::192.0.2.1", "::127.0.0.1"} {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("failed to parse %q", raw)
		}
		if !isSpecialUseSubscriptionIP(ip) {
			t.Fatalf("expected %q to be blocked as special-use IP", raw)
		}
	}
}
