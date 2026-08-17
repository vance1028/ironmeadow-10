package orchestrator

import (
	"fmt"
	"time"

	"museum-authz/internal/domain"
	"museum-authz/internal/store"
)

// Clock returns the current time, injectable for deterministic tests.
type Clock func() time.Time

func SystemClock() Clock { return func() time.Time { return time.Now().UTC() } }

// eventRecorder appends a timestamped audit event to the store.
type eventRecorder func(actor, action, entityType, entityID string, payload map[string]any)

type Config struct {
	Clock Clock
}

type Service struct {
	store       *store.Store
	coordinator *Coordinator
	transfer    *TransferManager
	clock       Clock
	record      eventRecorder
}

func NewService(st *store.Store, cfg Config) *Service {
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	s := &Service{store: st, clock: cfg.Clock}
	s.record = s.recordEvent
	s.coordinator = NewCoordinator(st, s.clock, s.record)
	s.transfer = NewTransferManager(st, s.clock, s.record)
	return s
}

func (s *Service) Now() time.Time { return s.clock() }

func (s *Service) recordEvent(actor, action, entityType, entityID string, payload map[string]any) {
	s.store.AppendEvent(domain.AuditEvent{
		ID:         domain.NewID("evt"),
		Timestamp:  s.clock(),
		Actor:      actor,
		Action:     action,
		EntityType: entityType,
		EntityID:   entityID,
		Payload:    payload,
	})
}

// Request and result types.

type CreateArtworkRequest struct {
	Title  string
	Artist string
	Heir   string
	Actor  string
}

type StartTransferRequest struct {
	ArtworkID  domain.ArtworkID
	UploadID   string
	TotalBytes int64
	Digest     string
	UploadedBy string
}

type ArchiveArtworkRequest struct {
	ArtworkID   domain.ArtworkID
	Materials   []domain.AcademicMaterial
	Exhibitions []domain.ExhibitionRecord
	Actor       string
}

type SubmitAuthorizationRequest struct {
	ArtworkID      domain.ArtworkID
	RightsHolder   string
	Source         string
	Scope          domain.AuthorizationScope
	ValidFrom      time.Time
	ValidUntil     time.Time
	ReviewDeadline time.Time
	Actor          string
}

type ReviewAuthorizationRequest struct {
	AuthorizationID domain.AuthorizationID
	Reviewer        string
	Decision        string
	Reason          string
}

type ReserveReferenceRequest struct {
	ArtworkID        domain.ArtworkID
	Exhibition       string
	AuthorizationID  domain.AuthorizationID
	Usage            string
	Region           string
	CurationDeadline time.Time
	Actor            string
}

type WithdrawResult struct {
	Artwork           domain.Artwork
	RevokedReferences []domain.ExhibitionReference
}

type ReauthResult struct {
	Previous         domain.Authorization
	NewAuthorization domain.Authorization
}

type SweepResult struct {
	ExpiredAuthorizations []domain.Authorization
	Reauthorizations      []domain.Authorization
	RevokedReferences     []domain.ExhibitionReference
}

type AuthorizationChain struct {
	Artwork        domain.Artwork
	Images         []domain.ImageAsset
	Materials      []domain.AcademicMaterial
	Exhibitions    []domain.ExhibitionRecord
	Authorizations []domain.Authorization
	References     []domain.ExhibitionReference
	Events         []domain.AuditEvent
}

func (s *Service) CreateArtwork(req CreateArtworkRequest) (domain.Artwork, error) {
	now := s.clock()
	a := domain.Artwork{
		ID:        domain.ArtworkID(domain.NewID("art")),
		Title:     req.Title,
		Artist:    req.Artist,
		Heir:      req.Heir,
		Status:    domain.ArtworkStatusDraft,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := a.Validate(); err != nil {
		return domain.Artwork{}, err
	}
	saved := s.store.SaveArtwork(a)
	s.record(req.Actor, "artwork.created", "artwork", string(saved.ID), map[string]any{
		"title": saved.Title, "artist": saved.Artist, "heir": saved.Heir,
	})
	return saved, nil
}

func (s *Service) GetArtwork(id domain.ArtworkID) (domain.Artwork, error) {
	a, ok := s.store.GetArtwork(id)
	if !ok {
		return domain.Artwork{}, domain.ErrArtworkNotFound
	}
	return a, nil
}

// Transfer operations delegate to the TransferManager.

func (s *Service) StartTransfer(req StartTransferRequest) (domain.ImageAsset, error) {
	return s.transfer.Start(req)
}

func (s *Service) ReceiveChunk(uploadID string, offset int64, data []byte, actor string) (domain.ImageAsset, bool, error) {
	return s.transfer.ReceiveChunk(uploadID, offset, data, actor)
}

func (s *Service) AbortTransfer(uploadID, actor string) (domain.ImageAsset, error) {
	return s.transfer.Abort(uploadID, actor)
}

func (s *Service) ArchiveArtwork(req ArchiveArtworkRequest) (domain.Artwork, error) {
	now := s.clock()
	art, ok := s.store.GetArtwork(req.ArtworkID)
	if !ok {
		return domain.Artwork{}, domain.ErrArtworkNotFound
	}
	images := s.store.ListImagesByArtwork(req.ArtworkID)
	hasComplete := false
	for _, im := range images {
		if im.IsComplete() {
			hasComplete = true
			break
		}
	}
	if !hasComplete {
		return domain.Artwork{}, domain.ErrImageIncomplete
	}
	if err := art.TransitionTo(domain.ArtworkStatusArchived); err != nil {
		return domain.Artwork{}, err
	}
	art.UpdatedAt = now
	saved := s.store.SaveArtwork(art)
	for i := range req.Materials {
		m := req.Materials[i]
		m.ArtworkID = art.ID
		if err := m.Validate(); err != nil {
			return domain.Artwork{}, err
		}
		m.ID = domain.NewID("mat")
		m.LinkedAt = now
		s.store.SaveMaterial(m)
		s.record(req.Actor, "material.linked", "artwork", string(art.ID), map[string]any{
			"material_id": m.ID, "author": m.Author, "title": m.Title,
		})
	}
	for i := range req.Exhibitions {
		e := req.Exhibitions[i]
		e.ArtworkID = art.ID
		if err := e.Validate(); err != nil {
			return domain.Artwork{}, err
		}
		e.ID = domain.NewID("exh")
		s.store.SaveExhibition(e)
		s.record(req.Actor, "exhibition.linked", "artwork", string(art.ID), map[string]any{
			"exhibition_id": e.ID, "name": e.Exhibition,
		})
	}
	s.record(req.Actor, "artwork.archived", "artwork", string(saved.ID), map[string]any{
		"materials": len(req.Materials), "exhibitions": len(req.Exhibitions),
	})
	return saved, nil
}

func (s *Service) SubmitAuthorization(req SubmitAuthorizationRequest) (domain.Authorization, error) {
	now := s.clock()
	art, ok := s.store.GetArtwork(req.ArtworkID)
	if !ok {
		return domain.Authorization{}, domain.ErrArtworkNotFound
	}
	if art.Status != domain.ArtworkStatusArchived && art.Status != domain.ArtworkStatusTransferred {
		return domain.Authorization{}, fmt.Errorf("artwork must be archived before authorization: %w", domain.ErrInvalidArtworkState)
	}
	version := 1
	for _, p := range s.store.ListAuthorizationsByArtwork(art.ID) {
		if p.Version >= version {
			version = p.Version + 1
		}
	}
	holder := req.RightsHolder
	if holder == "" {
		holder = art.Heir
	}
	a := domain.Authorization{
		ID:             domain.AuthorizationID(domain.NewID("auth")),
		ArtworkID:      art.ID,
		RightsHolder:   holder,
		Source:         req.Source,
		Scope:          req.Scope,
		ValidFrom:      req.ValidFrom,
		ValidUntil:     req.ValidUntil,
		ReviewDeadline: req.ReviewDeadline,
		Status:         domain.AuthStatusPending,
		Version:        version,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := a.Validate(); err != nil {
		return domain.Authorization{}, err
	}
	saved := s.store.SaveAuthorization(a)
	s.record(req.Actor, "authorization.submitted", "authorization", string(saved.ID), map[string]any{
		"artwork_id": string(art.ID), "version": version, "valid_until": req.ValidUntil,
	})
	return saved, nil
}

func (s *Service) ReviewAuthorization(req ReviewAuthorizationRequest) (domain.Authorization, error) {
	now := s.clock()
	a, ok := s.store.GetAuthorization(req.AuthorizationID)
	if !ok {
		return domain.Authorization{}, domain.ErrAuthorizationNotFound
	}
	if !a.ReviewDeadline.IsZero() && now.After(a.ReviewDeadline) {
		return domain.Authorization{}, domain.ErrDeadlinePassed
	}
	if a.Status != domain.AuthStatusUnderReview {
		if err := a.TransitionTo(domain.AuthStatusUnderReview); err != nil {
			return domain.Authorization{}, err
		}
		a.UpdatedAt = now
		s.store.SaveAuthorization(a)
	}
	var target domain.AuthorizationStatus
	switch req.Decision {
	case "approve":
		target = domain.AuthStatusApproved
	case "reject":
		target = domain.AuthStatusRejected
	default:
		return domain.Authorization{}, fmt.Errorf("decision must be approve or reject: %w", domain.ErrInvalidAuthorization)
	}
	if err := a.TransitionTo(target); err != nil {
		return domain.Authorization{}, err
	}
	a.ReviewedBy = req.Reviewer
	t := now
	a.ReviewedAt = &t
	a.UpdatedAt = now
	if req.Decision == "reject" {
		a.RejectReason = req.Reason
	}
	saved := s.store.SaveAuthorization(a)
	action := "authorization.approved"
	if req.Decision == "reject" {
		action = "authorization.rejected"
	}
	s.record(req.Reviewer, action, "authorization", string(saved.ID), map[string]any{
		"artwork_id": string(a.ArtworkID), "reason": req.Reason,
	})
	return saved, nil
}

// Reference operations delegate to the Coordinator.

func (s *Service) ReserveReference(req ReserveReferenceRequest) (domain.ExhibitionReference, error) {
	return s.coordinator.Reserve(req)
}

func (s *Service) ReleaseReference(refID domain.ReferenceID, actor string) (domain.ExhibitionReference, error) {
	return s.coordinator.Release(refID, actor)
}

func (s *Service) RevokeReference(refID domain.ReferenceID, actor, reason string) (domain.ExhibitionReference, error) {
	return s.coordinator.Revoke(refID, actor, reason)
}

func (s *Service) WithdrawArtwork(artworkID domain.ArtworkID, actor string) (WithdrawResult, error) {
	now := s.clock()
	art, ok := s.store.GetArtwork(artworkID)
	if !ok {
		return WithdrawResult{}, domain.ErrArtworkNotFound
	}
	if err := art.TransitionTo(domain.ArtworkStatusWithdrawn); err != nil {
		return WithdrawResult{}, err
	}
	art.UpdatedAt = now
	saved := s.store.SaveArtwork(art)
	revoked := s.store.RevokeActiveReferencesForArtwork(artworkID, now, "temporary withdrawal")
	for _, r := range revoked {
		s.record(actor, "reference.revoked", "reference", string(r.ID), map[string]any{
			"artwork_id": string(artworkID), "reason": "temporary withdrawal",
		})
	}
	s.record(actor, "artwork.withdrawn", "artwork", string(artworkID), map[string]any{
		"revoked_references": len(revoked),
	})
	return WithdrawResult{Artwork: saved, RevokedReferences: revoked}, nil
}

func (s *Service) RestoreArtwork(artworkID domain.ArtworkID, actor string) (domain.Artwork, error) {
	now := s.clock()
	art, ok := s.store.GetArtwork(artworkID)
	if !ok {
		return domain.Artwork{}, domain.ErrArtworkNotFound
	}
	if err := art.TransitionTo(domain.ArtworkStatusArchived); err != nil {
		return domain.Artwork{}, err
	}
	art.UpdatedAt = now
	saved := s.store.SaveArtwork(art)
	s.record(actor, "artwork.restored", "artwork", string(artworkID), nil)
	return saved, nil
}

// ChangeRightsHolder expires the current authorization (if active), revokes its
// active references, and creates a new pending authorization for re-confirmation.
func (s *Service) ChangeRightsHolder(authID domain.AuthorizationID, newHolder, actor string) (ReauthResult, error) {
	now := s.clock()
	a, ok := s.store.GetAuthorization(authID)
	if !ok {
		return ReauthResult{}, domain.ErrAuthorizationNotFound
	}
	if newHolder == "" {
		return ReauthResult{}, fmt.Errorf("new rights holder is required: %w", domain.ErrInvalidAuthorization)
	}
	if a.Status == domain.AuthStatusApproved {
		_ = a.TransitionTo(domain.AuthStatusExpired)
		a.UpdatedAt = now
		s.store.SaveAuthorization(a)
		for _, r := range s.store.ListReferencesByArtwork(a.ArtworkID) {
			if r.AuthorizationID != a.ID && r.IsActive() {
				rev, _ := s.store.RevokeReference(r.ID, now, "rights holder changed; re-authorization required")
				s.record(actor, "reference.revoked", "reference", string(rev.ID), map[string]any{
					"reason": "rights holder change",
				})
			}
		}
	}
	newAuth, err := s.triggerReauthorization(a, newHolder, now, "rights holder change")
	if err != nil {
		return ReauthResult{}, err
	}
	s.record(actor, "authorization.reauth_triggered", "authorization", string(newAuth.ID), map[string]any{
		"artwork_id": string(a.ArtworkID), "previous_id": string(a.ID),
		"new_holder": newHolder, "version": newAuth.Version,
	})
	return ReauthResult{Previous: a, NewAuthorization: newAuth}, nil
}

func (s *Service) triggerReauthorization(a domain.Authorization, holder string, now time.Time, reason string) (domain.Authorization, error) {
	duration := a.ValidUntil.Sub(a.ValidFrom)
	if duration <= 0 {
		duration = 24 * time.Hour
	}
	newAuth := domain.Authorization{
		ID:           domain.AuthorizationID(domain.NewID("auth")),
		ArtworkID:    a.ArtworkID,
		RightsHolder: holder,
		Source:       a.Source,
		Scope:        a.Scope,
		ValidFrom:    now,
		ValidUntil:   now.Add(duration),
		Status:       domain.AuthStatusPending,
		Version:      a.Version + 1,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := newAuth.Validate(); err != nil {
		return domain.Authorization{}, err
	}
	saved := s.store.SaveAuthorization(newAuth)
	s.record("scheduler", "authorization.reauth_triggered", "authorization", string(saved.ID), map[string]any{
		"artwork_id": string(a.ArtworkID), "previous_id": string(a.ID), "reason": reason,
	})
	return saved, nil
}

// SweepExpired is invoked by the background scheduler. It expires approved
// authorizations past their term, revokes their references, triggers
// re-authorization, and revokes references whose curation deadline has passed.
func (s *Service) SweepExpired(now time.Time) (SweepResult, error) {
	result := SweepResult{}
	for _, a := range s.store.ListApprovedAuthorizations() {
		if !a.IsExpiredAt(now) {
			continue
		}
		_ = a.TransitionTo(domain.AuthStatusExpired)
		a.UpdatedAt = now
		s.store.SaveAuthorization(a)
		result.ExpiredAuthorizations = append(result.ExpiredAuthorizations, a)
		for _, r := range s.store.ListReferencesByArtwork(a.ArtworkID) {
			if r.AuthorizationID == a.ID && r.IsActive() {
				rev, _ := s.store.RevokeReference(r.ID, now, "authorization expired")
				result.RevokedReferences = append(result.RevokedReferences, rev)
				s.record("scheduler", "reference.revoked", "reference", string(rev.ID), map[string]any{
					"reason": "authorization expired",
				})
			}
		}
		reauth, err := s.triggerReauthorization(a, a.RightsHolder, now, "authorization expired")
		if err == nil {
			result.Reauthorizations = append(result.Reauthorizations, reauth)
		}
	}
	for _, r := range s.store.ListAllReferences() {
		if r.IsActive() && !r.CurationDeadline.IsZero() && !now.Before(r.CurationDeadline) {
			rev, err := s.store.RevokeReference(r.ID, now, "curation deadline passed")
			if err == nil {
				result.RevokedReferences = append(result.RevokedReferences, rev)
				s.record("scheduler", "reference.revoked", "reference", string(rev.ID), map[string]any{
					"reason": "curation deadline passed",
				})
			}
		}
	}
	return result, nil
}

// BuildChain assembles the full, traceable authorization chain for an artwork.
func (s *Service) BuildChain(artworkID domain.ArtworkID) (AuthorizationChain, error) {
	art, ok := s.store.GetArtwork(artworkID)
	if !ok {
		return AuthorizationChain{}, domain.ErrArtworkNotFound
	}
	auths := s.store.ListAuthorizationsByArtwork(artworkID)
	refs := s.store.ListReferencesByArtwork(artworkID)
	ids := []string{string(artworkID)}
	for _, a := range auths {
		ids = append(ids, string(a.ID))
	}
	for _, r := range refs {
		ids = append(ids, string(r.ID))
	}
	return AuthorizationChain{
		Artwork:        art,
		Images:         s.store.ListImagesByArtwork(artworkID),
		Materials:      s.store.ListMaterialsByArtwork(artworkID),
		Exhibitions:    s.store.ListExhibitionsByArtwork(artworkID),
		Authorizations: auths,
		References:     refs,
		Events:         s.store.ListEventsForEntities(ids),
	}, nil
}
