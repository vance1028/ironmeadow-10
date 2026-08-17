package domain

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

type ArtworkID string
type ImageID string

type ArtworkStatus string

const (
	ArtworkStatusDraft        ArtworkStatus = "draft"
	ArtworkStatusArchived     ArtworkStatus = "archived"
	ArtworkStatusTransferring ArtworkStatus = "transferring"
	ArtworkStatusTransferred  ArtworkStatus = "transferred"
	ArtworkStatusWithdrawn    ArtworkStatus = "withdrawn"
)

var (
	ErrInvalidArtwork      = errors.New("invalid artwork")
	ErrArtworkNotFound     = errors.New("artwork not found")
	ErrInvalidArtworkState = errors.New("invalid artwork state transition")
	ErrAlreadyWithdrawn    = errors.New("artwork already withdrawn")
	ErrArtworkNotAvailable = errors.New("artwork not available for exhibition")
	ErrImageNotFound       = errors.New("image not found")
	ErrDuplicateUpload     = errors.New("duplicate upload")
	ErrImageIncomplete     = errors.New("image transfer incomplete")
)

// NewID generates a collision-resistant identifier with the given prefix.
func NewID(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(b)
}

type Artwork struct {
	ID        ArtworkID
	Title     string
	Artist    string
	Heir      string
	Status    ArtworkStatus
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (a *Artwork) Validate() error {
	if a.ID == "" {
		return fmt.Errorf("artwork id is required: %w", ErrInvalidArtwork)
	}
	if a.Title == "" {
		return fmt.Errorf("artwork title is required: %w", ErrInvalidArtwork)
	}
	if a.Artist == "" {
		return fmt.Errorf("artist is required: %w", ErrInvalidArtwork)
	}
	if a.Heir == "" {
		return fmt.Errorf("heir or rights holder is required: %w", ErrInvalidArtwork)
	}
	return nil
}

var artworkTransitions = map[ArtworkStatus][]ArtworkStatus{
	ArtworkStatusDraft:        {ArtworkStatusTransferring, ArtworkStatusArchived},
	ArtworkStatusTransferring: {ArtworkStatusTransferred, ArtworkStatusDraft},
	ArtworkStatusTransferred:  {ArtworkStatusArchived, ArtworkStatusWithdrawn},
	ArtworkStatusArchived:     {ArtworkStatusWithdrawn, ArtworkStatusTransferred},
	ArtworkStatusWithdrawn:    {ArtworkStatusArchived, ArtworkStatusTransferred},
}

// TransitionTo moves the artwork to target if the transition is permitted.
func (a *Artwork) TransitionTo(target ArtworkStatus) error {
	for _, t := range artworkTransitions[a.Status] {
		if t == target {
			a.Status = target
			return nil
		}
	}
	return fmt.Errorf("%w: %s -> %s", ErrInvalidArtworkState, a.Status, target)
}

type ImageStatus string

const (
	ImageStatusPending     ImageStatus = "pending"
	ImageStatusUploading   ImageStatus = "uploading"
	ImageStatusComplete    ImageStatus = "complete"
	ImageStatusInterrupted ImageStatus = "interrupted"
)

type ImageAsset struct {
	ID            ImageID
	ArtworkID     ArtworkID
	UploadID      string
	Digest        string
	TotalBytes    int64
	ReceivedBytes int64
	Status        ImageStatus
	UploadedBy    string
	StartedAt     time.Time
	CompletedAt   *time.Time
}

func (img *ImageAsset) IsComplete() bool {
	return img.Status == ImageStatusComplete && img.TotalBytes > 0 && img.ReceivedBytes >= img.TotalBytes
}

func (img *ImageAsset) Progress() float64 {
	if img.TotalBytes <= 0 {
		return 0
	}
	if img.ReceivedBytes >= img.TotalBytes {
		return 1
	}
	return float64(img.ReceivedBytes) / float64(img.TotalBytes)
}

type AcademicMaterial struct {
	ID        string
	ArtworkID ArtworkID
	Author    string
	Title     string
	Source    string
	LinkedAt  time.Time
}

func (m *AcademicMaterial) Validate() error {
	if m.ArtworkID == "" {
		return fmt.Errorf("artwork id is required: %w", ErrInvalidArtwork)
	}
	if m.Author == "" {
		return fmt.Errorf("material author is required: %w", ErrInvalidArtwork)
	}
	if m.Title == "" {
		return fmt.Errorf("material title is required: %w", ErrInvalidArtwork)
	}
	return nil
}

type ExhibitionRecord struct {
	ID         string
	ArtworkID  ArtworkID
	Exhibition string
	StartDate  time.Time
	EndDate    time.Time
}

func (e *ExhibitionRecord) Validate() error {
	if e.ArtworkID == "" {
		return fmt.Errorf("artwork id is required: %w", ErrInvalidArtwork)
	}
	if e.Exhibition == "" {
		return fmt.Errorf("exhibition name is required: %w", ErrInvalidArtwork)
	}
	if !e.EndDate.After(e.StartDate) {
		return fmt.Errorf("exhibition end date must be after start date: %w", ErrInvalidArtwork)
	}
	return nil
}
