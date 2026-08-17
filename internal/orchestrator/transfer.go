package orchestrator

import (
	"fmt"

	"museum-authz/internal/domain"
	"museum-authz/internal/store"
)

// TransferManager handles high-resolution image ingestion with idempotent starts
// and breakpoint resume across interrupted transfers.
type TransferManager struct {
	store  *store.Store
	clock  Clock
	record eventRecorder
}

func NewTransferManager(st *store.Store, clock Clock, record eventRecorder) *TransferManager {
	return &TransferManager{store: st, clock: clock, record: record}
}

// Start begins a new transfer or resumes an existing one keyed by UploadID.
func (tm *TransferManager) Start(req StartTransferRequest) (domain.ImageAsset, error) {
	now := tm.clock()
	if req.UploadID == "" {
		return domain.ImageAsset{}, fmt.Errorf("upload id is required: %w", domain.ErrInvalidArtwork)
	}
	if req.TotalBytes <= 0 {
		return domain.ImageAsset{}, fmt.Errorf("total bytes must be positive: %w", domain.ErrInvalidArtwork)
	}
	if existing, ok := tm.store.GetImageByUpload(req.UploadID); ok {
		return existing, nil
	}
	art, ok := tm.store.GetArtwork(req.ArtworkID)
	if !ok {
		return domain.ImageAsset{}, domain.ErrArtworkNotFound
	}
	if err := art.TransitionTo(domain.ArtworkStatusTransferring); err != nil {
		return domain.ImageAsset{}, err
	}
	art.UpdatedAt = now
	tm.store.SaveArtwork(art)
	img := domain.ImageAsset{
		ID:         domain.ImageID(domain.NewID("img")),
		ArtworkID:  art.ID,
		UploadID:   req.UploadID,
		Digest:     req.Digest,
		TotalBytes: req.TotalBytes,
		Status:     domain.ImageStatusPending,
		UploadedBy: req.UploadedBy,
		StartedAt:  now,
	}
	saved := tm.store.SaveImage(img)
	tm.record(req.UploadedBy, "image.transfer_started", "image", string(saved.ID), map[string]any{
		"upload_id": req.UploadID, "total_bytes": req.TotalBytes, "artwork_id": string(art.ID),
	})
	return saved, nil
}

// ReceiveChunk appends a contiguous chunk, completing the transfer when full.
func (tm *TransferManager) ReceiveChunk(uploadID string, offset int64, data []byte, actor string) (domain.ImageAsset, bool, error) {
	now := tm.clock()
	img, complete, err := tm.store.AppendImageChunk(uploadID, offset, data, now)
	if err != nil {
		return domain.ImageAsset{}, false, err
	}
	if complete {
		if art, ok := tm.store.GetArtwork(img.ArtworkID); ok {
			_ = art.TransitionTo(domain.ArtworkStatusTransferred)
			art.UpdatedAt = now
			tm.store.SaveArtwork(art)
		}
		tm.record(actor, "image.transfer_completed", "image", string(img.ID), map[string]any{
			"received_bytes": img.ReceivedBytes, "digest": img.Digest,
		})
	} else {
		tm.record(actor, "image.chunk_received", "image", string(img.ID), map[string]any{
			"offset": offset, "bytes": len(data), "received": img.ReceivedBytes,
		})
	}
	return img, complete, nil
}

// Abort marks an in-flight transfer interrupted so it can be resumed later.
func (tm *TransferManager) Abort(uploadID, actor string) (domain.ImageAsset, error) {
	now := tm.clock()
	img, err := tm.store.MarkImageInterrupted(uploadID, now)
	if err != nil {
		return domain.ImageAsset{}, err
	}
	tm.record(actor, "image.transfer_interrupted", "image", string(img.ID), map[string]any{
		"received_bytes": img.ReceivedBytes,
	})
	return img, nil
}
