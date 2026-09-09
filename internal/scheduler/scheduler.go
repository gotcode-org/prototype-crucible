// Package scheduler manages job schedules: ad-hoc, one-time, and recurring.
package scheduler

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
)

// TriggerType identifies how a schedule fires.
type TriggerType int

const (
	AdHoc     TriggerType = 0
	OneTime   TriggerType = 1
	Recurring TriggerType = 2
)

// Schedule represents a registered job trigger.
type Schedule struct {
	ID          string
	Name        string
	ConfigPath  string
	TriggerType TriggerType
	CronExpr    string     // for Recurring
	RunAt       *time.Time // for OneTime
	Enabled     bool
	EnvJSON     string
	cronEntryID cron.EntryID
	cancelTimer context.CancelFunc
}

// RunFunc is the callback invoked when a schedule fires.
type RunFunc func(scheduleID, configPath, envJSON string)

// Scheduler orchestrates cron-based and one-time scheduled jobs.
type Scheduler struct {
	mu        sync.RWMutex
	schedules map[string]*Schedule
	cron      *cron.Cron
	runFn     RunFunc
}

// New creates a Scheduler. runFn may be nil and set later via SetRunFn.
func New(runFn RunFunc) *Scheduler {
	c := cron.New() // Standard 5-field cron (minute, hour, dom, month, dow)
	return &Scheduler{
		schedules: make(map[string]*Schedule),
		cron:      c,
		runFn:     runFn,
	}
}

// SetRunFn sets or replaces the callback invoked when a schedule fires.
// This allows the run function to be wired in after both the scheduler and
// server are created, avoiding the circular dependency.
func (s *Scheduler) SetRunFn(fn RunFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runFn = fn
}

// Start begins the underlying cron runner.
func (s *Scheduler) Start() {
	s.cron.Start()
}

// Stop gracefully stops the cron runner.
func (s *Scheduler) Stop() context.Context {
	return s.cron.Stop()
}

// Add registers a schedule. For OneTime / Recurring, it also arms the trigger.
// For AdHoc schedules the caller is expected to invoke Run directly.
func (s *Scheduler) Add(sched *Schedule) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.schedules[sched.ID]; exists {
		return fmt.Errorf("schedule %q already registered", sched.ID)
	}

	s.schedules[sched.ID] = sched

	if sched.Enabled {
		if err := s.arm(sched); err != nil {
			return err
		}
	}
	return nil
}

// Remove cancels and removes a schedule.
func (s *Scheduler) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sched, ok := s.schedules[id]
	if !ok {
		return fmt.Errorf("schedule %q not found", id)
	}
	s.disarm(sched)
	delete(s.schedules, id)
	return nil
}

// SetEnabled enables or disables a schedule, arming/disarming as needed.
func (s *Scheduler) SetEnabled(id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sched, ok := s.schedules[id]
	if !ok {
		return fmt.Errorf("schedule %q not found", id)
	}
	
	if sched.Enabled == enabled {
		return nil
	}
	
	s.disarm(sched)
	sched.Enabled = enabled
	
	if enabled {
		return s.arm(sched)
	}
	return nil
}

// Update modifies a schedule in-memory and re-arms it if enabled.
func (s *Scheduler) Update(id string, enabled bool, cronExpr string, runAt *time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sched, ok := s.schedules[id]
	if !ok {
		return fmt.Errorf("schedule %q not found", id)
	}

	s.disarm(sched)

	sched.Enabled = enabled
	sched.CronExpr = cronExpr
	sched.RunAt = runAt

	if enabled {
		return s.arm(sched)
	}
	return nil
}

// List returns a snapshot of all registered schedules.
func (s *Scheduler) List() []*Schedule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Schedule, 0, len(s.schedules))
	for _, sc := range s.schedules {
		out = append(out, sc)
	}
	return out
}

// Get returns a single schedule by ID.
func (s *Scheduler) Get(id string) (*Schedule, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sc, ok := s.schedules[id]
	return sc, ok
}

// NextRun returns the next fire time for a Recurring schedule (zero for others).
func (s *Scheduler) NextRun(id string) time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sched, ok := s.schedules[id]
	if !ok || sched.TriggerType != Recurring || sched.cronEntryID == 0 {
		return time.Time{}
	}
	entry := s.cron.Entry(sched.cronEntryID)
	return entry.Next
}

// ---------------------------------------------------------------------------
// Internal arming / disarming
// ---------------------------------------------------------------------------

// arm must be called with s.mu held.
func (s *Scheduler) arm(sched *Schedule) error {
	switch sched.TriggerType {
	case AdHoc:
		// Nothing to arm — caller fires directly
		return nil

	case OneTime:
		if sched.RunAt == nil {
			return fmt.Errorf("one-time schedule %q has no run_at time", sched.ID)
		}
		delay := time.Until(*sched.RunAt)
		if delay <= 0 {
			log.Printf("[scheduler] one-time schedule %q run_at is in the past, skipping arm", sched.ID)
			return nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		sched.cancelTimer = cancel
		id := sched.ID
		configPath := sched.ConfigPath
		envJSON := sched.EnvJSON
		go func() {
			select {
			case <-time.After(delay):
				log.Printf("[scheduler] firing one-time schedule %q", id)
				
				s.mu.RLock()
				fn := s.runFn
				s.mu.RUnlock()
				if fn != nil {
					fn(id, configPath, envJSON)
				}

				// Disable after firing
				s.mu.Lock()
				if sc, ok := s.schedules[id]; ok {
					sc.Enabled = false
				}
				s.mu.Unlock()
			case <-ctx.Done():
				// Cancelled (schedule removed or disabled)
			}
		}()
		return nil

	case Recurring:
		if sched.CronExpr == "" {
			return fmt.Errorf("recurring schedule %q has no cron expression", sched.ID)
		}
		id := sched.ID
		configPath := sched.ConfigPath
		envJSON := sched.EnvJSON
		entryID, err := s.cron.AddFunc(sched.CronExpr, func() {
			log.Printf("[scheduler] firing recurring schedule %q", id)
			s.mu.RLock()
			fn := s.runFn
			s.mu.RUnlock()
			if fn != nil {
				fn(id, configPath, envJSON)
			}
		})
		if err != nil {
			return fmt.Errorf("adding cron expression %q for schedule %q: %w", sched.CronExpr, sched.ID, err)
		}
		sched.cronEntryID = entryID
		return nil

	default:
		return fmt.Errorf("unknown trigger type %d", sched.TriggerType)
	}
}

// disarm must be called with s.mu held.
func (s *Scheduler) disarm(sched *Schedule) {
	if sched.cancelTimer != nil {
		sched.cancelTimer()
		sched.cancelTimer = nil
	}
	if sched.cronEntryID != 0 {
		s.cron.Remove(sched.cronEntryID)
		sched.cronEntryID = 0
	}
}
