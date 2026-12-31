package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"

	"git.gotunix.net/samples-golang/ansible/gen/runner"
	"git.gotunix.net/samples-golang/ansible/internal/config"
)

// ---------------------------------------------------------------------------
// CLI config file helpers
// ---------------------------------------------------------------------------

func cliConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".go-runner", "config.yaml")
}

func loadCLIConfig() *config.CLIConfig {
	path := cliConfigPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return &config.CLIConfig{Server: "localhost:50051"}
	}
	cfg := &config.CLIConfig{}
	// Simple YAML parse (just key: value lines)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "server:") {
			cfg.Server = strings.TrimSpace(strings.TrimPrefix(line, "server:"))
		}
		if strings.HasPrefix(line, "token:") {
			cfg.Token = strings.TrimSpace(strings.TrimPrefix(line, "token:"))
		}
	}
	return cfg
}

func saveCLIConfig(cfg *config.CLIConfig) error {
	path := cliConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	content := fmt.Sprintf("server: %s\ntoken: %s\ntls: false\n",
		cfg.Server, cfg.Token)
	return os.WriteFile(path, []byte(content), 0600)
}

// ---------------------------------------------------------------------------
// gRPC client factory
// ---------------------------------------------------------------------------

func newClient(serverAddr, token string) (runner.JobServiceClient, *grpc.ClientConn, error) {
	conn, err := grpc.NewClient(serverAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("connecting to %s: %w", serverAddr, err)
	}
	return runner.NewJobServiceClient(conn), conn, nil
}

func authCtx(ctx context.Context, token string) context.Context {
	if token == "" {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
}

// ---------------------------------------------------------------------------
// main
// ---------------------------------------------------------------------------

func main() {
	cliCfg := loadCLIConfig()

	var serverFlag string

	root := &cobra.Command{
		Use:   "go-runner",
		Short: "go-runner CLI — manage and monitor jobs",
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			if serverFlag != "" {
				cliCfg.Server = serverFlag
			}
		},
	}
	root.PersistentFlags().StringVar(&serverFlag, "server", "", "gRPC server address (overrides ~/.go-runner/config.yaml)")

	// ── run ─────────────────────────────────────────────────────────────────
	var (
		runEnv    []string
		runFollow bool
	)
	runCmd := &cobra.Command{
		Use:   "run <config>",
		Short: "Run a task config ad-hoc",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := newClient(cliCfg.Server, cliCfg.Token)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()

			envMap := parseEnvFlags(runEnv)
			ctx := authCtx(context.Background(), cliCfg.Token)

			resp, err := client.RunJob(ctx, &runner.RunJobRequest{
				ConfigPath: args[0],
				Env:        envMap,
			})
			if err != nil {
				return fmt.Errorf("RunJob: %w", err)
			}
			fmt.Printf("✓ Run started: %s\n", resp.RunId)

			if runFollow {
				return followAllLogs(ctx, client, resp.RunId)
			}
			return nil
		},
	}
	runCmd.Flags().StringArrayVar(&runEnv, "env", nil, "Environment variable overrides (KEY=VALUE)")
	runCmd.Flags().BoolVar(&runFollow, "follow", false, "Stream all job logs to stdout")
	root.AddCommand(runCmd)

	// ── status ──────────────────────────────────────────────────────────────
	statusCmd := &cobra.Command{
		Use:   "status [run-id]",
		Short: "Show run status",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := newClient(cliCfg.Server, cliCfg.Token)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()
			ctx := context.Background()

			if len(args) > 0 {
				return showRun(ctx, client, args[0])
			}
			return listRuns(ctx, client)
		},
	}
	root.AddCommand(statusCmd)

	// ── logs ────────────────────────────────────────────────────────────────
	logsCmd := &cobra.Command{
		Use:   "logs <run-id> [job-name]",
		Short: "Stream logs for a specific job or all jobs in a run",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := newClient(cliCfg.Server, cliCfg.Token)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()
			ctx := authCtx(context.Background(), cliCfg.Token)

			if len(args) == 1 {
				return followAllLogs(ctx, client, args[0])
			}
			return streamLogs(ctx, client, args[0], args[1])
		},
	}
	root.AddCommand(logsCmd)

	// ── cancel ──────────────────────────────────────────────────────────────
	cancelCmd := &cobra.Command{
		Use:   "cancel <run-id>",
		Short: "Cancel an in-progress run",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := newClient(cliCfg.Server, cliCfg.Token)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()
			ctx := authCtx(context.Background(), cliCfg.Token)
			resp, err := client.CancelRun(ctx, &runner.CancelRunRequest{RunId: args[0]})
			if err != nil {
				return err
			}
			if resp.Ok {
				fmt.Printf("✓ Run %s cancelled\n", args[0])
			} else {
				fmt.Printf("✗ Run %s not found or already finished\n", args[0])
			}
			return nil
		},
	}
	root.AddCommand(cancelCmd)

	// ── schedule ─────────────────────────────────────────────────────────────
	schedCmd := &cobra.Command{Use: "schedule", Short: "Manage job schedules"}

	var (
		schedName string
		schedAt   string
		schedCron string
		schedEnv  []string
	)
	schedCreateCmd := &cobra.Command{
		Use:   "create <config>",
		Short: "Create a new schedule",
		Long: `Create a schedule from a tasks YAML file.

Schedule details (cron/at, name) can be provided via flags or embedded in the
YAML file under a top-level "schedule:" key. CLI flags take precedence.

Examples:
  go-runner schedule create tasks.yaml --cron "0 20 * * SAT" --name "Weekly deploy"
  go-runner schedule create tasks.yaml --at "2026-07-20 20:00"
  go-runner schedule create tasks.yaml  (reads schedule from YAML)`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := newClient(cliCfg.Server, cliCfg.Token)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()
			ctx := authCtx(context.Background(), cliCfg.Token)

			req := &runner.CreateScheduleRequest{
				ConfigPath: args[0],
				Env:        parseEnvFlags(schedEnv),
			}

			// Determine schedule source: CLI flags take precedence over YAML
			hasExplicitTrigger := schedCron != "" || schedAt != ""
			hasExplicitName := schedName != ""

			if !hasExplicitTrigger {
				// Read schedule from YAML
				taskCfg, loadErr := config.LoadTaskConfig(args[0])
				if loadErr != nil {
					return fmt.Errorf("loading task config: %w", loadErr)
				}
				if taskCfg.Schedule == nil {
					return fmt.Errorf("no schedule specified via --cron/--at, and no 'schedule:' section found in %q", args[0])
				}
				sc := taskCfg.Schedule
				switch {
				case sc.Cron != "" && sc.At != "":
					return fmt.Errorf("schedule in %q has both 'cron' and 'at' — use only one", args[0])
				case sc.Cron != "":
					req.TriggerType = runner.TriggerType_RECURRING
					req.CronExpr = sc.Cron
				case sc.At != "":
					t, parseErr := time.ParseInLocation("2006-01-02 15:04", sc.At, time.Local)
					if parseErr != nil {
						return fmt.Errorf("invalid 'at' in schedule (expected 'YYYY-MM-DD HH:MM'): %w", parseErr)
					}
					req.TriggerType = runner.TriggerType_ONE_TIME
					req.RunAt = timestamppb.New(t)
				default:
					return fmt.Errorf("schedule in %q has neither 'cron' nor 'at'", args[0])
				}
				if !hasExplicitName {
					if sc.Name != "" {
						req.Name = sc.Name
					} else {
						req.Name = taskCfg.Name
					}
				}
			}

			// Apply CLI flag overrides (always win)
			if hasExplicitName {
				req.Name = schedName
			}
			switch {
			case schedCron != "":
				req.TriggerType = runner.TriggerType_RECURRING
				req.CronExpr = schedCron
			case schedAt != "":
				t, parseErr := time.ParseInLocation("2006-01-02 15:04", schedAt, time.Local)
				if parseErr != nil {
					return fmt.Errorf("invalid --at format (expected 'YYYY-MM-DD HH:MM'): %w", parseErr)
				}
				req.TriggerType = runner.TriggerType_ONE_TIME
				req.RunAt = timestamppb.New(t)
			}

			if req.Name == "" {
				return fmt.Errorf("schedule name is required — provide --name or add a 'schedule:' section with a name field in the YAML")
			}

			sched, err := client.CreateSchedule(ctx, req)
			if err != nil {
				return err
			}
			fmt.Printf("✓ Schedule created: %s  (id: %s)\n", sched.Name, sched.Id)
			return nil
		},
	}
	schedCreateCmd.Flags().StringVar(&schedName, "name", "", "Human-readable schedule name")
	schedCreateCmd.Flags().StringVar(&schedAt, "at", "", "One-time: run at 'YYYY-MM-DD HH:MM'")
	schedCreateCmd.Flags().StringVar(&schedCron, "cron", "", "Recurring: cron expression e.g. '0 20 * * SAT'")
	schedCreateCmd.Flags().StringArrayVar(&schedEnv, "env", nil, "Environment variable overrides")
	schedCmd.AddCommand(schedCreateCmd)

	schedListCmd := &cobra.Command{
		Use:   "list",
		Short: "List all schedules",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := newClient(cliCfg.Server, cliCfg.Token)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()
			resp, err := client.ListSchedules(context.Background(), &runner.ListSchedulesRequest{})
			if err != nil {
				return err
			}
			printSchedules(resp.Schedules)
			return nil
		},
	}
	schedCmd.AddCommand(schedListCmd)

	schedEnableCmd := &cobra.Command{
		Use:   "enable <id>",
		Short: "Enable a schedule",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return setScheduleEnabled(cliCfg, args[0], true)
		},
	}
	schedCmd.AddCommand(schedEnableCmd)

	schedDisableCmd := &cobra.Command{
		Use:   "disable <id>",
		Short: "Disable a schedule",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return setScheduleEnabled(cliCfg, args[0], false)
		},
	}
	schedCmd.AddCommand(schedDisableCmd)

	schedDeleteCmd := &cobra.Command{
		Use:   "delete <id | config>",
		Short: "Delete a schedule by ID or config path",
		Long: `Delete a schedule by its ID, or by pointing to the task YAML it was created from.

Examples:
  go-runner schedule delete <schedule-id>
  go-runner schedule delete tasks.yaml`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := newClient(cliCfg.Server, cliCfg.Token)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()
			ctx := authCtx(context.Background(), cliCfg.Token)

			arg := args[0]

			// If the arg looks like a schedule ID (UUID format), delete directly
			if looksLikeUUID(arg) {
				_, err = client.DeleteSchedule(ctx, &runner.DeleteScheduleRequest{Id: arg})
				if err != nil {
					return err
				}
				fmt.Printf("✓ Schedule %s deleted\n", arg)
				return nil
			}

			// Otherwise, treat arg as a config file path — list schedules and match
			listResp, err := client.ListSchedules(ctx, &runner.ListSchedulesRequest{})
			if err != nil {
				return fmt.Errorf("listing schedules: %w", err)
			}

			var matched []*runner.Schedule
			for _, s := range listResp.Schedules {
				if s.ConfigPath == arg || filepath.Base(s.ConfigPath) == filepath.Base(arg) {
					matched = append(matched, s)
				}
			}

			if len(matched) == 0 {
				return fmt.Errorf("no schedules found matching config %q", arg)
			}

			for _, s := range matched {
				_, err = client.DeleteSchedule(ctx, &runner.DeleteScheduleRequest{Id: s.Id})
				if err != nil {
					fmt.Fprintf(os.Stderr, "✗ failed to delete schedule %s (%s): %v\n", s.Id, s.Name, err)
					continue
				}
				fmt.Printf("✓ Schedule %s (%s) deleted\n", s.Id, s.Name)
			}
			return nil
		},
	}
	schedCmd.AddCommand(schedDeleteCmd)
	root.AddCommand(schedCmd)

	// ── auth ─────────────────────────────────────────────────────────────────
	authCmd := &cobra.Command{Use: "auth", Short: "Manage authentication"}

	var loginToken string
	loginCmd := &cobra.Command{
		Use:   "login",
		Short: "Save server address and token to ~/.go-runner/config.yaml",
		RunE: func(cmd *cobra.Command, args []string) error {
			cliCfg.Token = loginToken
			if err := saveCLIConfig(cliCfg); err != nil {
				return err
			}
			fmt.Printf("✓ Saved config to %s\n", cliConfigPath())
			return nil
		},
	}
	loginCmd.Flags().StringVar(&loginToken, "token", "", "API bearer token (required)")
	_ = loginCmd.MarkFlagRequired("token")
	authCmd.AddCommand(loginCmd)

	whoamiCmd := &cobra.Command{
		Use:   "whoami",
		Short: "Show current auth context",
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Printf("Server: %s\n", cliCfg.Server)
			if cliCfg.Token != "" {
				display := cliCfg.Token
				if len(display) > 12 {
					display = display[:8] + "..." + display[len(display)-4:]
				}
				fmt.Printf("Token:  %s\n", display)
			} else {
				fmt.Println("Token:  (none)")
			}
			return nil
		},
	}
	authCmd.AddCommand(whoamiCmd)

	tokenCmd := &cobra.Command{Use: "token", Short: "Manage API tokens"}

	var tokenName, tokenExpires string
	tokenCreateCmd := &cobra.Command{
		Use:   "create",
		Short: "Create a new API token",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := newClient(cliCfg.Server, cliCfg.Token)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()
			ctx := authCtx(context.Background(), cliCfg.Token)

			req := &runner.CreateTokenRequest{Name: tokenName}
			if tokenExpires != "" {
				d, durationErr := time.ParseDuration(tokenExpires)
				if durationErr != nil {
					// Try NNd format
					var days int
					_, _ = fmt.Sscanf(tokenExpires, "%dd", &days)
					if days > 0 {
						d = time.Duration(days) * 24 * time.Hour
					} else {
						return fmt.Errorf("invalid duration %q", tokenExpires)
					}
				}
				t := time.Now().Add(d)
				req.ExpiresAt = timestamppb.New(t)
			}

			resp, err := client.CreateToken(ctx, req)
			if err != nil {
				return err
			}
			fmt.Printf("✓ Token created (save this — shown only once):\n")
			fmt.Printf("  ID:    %s\n", resp.Id)
			fmt.Printf("  Name:  %s\n", resp.Name)
			fmt.Printf("  Token: %s\n", resp.Token)
			return nil
		},
	}
	tokenCreateCmd.Flags().StringVar(&tokenName, "name", "", "Token label (required)")
	tokenCreateCmd.Flags().StringVar(&tokenExpires, "expires", "", "Expiry duration e.g. 90d or 720h")
	_ = tokenCreateCmd.MarkFlagRequired("name")
	tokenCmd.AddCommand(tokenCreateCmd)

	tokenListCmd := &cobra.Command{
		Use:   "list",
		Short: "List all API tokens",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := newClient(cliCfg.Server, cliCfg.Token)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()
			ctx := authCtx(context.Background(), cliCfg.Token)
			resp, err := client.ListTokens(ctx, &runner.ListTokensRequest{})
			if err != nil {
				return err
			}
			fmt.Printf("%-36s  %-20s  %-8s  %s\n", "ID", "NAME", "REVOKED", "CREATED")
			for _, t := range resp.Tokens {
				revoked := "no"
				if t.Revoked {
					revoked = "yes"
				}
				fmt.Printf("%-36s  %-20s  %-8s  %s\n",
					t.Id, t.Name, revoked,
					t.CreatedAt.AsTime().Local().Format("2006-01-02 15:04 MST"))
			}
			return nil
		},
	}
	tokenCmd.AddCommand(tokenListCmd)

	tokenRevokeCmd := &cobra.Command{
		Use:   "revoke <id>",
		Short: "Revoke an API token",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := newClient(cliCfg.Server, cliCfg.Token)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()
			ctx := authCtx(context.Background(), cliCfg.Token)
			_, err = client.RevokeToken(ctx, &runner.RevokeTokenRequest{Id: args[0]})
			if err != nil {
				return err
			}
			fmt.Printf("✓ Token %s revoked\n", args[0])
			return nil
		},
	}
	tokenCmd.AddCommand(tokenRevokeCmd)
	authCmd.AddCommand(tokenCmd)
	root.AddCommand(authCmd)

	// ── history ─────────────────────────────────────────────────────────────
	historyCmd := &cobra.Command{
		Use:   "history",
		Short: "Manage execution history",
	}
	historyClearCmd := &cobra.Command{
		Use:   "clear",
		Short: "Clear all run history, logs, and report HTML files",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := newClient(cliCfg.Server, cliCfg.Token)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()
			ctx := authCtx(context.Background(), cliCfg.Token)
			_, err = client.ClearHistory(ctx, &runner.ClearHistoryRequest{})
			if err != nil {
				return fmt.Errorf("ClearHistory: %w", err)
			}
			fmt.Println("✓ Successfully cleared all run history, logs, and HTML reports from the server.")
			return nil
		},
	}
	historyCmd.AddCommand(historyClearCmd)
	root.AddCommand(historyCmd)

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

// ---------------------------------------------------------------------------
// Output helpers
// ---------------------------------------------------------------------------

func showRun(ctx context.Context, client runner.JobServiceClient, runID string) error {
	run, err := client.GetRun(ctx, &runner.GetRunRequest{RunId: runID})
	if err != nil {
		return err
	}
	fmt.Printf("Run ID:   %s\n", run.RunId)
	fmt.Printf("Config:   %s\n", run.ConfigPath)
	fmt.Printf("Status:   %s\n", statusIcon(run.Status))
	fmt.Printf("Started:  %s\n", run.StartedAt.AsTime().Local().Format(time.RFC3339))
	if run.FinishedAt != nil {
		fmt.Printf("Finished: %s\n", run.FinishedAt.AsTime().Local().Format(time.RFC3339))
	}
	fmt.Println()
	fmt.Printf("%-40s  %-12s  %-10s  %s\n", "JOB", "GROUP", "STATE", "DURATION")
	for _, j := range run.Jobs {
		fmt.Printf("%-40s  %-12s  %-10s  %dms\n",
			j.JobName, j.GroupName, statusIcon(j.State), j.DurationMs)
	}
	return nil
}

func listRuns(ctx context.Context, client runner.JobServiceClient) error {
	resp, err := client.ListRuns(ctx, &runner.ListRunsRequest{Limit: 20})
	if err != nil {
		return err
	}
	fmt.Printf("%-36s  %-10s  %-50s  %s\n", "RUN ID", "STATUS", "CONFIG", "STARTED")
	for _, r := range resp.Runs {
		fmt.Printf("%-36s  %-10s  %-50s  %s\n",
			r.RunId, statusIcon(r.Status),
			truncate(r.ConfigPath, 50),
			r.StartedAt.AsTime().Local().Format("2006-01-02 15:04:05 MST"))
	}
	return nil
}

func streamLogs(ctx context.Context, client runner.JobServiceClient, runID, jobName string) error {
	stream, err := client.StreamLogs(ctx, &runner.StreamLogsRequest{
		RunId:   runID,
		JobName: jobName,
	})
	if err != nil {
		return fmt.Errorf("StreamLogs: %w", err)
	}
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if chunk.IsEof {
			return nil
		}
		// stderr in a slightly different format so operators can distinguish
		if chunk.Stream == "stderr" {
			fmt.Fprintf(os.Stderr, "[stderr] %s\n", chunk.Data)
		} else {
			fmt.Println(chunk.Data)
		}
	}
}

func followAllLogs(ctx context.Context, client runner.JobServiceClient, runID string) error {
	// Watch for job events so we know what jobs exist
	watchStream, err := client.WatchRun(ctx, &runner.WatchRunRequest{RunId: runID})
	if err != nil {
		return fmt.Errorf("WatchRun: %w", err)
	}
	seen := make(map[string]bool)
	for {
		evt, err := watchStream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !seen[evt.JobName] {
			seen[evt.JobName] = true
			go func(jn string) {
				fmt.Printf("\n=== %s ===\n", jn)
				_ = streamLogs(ctx, client, runID, jn)
			}(evt.JobName)
		}
	}
}

func printSchedules(schedules []*runner.Schedule) {
	fmt.Printf("%-36s  %-30s  %-12s  %-8s  %s\n", "ID", "NAME", "TYPE", "ENABLED", "NEXT RUN")
	for _, s := range schedules {
		triggerType := "ad-hoc"
		switch s.TriggerType {
		case runner.TriggerType_ONE_TIME:
			triggerType = "one-time"
		case runner.TriggerType_RECURRING:
			triggerType = "recurring"
		}
		enabled := "yes"
		if !s.Enabled {
			enabled = "no"
		}
		nextRun := "-"
		if s.NextRun != nil {
			nextRun = s.NextRun.AsTime().Local().Format("2006-01-02 15:04 MST")
		} else if s.RunAt != nil {
			nextRun = s.RunAt.AsTime().Local().Format("2006-01-02 15:04 MST")
		}
		fmt.Printf("%-36s  %-30s  %-12s  %-8s  %s\n",
			s.Id, s.Name, triggerType, enabled, nextRun)
	}
}

func setScheduleEnabled(cliCfg *config.CLIConfig, id string, enabled bool) error {
	client, conn, err := newClient(cliCfg.Server, cliCfg.Token)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	ctx := authCtx(context.Background(), cliCfg.Token)
	_, err = client.UpdateSchedule(ctx, &runner.UpdateScheduleRequest{
		Id:      id,
		Enabled: enabled,
	})
	if err != nil {
		return err
	}
	state := "enabled"
	if !enabled {
		state = "disabled"
	}
	fmt.Printf("✓ Schedule %s %s\n", id, state)
	return nil
}

func parseEnvFlags(flags []string) map[string]string {
	m := make(map[string]string)
	for _, f := range flags {
		parts := strings.SplitN(f, "=", 2)
		if len(parts) == 2 {
			m[parts[0]] = parts[1]
		}
	}
	return m
}

func statusIcon(s string) string {
	switch s {
	case "success":
		return "✅ success"
	case "failed":
		return "❌ failed"
	case "failed_ignored":
		return "⚠️  failed_ignored"
	case "running":
		return "🔄 running"
	case "cancelled":
		return "🚫 cancelled"
	case "skipped":
		return "⏭  skipped"
	case "disabled":
		return "💤 disabled"
	default:
		return s
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "..." + s[len(s)-n+3:]
}

func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	return s[8] == '-' && s[13] == '-' && s[18] == '-' && s[23] == '-'
}
