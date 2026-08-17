package store

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"museum-authz/internal/domain"
)

func newArtwork(st *Store, id domain.ArtworkID) domain.Artwork {
	return st.SaveArtwork(domain.Artwork{
		ID: id, Title: "T", Artist: "A", Heir: "Estate",
		Status: domain.ArtworkStatusArchived,
	})
}

func newApprovedAuth(st *Store, artworkID domain.ArtworkID, maxUses int, usages, regions []string) domain.Authorization {
	now := time.Now()
	return st.SaveAuthorization(domain.Authorization{
		ID: domain.AuthorizationID("auth_" + string(artworkID)), ArtworkID: artworkID,
		RightsHolder: "Estate", Source: "license",
		Scope:      domain.AuthorizationScope{MaxConcurrentUses: maxUses, Usages: usages, Regions: regions},
		ValidFrom:  now.Add(-time.Hour),
		ValidUntil: now.Add(48 * time.Hour),
		Status:     domain.AuthStatusApproved,
	})
}

func TestStoreReserveReferenceOverAuthorized(t *testing.T) {
	st := New()
	art := newArtwork(st, "art_1")
	auth := newApprovedAuth(st, art.ID, 2, []string{"exhibition"}, []string{"CN"})
	now := time.Now()
	deadline := now.Add(24 * time.Hour)
	req := ReserveRequest{
		ArtworkID: art.ID, AuthorizationID: auth.ID, Usage: "exhibition",
		Region: "CN", CurationDeadline: deadline, Exhibition: "exhA",
	}
	for i := 0; i < 2; i++ {
		req.Exhibition = "exh" + string(rune('A'+i))
		if _, err := st.ReserveReference(req, now); err != nil {
			t.Fatalf("reserve %d: %v", i, err)
		}
	}
	req.Exhibition = "exhC"
	_, err := st.ReserveReference(req, now)
	if !errors.Is(err, domain.ErrOverAuthorized) {
		t.Fatalf("expected over-authorized, got %v", err)
	}
}

func TestStoreReserveReferenceDuplicateLending(t *testing.T) {
	st := New()
	art := newArtwork(st, "art_2")
	auth := newApprovedAuth(st, art.ID, 5, nil, nil)
	now := time.Now()
	req := ReserveRequest{
		ArtworkID: art.ID, AuthorizationID: auth.ID, Usage: "exhibition",
		Exhibition: "sameExhibition", CurationDeadline: now.Add(24 * time.Hour),
	}
	if _, err := st.ReserveReference(req, now); err != nil {
		t.Fatalf("first reserve: %v", err)
	}
	_, err := st.ReserveReference(req, now)
	if !errors.Is(err, domain.ErrDuplicateLending) {
		t.Fatalf("expected duplicate lending, got %v", err)
	}
}

func TestStoreReserveReferenceScopeAndDeadline(t *testing.T) {
	st := New()
	art := newArtwork(st, "art_3")
	auth := newApprovedAuth(st, art.ID, 1, []string{"exhibition"}, []string{"CN"})
	now := time.Now()
	// usage not allowed
	_, err := st.ReserveReference(ReserveRequest{
		ArtworkID: art.ID, AuthorizationID: auth.ID, Usage: "broadcast",
		Exhibition: "ex", CurationDeadline: now.Add(24 * time.Hour),
	}, now)
	if !errors.Is(err, domain.ErrUsageNotAllowed) {
		t.Fatalf("expected usage not allowed, got %v", err)
	}
	// region not allowed
	_, err = st.ReserveReference(ReserveRequest{
		ArtworkID: art.ID, AuthorizationID: auth.ID, Usage: "exhibition", Region: "JP",
		Exhibition: "ex", CurationDeadline: now.Add(24 * time.Hour),
	}, now)
	if !errors.Is(err, domain.ErrRegionNotAllowed) {
		t.Fatalf("expected region not allowed, got %v", err)
	}
	// deadline passed
	_, err = st.ReserveReference(ReserveRequest{
		ArtworkID: art.ID, AuthorizationID: auth.ID, Usage: "exhibition", Region: "CN",
		Exhibition: "ex", CurationDeadline: now.Add(-time.Hour),
	}, now)
	if !errors.Is(err, domain.ErrDeadlinePassed) {
		t.Fatalf("expected deadline passed, got %v", err)
	}
}

func TestStoreAppendImageChunkResumeAndComplete(t *testing.T) {
	st := New()
	st.SaveArtwork(domain.Artwork{ID: "art_x", Title: "T", Artist: "A", Heir: "E", Status: domain.ArtworkStatusTransferring})
	st.SaveImage(domain.ImageAsset{ID: "img_1", ArtworkID: "art_x", UploadID: "up_1", TotalBytes: 100, Status: domain.ImageStatusPending})
	now := time.Now()
	// send 40 bytes
	img, complete, err := st.AppendImageChunk("up_1", 0, make([]byte, 40), now)
	if err != nil || complete {
		t.Fatalf("first chunk: err=%v complete=%v", err, complete)
	}
	if img.ReceivedBytes != 40 || img.Status != domain.ImageStatusUploading {
		t.Fatalf("unexpected state: %+v", img)
	}
	// simulate interruption + resume with retransmit of already-received bytes (idempotent)
	st.MarkImageInterrupted("up_1", now)
	img2, complete2, err := st.AppendImageChunk("up_1", 0, make([]byte, 40), now)
	if err != nil || complete2 || img2.ReceivedBytes != 40 {
		t.Fatalf("retransmit should be idempotent: err=%v complete=%v received=%d", err, complete2, img2.ReceivedBytes)
	}
	// gap: offset beyond received
	_, _, err = st.AppendImageChunk("up_1", 80, make([]byte, 20), now)
	if !errors.Is(err, domain.ErrImageIncomplete) {
		t.Fatalf("expected gap error, got %v", err)
	}
	// continue from 40 to 100
	img3, complete3, err := st.AppendImageChunk("up_1", 40, make([]byte, 60), now)
	if err != nil || !complete3 {
		t.Fatalf("final chunk: err=%v complete=%v", err, complete3)
	}
	if img3.Status != domain.ImageStatusComplete || img3.ReceivedBytes != 100 {
		t.Fatalf("expected complete: %+v", img3)
	}
	// already complete is idempotent
	_, complete4, err := st.AppendImageChunk("up_1", 0, make([]byte, 100), now)
	if err != nil || !complete4 {
		t.Fatalf("complete retransmit: err=%v complete=%v", err, complete4)
	}
}

func TestStoreReleaseAndRevokeReference(t *testing.T) {
	st := New()
	art := newArtwork(st, "art_4")
	auth := newApprovedAuth(st, art.ID, 2, nil, nil)
	now := time.Now()
	ref, err := st.ReserveReference(ReserveRequest{
		ArtworkID: art.ID, AuthorizationID: auth.ID, Exhibition: "ex",
		CurationDeadline: now.Add(24 * time.Hour),
	}, now)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	// release then cannot release again
	if _, err := st.ReleaseReference(ref.ID, now); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, err := st.ReleaseReference(ref.ID, now); !errors.Is(err, domain.ErrInvalidReferenceState) {
		t.Fatalf("double release should fail, got %v", err)
	}
	// revoke a second reference
	ref2, err := st.ReserveReference(ReserveRequest{
		ArtworkID: art.ID, AuthorizationID: auth.ID, Exhibition: "ex2",
		CurationDeadline: now.Add(24 * time.Hour),
	}, now)
	if err != nil {
		t.Fatalf("reserve2: %v", err)
	}
	revoked := st.RevokeActiveReferencesForArtwork(art.ID, now, "withdrawal")
	if len(revoked) != 1 || revoked[0].ID != ref2.ID {
		t.Fatalf("expected one active revoked, got %+v", revoked)
	}
}

func TestStoreConcurrentReserveRespectsLimit(t *testing.T) {
	st := New()
	art := newArtwork(st, "art_5")
	auth := newApprovedAuth(st, art.ID, 3, nil, nil)
	now := time.Now()
	deadline := now.Add(24 * time.Hour)
	var wg sync.WaitGroup
	succ := make(chan struct{}, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := st.ReserveReference(ReserveRequest{
				ArtworkID: art.ID, AuthorizationID: auth.ID,
				Exhibition: fmt.Sprintf("exh%d", i), CurationDeadline: deadline,
			}, now)
			if err == nil {
				succ <- struct{}{}
			}
		}(i)
	}
	wg.Wait()
	close(succ)
	count := 0
	for range succ {
		count++
	}
	// with unique exhibitions, exactly MaxConcurrentUses (3) should succeed; the rest are over-authorized.
	if count != 3 {
		t.Fatalf("expected exactly 3 successes (concurrency limit), got %d", count)
	}
}
