package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/spf13/cobra"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"git.gotunix.net/samples-golang/ansible/gen/runner"
	"git.gotunix.net/samples-golang/ansible/internal/config"
	"git.gotunix.net/samples-golang/ansible/internal/version"
)

//go:embed static
var staticFiles embed.FS

//go:embed templates
var templateFiles embed.FS

func main() {
	var (
		cfgPath    string
		serverAddr string
		httpAddr   string
		reportsDir string
		tlsEnabled bool
		certFile   string
		keyFile    string
	)

	root := &cobra.Command{
		Use:   "go-runner-web",
		Short: "Web dashboard for go-runner",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadWebConfig(cfgPath)
			if err != nil {
				return err
			}
			if serverAddr != "" {
				cfg.ServerAddr = serverAddr
			}
			if httpAddr != "" {
				cfg.HTTPAddr = httpAddr
			}
			if reportsDir != "" {
				cfg.ReportsDir = reportsDir
			}
			if tlsEnabled {
				cfg.TLS = true
			}
			if certFile != "" {
				cfg.CertFile = certFile
			}
			if keyFile != "" {
				cfg.KeyFile = keyFile
			}
			return runWeb(cfg)
		},
	}
	root.Flags().StringVarP(&cfgPath, "config", "c", "", "Path to web config YAML")
	root.Flags().StringVar(&serverAddr, "server", "", "gRPC server address (overrides config)")
	root.Flags().StringVar(&httpAddr, "http-addr", "", "HTTP listen address (overrides config)")
	root.Flags().StringVar(&reportsDir, "reports-dir", "", "Directory to serve HTML reports from (overrides config)")
	root.Flags().BoolVar(&tlsEnabled, "tls", false, "Enable TLS (HTTPS)")
	root.Flags().StringVar(&certFile, "cert", "", "Path to TLS certificate file")
	root.Flags().StringVar(&keyFile, "key", "", "Path to TLS private key file")

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func runWeb(cfg *config.WebConfig) error {
	// Connect to gRPC server (no auth — web is read-only)
	conn, err := grpc.NewClient(cfg.ServerAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return fmt.Errorf("connecting to server %s: %w", cfg.ServerAddr, err)
	}
	defer func() { _ = conn.Close() }()

	client := runner.NewJobServiceClient(conn)

	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)

	// Static assets
	staticFS, _ := fs.Sub(staticFiles, "static")
	r.Handle("/static/*", http.StripPrefix("/static/", http.FileServer(http.FS(staticFS))))

	// HTML Reports serving
	_ = os.MkdirAll(cfg.ReportsDir, 0755)
	r.Handle("/reports/*", http.StripPrefix("/reports/", http.FileServer(http.Dir(cfg.ReportsDir))))

	// Pages
	r.Get("/", handleIndex(cfg, client))
	r.Get("/runs/{runID}", handleRunDetail(cfg, client))
	r.Get("/runs/{runID}/logs/{jobName}", handleJobLog(cfg, client))
	r.Get("/schedules", handleSchedules(cfg, client))

	// API — SSE and JSON
	r.Get("/api/runs", handleAPIRuns(client))
	r.Get("/api/runs/{runID}", handleAPIRun(client))
	r.Get("/api/schedules", handleAPISchedules(client))
	r.Get("/api/logs/{runID}/{jobName}", handleSSELogs(client))
	r.Get("/api/events/{runID}", handleSSEWatch(client))

	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: r}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		addr := cfg.HTTPAddr
		if strings.HasPrefix(addr, ":") {
			addr = "localhost" + addr
		}
		if cfg.TLS {
			log.Printf("[web] listening on https://%s (TLS enabled)", addr)
			if err := srv.ListenAndServeTLS(cfg.CertFile, cfg.KeyFile); err != nil && err != http.ErrServerClosed {
				log.Printf("[web] serve TLS error: %v", err)
			}
		} else {
			log.Printf("[web] listening on http://%s", addr)
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("[web] serve error: %v", err)
			}
		}
	}()

	<-quit
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(ctx)
}

// ---------------------------------------------------------------------------
// Page handlers — serve raw HTML; JS fetches all data via /api/ endpoints
// ---------------------------------------------------------------------------

func handleIndex(_ *config.WebConfig, _ runner.JobServiceClient) http.HandlerFunc {
	tmpl := loadTemplate("index.html")
	return func(w http.ResponseWriter, r *http.Request) {
		renderTemplate(w, tmpl, map[string]interface{}{"Version": version.Version})
	}
}

func handleRunDetail(_ *config.WebConfig, _ runner.JobServiceClient) http.HandlerFunc {
	tmpl := loadTemplate("run_detail.html")
	return func(w http.ResponseWriter, r *http.Request) {
		renderTemplate(w, tmpl, map[string]interface{}{"Version": version.Version})
	}
}

func handleJobLog(_ *config.WebConfig, _ runner.JobServiceClient) http.HandlerFunc {
	tmpl := loadTemplate("log_viewer.html")
	return func(w http.ResponseWriter, r *http.Request) {
		renderTemplate(w, tmpl, map[string]interface{}{
			"Version": version.Version,
			"RunID":   chi.URLParam(r, "runID"),
			"JobName": chi.URLParam(r, "jobName"),
		})
	}
}

func handleSchedules(_ *config.WebConfig, _ runner.JobServiceClient) http.HandlerFunc {
	tmpl := loadTemplate("schedules.html")
	return func(w http.ResponseWriter, r *http.Request) {
		renderTemplate(w, tmpl, map[string]interface{}{"Version": version.Version})
	}
}

// ---------------------------------------------------------------------------
// API handlers (JSON)
// ---------------------------------------------------------------------------

func handleAPIRuns(client runner.JobServiceClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status := r.URL.Query().Get("status")
		jobFilter := r.URL.Query().Get("job")
		clusterFilter := r.URL.Query().Get("cluster")
		dateFilter := r.URL.Query().Get("date")

		limitStr := r.URL.Query().Get("limit")
		offsetStr := r.URL.Query().Get("offset")
		limit := int32(10) // default to 10
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 {
			limit = int32(l)
		}
		offset := int32(0)
		if o, err := strconv.Atoi(offsetStr); err == nil && o >= 0 {
			offset = int32(o)
		}

		resp, err := client.ListRuns(r.Context(), &runner.ListRunsRequest{
			Limit:         limit,
			Offset:        offset,
			Status:        status,
			JobNameFilter: jobFilter,
			ClusterFilter: clusterFilter,
			DateFilter:    dateFilter,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, resp)
	}
}

func handleAPIRun(client runner.JobServiceClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		runID := chi.URLParam(r, "runID")
		resp, err := client.GetRun(r.Context(), &runner.GetRunRequest{RunId: runID})
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, resp)
	}
}

func handleAPISchedules(client runner.JobServiceClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp, err := client.ListSchedules(r.Context(), &runner.ListSchedulesRequest{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, resp)
	}
}

// ---------------------------------------------------------------------------
// SSE: live log streaming
// ---------------------------------------------------------------------------

func handleSSELogs(client runner.JobServiceClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		runID := chi.URLParam(r, "runID")
		jobName := chi.URLParam(r, "jobName")

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no") // disable nginx buffering

		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming not supported", http.StatusInternalServerError)
			return
		}

		stream, err := client.StreamLogs(r.Context(), &runner.StreamLogsRequest{
			RunId:   runID,
			JobName: jobName,
		})
		if err != nil {
			log.Printf("[web] StreamLogs initiate error: %v", err)
			_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", err.Error())
			flusher.Flush()
			return
		}

		for {
			chunk, err := stream.Recv()
			if err != nil {
				// Don't log normal client disconnect as error
				if err.Error() != "EOF" && r.Context().Err() == nil {
					log.Printf("[web] StreamLogs Recv error: %v", err)
				}
				_, _ = fmt.Fprintf(w, "event: close\ndata: {}\n\n")
				flusher.Flush()
				return
			}
			if chunk.IsEof {
				_, _ = fmt.Fprintf(w, "event: close\ndata: {}\n\n")
				flusher.Flush()
				return
			}
			data, _ := json.Marshal(map[string]string{
				"stream": chunk.Stream,
				"data":   chunk.Data,
				"job":    chunk.JobName,
			})
			_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", data)
			flusher.Flush()
		}
	}
}

// ---------------------------------------------------------------------------
// SSE: live job state watch
// ---------------------------------------------------------------------------

func handleSSEWatch(client runner.JobServiceClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		runID := chi.URLParam(r, "runID")

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")

		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming not supported", http.StatusInternalServerError)
			return
		}

		stream, err := client.WatchRun(r.Context(), &runner.WatchRunRequest{RunId: runID})
		if err != nil {
			log.Printf("[web] WatchRun initiate error: %v", err)
			_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", err.Error())
			flusher.Flush()
			return
		}

		for {
			evt, err := stream.Recv()
			if err != nil {
				if err.Error() != "EOF" && r.Context().Err() == nil {
					log.Printf("[web] WatchRun Recv error: %v", err)
				}
				_, _ = fmt.Fprintf(w, "event: close\ndata: {}\n\n")
				flusher.Flush()
				return
			}
			data, _ := json.Marshal(map[string]interface{}{
				"jobName":    evt.JobName,
				"groupName":  evt.GroupName,
				"state":      evt.State,
				"durationMs": evt.DurationMs,
			})
			_, _ = fmt.Fprintf(w, "event: job\ndata: %s\n\n", data)
			flusher.Flush()
		}
	}
}

// ---------------------------------------------------------------------------
// Template helpers
// ---------------------------------------------------------------------------

func loadTemplate(name string) *template.Template {
	data, err := templateFiles.ReadFile("templates/" + name)
	if err != nil {
		t, _ := template.New(name).Parse(fmt.Sprintf("<h1>Template %s not found</h1>", name))
		return t
	}
	t, err := template.New(name).Parse(string(data))
	if err != nil {
		t, _ = template.New(name).Parse(fmt.Sprintf("<h1>Template parse error: %v</h1>", err))
	}
	return t
}

func renderTemplate(w http.ResponseWriter, tmpl *template.Template, data interface{}) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.Execute(w, data); err != nil {
		log.Printf("template execute error: %v", err)
	}
}

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	if msg, ok := v.(proto.Message); ok {
		b, err := protojson.Marshal(msg)
		if err == nil {
			_, _ = w.Write(b)
			return
		}
	}
	b, _ := json.Marshal(v)
	_, _ = w.Write(b)
}
