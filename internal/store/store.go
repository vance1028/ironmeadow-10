package store

import (
	"fmt"
	"sync"
	"time"

	"museum-authz/internal/domain"
)

// ReserveRequest carries the data needed to atomically reserve an exhibition reference.
type ReserveRequest struct {
	ArtworkID        domain.ArtworkID
	Exhibition       string
	AuthorizationID  domain.AuthorizationID
	Usage            string
	Region           string
	CurationDeadline time.Time
	RequestedAt      time.Time
}

// Store is a concurrency-safe, in-memory persistence layer. Reads return value
// copies so callers cannot mutate internal state outside the lock.
type Store struct {
	mu             sync.RWMutex
	artworks       map[domain.ArtworkID]*domain.Artwork
	images         map[domain.ImageID]*domain.ImageAsset
	imagesByUpload map[string]domain.ImageID
	materials      map[string]*domain.AcademicMaterial
	exhibitions    map[string]*domain.ExhibitionRecord
	authorizations map[domain.AuthorizationID]*domain.Authorization
	references     map[domain.ReferenceID]*domain.ExhibitionReference
	events         []*domain.AuditEvent
}

func New() *Store {
	return &Store{
		artworks:       make(map[domain.ArtworkID]*domain.Artwork),
		images:         make(map[domain.ImageID]*domain.ImageAsset),
		imagesByUpload: make(map[string]domain.ImageID),
		materials:      make(map[string]*domain.AcademicMaterial),
		exhibitions:    make(map[string]*domain.ExhibitionRecord),
		authorizations: make(map[domain.AuthorizationID]*domain.Authorization),
		references:     make(map[domain.ReferenceID]*domain.ExhibitionReference),
	}
}

func (s *Store) SaveArtwork(a domain.Artwork) domain.Artwork {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := a
	s.artworks[a.ID] = &cp
	return cp
}

func (s *Store) GetArtwork(id domain.ArtworkID) (domain.Artwork, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.artworks[id]
	if !ok {
		return domain.Artwork{}, false
	}
	return *a, true
}

func (s *Store) ListArtworks() []domain.Artwork {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Artwork, 0, len(s.artworks))
	for _, a := range s.artworks {
		out = append(out, *a)
	}
	return out
}

func (s *Store) SaveImage(img domain.ImageAsset) domain.ImageAsset {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := img
	s.images[img.ID] = &cp
	if img.UploadID != "" {
		s.imagesByUpload[img.UploadID] = img.ID
	}
	return cp
}

func (s *Store) GetImage(id domain.ImageID) (domain.ImageAsset, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	img, ok := s.images[id]
	if !ok {
		return domain.ImageAsset{}, false
	}
	return *img, true
}

func (s *Store) GetImageByUpload(uploadID string) (domain.ImageAsset, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.imagesByUpload[uploadID]
	if !ok {
		return domain.ImageAsset{}, false
	}
	return *s.images[id], true
}

func (s *Store) ListImagesByArtwork(artworkID domain.ArtworkID) []domain.ImageAsset {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.ImageAsset
	for _, img := range s.images {
		if img.ArtworkID == artworkID {
			out = append(out, *img)
		}
	}
	return out
}

// AppendImageChunk appends a contiguous chunk, supporting breakpoint resume and
// idempotent retransmission of already-received bytes.
func (s *Store) AppendImageChunk(uploadID string, offset int64, data []byte, now time.Time) (domain.ImageAsset, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	imgID, ok := s.imagesByUpload[uploadID]
	if !ok {
		return domain.ImageAsset{}, false, domain.ErrImageNotFound
	}
	img := s.images[imgID]
	if img.Status == domain.ImageStatusComplete {
		return *img, true, nil
	}
	if img.Status == domain.ImageStatusInterrupted {
		img.Status = domain.ImageStatusUploading
	}
	if offset > img.ReceivedBytes {
		return *img, false, fmt.Errorf("gap detected: offset %d beyond received %d: %w", offset, img.ReceivedBytes, domain.ErrImageIncomplete)
	}
	if offset < img.ReceivedBytes {
		return *img, img.IsComplete(), nil
	}
	img.ReceivedBytes += int64(len(data))
	if img.Status == domain.ImageStatusPending {
		img.Status = domain.ImageStatusUploading
	}
	complete := img.ReceivedBytes >= img.TotalBytes
	if complete {
		img.ReceivedBytes = img.TotalBytes
		img.Status = domain.ImageStatusComplete
		t := now
		img.CompletedAt = &t
	}
	return *img, complete, nil
}

func (s *Store) MarkImageInterrupted(uploadID string, _ time.Time) (domain.ImageAsset, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	imgID, ok := s.imagesByUpload[uploadID]
	if !ok {
		return domain.ImageAsset{}, domain.ErrImageNotFound
	}
	img := s.images[imgID]
	if img.Status == domain.ImageStatusComplete {
		return *img, nil
	}
	img.Status = domain.ImageStatusInterrupted
	return *img, nil
}

func (s *Store) SaveMaterial(m domain.AcademicMaterial) domain.AcademicMaterial {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := m
	s.materials[m.ID] = &cp
	return cp
}

func (s *Store) ListMaterialsByArtwork(artworkID domain.ArtworkID) []domain.AcademicMaterial {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.AcademicMaterial
	for _, m := range s.materials {
		if m.ArtworkID == artworkID {
			out = append(out, *m)
		}
	}
	return out
}

func (s *Store) SaveExhibition(e domain.ExhibitionRecord) domain.ExhibitionRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := e
	s.exhibitions[e.ID] = &cp
	return cp
}

func (s *Store) ListExhibitionsByArtwork(artworkID domain.ArtworkID) []domain.ExhibitionRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.ExhibitionRecord
	for _, e := range s.exhibitions {
		if e.ArtworkID == artworkID {
			out = append(out, *e)
		}
	}
	return out
}

func (s *Store) SaveAuthorization(a domain.Authorization) domain.Authorization {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := a
	s.authorizations[a.ID] = &cp
	return cp
}

func (s *Store) GetAuthorization(id domain.AuthorizationID) (domain.Authorization, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.authorizations[id]
	if !ok {
		return domain.Authorization{}, false
	}
	return *a, true
}

func (s *Store) ListAuthorizationsByArtwork(artworkID domain.ArtworkID) []domain.Authorization {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Authorization
	for _, a := range s.authorizations {
		if a.ArtworkID == artworkID {
			out = append(out, *a)
		}
	}
	return out
}

func (s *Store) ListApprovedAuthorizations() []domain.Authorization {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Authorization
	for _, a := range s.authorizations {
		if a.Status == domain.AuthStatusApproved {
			out = append(out, *a)
		}
	}
	return out
}

// ReserveReference atomically verifies authorization, scope, deadline, duplicate
// and concurrency limits, then locks a reference slot. Over-authorization and
// duplicate lending are blocked here under the write lock.
func (s *Store) ReserveReference(req ReserveRequest, now time.Time) (domain.ExhibitionReference, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	art, ok := s.artworks[req.ArtworkID]
	if !ok {
		return domain.ExhibitionReference{}, domain.ErrArtworkNotFound
	}
	if art.Status == domain.ArtworkStatusWithdrawn {
		return domain.ExhibitionReference{}, domain.ErrArtworkNotAvailable
	}
	auth, ok := s.authorizations[req.AuthorizationID]
	if !ok {
		return domain.ExhibitionReference{}, domain.ErrAuthorizationNotFound
	}
	if auth.ArtworkID != req.ArtworkID {
		return domain.ExhibitionReference{}, domain.ErrInvalidAuthorization
	}
	if !auth.IsActiveAt(now) {
		if auth.IsExpiredAt(now) {
			return domain.ExhibitionReference{}, domain.ErrAuthorizationExpired
		}
		return domain.ExhibitionReference{}, domain.ErrNotApproved
	}
	if !req.CurationDeadline.IsZero() && !now.Before(req.CurationDeadline) {
		return domain.ExhibitionReference{}, domain.ErrDeadlinePassed
	}
	if !auth.Scope.AllowsUsage(req.Usage) {
		return domain.ExhibitionReference{}, domain.ErrUsageNotAllowed
	}
	if !auth.Scope.AllowsRegion(req.Region) {
		return domain.ExhibitionReference{}, domain.ErrRegionNotAllowed
	}
	active := 0
	for _, ref := range s.references {
		if ref.AuthorizationID == auth.ID && ref.IsActive() {
			active++
			if ref.Exhibition == req.Exhibition {
				return domain.ExhibitionReference{}, domain.ErrDuplicateLending
			}
		}
	}
	if active >= auth.Scope.MaxConcurrentUses {
		return domain.ExhibitionReference{}, domain.ErrOverAuthorized
	}
	nowCopy := now
	ref := &domain.ExhibitionReference{
		ID:               domain.ReferenceID(domain.NewID("ref")),
		ArtworkID:        req.ArtworkID,
		Exhibition:       req.Exhibition,
		AuthorizationID:  req.AuthorizationID,
		Usage:            req.Usage,
		Region:           req.Region,
		CurationDeadline: req.CurationDeadline,
		Status:           domain.ReferenceStatusLocked,
		RequestedAt:      req.RequestedAt,
		LockedAt:         &nowCopy,
	}
	s.references[ref.ID] = ref
	return *ref, nil
}

func (s *Store) GetReference(id domain.ReferenceID) (domain.ExhibitionReference, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.references[id]
	if !ok {
		return domain.ExhibitionReference{}, false
	}
	return *r, true
}

func (s *Store) ListReferencesByArtwork(artworkID domain.ArtworkID) []domain.ExhibitionReference {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.ExhibitionReference
	for _, r := range s.references {
		if r.ArtworkID == artworkID {
			out = append(out, *r)
		}
	}
	return out
}

func (s *Store) ListAllReferences() []domain.ExhibitionReference {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.ExhibitionReference, 0, len(s.references))
	for _, r := range s.references {
		out = append(out, *r)
	}
	return out
}

func (s *Store) ReleaseReference(id domain.ReferenceID, now time.Time) (domain.ExhibitionReference, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ref, ok := s.references[id]
	if !ok {
		return domain.ExhibitionReference{}, domain.ErrReferenceNotFound
	}
	if err := ref.TransitionTo(domain.ReferenceStatusReleased); err != nil {
		return domain.ExhibitionReference{}, err
	}
	t := now
	ref.ReleasedAt = &t
	return *ref, nil
}

func (s *Store) RevokeReference(id domain.ReferenceID, now time.Time, reason string) (domain.ExhibitionReference, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ref, ok := s.references[id]
	if !ok {
		return domain.ExhibitionReference{}, domain.ErrReferenceNotFound
	}
	if err := ref.TransitionTo(domain.ReferenceStatusRevoked); err != nil {
		return domain.ExhibitionReference{}, err
	}
	t := now
	ref.RevokedAt = &t
	ref.RevokedReason = reason
	return *ref, nil
}

func (s *Store) RevokeActiveReferencesForArtwork(artworkID domain.ArtworkID, now time.Time, reason string) []domain.ExhibitionReference {
	s.mu.Lock()
	defer s.mu.Unlock()
	var revoked []domain.ExhibitionReference
	t := now
	for _, ref := range s.references {
		if ref.ArtworkID == artworkID && ref.IsActive() {
			if err := ref.TransitionTo(domain.ReferenceStatusRevoked); err == nil {
				ref.RevokedAt = &t
				ref.RevokedReason = reason
				revoked = append(revoked, *ref)
			}
		}
	}
	return revoked
}

func (s *Store) AppendEvent(e domain.AuditEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, &e)
}

func (s *Store) ListEventsForEntities(ids []string) []domain.AuditEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	var out []domain.AuditEvent
	for _, e := range s.events {
		if _, ok := set[e.EntityID]; ok {
			out = append(out, *e)
		}
	}
	return out
}
