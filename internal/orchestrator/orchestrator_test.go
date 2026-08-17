package orchestrator

import (
	"errors"
	"sync"
	"testing"
	"time"

	"museum-authz/internal/domain"
	"museum-authz/internal/store"
)

type fakeClock struct{ t time.Time }

func (f *fakeClock) clock() time.Time { return f.t }

func newServiceWithClock() (*Service, *fakeClock) {
	fc := &fakeClock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	svc := NewService(store.New(), Config{Clock: fc.clock})
	return svc, fc
}

// seedAuthorized creates an artwork with a complete image, archives it with
// member academic material and a past exhibition record, then submits and
// approves an authorization. Returns artwork and authorization IDs.
func seedAuthorized(t *testing.T, svc *Service, fc *fakeClock, maxUses int) (domain.ArtworkID, domain.AuthorizationID) {
	t.Helper()
	art, err := svc.CreateArtwork(CreateArtworkRequest{Title: "Starry Night", Artist: "van Gogh", Heir: "Estate", Actor: "collector"})
	if err != nil {
		t.Fatalf("create artwork: %v", err)
	}
	if _, err := svc.StartTransfer(StartTransferRequest{ArtworkID: art.ID, UploadID: "up-1", TotalBytes: 100, Digest: "sha256:abc", UploadedBy: "collector"}); err != nil {
		t.Fatalf("start transfer: %v", err)
	}
	if _, _, err := svc.ReceiveChunk("up-1", 0, make([]byte, 100), "collector"); err != nil {
		t.Fatalf("receive chunk: %v", err)
	}
	_, err = svc.ArchiveArtwork(ArchiveArtworkRequest{
		ArtworkID: art.ID,
		Materials: []domain.AcademicMaterial{{Author: "Dr. Stone", Title: "Pigment Analysis", Source: "journal"}},
		Exhibitions: []domain.ExhibitionRecord{{
			Exhibition: "Post-Impressionism 2024",
			StartDate:  fc.t.Add(-720 * time.Hour),
			EndDate:    fc.t.Add(-360 * time.Hour),
		}},
		Actor: "curator",
	})
	if err != nil {
		t.Fatalf("archive: %v", err)
	}
	auth, err := svc.SubmitAuthorization(SubmitAuthorizationRequest{
		ArtworkID:      art.ID,
		RightsHolder:   "Estate",
		Source:         "estate-license",
		Scope:          domain.AuthorizationScope{MaxConcurrentUses: maxUses, Usages: []string{"exhibition"}, Regions: []string{"CN"}},
		ValidFrom:      fc.t,
		ValidUntil:     fc.t.Add(72 * time.Hour),
		ReviewDeadline: fc.t.Add(48 * time.Hour),
		Actor:          "curator",
	})
	if err != nil {
		t.Fatalf("submit auth: %v", err)
	}
	if _, err := svc.ReviewAuthorization(ReviewAuthorizationRequest{AuthorizationID: auth.ID, Reviewer: "reviewer1", Decision: "approve"}); err != nil {
		t.Fatalf("review: %v", err)
	}
	return art.ID, auth.ID
}

func TestServiceUploadArchiveAuthorizeReference(t *testing.T) {
	svc, fc := newServiceWithClock()
	artID, authID := seedAuthorized(t, svc, fc, 2)

	ref, err := svc.ReserveReference(ReserveReferenceRequest{
		ArtworkID: artID, Exhibition: "Summer Show", AuthorizationID: authID,
		Usage: "exhibition", Region: "CN", CurationDeadline: fc.t.Add(24 * time.Hour), Actor: "curator",
	})
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	if ref.Status != domain.ReferenceStatusLocked {
		t.Fatalf("expected locked, got %s", ref.Status)
	}
	if _, err := svc.GetArtwork(artID); err != nil {
		t.Fatalf("get artwork: %v", err)
	}
}

func TestServiceReviewRejectedCanResubmit(t *testing.T) {
	svc, fc := newServiceWithClock()
	art, _ := seedAuthorized(t, svc, fc, 1)
	// second authorization to reject
	auth2, err := svc.SubmitAuthorization(SubmitAuthorizationRequest{
		ArtworkID:    art,
		RightsHolder: "Estate",
		Source:       "alt-license",
		Scope:        domain.AuthorizationScope{MaxConcurrentUses: 1},
		ValidFrom:    fc.t,
		ValidUntil:   fc.t.Add(72 * time.Hour),
		Actor:        "curator",
	})
	if err != nil {
		t.Fatalf("submit auth2: %v", err)
	}
	rej, err := svc.ReviewAuthorization(ReviewAuthorizationRequest{AuthorizationID: auth2.ID, Reviewer: "reviewer1", Decision: "reject", Reason: "source unverified"})
	if err != nil {
		t.Fatalf("reject: %v", err)
	}
	if rej.Status != domain.AuthStatusRejected || rej.RejectReason != "source unverified" {
		t.Fatalf("unexpected rejected auth: %+v", rej)
	}
	// rollback path: rejected can transition back to pending for resubmission
	if err := rej.TransitionTo(domain.AuthStatusPending); err != nil {
		t.Fatalf("rejected->pending: %v", err)
	}
	// cannot reserve against a rejected authorization
	_, err = svc.ReserveReference(ReserveReferenceRequest{
		ArtworkID: art, Exhibition: "Late Show", AuthorizationID: auth2.ID,
		Usage: "exhibition", Region: "CN", CurationDeadline: fc.t.Add(24 * time.Hour), Actor: "curator",
	})
	if !errors.Is(err, domain.ErrNotApproved) {
		t.Fatalf("expected not approved, got %v", err)
	}
}

func TestServiceReviewAfterDeadlineBlocked(t *testing.T) {
	svc, fc := newServiceWithClock()
	art, _ := seedAuthorized(t, svc, fc, 1)
	auth2, _ := svc.SubmitAuthorization(SubmitAuthorizationRequest{
		ArtworkID:      art,
		RightsHolder:   "Estate",
		Source:         "late-license",
		Scope:          domain.AuthorizationScope{MaxConcurrentUses: 1},
		ValidFrom:      fc.t,
		ValidUntil:     fc.t.Add(72 * time.Hour),
		ReviewDeadline: fc.t.Add(1 * time.Hour),
		Actor:          "curator",
	})
	// move past review deadline
	fc.t = fc.t.Add(49 * time.Hour)
	_, err := svc.ReviewAuthorization(ReviewAuthorizationRequest{AuthorizationID: auth2.ID, Reviewer: "r", Decision: "approve"})
	if !errors.Is(err, domain.ErrDeadlinePassed) {
		t.Fatalf("expected deadline passed, got %v", err)
	}
}

func TestServiceWithdrawRestoresReferences(t *testing.T) {
	svc, fc := newServiceWithClock()
	art, auth := seedAuthorized(t, svc, fc, 2)
	_, err := svc.ReserveReference(ReserveReferenceRequest{
		ArtworkID: art, Exhibition: "Show A", AuthorizationID: auth,
		Usage: "exhibition", Region: "CN", CurationDeadline: fc.t.Add(24 * time.Hour), Actor: "curator",
	})
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	res, err := svc.WithdrawArtwork(art, "curator")
	if err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if res.Artwork.Status != domain.ArtworkStatusWithdrawn {
		t.Fatalf("expected withdrawn, got %s", res.Artwork.Status)
	}
	if len(res.RevokedReferences) != 1 {
		t.Fatalf("expected 1 revoked reference, got %d", len(res.RevokedReferences))
	}
	// cannot reserve while withdrawn
	_, err = svc.ReserveReference(ReserveReferenceRequest{
		ArtworkID: art, Exhibition: "Show B", AuthorizationID: auth,
		Usage: "exhibition", Region: "CN", CurationDeadline: fc.t.Add(24 * time.Hour), Actor: "curator",
	})
	if !errors.Is(err, domain.ErrArtworkNotAvailable) {
		t.Fatalf("expected not available, got %v", err)
	}
	// restore and reserve again
	if _, err := svc.RestoreArtwork(art, "curator"); err != nil {
		t.Fatalf("restore: %v", err)
	}
	_, err = svc.ReserveReference(ReserveReferenceRequest{
		ArtworkID: art, Exhibition: "Show C", AuthorizationID: auth,
		Usage: "exhibition", Region: "CN", CurationDeadline: fc.t.Add(24 * time.Hour), Actor: "curator",
	})
	if err != nil {
		t.Fatalf("reserve after restore: %v", err)
	}
}

func TestServiceChangeRightsHolderTriggersReauth(t *testing.T) {
	svc, fc := newServiceWithClock()
	art, auth := seedAuthorized(t, svc, fc, 2)
	_, err := svc.ReserveReference(ReserveReferenceRequest{
		ArtworkID: art, Exhibition: "Show A", AuthorizationID: auth,
		Usage: "exhibition", Region: "CN", CurationDeadline: fc.t.Add(24 * time.Hour), Actor: "curator",
	})
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	res, err := svc.ChangeRightsHolder(auth, "Heir Foundation", "admin")
	if err != nil {
		t.Fatalf("change holder: %v", err)
	}
	if res.Previous.Status != domain.AuthStatusExpired {
		t.Fatalf("expected previous expired, got %s", res.Previous.Status)
	}
	if res.NewAuthorization.Status != domain.AuthStatusPending || res.NewAuthorization.Version != res.Previous.Version+1 {
		t.Fatalf("unexpected new auth: %+v", res.NewAuthorization)
	}
	// active reference should have been revoked
	chain, _ := svc.BuildChain(art)
	active := 0
	for _, r := range chain.References {
		if r.IsActive() {
			active++
		}
	}
	if active != 0 {
		t.Fatalf("expected no active references after reauth, got %d", active)
	}
}

func TestServiceSweepExpiredReauthAndRevoke(t *testing.T) {
	svc, fc := newServiceWithClock()
	art, auth := seedAuthorized(t, svc, fc, 2)
	_, err := svc.ReserveReference(ReserveReferenceRequest{
		ArtworkID: art, Exhibition: "Show A", AuthorizationID: auth,
		Usage: "exhibition", Region: "CN", CurationDeadline: fc.t.Add(96 * time.Hour), Actor: "curator",
	})
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	// advance past the authorization's 72h term
	fc.t = fc.t.Add(80 * time.Hour)
	res, err := svc.SweepExpired(fc.t)
	if err != nil {
		t.Fatalf("sweep: %v", err)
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
}

func TestServiceSweepRevokesDeadlinePassedReference(t *testing.T) {
	svc, fc := newServiceWithClock()
	art, auth := seedAuthorized(t, svc, fc, 2)
	// deadline in the past relative to a future sweep time
	_, err := svc.ReserveReference(ReserveReferenceRequest{
		ArtworkID: art, Exhibition: "Show A", AuthorizationID: auth,
		Usage: "exhibition", Region: "CN", CurationDeadline: fc.t.Add(2 * time.Hour), Actor: "curator",
	})
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	// advance past curation deadline but before authorization expiry
	fc.t = fc.t.Add(10 * time.Hour)
	res, _ := svc.SweepExpired(fc.t)
	if len(res.RevokedReferences) != 1 {
		t.Fatalf("expected deadline-passed revocation, got %d", len(res.RevokedReferences))
	}
}

func TestCoordinatorConcurrentReserveRespectsLimit(t *testing.T) {
	svc, fc := newServiceWithClock()
	art, auth := seedAuthorized(t, svc, fc, 3)
	var wg sync.WaitGroup
	succ := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := svc.ReserveReference(ReserveReferenceRequest{
				ArtworkID: art, Exhibition: uniqueExhibition(i), AuthorizationID: auth,
				Usage: "exhibition", Region: "CN", CurationDeadline: fc.t.Add(24 * time.Hour), Actor: "curator",
			})
			succ <- err
		}(i)
	}
	wg.Wait()
	close(succ)
	ok := 0
	for err := range succ {
		if err == nil {
			ok++
		}
	}
	if ok != 3 {
		t.Fatalf("expected exactly 3 successful concurrent reserves (limit), got %d", ok)
	}
}

func uniqueExhibition(i int) string {
	const letters = "ABCDEFGHJKLMNPQRSTUVWXYZ"
	return "Exhibition-" + string(letters[i%len(letters)]) + "-" + itoa(i)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func TestServiceBuildChainTraceability(t *testing.T) {
	svc, fc := newServiceWithClock()
	art, auth := seedAuthorized(t, svc, fc, 1)
	_, err := svc.ReserveReference(ReserveReferenceRequest{
		ArtworkID: art, Exhibition: "Show A", AuthorizationID: auth,
		Usage: "exhibition", Region: "CN", CurationDeadline: fc.t.Add(24 * time.Hour), Actor: "curator",
	})
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	chain, err := svc.BuildChain(art)
	if err != nil {
		t.Fatalf("build chain: %v", err)
	}
	if chain.Artwork.ID != art {
		t.Fatal("chain artwork mismatch")
	}
	if len(chain.Authorizations) != 1 {
		t.Fatalf("expected 1 auth, got %d", len(chain.Authorizations))
	}
	if len(chain.References) != 1 {
		t.Fatalf("expected 1 reference, got %d", len(chain.References))
	}
	if len(chain.Images) != 1 || !chain.Images[0].IsComplete() {
		t.Fatalf("expected 1 complete image, got %+v", chain.Images)
	}
	if len(chain.Materials) != 1 || len(chain.Exhibitions) != 1 {
		t.Fatalf("expected 1 material and 1 exhibition, got %d/%d", len(chain.Materials), len(chain.Exhibitions))
	}
	// chain must include lifecycle events across entities
	if len(chain.Events) < 6 {
		t.Fatalf("expected at least 6 traceable events, got %d", len(chain.Events))
	}
}

func TestServiceTransferAbortResume(t *testing.T) {
	svc, _ := newServiceWithClock()
	art, err := svc.CreateArtwork(CreateArtworkRequest{Title: "T", Artist: "A", Heir: "E", Actor: "collector"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := svc.StartTransfer(StartTransferRequest{ArtworkID: art.ID, UploadID: "up-resume", TotalBytes: 50, Digest: "d", UploadedBy: "collector"}); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, _, err := svc.ReceiveChunk("up-resume", 0, make([]byte, 20), "collector"); err != nil {
		t.Fatalf("chunk1: %v", err)
	}
	// interrupt then abort
	img, err := svc.AbortTransfer("up-resume", "collector")
	if err != nil {
		t.Fatalf("abort: %v", err)
	}
	if img.Status != domain.ImageStatusInterrupted {
		t.Fatalf("expected interrupted, got %s", img.Status)
	}
	// resume: start is idempotent and returns existing interrupted image
	resumed, err := svc.StartTransfer(StartTransferRequest{ArtworkID: art.ID, UploadID: "up-resume", TotalBytes: 50, Digest: "d", UploadedBy: "collector"})
	if err != nil {
		t.Fatalf("resume start: %v", err)
	}
	if resumed.ReceivedBytes != 20 {
		t.Fatalf("expected resume to preserve 20 bytes, got %d", resumed.ReceivedBytes)
	}
	// complete remaining bytes
	final, complete, err := svc.ReceiveChunk("up-resume", 20, make([]byte, 30), "collector")
	if err != nil || !complete {
		t.Fatalf("complete: err=%v complete=%v", err, complete)
	}
	if final.Status != domain.ImageStatusComplete || final.ReceivedBytes != 50 {
		t.Fatalf("unexpected final: %+v", final)
	}
	// artwork moved to transferred
	a, _ := svc.GetArtwork(art.ID)
	if a.Status != domain.ArtworkStatusTransferred {
		t.Fatalf("expected artwork transferred, got %s", a.Status)
	}
}
