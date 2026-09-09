// Package grpcserver implements the JobService gRPC server.
package grpcserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"git.gotunix.net/samples-golang/ansible/gen/runner"
	"git.gotunix.net/samples-golang/ansible/internal/auth"
	"git.gotunix.net/samples-golang/ansible/internal/config"
	"git.gotunix.net/samples-golang/ansible/internal/engine"
	"git.gotunix.net/samples-golang/ansible/internal/notify"
	"git.gotunix.net/samples-golang/ansible/internal/scheduler"
	"git.gotunix.net/samples-golang/ansible/internal/store"
)

// Server implements runner.JobServiceServer.
type Server struct {
	runner.UnimplementedJobServiceServer

	store      *store.Store
	engine     *engine.Engine
	scheduler  *scheduler.Scheduler
	reportsDir string
	configsDir string
	notifier   *notify.Sender

	// in-flight run tracking
	mu      sync.RWMutex
	cancels map[string]context.CancelFunc      // runID → cancel
	watches map[string][]chan *runner.JobEvent // runID → subscribers
}

// New creates a new gRPC server handler.
func New(st *store.Store, eng *engine.Engine, sched *scheduler.Scheduler, reportsDir string, configsDir string, notifier *notify.Sender) *Server {
	s := &Server{
		store:      st,
		engine:     eng,
		scheduler:  sched,
		reportsDir: reportsDir,
		configsDir: configsDir,
		notifier:   notifier,
		cancels:    make(map[string]context.CancelFunc),
		watches:    make(map[string][]chan *runner.JobEvent),
	}
	return s
}

func (s *Server) resolveConfigPath(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if _, err := os.Stat(path); err == nil {
		return path
	}
	if s.configsDir != "" {
		fullPath := filepath.Join(s.configsDir, path)
		if _, err := os.Stat(fullPath); err == nil {
			return fullPath
		}
	}
	return path
}

// ---------------------------------------------------------------------------
// Execution RPCs
// ---------------------------------------------------------------------------

// StartRun starts a job run programmatically (used by the scheduler).
// It is equivalent to RunJob but takes plain Go types instead of proto.
func (s *Server) StartRun(ctx context.Context, scheduleID, configPath string, extraEnv map[string]string) (string, error) {
	resolvedPath := s.resolveConfigPath(configPath)
	cfg, err := config.LoadTaskConfig(resolvedPath)
	if err != nil {
		return "", fmt.Errorf("loading config %q: %w", resolvedPath, err)
	}
	return s.launchRun(ctx, scheduleID, resolvedPath, cfg, extraEnv)
}

func (s *Server) RunJob(ctx context.Context, req *runner.RunJobRequest) (*runner.RunJobResponse, error) {
	resolvedPath := s.resolveConfigPath(req.ConfigPath)
	cfg, err := config.LoadTaskConfig(resolvedPath)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "loading config: %v", err)
	}
	runID, err := s.launchRun(ctx, "", resolvedPath, cfg, req.Env)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "launching run: %v", err)
	}
	return &runner.RunJobResponse{RunId: runID}, nil
}

// launchRun is the shared implementation for RunJob and StartRun.
func (s *Server) launchRun(ctx context.Context, scheduleID, configPath string, cfg *config.TaskConfig, extraEnv map[string]string) (string, error) {
	runID := uuid.NewString()
	if err := s.store.CreateRun(ctx, runID, scheduleID, configPath); err != nil {
		return "", fmt.Errorf("creating run record: %w", err)
	}

	// Pre-create the sharded reports folder so the user's scripts don't have to run mkdir -p
	if len(runID) >= 4 {
		shardDir := filepath.Join(s.reportsDir, runID[0:2], runID[2:4])
		if err := os.MkdirAll(shardDir, 0755); err != nil {
			log.Printf("[server] ERROR pre-creating report directory %q: %v", shardDir, err)
		} else {
			log.Printf("[server] Successfully pre-created report directory %q", shardDir)
		}
	}

	// Build per-job notification map (only jobs with explicit config)
	notifyMap := notify.BuildNotificationMap(cfg)

	// Resolve top-level run-level notification config
	var runNC config.ResolvedNotification
	if cfg.Notifications != nil {
		runNC = config.ResolveNotification(nil, nil, cfg.Notifications)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancels[runID] = cancel
	s.mu.Unlock()

	go func() {
		var logWG sync.WaitGroup

		defer func() {
			s.mu.Lock()
			delete(s.cancels, runID)
			s.mu.Unlock()
			cancel()
			s.engine.CleanupRun(runID)
		}()

		// Send run-level "started" notification
		if !s.notifier.Disabled() && runNC.Email != "" && runNC.OnStart {
			go func() {
				if err := s.notifier.SendRunStarted(runID, cfg.Name, runNC.Email); err != nil {
					log.Printf("[server] notify run start %s: %v", runID, err)
				}
			}()
		}

		finalStatus := "success"
		err := s.engine.RunConfig(runCtx, runID, cfg, extraEnv, func(j *engine.Job) {
			_ = s.store.UpsertJobEvent(context.Background(),
				runID, j.Name, j.GroupName, j.State, j.DurationMs)
			s.broadcastJobEvent(runID, &runner.JobEvent{
				RunId:      runID,
				JobName:    j.Name,
				GroupName:  j.GroupName,
				State:      j.State,
				DurationMs: j.DurationMs,
				Timestamp:  timestamppb.Now(),
			})

			// Per-job notifications (only if explicitly configured at job/task level)
			if !s.notifier.Disabled() {
				key := notify.JoinGroupJob(j.GroupName, j.Name)
				if nc, ok := notifyMap[key]; ok && nc.Email != "" {
					s.dispatchNotification(runID, j, nc)
				}
			}
		})

		if err != nil {
			log.Printf("[server] run %s error: %v", runID, err)
			finalStatus = "failed"
		}

		if finalStatus == "success" {
			events, _ := s.store.ListJobEvents(context.Background(), runID)
			for _, e := range events {
				if e.State == engine.StateFailed {
					finalStatus = "failed"
					break
				}
			}
		}

		logWG.Wait()
		_ = s.store.FinishRun(context.Background(), runID, finalStatus)
		s.closeWatchers(runID)
		log.Printf("[server] run %s finished with status %s", runID, finalStatus)

		// Send run-level "finished" notification
		s.dispatchRunFinished(runID, cfg.Name, finalStatus, runNC)
	}()

	return runID, nil
}

func (s *Server) dispatchNotification(runID string, j *engine.Job, nc config.ResolvedNotification) {
	switch j.State {
	case engine.StateRunning:
		if nc.OnStart {
			go func() {
				if err := s.notifier.SendJobStarted(runID, j.Name, j.GroupName, nc.Email); err != nil {
					log.Printf("[server] notify start %s/%s: %v", j.GroupName, j.Name, err)
				}
			}()
		}
	case engine.StateSuccess:
		if nc.OnSuccess {
			go func() {
				if err := s.notifier.SendJobSuccess(runID, j.Name, j.GroupName, j.DurationMs, nc.Email); err != nil {
					log.Printf("[server] notify success %s/%s: %v", j.GroupName, j.Name, err)
				}
			}()
		}
	case engine.StateFailed, engine.StateFailedIgnored:
		if nc.OnFailure {
			go func() {
				if err := s.notifier.SendJobFailed(runID, j.Name, j.GroupName, j.DurationMs, nc.Email); err != nil {
					log.Printf("[server] notify failure %s/%s: %v", j.GroupName, j.Name, err)
				}
			}()
		}
	}
}

func (s *Server) dispatchRunFinished(runID, taskName, status string, nc config.ResolvedNotification) {
	if s.notifier.Disabled() || nc.Email == "" {
		return
	}
	switch status {
	case "success":
		if nc.OnSuccess {
			go func() {
				if err := s.notifier.SendRunFinished(runID, taskName, status, nc.Email); err != nil {
					log.Printf("[server] notify run finish %s: %v", runID, err)
				}
			}()
		}
	case "failed", "cancelled":
		if nc.OnFailure {
			go func() {
				if err := s.notifier.SendRunFinished(runID, taskName, status, nc.Email); err != nil {
					log.Printf("[server] notify run finish %s: %v", runID, err)
				}
			}()
		}
	}
}

func (s *Server) CancelRun(ctx context.Context, req *runner.CancelRunRequest) (*runner.CancelRunResponse, error) {
	s.mu.RLock()
	cancel, ok := s.cancels[req.RunId]
	s.mu.RUnlock()
	if !ok {
		return &runner.CancelRunResponse{Ok: false}, nil
	}
	cancel()
	_ = s.store.FinishRun(ctx, req.RunId, "cancelled")
	return &runner.CancelRunResponse{Ok: true}, nil
}

// ---------------------------------------------------------------------------
// Scheduling RPCs
// ---------------------------------------------------------------------------

func (s *Server) CreateSchedule(ctx context.Context, req *runner.CreateScheduleRequest) (*runner.Schedule, error) {
	id := uuid.NewString()

	envJSON, _ := json.Marshal(req.Env)

	rec := store.ScheduleRecord{
		ID:          id,
		Name:        req.Name,
		ConfigPath:  req.ConfigPath,
		TriggerType: int(req.TriggerType),
		EnvJSON:     string(envJSON),
		Enabled:     true,
	}
	if req.CronExpr != "" {
		rec.CronExpr = req.CronExpr
	}
	if req.RunAt != nil {
		t := req.RunAt.AsTime()
		rec.RunAt = &t
	}

	if err := s.store.CreateSchedule(ctx, rec); err != nil {
		return nil, status.Errorf(codes.Internal, "storing schedule: %v", err)
	}

	sched := &scheduler.Schedule{
		ID:          id,
		Name:        req.Name,
		ConfigPath:  req.ConfigPath,
		TriggerType: scheduler.TriggerType(req.TriggerType),
		CronExpr:    rec.CronExpr,
		RunAt:       rec.RunAt,
		Enabled:     true,
		EnvJSON:     string(envJSON),
	}
	if err := s.scheduler.Add(sched); err != nil {
		return nil, status.Errorf(codes.Internal, "registering schedule: %v", err)
	}

	return scheduleToProto(rec, s.scheduler.NextRun(id)), nil
}

func (s *Server) UpdateSchedule(ctx context.Context, req *runner.UpdateScheduleRequest) (*runner.Schedule, error) {
	var runAt *time.Time
	if req.RunAt != nil {
		t := req.RunAt.AsTime()
		runAt = &t
	}
	if err := s.store.UpdateSchedule(ctx, req.Id, req.Enabled, req.CronExpr, runAt); err != nil {
		return nil, status.Errorf(codes.Internal, "updating schedule: %v", err)
	}
	if err := s.scheduler.Update(req.Id, req.Enabled, req.CronExpr, runAt); err != nil {
		log.Printf("[server] scheduler.Update %s: %v", req.Id, err)
	}

	recs, _ := s.store.ListSchedules(ctx)
	for _, r := range recs {
		if r.ID == req.Id {
			return scheduleToProto(r, s.scheduler.NextRun(req.Id)), nil
		}
	}
	return nil, status.Errorf(codes.NotFound, "schedule %q not found", req.Id)
}

func (s *Server) DeleteSchedule(ctx context.Context, req *runner.DeleteScheduleRequest) (*runner.DeleteScheduleResponse, error) {
	_ = s.scheduler.Remove(req.Id)
	if err := s.store.DeleteSchedule(ctx, req.Id); err != nil {
		return nil, status.Errorf(codes.Internal, "deleting schedule: %v", err)
	}
	return &runner.DeleteScheduleResponse{Ok: true}, nil
}

func (s *Server) ListSchedules(ctx context.Context, _ *runner.ListSchedulesRequest) (*runner.ListSchedulesResponse, error) {
	recs, err := s.store.ListSchedules(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "listing schedules: %v", err)
	}
	var protos []*runner.Schedule
	for _, r := range recs {
		protos = append(protos, scheduleToProto(r, s.scheduler.NextRun(r.ID)))
	}
	return &runner.ListSchedulesResponse{Schedules: protos}, nil
}

// ---------------------------------------------------------------------------
// Run observability RPCs
// ---------------------------------------------------------------------------

func (s *Server) GetRun(ctx context.Context, req *runner.GetRunRequest) (*runner.Run, error) {
	rec, err := s.store.GetRun(ctx, req.RunId)
	if err != nil || rec == nil {
		return nil, status.Errorf(codes.NotFound, "run %q not found", req.RunId)
	}
	events, _ := s.store.ListJobEvents(ctx, req.RunId)
	return runToProto(*rec, events), nil
}

func (s *Server) ListRuns(ctx context.Context, req *runner.ListRunsRequest) (*runner.ListRunsResponse, error) {
	limit := int(req.Limit)
	if limit == 0 {
		limit = 50
	}
	recs, total, err := s.store.ListRuns(ctx, limit, int(req.Offset), req.Status, req.JobNameFilter, req.ClusterFilter, req.DateFilter)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "listing runs: %v", err)
	}
	var protos []*runner.Run
	for _, r := range recs {
		protos = append(protos, runToProto(r, nil))
	}
	return &runner.ListRunsResponse{Runs: protos, Total: int32(total)}, nil
}

// ---------------------------------------------------------------------------
// Streaming RPCs
// ---------------------------------------------------------------------------

func (s *Server) WatchRun(req *runner.WatchRunRequest, stream runner.JobService_WatchRunServer) error {
	ch := make(chan *runner.JobEvent, 64)

	s.mu.Lock()
	s.watches[req.RunId] = append(s.watches[req.RunId], ch)
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		watchers := s.watches[req.RunId]
		for i, w := range watchers {
			if w == ch {
				s.watches[req.RunId] = append(watchers[:i], watchers[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
	}()

	// Send existing job events for already-in-progress runs
	events, _ := s.store.ListJobEvents(stream.Context(), req.RunId)
	for _, e := range events {
		if err := stream.Send(&runner.JobEvent{
			RunId:      e.RunID,
			JobName:    e.JobName,
			GroupName:  e.GroupName,
			State:      e.State,
			DurationMs: e.DurationMs,
			Timestamp:  timestamppb.New(e.RecordedAt),
		}); err != nil {
			return err
		}
	}

	for {
		select {
		case evt, ok := <-ch:
			if !ok {
				return nil // run finished
			}
			if err := stream.Send(evt); err != nil {
				return err
			}
		case <-stream.Context().Done():
			return nil
		}
	}
}

func (s *Server) StreamLogs(req *runner.StreamLogsRequest, stream runner.JobService_StreamLogsServer) error {
	shard := ""
	if len(req.RunId) >= 4 {
		shard = fmt.Sprintf("%s/%s", req.RunId[0:2], req.RunId[2:4])
	}
	jobSlug := strings.ReplaceAll(req.JobName, " ", "_")
	logPath := filepath.Join(s.reportsDir, shard, fmt.Sprintf("%s_%s.log", req.RunId, jobSlug))

	file, err := os.Open(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			// No log file created yet (or failed to create), just send EOF
			return stream.Send(&runner.LogChunk{RunId: req.RunId, IsEof: true})
		}
		return status.Errorf(codes.Internal, "opening log file: %v", err)
	}
	defer file.Close()

	// Read and stream lines
	buf := make([]byte, 65536)
	lineBuf := ""
	
	for {
		n, err := file.Read(buf)
		if n > 0 {
			lineBuf += string(buf[:n])
			for {
				idx := strings.IndexByte(lineBuf, '\n')
				if idx == -1 {
					break
				}
				line := lineBuf[:idx]
				lineBuf = lineBuf[idx+1:]

				if sendErr := stream.Send(&runner.LogChunk{
					RunId:     req.RunId,
					JobName:   req.JobName,
					Stream:    "stdout", // the engine bakes ANSI coloring directly into the line
					Data:      line,
					Timestamp: timestamppb.Now(),
				}); sendErr != nil {
					return sendErr
				}
			}
		}

		if err != nil {
			if err == os.ErrClosed || err.Error() == "EOF" {
				// We reached EOF. Is the run finished?
				b, ok := s.engine.GetBroadcaster(req.RunId, req.JobName)
				if !ok || b.IsDone() {
					// Also flush the remaining lineBuf if any
					if len(lineBuf) > 0 {
						_ = stream.Send(&runner.LogChunk{
							RunId:     req.RunId,
							JobName:   req.JobName,
							Stream:    "stdout",
							Data:      lineBuf,
							Timestamp: timestamppb.Now(),
						})
					}
					_ = stream.Send(&runner.LogChunk{RunId: req.RunId, IsEof: true})
					return nil
				}
				// Job is still active, wait for more data to be written
				time.Sleep(100 * time.Millisecond)
				continue
			}
			return err
		}
	}
}

// ---------------------------------------------------------------------------
// Token RPCs
// ---------------------------------------------------------------------------

func (s *Server) CreateToken(ctx context.Context, req *runner.CreateTokenRequest) (*runner.CreateTokenResponse, error) {
	plaintext, hash, err := auth.GenerateToken()
	if err != nil {
		return nil, status.Errorf(codes.Internal, "generating token: %v", err)
	}
	id := uuid.NewString()
	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		t := req.ExpiresAt.AsTime()
		expiresAt = &t
	}
	if err := s.store.CreateToken(ctx, id, req.Name, hash, expiresAt); err != nil {
		return nil, status.Errorf(codes.Internal, "storing token: %v", err)
	}
	return &runner.CreateTokenResponse{Id: id, Name: req.Name, Token: plaintext}, nil
}

func (s *Server) RevokeToken(ctx context.Context, req *runner.RevokeTokenRequest) (*runner.RevokeTokenResponse, error) {
	if err := s.store.RevokeToken(ctx, req.Id); err != nil {
		return nil, status.Errorf(codes.NotFound, "revoking token: %v", err)
	}
	return &runner.RevokeTokenResponse{Ok: true}, nil
}

func (s *Server) ListTokens(ctx context.Context, _ *runner.ListTokensRequest) (*runner.ListTokensResponse, error) {
	recs, err := s.store.ListTokens(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "listing tokens: %v", err)
	}
	var protos []*runner.TokenInfo
	for _, r := range recs {
		ti := &runner.TokenInfo{
			Id:        r.ID,
			Name:      r.Name,
			Revoked:   r.Revoked,
			CreatedAt: timestamppb.New(r.CreatedAt),
		}
		if r.LastUsed != nil {
			ti.LastUsed = timestamppb.New(*r.LastUsed)
		}
		if r.ExpiresAt != nil {
			ti.ExpiresAt = timestamppb.New(*r.ExpiresAt)
		}
		protos = append(protos, ti)
	}
	return &runner.ListTokensResponse{Tokens: protos}, nil
}

func (s *Server) ClearHistory(ctx context.Context, _ *runner.ClearHistoryRequest) (*runner.ClearHistoryResponse, error) {
	if err := s.store.ClearHistory(ctx); err != nil {
		return nil, status.Errorf(codes.Internal, "clearing database history: %v", err)
	}

	if s.reportsDir != "" {
		entries, err := os.ReadDir(s.reportsDir)
		if err == nil {
			for _, entry := range entries {
				path := filepath.Join(s.reportsDir, entry.Name())
				_ = os.RemoveAll(path)
			}
		}
	}

	log.Println("[server] run history cleared successfully")
	return &runner.ClearHistoryResponse{Ok: true}, nil
}

// ---------------------------------------------------------------------------
// Watch helpers
// ---------------------------------------------------------------------------

func (s *Server) broadcastJobEvent(runID string, evt *runner.JobEvent) {
	s.mu.RLock()
	watchersRaw := s.watches[runID]
	if len(watchersRaw) == 0 {
		s.mu.RUnlock()
		return
	}
	watchers := make([]chan *runner.JobEvent, len(watchersRaw))
	copy(watchers, watchersRaw)
	s.mu.RUnlock()

	for _, ch := range watchers {
		select {
		case ch <- evt:
		default:
		}
	}
}

func (s *Server) closeWatchers(runID string) {
	s.mu.Lock()
	watchers := s.watches[runID]
	delete(s.watches, runID)
	s.mu.Unlock()
	for _, ch := range watchers {
		close(ch)
	}
}

// ---------------------------------------------------------------------------
// Proto conversion helpers
// ---------------------------------------------------------------------------

func scheduleToProto(r store.ScheduleRecord, nextRun time.Time) *runner.Schedule {
	p := &runner.Schedule{
		Id:          r.ID,
		Name:        r.Name,
		ConfigPath:  r.ConfigPath,
		TriggerType: runner.TriggerType(r.TriggerType),
		CronExpr:    r.CronExpr,
		Enabled:     r.Enabled,
	}
	if r.RunAt != nil {
		p.RunAt = timestamppb.New(*r.RunAt)
	}
	if !nextRun.IsZero() {
		p.NextRun = timestamppb.New(nextRun)
	}
	return p
}

func runToProto(r store.RunRecord, events []store.JobEventRecord) *runner.Run {
	p := &runner.Run{
		RunId:      r.ID,
		ScheduleId: r.ScheduleID,
		ConfigPath: r.ConfigPath,
		Status:     r.Status,
		StartedAt:  timestamppb.New(r.StartedAt),
	}
	if r.FinishedAt != nil {
		p.FinishedAt = timestamppb.New(*r.FinishedAt)
	}

	latestJobs := make(map[string]store.JobEventRecord)
	var jobNames []string
	for _, e := range events {
		if _, exists := latestJobs[e.JobName]; !exists {
			jobNames = append(jobNames, e.JobName)
		}
		latestJobs[e.JobName] = e
	}

	for _, name := range jobNames {
		e := latestJobs[name]
		p.Jobs = append(p.Jobs, &runner.JobEvent{
			RunId:      e.RunID,
			JobName:    e.JobName,
			GroupName:  e.GroupName,
			State:      e.State,
			DurationMs: e.DurationMs,
			Timestamp:  timestamppb.New(e.RecordedAt),
		})
	}
	return p
}

func chunkToProto(runID string, c engine.LogChunk) *runner.LogChunk {
	return &runner.LogChunk{
		RunId:     runID,
		JobName:   c.JobName,
		Stream:    c.Stream,
		Data:      c.Data,
		IsEof:     c.IsEOF,
		Timestamp: timestamppb.New(c.Timestamp),
	}
}
