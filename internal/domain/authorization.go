package domain

import (
	"errors"
	"fmt"
	"time"
)

type AuthorizationID string
type ReferenceID string

type AuthorizationStatus string

const (
	AuthStatusPending     AuthorizationStatus = "pending"
	AuthStatusUnderReview AuthorizationStatus = "under_review"
	AuthStatusApproved    AuthorizationStatus = "approved"
	AuthStatusRejected    AuthorizationStatus = "rejected"
	AuthStatusExpired     AuthorizationStatus = "expired"
)

var (
	ErrAuthorizationNotFound = errors.New("authorization not found")
	ErrInvalidAuthorization  = errors.New("invalid authorization")
	ErrInvalidAuthTransition = errors.New("invalid authorization state transition")
	ErrAuthorizationExpired  = errors.New("authorization expired")
	ErrNotApproved           = errors.New("authorization not approved")
	ErrOverAuthorized        = errors.New("over-authorized: concurrent use limit exceeded")
	ErrDuplicateLending      = errors.New("duplicate lending: exhibition already references artwork")
	ErrDeadlinePassed        = errors.New("curation deadline passed")
	ErrUsageNotAllowed       = errors.New("usage not allowed by authorization scope")
	ErrRegionNotAllowed      = errors.New("region not allowed by authorization scope")
	ErrReferenceNotFound     = errors.New("reference not found")
	ErrInvalidReferenceState = errors.New("invalid reference state transition")
)

// AuthorizationScope bounds how an approved authorization may be concurrently used.
type AuthorizationScope struct {
	MaxConcurrentUses int      `json:"max_concurrent_uses"`
	Usages            []string `json:"usages"`
	Regions           []string `json:"regions"`
}

func (s AuthorizationScope) Validate() error {
	if s.MaxConcurrentUses <= 0 {
		return fmt.Errorf("max concurrent uses must be positive: %w", ErrInvalidAuthorization)
	}
	return nil
}

func (s AuthorizationScope) AllowsUsage(usage string) bool {
	if len(s.Usages) == 0 {
		return true
	}
	for _, u := range s.Usages {
		if u == usage {
			return true
		}
	}
	return false
}

func (s AuthorizationScope) AllowsRegion(region string) bool {
	if len(s.Regions) == 0 {
		return true
	}
	for _, r := range s.Regions {
		if r == region {
			return true
		}
	}
	return false
}

type Authorization struct {
	ID             AuthorizationID
	ArtworkID      ArtworkID
	RightsHolder   string
	Source         string
	Scope          AuthorizationScope
	ValidFrom      time.Time
	ValidUntil     time.Time
	ReviewDeadline time.Time
	Status         AuthorizationStatus
	ReviewedBy     string
	ReviewedAt     *time.Time
	RejectReason   string
	Version        int
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (a *Authorization) Validate() error {
	if a.ID == "" {
		return fmt.Errorf("authorization id is required: %w", ErrInvalidAuthorization)
	}
	if a.ArtworkID == "" {
		return fmt.Errorf("artwork id is required: %w", ErrInvalidAuthorization)
	}
	if a.RightsHolder == "" {
		return fmt.Errorf("rights holder is required: %w", ErrInvalidAuthorization)
	}
	if a.Source == "" {
		return fmt.Errorf("authorization source is required: %w", ErrInvalidAuthorization)
	}
	if err := a.Scope.Validate(); err != nil {
		return err
	}
	if a.ValidFrom.IsZero() || a.ValidUntil.IsZero() {
		return fmt.Errorf("valid from and until are required: %w", ErrInvalidAuthorization)
	}
	if !a.ValidUntil.After(a.ValidFrom) {
		return fmt.Errorf("valid until must be after valid from: %w", ErrInvalidAuthorization)
	}
	return nil
}

// IsActiveAt reports whether the authorization is approved and within its term at now.
func (a *Authorization) IsActiveAt(now time.Time) bool {
	return a.Status == AuthStatusApproved && !now.Before(a.ValidFrom) && now.Before(a.ValidUntil)
}

func (a *Authorization) IsExpiredAt(now time.Time) bool {
	return !now.Before(a.ValidUntil)
}

var authTransitions = map[AuthorizationStatus][]AuthorizationStatus{
	AuthStatusPending:     {AuthStatusUnderReview, AuthStatusRejected},
	AuthStatusUnderReview: {AuthStatusApproved, AuthStatusRejected, AuthStatusPending},
	AuthStatusApproved:    {AuthStatusExpired},
	AuthStatusRejected:    {AuthStatusPending},
	AuthStatusExpired:     {},
}

func (a *Authorization) TransitionTo(target AuthorizationStatus) error {
	for _, t := range authTransitions[a.Status] {
		if t == target {
			a.Status = target
			return nil
		}
	}
	return fmt.Errorf("%w: %s -> %s", ErrInvalidAuthTransition, a.Status, target)
}

type ReferenceStatus string

const (
	ReferenceStatusRequested ReferenceStatus = "requested"
	ReferenceStatusLocked    ReferenceStatus = "locked"
	ReferenceStatusReleased  ReferenceStatus = "released"
	ReferenceStatusRevoked   ReferenceStatus = "revoked"
)

type ExhibitionReference struct {
	ID               ReferenceID
	ArtworkID        ArtworkID
	Exhibition       string
	AuthorizationID  AuthorizationID
	Usage            string
	Region           string
	CurationDeadline time.Time
	Status           ReferenceStatus
	RequestedAt      time.Time
	LockedAt         *time.Time
	ReleasedAt       *time.Time
	RevokedAt        *time.Time
	RevokedReason    string
}

func (r *ExhibitionReference) IsActive() bool {
	return r.Status == ReferenceStatusLocked
}

var referenceTransitions = map[ReferenceStatus][]ReferenceStatus{
	ReferenceStatusRequested: {ReferenceStatusLocked, ReferenceStatusRevoked},
	ReferenceStatusLocked:    {ReferenceStatusReleased, ReferenceStatusRevoked},
	ReferenceStatusReleased:  {},
	ReferenceStatusRevoked:   {},
}

func (r *ExhibitionReference) TransitionTo(target ReferenceStatus) error {
	for _, t := range referenceTransitions[r.Status] {
		if t == target {
			r.Status = target
			return nil
		}
	}
	return fmt.Errorf("%w: %s -> %s", ErrInvalidReferenceState, r.Status, target)
}

// AuditEvent is an immutable record in the authorization chain for traceability.
type AuditEvent struct {
	ID         string
	Timestamp  time.Time
	Actor      string
	Action     string
	EntityType string
	EntityID   string
	Payload    map[string]any
}
