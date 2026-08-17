package domain

import (
	"errors"
	"testing"
	"time"
)

func TestArtworkTransition(t *testing.T) {
	a := &Artwork{Status: ArtworkStatusDraft}
	if err := a.TransitionTo(ArtworkStatusTransferring); err != nil {
		t.Fatalf("draft->transferring: %v", err)
	}
	if err := a.TransitionTo(ArtworkStatusTransferred); err != nil {
		t.Fatalf("transferring->transferred: %v", err)
	}
	if err := a.TransitionTo(ArtworkStatusArchived); err != nil {
		t.Fatalf("transferred->archived: %v", err)
	}
	if err := a.TransitionTo(ArtworkStatusWithdrawn); err != nil {
		t.Fatalf("archived->withdrawn: %v", err)
	}
	if err := a.TransitionTo(ArtworkStatusArchived); err != nil {
		t.Fatalf("withdrawn->archived restore: %v", err)
	}
	// denied: archived cannot go directly back to draft
	b := &Artwork{Status: ArtworkStatusArchived}
	if err := b.TransitionTo(ArtworkStatusDraft); !errors.Is(err, ErrInvalidArtworkState) {
		t.Fatalf("expected invalid transition error, got %v", err)
	}
}

func TestAuthorizationScope(t *testing.T) {
	s := AuthorizationScope{MaxConcurrentUses: 3, Usages: []string{"exhibition", "print"}, Regions: []string{"CN", "US"}}
	if err := s.Validate(); err != nil {
		t.Fatalf("valid scope: %v", err)
	}
	if !s.AllowsUsage("exhibition") {
		t.Fatal("expected exhibition allowed")
	}
	if s.AllowsUsage("broadcast") {
		t.Fatal("broadcast should not be allowed")
	}
	if !s.AllowsRegion("CN") {
		t.Fatal("CN should be allowed")
	}
	if s.AllowsRegion("JP") {
		t.Fatal("JP should not be allowed")
	}
	empty := AuthorizationScope{}
	if err := empty.Validate(); !errors.Is(err, ErrInvalidAuthorization) {
		t.Fatalf("zero max uses should be invalid, got %v", err)
	}
	if !empty.AllowsUsage("anything") || !empty.AllowsRegion("anywhere") {
		t.Fatal("empty scope should allow all usage/region")
	}
}

func TestAuthorizationLifecycle(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := &Authorization{
		ID: "auth_1", ArtworkID: "art_1", RightsHolder: "Estate", Source: "license",
		Scope:      AuthorizationScope{MaxConcurrentUses: 1},
		ValidFrom:  now,
		ValidUntil: now.Add(48 * time.Hour),
		Status:     AuthStatusApproved,
	}
	if err := a.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if !a.IsActiveAt(now.Add(1 * time.Hour)) {
		t.Fatal("should be active mid-term")
	}
	if a.IsActiveAt(now.Add(49 * time.Hour)) {
		t.Fatal("should be inactive after expiry")
	}
	if !a.IsExpiredAt(now.Add(49 * time.Hour)) {
		t.Fatal("should be expired after valid until")
	}
	// invalid: until before from
	bad := *a
	bad.ValidUntil = now.Add(-1 * time.Hour)
	if err := bad.Validate(); !errors.Is(err, ErrInvalidAuthorization) {
		t.Fatalf("expected invalid authorization, got %v", err)
	}
	// transitions: approved -> expired allowed, approved -> approved denied
	if err := a.TransitionTo(AuthStatusExpired); err != nil {
		t.Fatalf("approved->expired: %v", err)
	}
	if err := a.TransitionTo(AuthStatusApproved); !errors.Is(err, ErrInvalidAuthTransition) {
		t.Fatalf("expected transition error, got %v", err)
	}
}

func TestReferenceTransition(t *testing.T) {
	r := &ExhibitionReference{Status: ReferenceStatusLocked}
	if !r.IsActive() {
		t.Fatal("locked should be active")
	}
	if err := r.TransitionTo(ReferenceStatusReleased); err != nil {
		t.Fatalf("locked->released: %v", err)
	}
	if err := r.TransitionTo(ReferenceStatusLocked); !errors.Is(err, ErrInvalidReferenceState) {
		t.Fatalf("released->locked should fail, got %v", err)
	}
	revoked := &ExhibitionReference{Status: ReferenceStatusLocked}
	if err := revoked.TransitionTo(ReferenceStatusRevoked); err != nil {
		t.Fatalf("locked->revoked: %v", err)
	}
	if revoked.IsActive() {
		t.Fatal("revoked should not be active")
	}
}
