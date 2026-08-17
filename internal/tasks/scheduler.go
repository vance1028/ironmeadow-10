package tasks

import (
	"sync"
	"time"

	"museum-authz/internal/orchestrator"
)

// Scheduler periodically runs the expiry sweep that expires authorizations,
// revokes stale references, and triggers re-authorization.
type Scheduler struct {
	service  *orchestrator.Service
	interval time.Duration
	stop     chan struct{}
	done     chan struct{}
	mu       sync.Mutex
	running  bool
}

func NewScheduler(svc *orchestrator.Service, interval time.Duration) *Scheduler {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	return &Scheduler{
		service:  svc,
		interval: interval,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

func (s *Scheduler) Start() {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.mu.Unlock()
	go s.loop()
}

func (s *Scheduler) loop() {
	defer close(s.done)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			_, _ = s.service.SweepExpired(s.service.Now())
		}
	}
}

// Tick runs a single sweep synchronously, used by tests and on-demand triggers.
func (s *Scheduler) Tick() (orchestrator.SweepResult, error) {
	return s.service.SweepExpired(s.service.Now())
}

func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	close(s.stop)
	s.mu.Unlock()
	<-s.done
}
