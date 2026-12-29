package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/grpc"

	"git.gotunix.net/samples-golang/ansible/gen/runner"
	"git.gotunix.net/samples-golang/ansible/internal/auth"
	"git.gotunix.net/samples-golang/ansible/internal/config"
	"git.gotunix.net/samples-golang/ansible/internal/engine"
	"git.gotunix.net/samples-golang/ansible/internal/grpcserver"
	"git.gotunix.net/samples-golang/ansible/internal/notify"
	"git.gotunix.net/samples-golang/ansible/internal/scheduler"
	"git.gotunix.net/samples-golang/ansible/internal/store"
)

func main() {
	var (
		cfgPath    string
		reportsDir string
		configsDir string
	)

	root := &cobra.Command{
		Use:   "go-runner-server",
		Short: "Job runner server with gRPC API",
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(cfgPath, reportsDir, configsDir)
		},
	}
	root.Flags().StringVarP(&cfgPath, "config", "c", "", "Path to server config YAML (optional)")
	root.Flags().StringVar(&reportsDir, "reports-dir", "", "Directory to store HTML reports (overrides config)")
	root.Flags().StringVar(&configsDir, "configs-dir", "", "Directory to look for task YAML files (overrides config)")

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func run(cfgPath, reportsDir, configsDir string) error {
	cfg, err := config.LoadServerConfig(cfgPath)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}
	if reportsDir != "" {
		cfg.ReportsDir = reportsDir
	}
	if configsDir != "" {
		cfg.ConfigsDir = configsDir
	}

	// Open database
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return fmt.Errorf("opening store: %w", err)
	}
	defer func() { _ = st.Close() }()

	// Bootstrap: if no tokens exist, generate one and print it
	ctx := context.Background()
	n, err := st.TokenCount(ctx)
	if err != nil {
		return fmt.Errorf("checking token count: %w", err)
	}
	if n == 0 {
		plaintext, hash, tokenErr := auth.GenerateToken()
		if tokenErr != nil {
			return fmt.Errorf("generating bootstrap token: %w", tokenErr)
		}
		bootstrapID := "bootstrap-" + time.Now().Format("20060102150405")
		if storeErr := st.CreateToken(ctx, bootstrapID, "bootstrap", hash, nil); storeErr != nil {
			return fmt.Errorf("storing bootstrap token: %w", storeErr)
		}
		fmt.Println("╔══════════════════════════════════════════════════════════════╗")
		fmt.Println("║  Bootstrap token — store this now, shown only once:          ║")
		fmt.Printf("║  %s  ║\n", plaintext)
		fmt.Println("║                                                               ║")
		fmt.Println("║  go-runner auth login \\                                       ║")
		fmt.Println("║      --server localhost:50051 \\                               ║")
		fmt.Printf("║      --token %s...  ║\n", plaintext[:16])
		fmt.Println("╚══════════════════════════════════════════════════════════════╝")
	}

	// Build engine and scheduler (scheduler runFn set after handler is created)
	eng := engine.NewEngine(cfg.ReportsDir)
	sched := scheduler.New(nil) // runFn wired below

	// Build email notifier from SMTP config (nil = no notifications)
	notifier := notify.NewSender(cfg.SMTP, cfg.WebURL, cfg.ReportsDir)
	if notifier.Disabled() {
		log.Println("[server] SMTP not configured — email notifications disabled")
	} else {
		log.Printf("[server] notifications enabled via %s:%d", cfg.SMTP.Host, cfg.SMTP.Port)
	}

	// Build gRPC handler (needs engine + scheduler + reportsDir + configsDir)
	handler := grpcserver.New(st, eng, sched, cfg.ReportsDir, cfg.ConfigsDir, notifier)

	// Wire scheduler → handler (breaks the circular dependency)
	sched.SetRunFn(func(scheduleID, configPath, envJSON string) {
		active, err := st.HasActiveRunForSchedule(context.Background(), scheduleID)
		if err != nil {
			log.Printf("[scheduler] error checking active runs for schedule %s: %v", scheduleID, err)
			return
		}
		if active {
			log.Printf("[scheduler] skipping schedule %s (already running)", scheduleID)
			return
		}

		var extraEnv map[string]string
		if envJSON != "" && envJSON != "{}" {
			_ = json.Unmarshal([]byte(envJSON), &extraEnv)
		}
		runID, startErr := handler.StartRun(context.Background(), scheduleID, configPath, extraEnv)
		if startErr != nil {
			log.Printf("[scheduler] error starting run for schedule %s: %v", scheduleID, startErr)
			return
		}
		log.Printf("[scheduler] schedule %s fired → run %s", scheduleID, runID)
	})

	// Reload persisted schedules from DB and register with scheduler
	schedRecs, err := st.ListSchedules(ctx)
	if err != nil {
		return fmt.Errorf("loading schedules: %w", err)
	}
	for _, rec := range schedRecs {
		sc := &scheduler.Schedule{
			ID:          rec.ID,
			Name:        rec.Name,
			ConfigPath:  rec.ConfigPath,
			TriggerType: scheduler.TriggerType(rec.TriggerType),
			CronExpr:    rec.CronExpr,
			RunAt:       rec.RunAt,
			Enabled:     rec.Enabled,
			EnvJSON:     rec.EnvJSON,
		}
		if addErr := sched.Add(sc); addErr != nil {
			log.Printf("[server] reloading schedule %s: %v", rec.ID, addErr)
		}
	}

	sched.Start()
	defer sched.Stop()

	// Build gRPC server with auth interceptors
	grpcSrv := grpc.NewServer(
		grpc.UnaryInterceptor(auth.UnaryInterceptor(st)),
		grpc.StreamInterceptor(auth.StreamInterceptor(st)),
	)
	runner.RegisterJobServiceServer(grpcSrv, handler)

	// Start gRPC listener
	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("gRPC listen %s: %w", cfg.GRPCAddr, err)
	}

	// Health check HTTP server
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	httpSrv := &http.Server{
		Addr:    cfg.HTTPAddr,
		Handler: mux,
	}

	// Graceful shutdown on SIGINT / SIGTERM
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		log.Printf("[server] gRPC listening on %s", cfg.GRPCAddr)
		if err := grpcSrv.Serve(lis); err != nil {
			log.Printf("[server] gRPC serve error: %v", err)
		}
	}()
	go func() {
		log.Printf("[server] health check HTTP on %s", cfg.HTTPAddr)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("[server] HTTP serve error: %v", err)
		}
	}()

	log.Printf("[server] ready — %d schedule(s) loaded", len(schedRecs))
	<-quit
	log.Println("[server] shutting down…")
	grpcSrv.GracefulStop()
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
	log.Println("[server] bye")
	return nil
}
