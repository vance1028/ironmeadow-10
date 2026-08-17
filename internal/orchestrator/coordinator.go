package orchestrator

import (
	"museum-authz/internal/domain"
	"museum-authz/internal/store"
)

// Coordinator owns the lifecycle of exhibition references: reserving a slot
// within authorization scope, releasing it back, and revoking it on exception.
type Coordinator struct {
	store  *store.Store
	clock  Clock
	record eventRecorder
}

func NewCoordinator(st *store.Store, clock Clock, record eventRecorder) *Coordinator {
	return &Coordinator{store: st, clock: clock, record: record}
}

// Reserve attempts to lock a concurrent exhibition reference within the
// authorization scope, blocking over-authorization and duplicate lending.
func (c *Coordinator) Reserve(req ReserveReferenceRequest) (domain.ExhibitionReference, error) {
	now := c.clock()
	rreq := store.ReserveRequest{
		ArtworkID:        req.ArtworkID,
		Exhibition:       req.Exhibition,
		AuthorizationID:  req.AuthorizationID,
		Usage:            req.Usage,
		Region:           req.Region,
		CurationDeadline: req.CurationDeadline,
		RequestedAt:      now,
	}
	ref, err := c.store.ReserveReference(rreq, now)
	if err != nil {
		c.record(req.Actor, "reference.reserve_failed", "artwork", string(req.ArtworkID), map[string]any{
			"exhibition": req.Exhibition, "error": err.Error(),
		})
		return domain.ExhibitionReference{}, err
	}
	c.record(req.Actor, "reference.locked", "reference", string(ref.ID), map[string]any{
		"artwork_id": string(req.ArtworkID), "exhibition": req.Exhibition,
		"authorization_id": string(req.AuthorizationID),
	})
	return ref, nil
}

// Release returns a locked slot to the pool (e.g. exhibition ended).
func (c *Coordinator) Release(refID domain.ReferenceID, actor string) (domain.ExhibitionReference, error) {
	now := c.clock()
	ref, err := c.store.ReleaseReference(refID, now)
	if err != nil {
		return domain.ExhibitionReference{}, err
	}
	c.record(actor, "reference.released", "reference", string(ref.ID), map[string]any{
		"artwork_id": string(ref.ArtworkID),
	})
	return ref, nil
}

// Revoke rolls back a reference on exception (withdrawal, expiry, deadline).
func (c *Coordinator) Revoke(refID domain.ReferenceID, actor, reason string) (domain.ExhibitionReference, error) {
	now := c.clock()
	ref, err := c.store.RevokeReference(refID, now, reason)
	if err != nil {
		return domain.ExhibitionReference{}, err
	}
	c.record(actor, "reference.revoked", "reference", string(ref.ID), map[string]any{
		"artwork_id": string(ref.ArtworkID), "reason": reason,
	})
	return ref, nil
}
