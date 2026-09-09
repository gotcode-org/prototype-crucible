// Package engine ports the py-runner job execution logic to Go.
// It executes jobs as OS subprocesses, streaming stdout/stderr in real time
// through a LogBroadcaster for each job run.
package engine

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.gotunix.net/samples-golang/ansible/internal/config"
)

// ---------------------------------------------------------------------------
// Job states
// ---------------------------------------------------------------------------

const (
	StateWaiting       = "waiting"
	StateRunning       = "running"
	StateSuccess       = "success"
	StateFailed        = "failed"
	StateFailedIgnored = "failed_ignored"
	StateSkipped       = "skipped"
	StateDisabled      = "disabled"
)

// ---------------------------------------------------------------------------
// LogChunk — a single streamed line from a subprocess
// ---------------------------------------------------------------------------

// LogChunk is a single line of output from a running job.
type LogChunk struct {
	JobName   string
	GroupName string
	Stream    string // "stdout" or "stderr"
	Data      string
	IsEOF     bool
	Timestamp time.Time
}

// ---------------------------------------------------------------------------
// LogBroadcaster — fan-out hub per job
// ---------------------------------------------------------------------------

// LogBroadcaster fans out log chunks from a single job to N subscribers.
// It also maintains an in-memory ring buffer so late-joining clients receive
// recent history before the live stream.
type LogBroadcaster struct {
	mu         sync.Mutex
	subs       map[string]chan LogChunk
	file       *os.File
	done       bool
}

func newLogBroadcaster(filePath string) *LogBroadcaster {
	var f *os.File
	if filePath != "" {
		if err := os.MkdirAll(filepath.Dir(filePath), 0755); err == nil {
			f, _ = os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		}
	}
	return &LogBroadcaster{
		subs: make(map[string]chan LogChunk),
		file: f,
	}
}

// Subscribe returns a channel for live chunks. (History is now read from file by the caller).
func (b *LogBroadcaster) Subscribe(id string) <-chan LogChunk {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch := make(chan LogChunk, 256)
	b.subs[id] = ch
	return ch
}

// Unsubscribe removes a subscriber and closes its channel.
func (b *LogBroadcaster) Unsubscribe(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ch, ok := b.subs[id]; ok {
		close(ch)
		delete(b.subs, id)
	}
}

// publish sends a chunk to all subscribers and appends it to the file.
func (b *LogBroadcaster) publish(chunk LogChunk) {
	b.mu.Lock()
	defer b.mu.Unlock()
	
	if b.file != nil {
		data := chunk.Data
		if chunk.Stream == "stderr" {
			data = "\x1b[31m" + data + "\x1b[0m"
		}
		b.file.WriteString(data + "\n")
	}

	// Fan out — drop if subscriber channel is full (never stall the engine)
	for _, ch := range b.subs {
		select {
		case ch <- chunk:
		default:
		}
	}
}

// close marks the broadcaster as done and sends an EOF chunk to all
// subscribers, then drains and closes every subscriber channel.
func (b *LogBroadcaster) close(jobName, groupName string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.done = true
	eof := LogChunk{
		JobName:   jobName,
		GroupName: groupName,
		IsEOF:     true,
		Timestamp: time.Now(),
	}
	for _, ch := range b.subs {
		select {
		case ch <- eof:
		default:
		}
		close(ch)
	}
	if b.file != nil {
		b.file.Close()
		b.file = nil
	}
	b.subs = make(map[string]chan LogChunk)
}

// IsDone reports whether the job that owns this broadcaster has exited.
func (b *LogBroadcaster) IsDone() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.done
}

// ---------------------------------------------------------------------------
// Job
// ---------------------------------------------------------------------------

// Job is a single executable unit within a JobGroup.
type Job struct {
	RunID       string
	GroupName   string
	Name        string
	Command     string
	Env         map[string]string
	State       string
	DurationMs  int64
	Broadcaster *LogBroadcaster
	IgnoreErrors bool

	mu     sync.Mutex
	cancel context.CancelFunc
}

func newJob(reportsDir, runID, groupName, name, command string, env map[string]string, disabled bool, ignoreErrors bool) *Job {
	state := StateWaiting
	if disabled {
		state = StateDisabled
	}
	
	shard := ""
	if len(runID) >= 4 {
		shard = fmt.Sprintf("%s/%s", runID[0:2], runID[2:4])
	}
	jobSlug := strings.ReplaceAll(name, " ", "_")
	var logPath string
	if reportsDir != "" {
		logPath = filepath.Join(reportsDir, shard, fmt.Sprintf("%s_%s.log", runID, jobSlug))
	}

	return &Job{
		RunID:        runID,
		GroupName:    groupName,
		Name:         name,
		Command:      command,
		Env:          env,
		State:        state,
		Broadcaster:  newLogBroadcaster(logPath),
		IgnoreErrors: ignoreErrors,
	}
}

func (j *Job) setState(s string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.State = s
}

func (j *Job) getState() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.State
}

// ---------------------------------------------------------------------------
// JobGroup
// ---------------------------------------------------------------------------

// JobGroup holds a set of Jobs that execute sequentially within the group.
// Groups within the same priority tier can run concurrently.
type JobGroup struct {
	Name              string
	Priority          int
	WaitForCompletion bool
	RunOn             string // "always" | "success" | "failure"
	Jobs              []*Job
}

func (g *JobGroup) run(ctx context.Context, stateChange func(j *Job)) error {
	for _, job := range g.Jobs {
		if job.getState() == StateDisabled {
			continue
		}
		success, err := runCommand(ctx, job, stateChange)
		if err != nil {
			return err
		}
		if !success {
			// Mark remaining waiting jobs in this group as skipped
			found := false
			for _, j := range g.Jobs {
				if j == job {
					found = true
					continue
				}
				if found && j.getState() == StateWaiting {
					j.setState(StateSkipped)
					if stateChange != nil {
						stateChange(j)
					}
				}
			}
			return nil
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Variable interpolation (ported from py-runner)
// ---------------------------------------------------------------------------

func buildDynamicVars(jobEnv map[string]string) map[string]string {
	vars := make(map[string]string)

	// OS environment fallback
	for _, kv := range os.Environ() {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) == 2 {
			vars["${"+parts[0]+"}"] = parts[1]
		}
	}

	// Built-in dynamic vars
	vars["${TIMESTAMP}"] = strconv.FormatInt(time.Now().Unix(), 10)
	if u, err := user.Current(); err == nil {
		vars["${USER}"] = u.Username
	}
	if wd, err := os.Getwd(); err == nil {
		vars["${PWD}"] = wd
	}

	// Job-level env overrides
	for k, v := range jobEnv {
		vars["${"+k+"}"] = v
	}

	// Multi-pass resolution (up to 3 passes for chained vars)
	for pass := 0; pass < 3; pass++ {
		for k, v := range vars {
			for dk, dv := range vars {
				if k != dk && strings.Contains(v, dk) {
					vars[k] = strings.ReplaceAll(v, dk, dv)
				}
			}
		}
	}

	return vars
}

func resolveString(s string, vars map[string]string) string {
	for k, v := range vars {
		s = strings.ReplaceAll(s, k, v)
	}
	return s
}

// ---------------------------------------------------------------------------
// Command execution
// ---------------------------------------------------------------------------

func runCommand(ctx context.Context, job *Job, stateChange func(*Job)) (bool, error) {
	job.setState(StateRunning)
	if stateChange != nil {
		stateChange(job)
	}

	start := time.Now()

	// Build environment
	dynVars := buildDynamicVars(job.Env)
	dynVars["${RUN_ID}"] = job.RunID

	shard := ""
	if len(job.RunID) >= 4 {
		shard = fmt.Sprintf("%s/%s", job.RunID[0:2], job.RunID[2:4])
	}
	dynVars["${RUN_SHARD}"] = shard

	dynVars["${JOB_NAME}"] = job.Name
	dynVars["${JOB_SLUG}"] = strings.ReplaceAll(job.Name, " ", "_")
	dynVars["${JOB_GROUP}"] = job.GroupName
	dynVars["${LOGFILE}"] = fmt.Sprintf("%s_%s_%d.log", job.GroupName, job.Name, time.Now().Unix())

	// Extra resolution pass for LOGFILE and other chained vars
	for pass := 0; pass < 2; pass++ {
		for k, v := range dynVars {
			for dk, dv := range dynVars {
				if k != dk && strings.Contains(v, dk) {
					dynVars[k] = strings.ReplaceAll(v, dk, dv)
				}
			}
		}
	}

	runEnv := os.Environ()
	for k := range job.Env {
		if resolved, ok := dynVars["${"+k+"}"]; ok {
			runEnv = append(runEnv, k+"="+resolved)
		}
	}

	cmdStr := resolveString(job.Command, dynVars)
	log.Printf("[engine] Executing command: %q", cmdStr)

	jobCtx, cancel := context.WithCancel(ctx)
	job.mu.Lock()
	job.cancel = cancel
	job.mu.Unlock()
	defer cancel()

	cmd := exec.CommandContext(jobCtx, "sh", "-c", cmdStr)
	cmd.Env = runEnv

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		job.setState(StateFailed)
		job.Broadcaster.close(job.Name, job.GroupName)
		return false, fmt.Errorf("stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		job.setState(StateFailed)
		job.Broadcaster.close(job.Name, job.GroupName)
		return false, fmt.Errorf("stderr pipe: %w", err)
	}

	if startErr := cmd.Start(); startErr != nil {
		job.setState(StateFailed)
		job.Broadcaster.close(job.Name, job.GroupName)
		return false, fmt.Errorf("starting command: %w", startErr)
	}

	// Drain stdout and stderr concurrently
	var wg sync.WaitGroup
	wg.Add(2)

	drain := func(scanner *bufio.Scanner, stream string) {
		defer wg.Done()
		for scanner.Scan() {
			job.Broadcaster.publish(LogChunk{
				JobName:   job.Name,
				GroupName: job.GroupName,
				Stream:    stream,
				Data:      scanner.Text(),
				Timestamp: time.Now(),
			})
		}
	}

	go drain(bufio.NewScanner(stdoutPipe), "stdout")
	go drain(bufio.NewScanner(stderrPipe), "stderr")

	wg.Wait()
	err = cmd.Wait()

	elapsed := time.Since(start)
	job.mu.Lock()
	job.DurationMs = elapsed.Milliseconds()
	job.mu.Unlock()

	job.Broadcaster.close(job.Name, job.GroupName)

	if err != nil {
		if job.IgnoreErrors {
			job.setState(StateFailedIgnored)
			if stateChange != nil {
				stateChange(job)
			}
			return true, nil
		}
		job.setState(StateFailed)
		if stateChange != nil {
			stateChange(job)
		}
		return false, nil
	}

	job.setState(StateSuccess)
	if stateChange != nil {
		stateChange(job)
	}
	return true, nil
}

// ---------------------------------------------------------------------------
// Engine
// ---------------------------------------------------------------------------

// Engine orchestrates all job groups across priority tiers.
type Engine struct {
	mu           sync.RWMutex
	broadcasters map[string]*LogBroadcaster // keyed by "runID/jobName"
	reportsDir   string
}

// NewEngine creates a new Engine instance.
func NewEngine(reportsDir string) *Engine {
	return &Engine{
		broadcasters: make(map[string]*LogBroadcaster),
		reportsDir:   reportsDir,
	}
}

// GetBroadcaster returns the LogBroadcaster for a specific job within a run.
// Returns nil, false if the run/job is unknown.
func (e *Engine) GetBroadcaster(runID, jobName string) (*LogBroadcaster, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	b, ok := e.broadcasters[runID+"/"+jobName]
	return b, ok
}

// GetAllBroadcastersForRun returns all broadcasters for all jobs in a run.
func (e *Engine) GetAllBroadcastersForRun(runID string) []*LogBroadcaster {
	e.mu.RLock()
	defer e.mu.RUnlock()
	prefix := runID + "/"
	var result []*LogBroadcaster
	for k, b := range e.broadcasters {
		if strings.HasPrefix(k, prefix) {
			result = append(result, b)
		}
	}
	return result
}

// CleanupRun deletes all broadcasters associated with a specific run ID to prevent memory leaks.
func (e *Engine) CleanupRun(runID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	prefix := runID + "/"
	for k := range e.broadcasters {
		if strings.HasPrefix(k, prefix) {
			delete(e.broadcasters, k)
		}
	}
}

// RunConfig executes a TaskConfig under the given runID. stateChange is called
// every time a job changes state (used to push events to gRPC subscribers).
func (e *Engine) RunConfig(ctx context.Context, runID string, cfg *config.TaskConfig, extraEnv map[string]string, stateChange func(*Job)) error {
	// Merge top-level env with extra env
	topEnv := make(map[string]string)
	for k, v := range cfg.Env {
		topEnv[k] = v
	}
	for k, v := range extraEnv {
		topEnv[k] = v
	}

	topVars := buildDynamicVars(topEnv)

	// Build tiers
	tiers := make(map[int][]*JobGroup)
	var sortedPriorities []int

	for _, jc := range cfg.Jobs {
		priorityEnv := make(map[string]string)
		for k, v := range topEnv {
			priorityEnv[k] = v
		}
		for k, v := range jc.Env {
			priorityEnv[k] = v
		}
		clusterVars := buildDynamicVars(priorityEnv)

		priority := resolvePriority(jc.Priority, clusterVars)
		waitFlag := resolveBool(jc.WaitForCompletion)
		runOn := strings.ToLower(jc.RunOn)
		if runOn == "" {
			runOn = "success"
		}

		var group *JobGroup

		if jc.Cluster != "" {
			// Cluster group
			clusterName := resolveString(jc.Cluster, clusterVars)
			clusterDisabled := resolveDisabled(jc.Disabled, jc.Enabled)

			group = &JobGroup{
				Name:              clusterName,
				Priority:          priority,
				WaitForCompletion: waitFlag,
				RunOn:             runOn,
			}

			for _, t := range jc.Tasks {
				tEnv := make(map[string]string)
				for k, v := range priorityEnv {
					tEnv[k] = v
				}
				for k, v := range t.Env {
					tEnv[k] = v
				}
				tVars := buildDynamicVars(tEnv)
				tName := resolveString(t.Name, tVars)
				isDisabled := resolveDisabled(t.Disabled, t.Enabled) || clusterDisabled
				ignoreErrors := resolveIgnoreErrors(jc.IgnoreErrors, t.IgnoreErrors)

				job := newJob(e.reportsDir, runID, clusterName, tName, t.Command, tEnv, isDisabled, ignoreErrors)
				group.Jobs = append(group.Jobs, job)
				e.mu.Lock()
				e.broadcasters[runID+"/"+tName] = job.Broadcaster
				e.mu.Unlock()
			}
		} else {
			// Standalone job
			tEnv := make(map[string]string)
			for k, v := range priorityEnv {
				tEnv[k] = v
			}
			tVars := buildDynamicVars(tEnv)
			tName := resolveString(jc.Name, tVars)
			if tName == "" {
				tName = "unnamed"
			}
			isDisabled := resolveDisabled(jc.Disabled, jc.Enabled)
			ignoreErrors := resolveIgnoreErrors(jc.IgnoreErrors, nil)

			group = &JobGroup{
				Name:              "standalone",
				Priority:          priority,
				WaitForCompletion: waitFlag,
				RunOn:             runOn,
			}
			job := newJob(e.reportsDir, runID, "standalone", tName, jc.Command, tEnv, isDisabled, ignoreErrors)
			group.Jobs = append(group.Jobs, job)
			e.mu.Lock()
			e.broadcasters[runID+"/"+tName] = job.Broadcaster
			e.mu.Unlock()
		}

		if _, seen := tiersContain(tiers, priority); !seen {
			sortedPriorities = append(sortedPriorities, priority)
		}
		tiers[priority] = append(tiers[priority], group)
	}

	sortInts(sortedPriorities)

	_ = topVars // used for name/info resolution upstream

	return e.executeTiers(ctx, tiers, sortedPriorities, stateChange)
}

func (e *Engine) executeTiers(ctx context.Context, tiers map[int][]*JobGroup, sorted []int, stateChange func(*Job)) error {
	pipelineFailed := false

	for _, p := range sorted {
		groups := tiers[p]

		type result struct{ err error }
		results := make(chan result, len(groups))

		var runningWg sync.WaitGroup
		runningCount := 0

		for _, grp := range groups {
			// Wait barrier: flush any concurrently running tasks first
			if grp.WaitForCompletion && runningCount > 0 {
				runningWg.Wait()
				runningCount = 0
				// Re-check pipeline health after barrier
				for _, g := range groups {
					for _, j := range g.Jobs {
						if j.getState() == StateFailed {
							pipelineFailed = true
						}
					}
				}
			}

			// Determine whether this group should run
			shouldRun := false
			switch grp.RunOn {
			case "always":
				shouldRun = true
			case "success":
				shouldRun = !pipelineFailed
			case "failure":
				shouldRun = pipelineFailed
			}

			if !shouldRun {
				for _, j := range grp.Jobs {
					if j.getState() != StateDisabled {
						j.setState(StateSkipped)
						if stateChange != nil {
							stateChange(j)
						}
					}
				}
				continue
			}

			grpCopy := grp
			if grp.WaitForCompletion {
				// Run synchronously (barrier group)
				if err := grpCopy.run(ctx, stateChange); err != nil {
					return err
				}
				for _, j := range grpCopy.Jobs {
					if j.getState() == StateFailed {
						pipelineFailed = true
					}
				}
			} else {
				// Run concurrently
				runningWg.Add(1)
				runningCount++
				go func() {
					defer runningWg.Done()
					if err := grpCopy.run(ctx, stateChange); err != nil {
						results <- result{err}
						return
					}
					results <- result{}
				}()
			}
		}

		runningWg.Wait()
		close(results)
		for r := range results {
			if r.err != nil {
				return r.err
			}
		}

		// Scan full tier to update pipeline health
		for _, grp := range groups {
			for _, j := range grp.Jobs {
				if j.getState() == StateFailed {
					pipelineFailed = true
				}
			}
		}
	}

	return nil
}

// Helpers

func resolvePriority(raw interface{}, vars map[string]string) int {
	if raw == nil {
		return 99
	}
	s := resolveString(fmt.Sprintf("%v", raw), vars)
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 99
	}
	return n
}

func resolveBool(v interface{}) bool {
	if v == nil {
		return false
	}
	return strings.ToLower(fmt.Sprintf("%v", v)) == "true"
}

func resolveDisabled(disabled, enabled interface{}) bool {
	if disabled != nil {
		return strings.ToLower(fmt.Sprintf("%v", disabled)) == "true"
	}
	if enabled != nil {
		return strings.ToLower(fmt.Sprintf("%v", enabled)) == "false"
	}
	return false
}

func resolveIgnoreErrors(jobLevel, taskLevel interface{}) bool {
	// Task-level override takes precedence if set
	if taskLevel != nil {
		return strings.ToLower(fmt.Sprintf("%v", taskLevel)) == "true"
	}
	if jobLevel != nil {
		return strings.ToLower(fmt.Sprintf("%v", jobLevel)) == "true"
	}
	return false
}

func tiersContain(tiers map[int][]*JobGroup, p int) ([]*JobGroup, bool) {
	g, ok := tiers[p]
	return g, ok
}

func sortInts(s []int) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
