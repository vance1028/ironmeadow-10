package api

import (
	"net/http"

	"museum-authz/internal/orchestrator"
)

type Server struct {
	service *orchestrator.Service
	mux     *http.ServeMux
}

func NewServer(svc *orchestrator.Service) *Server {
	srv := &Server{service: svc, mux: http.NewServeMux()}
	srv.routes()
	return srv
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /api/healthz", s.healthz)
	m.HandleFunc("POST /api/artworks", s.createArtwork)
	m.HandleFunc("GET /api/artworks/{id}", s.getArtwork)
	m.HandleFunc("POST /api/artworks/{id}/transfers", s.startTransfer)
	m.HandleFunc("POST /api/transfers/{uploadID}/chunks", s.receiveChunk)
	m.HandleFunc("POST /api/transfers/{uploadID}/abort", s.abortTransfer)
	m.HandleFunc("POST /api/artworks/{id}/archive", s.archiveArtwork)
	m.HandleFunc("POST /api/authorizations", s.submitAuthorization)
	m.HandleFunc("POST /api/authorizations/{id}/review", s.reviewAuthorization)
	m.HandleFunc("POST /api/authorizations/{id}/rights-holder", s.changeRightsHolder)
	m.HandleFunc("POST /api/references", s.reserveReference)
	m.HandleFunc("POST /api/references/{id}/release", s.releaseReference)
	m.HandleFunc("POST /api/references/{id}/revoke", s.revokeReference)
	m.HandleFunc("POST /api/artworks/{id}/withdraw", s.withdrawArtwork)
	m.HandleFunc("POST /api/artworks/{id}/restore", s.restoreArtwork)
	m.HandleFunc("GET /api/artworks/{id}/chain", s.getChain)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) ListenAndServe(addr string) error {
	return http.ListenAndServe(addr, s)
}
