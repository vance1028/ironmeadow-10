package tasks

import (
	"testing"
	"time"

	"museum-authz/internal/domain"
	"museum-authz/internal/orchestrator"
	"museum-authz/internal/store"
)

type fakeClock struct{ t time.Time }

func (f *fakeClock) clock() time.Time { return f.t }

func seedExpiredSetup(t *testing.T, svc *orchestrator.Service, fc *fakeClock) (domain.ArtworkID, domain.AuthorizationID) {
	t.Helper()
	art, err := svc.CreateArtwork(orchestrator.CreateArtworkRequest{Title: "The Scream", Artist: "Munch", Heir: "Estate", Actor: "collector"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := svc.StartTransfer(orchestrator.StartTransferRequest{ArtworkID: art.ID, UploadID: "up-s", TotalBytes: 10, Digest: "d", UploadedBy: "collector"}); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, _, err := svc.ReceiveChunk("up-s", 0, make([]byte, 10), "collector"); err != nil {
		t.Fatalf("chunk: %v", err)
	}
	if _, err := svc.ArchiveArtwork(orchestrator.ArchiveArtworkRequest{ArtworkID: art.ID, Actor: "curator",
		Exhibitions: []domain.ExhibitionRecord{{Exhibition: "Past 2023", StartDate: fc.t.Add(-500 * time.Hour), EndDate: fc.t.Add(-100 * time.Hour)}}}); err != nil {
		t.Fatalf("archive: %v", err)
	}
	auth, err := svc.SubmitAuthorization(orchestrator.SubmitAuthorizationRequest{
		ArtworkID:    art.ID,
		RightsHolder: "Estate",
		Source:       "license",
		Scope:        domain.AuthorizationScope{MaxConcurrentUses: 2, Usages: []string{"exhibition"}, Regions: []string{"CN"}},
		ValidFrom:    fc.t,
		ValidUntil:   fc.t.Add(72 * time.Hour),
		Actor:        "curator",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if _, err := svc.ReviewAuthorization(orchestrator.ReviewAuthorizationRequest{AuthorizationID: auth.ID, Reviewer: "r", Decision: "approve"}); err != nil {
		t.Fatalf("review: %v", err)
	}
	return art.ID, auth.ID
}

func TestSchedulerTickSweepsExpired(t *testing.T) {
	fc := &fakeClock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	svc := orchestrator.NewService(store.New(), orchestrator.Config{Clock: fc.clock})
	artID, authID := seedExpiredSetup(t, svc, fc)

	// reserve a reference, then advance past the 72h authorization term
	_, err := svc.ReserveReference(orchestrator.ReserveReferenceRequest{
		ArtworkID: artID, Exhibition: "Future Show", AuthorizationID: authID,
		Usage: "exhibition", Region: "CN", CurationDeadline: fc.t.Add(96 * time.Hour), Actor: "curator",
	})
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	fc.t = fc.t.Add(80 * time.Hour)

	sched := NewScheduler(svc, time.Hour)
	res, err := sched.Tick()
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	if len(res.ExpiredAuthorizations) != 1 {
		t.Fatalf("expected 1 expired auth, got %d", len(res.ExpiredAuthorizations))
	}
	if len(res.Reauthorizations) != 1 {
		t.Fatalf("expected 1 reauth, got %d", len(res.Reauthorizations))
	}
	if len(res.RevokedReferences) != 1 {
		t.Fatalf("expected 1 revoked reference, got %d", len(res.RevokedReferences))
	}
	// the new pending authorization should be reviewable
	chain, _ := svc.BuildChain(artID)
	pendingCount := 0
	for _, a := range chain.Authorizations {
		if a.Status == domain.AuthStatusPending {
			pendingCount++
		}
	}
	if pendingCount != 1 {
		t.Fatalf("expected 1 pending reauth authorization, got %d", pendingCount)
	}
}

func TestSchedulerStartStop(t *testing.T) {
	fc := &fakeClock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	svc := orchestrator.NewService(store.New(), orchestrator.Config{Clock: fc.clock})
	sched := NewScheduler(svc, 5*time.Millisecond)
	sched.Start()
	// stopping must be idempotent and must not block
	sched.Stop()
	sched.Stop()
	// Start again after stop is permitted and should run without panic
	sched2 := NewScheduler(svc, 5*time.Millisecond)
	sched2.Start()
	sched2.Stop()
}
