package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"museum-authz/internal/domain"
	"museum-authz/internal/orchestrator"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	writeJSON(w, mapError(err), map[string]string{"error": err.Error()})
}

func decode(r io.Reader, v any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func mapError(err error) int {
	switch {
	case errors.Is(err, domain.ErrArtworkNotFound),
		errors.Is(err, domain.ErrAuthorizationNotFound),
		errors.Is(err, domain.ErrReferenceNotFound),
		errors.Is(err, domain.ErrImageNotFound):
		return http.StatusNotFound
	case errors.Is(err, domain.ErrOverAuthorized),
		errors.Is(err, domain.ErrDuplicateLending),
		errors.Is(err, domain.ErrDeadlinePassed),
		errors.Is(err, domain.ErrAlreadyWithdrawn),
		errors.Is(err, domain.ErrArtworkNotAvailable),
		errors.Is(err, domain.ErrAuthorizationExpired),
		errors.Is(err, domain.ErrInvalidArtworkState),
		errors.Is(err, domain.ErrInvalidAuthTransition),
		errors.Is(err, domain.ErrInvalidReferenceState):
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) createArtwork(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title  string `json:"title"`
		Artist string `json:"artist"`
		Heir   string `json:"heir"`
		Actor  string `json:"actor"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	art, err := s.service.CreateArtwork(orchestrator.CreateArtworkRequest{
		Title: req.Title, Artist: req.Artist, Heir: req.Heir, Actor: req.Actor,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, art)
}

func (s *Server) getArtwork(w http.ResponseWriter, r *http.Request) {
	art, err := s.service.GetArtwork(domain.ArtworkID(r.PathValue("id")))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, art)
}

func (s *Server) startTransfer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UploadID   string `json:"upload_id"`
		TotalBytes int64  `json:"total_bytes"`
		Digest     string `json:"digest"`
		UploadedBy string `json:"uploaded_by"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	img, err := s.service.StartTransfer(orchestrator.StartTransferRequest{
		ArtworkID:  domain.ArtworkID(r.PathValue("id")),
		UploadID:   req.UploadID,
		TotalBytes: req.TotalBytes,
		Digest:     req.Digest,
		UploadedBy: req.UploadedBy,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, img)
}

func (s *Server) receiveChunk(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Offset int64  `json:"offset"`
		Data   []byte `json:"data"`
		Actor  string `json:"actor"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	img, complete, err := s.service.ReceiveChunk(r.PathValue("uploadID"), req.Offset, req.Data, req.Actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"image":          img,
		"complete":       complete,
		"received_bytes": img.ReceivedBytes,
	})
}

func (s *Server) abortTransfer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Actor string `json:"actor"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	img, err := s.service.AbortTransfer(r.PathValue("uploadID"), req.Actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, img)
}

func (s *Server) archiveArtwork(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Materials []struct {
			Author string `json:"author"`
			Title  string `json:"title"`
			Source string `json:"source"`
		} `json:"materials"`
		Exhibitions []struct {
			Exhibition string `json:"exhibition"`
			StartDate  string `json:"start_date"`
			EndDate    string `json:"end_date"`
		} `json:"exhibitions"`
		Actor string `json:"actor"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	out := orchestrator.ArchiveArtworkRequest{
		ArtworkID: domain.ArtworkID(r.PathValue("id")),
		Actor:     req.Actor,
	}
	for _, m := range req.Materials {
		out.Materials = append(out.Materials, domain.AcademicMaterial{
			Author: m.Author, Title: m.Title, Source: m.Source,
		})
	}
	for _, e := range req.Exhibitions {
		start, _ := time.Parse(time.RFC3339, e.StartDate)
		end, _ := time.Parse(time.RFC3339, e.EndDate)
		out.Exhibitions = append(out.Exhibitions, domain.ExhibitionRecord{
			Exhibition: e.Exhibition, StartDate: start, EndDate: end,
		})
	}
	art, err := s.service.ArchiveArtwork(out)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, art)
}

func (s *Server) submitAuthorization(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ArtworkID      string                    `json:"artwork_id"`
		RightsHolder   string                    `json:"rights_holder"`
		Source         string                    `json:"source"`
		Scope          domain.AuthorizationScope `json:"scope"`
		ValidFrom      string                    `json:"valid_from"`
		ValidUntil     string                    `json:"valid_until"`
		ReviewDeadline string                    `json:"review_deadline"`
		Actor          string                    `json:"actor"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	validFrom, _ := time.Parse(time.RFC3339, req.ValidFrom)
	validUntil, _ := time.Parse(time.RFC3339, req.ValidUntil)
	reviewDeadline, _ := time.Parse(time.RFC3339, req.ReviewDeadline)
	auth, err := s.service.SubmitAuthorization(orchestrator.SubmitAuthorizationRequest{
		ArtworkID:      domain.ArtworkID(req.ArtworkID),
		RightsHolder:   req.RightsHolder,
		Source:         req.Source,
		Scope:          req.Scope,
		ValidFrom:      validFrom,
		ValidUntil:     validUntil,
		ReviewDeadline: reviewDeadline,
		Actor:          req.Actor,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, auth)
}

func (s *Server) reviewAuthorization(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reviewer string `json:"reviewer"`
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	auth, err := s.service.ReviewAuthorization(orchestrator.ReviewAuthorizationRequest{
		AuthorizationID: domain.AuthorizationID(r.PathValue("id")),
		Reviewer:        req.Reviewer,
		Decision:        req.Decision,
		Reason:          req.Reason,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, auth)
}

func (s *Server) changeRightsHolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NewHolder string `json:"new_holder"`
		Actor     string `json:"actor"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.service.ChangeRightsHolder(domain.AuthorizationID(r.PathValue("id")), req.NewHolder, req.Actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) reserveReference(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ArtworkID        string `json:"artwork_id"`
		Exhibition       string `json:"exhibition"`
		AuthorizationID  string `json:"authorization_id"`
		Usage            string `json:"usage"`
		Region           string `json:"region"`
		CurationDeadline string `json:"curation_deadline"`
		Actor            string `json:"actor"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	deadline, _ := time.Parse(time.RFC3339, req.CurationDeadline)
	ref, err := s.service.ReserveReference(orchestrator.ReserveReferenceRequest{
		ArtworkID:        domain.ArtworkID(req.ArtworkID),
		Exhibition:       req.Exhibition,
		AuthorizationID:  domain.AuthorizationID(req.AuthorizationID),
		Usage:            req.Usage,
		Region:           req.Region,
		CurationDeadline: deadline,
		Actor:            req.Actor,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ref)
}

func (s *Server) releaseReference(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Actor string `json:"actor"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	ref, err := s.service.ReleaseReference(domain.ReferenceID(r.PathValue("id")), req.Actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ref)
}

func (s *Server) revokeReference(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Actor  string `json:"actor"`
		Reason string `json:"reason"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	ref, err := s.service.RevokeReference(domain.ReferenceID(r.PathValue("id")), req.Actor, req.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ref)
}

func (s *Server) withdrawArtwork(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Actor string `json:"actor"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.service.WithdrawArtwork(domain.ArtworkID(r.PathValue("id")), req.Actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) restoreArtwork(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Actor string `json:"actor"`
	}
	if err := decode(r.Body, &req); err != nil {
		writeError(w, err)
		return
	}
	art, err := s.service.RestoreArtwork(domain.ArtworkID(r.PathValue("id")), req.Actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, art)
}

func (s *Server) getChain(w http.ResponseWriter, r *http.Request) {
	chain, err := s.service.BuildChain(domain.ArtworkID(r.PathValue("id")))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chain)
}
