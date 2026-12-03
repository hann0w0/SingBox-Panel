package panel

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hann0w0/singbox-panel/internal/config"
	"github.com/hann0w0/singbox-panel/internal/domain/model"
)

func TestAppRunGracefulShutdownDrainsHTTPAndSSEBeforeClosingDB(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	cfg := config.Default()
	cfg.JWTSecret = "0123456789abcdef0123456789abcdef"
	cfg.Listen = "127.0.0.1:0"

	app := NewApp(cfg, db)
	inFlightStarted := make(chan struct{})
	releaseInFlight := make(chan struct{})
	dbOpenInFlight := make(chan error, 1)

	app.engine.GET("/test/slow-db", func(c *gin.Context) {
		close(inFlightStarted)
		<-releaseInFlight
		// DB must still be open until srv.Shutdown finishes draining this handler.
		var cnt int64
		err := app.db.Model(&model.Server{}).Count(&cnt).Error
		dbOpenInFlight <- err
		c.Status(http.StatusOK)
	})

	sseStarted := make(chan struct{})
	sseExited := make(chan struct{})
	app.engine.GET("/test/sse", func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		c.Writer.Flush()
		close(sseStarted)
		<-c.Request.Context().Done()
		close(sseExited)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	baseURL := "http://" + ln.Addr().String()

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() {
		runDone <- app.runWithListener(ctx, ln)
	}()

	// Start both an in-flight DB request and a long-lived SSE stream.
	slowDone := make(chan error, 1)
	go func() {
		resp, reqErr := http.Get(baseURL + "/test/slow-db")
		if reqErr == nil {
			_ = resp.Body.Close()
		}
		slowDone <- reqErr
	}()
	sseReqDone := make(chan error, 1)
	go func() {
		resp, reqErr := http.Get(baseURL + "/test/sse")
		if reqErr == nil {
			_ = resp.Body.Close()
		}
		sseReqDone <- reqErr
	}()

	<-inFlightStarted
	<-sseStarted

	// Trigger graceful shutdown.
	cancel()

	// SSE handler must exit promptly upon ctx.Done().
	select {
	case <-sseExited:
	case <-time.After(3 * time.Second):
		t.Fatal("SSE handler did not respond to shutdown ctx.Done()")
	}

	// Ensure Run has NOT exited and DB is NOT closed while slow handler is still in flight.
	select {
	case err := <-runDone:
		t.Fatalf("Run returned before in-flight HTTP request finished draining: %v", err)
	case <-time.After(80 * time.Millisecond):
	}

	close(releaseInFlight)
	if err := <-dbOpenInFlight; err != nil {
		t.Fatalf("DB was closed prematurely while HTTP handler was still running: %v", err)
	}
	if err := <-slowDone; err != nil {
		t.Fatalf("in-flight HTTP request failed: %v", err)
	}
	<-sseReqDone

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run returned unexpected error on graceful shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not finish graceful shutdown promptly")
	}

	// After Run completes, SQL DB must be closed.
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Ping(); err == nil {
		t.Fatal("expected SQL DB to be closed after Run returned")
	}
}

func TestAppRunCancelsBackgroundWorkersOnServeFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	cfg := config.Default()
	cfg.JWTSecret = "0123456789abcdef0123456789abcdef"

	app := NewApp(cfg, db)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// Close listener before Serve so Serve returns an immediate error while
	// parent context is still active.
	_ = ln.Close()

	done := make(chan error, 1)
	go func() {
		done <- app.runWithListener(context.Background(), ln)
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected Serve error on closed listener")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runWithListener hung instead of cancelling child ctx on Serve failure")
	}
}
