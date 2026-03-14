package server

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"
)

//go:embed static/*
var staticFiles embed.FS

// Start initializes and starts the HTTP server with graceful shutdown.
func Start() {
	// Setup structured logging
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	srv := NewServer()

	// Setup Handler
	// Since ServeHTTP is a method on *Server, we can use it directly.
	// However, we need to inject the static file system.
	// For simplicity, let's just use the srv as the handler and handle static files inside ServeHTTP?
	// But staticFiles is here.
	// Let's modify NewServer to accept fs.FS if we want clean injection,
	// or just let handler.go access the package-level variable if it was exported or shared.
	// Since handler.go is in the same package, it can access staticFiles if it's in same package.
	// BUT, staticFiles is private.
	// I'll make handler logic use a helper or just export the FS?
	// Or better, define the router here.

	mux := http.NewServeMux()

	// Static Files
	staticFS, err := fs.Sub(staticFiles, "static")
	if err != nil {
		slog.Error("Failed to load static files", "error", err)
		os.Exit(1)
	}
	mux.Handle("/", http.FileServer(http.FS(staticFS)))

	// API Handlers
	mux.HandleFunc("/api/run", srv.handleRun)
	mux.HandleFunc("/api/stop", srv.handleStop)
	mux.HandleFunc("/api/download", srv.handleDownload)

	httpServer := &http.Server{
		Addr:    ":" + port,
		Handler: mux,
	}

	// Graceful Shutdown Channel
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	go func() {
		slog.Info("Starting server", "url", "http://localhost:"+port)
		// Open browser
		go openBrowser("http://localhost:" + port)

		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("Server failed", "error", err)
			os.Exit(1)
		}
	}()

	<-stop
	slog.Info("Shutting down server...")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(ctx); err != nil {
		slog.Error("Server forced to shutdown", "error", err)
	}

	slog.Info("Server exited")
}

func openBrowser(url string) {
	var err error
	switch runtime.GOOS {
	case "linux":
		err = exec.Command("xdg-open", url).Start()
	case "windows":
		err = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		err = exec.Command("open", url).Start()
	default:
		// Just log if unsupported
		slog.Warn("Browser open not supported on this OS", "os", runtime.GOOS)
		return
	}
	if err != nil {
		slog.Warn("Failed to open browser", "error", err)
	}
}
