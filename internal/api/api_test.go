package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"museum-authz/internal/domain"
	"museum-authz/internal/orchestrator"
	"museum-authz/internal/store"
)

type fakeClock struct{ t time.Time }

func (f *fakeClock) clock() time.Time { return f.t }

func newTestServer(t *testing.T) (*httptest.Server, *orchestrator.Service, *fakeClock) {
	t.Helper()
	fc := &fakeClock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	svc := orchestrator.NewService(store.New(), orchestrator.Config{Clock: fc.clock})
	srv := httptest.NewServer(NewServer(svc))
	return srv, svc, fc
}

func doJSON(t *testing.T, srv *httptest.Server, method, path string, body any) (*http.Response, map[string]any) {
	t.Helper()
	var rdr *bytes.Buffer
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rdr = bytes.NewBuffer(b)
	} else {
		rdr = bytes.NewBuffer(nil)
	}
	req, err := http.NewRequest(method, srv.URL+path, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

// fullFlow seeds an artwork through upload, archive and approved authorization
// via the HTTP API, returning the artwork id and authorization id.
func fullFlow(t *testing.T, srv *httptest.Server, fc *fakeClock, maxUses int) (string, string) {
	t.Helper()
	resp, out := doJSON(t, srv, "POST", "/api/artworks", map[string]any{
		"title": "Guernica", "artist": "Picasso", "heir": "Estate", "actor": "collector",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create artwork: status %d body %v", resp.StatusCode, out)
	}
	artID := out["ID"].(string)
	resp, _ = doJSON(t, srv, "POST", "/api/artworks/"+artID+"/transfers", map[string]any{
		"upload_id": "up-api", "total_bytes": 12, "digest": "d", "uploaded_by": "collector",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start transfer: %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, srv, "POST", "/api/transfers/up-api/chunks", map[string]any{
		"offset": 0, "data": "AAAAAAAAAAAAAAAA", "actor": "collector",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("receive chunk: %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, srv, "POST", "/api/artworks/"+artID+"/archive", map[string]any{
		"actor":       "curator",
		"materials":   []map[string]any{{"author": "Dr. Stone", "title": "Analysis", "source": "journal"}},
		"exhibitions": []map[string]any{{"exhibition": "Modern 2024", "start_date": fc.t.Add(-720 * time.Hour).Format(time.RFC3339), "end_date": fc.t.Add(-360 * time.Hour).Format(time.RFC3339)}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("archive: %d", resp.StatusCode)
	}
	resp, out = doJSON(t, srv, "POST", "/api/authorizations", map[string]any{
		"artwork_id": artID, "rights_holder": "Estate", "source": "license",
		"scope":           map[string]any{"max_concurrent_uses": maxUses, "usages": []string{"exhibition"}, "regions": []string{"CN"}},
		"valid_from":      fc.t.Format(time.RFC3339),
		"valid_until":     fc.t.Add(72 * time.Hour).Format(time.RFC3339),
		"review_deadline": fc.t.Add(48 * time.Hour).Format(time.RFC3339),
		"actor":           "curator",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("submit auth: %d", resp.StatusCode)
	}
	authID := out["ID"].(string)
	resp, _ = doJSON(t, srv, "POST", "/api/authorizations/"+authID+"/review", map[string]any{
		"reviewer": "reviewer1", "decision": "approve",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("review: %d", resp.StatusCode)
	}
	return artID, authID
}

func TestAPIHealthz(t *testing.T) {
	srv, _, _ := newTestServer(t)
	defer srv.Close()
	resp, out := doJSON(t, srv, "GET", "/api/healthz", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status: %d", resp.StatusCode)
	}
	if out["status"] != "ok" {
		t.Fatalf("healthz body: %v", out)
	}
}

func TestAPICreateArchiveReviewChain(t *testing.T) {
	srv, _, fc := newTestServer(t)
	defer srv.Close()
	artID, authID := fullFlow(t, srv, fc, 2)
	deadline := fc.t.Add(24 * time.Hour).Format(time.RFC3339)
	resp, out := doJSON(t, srv, "POST", "/api/references", map[string]any{
		"artwork_id": artID, "exhibition": "Summer", "authorization_id": authID,
		"usage": "exhibition", "region": "CN", "curation_deadline": deadline, "actor": "curator",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("reserve: status %d body %v", resp.StatusCode, out)
	}
	// authorization chain
	resp, chain := doJSON(t, srv, "GET", "/api/artworks/"+artID+"/chain", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chain: status %d", resp.StatusCode)
	}
	auths := chain["Authorizations"].([]any)
	if len(auths) != 1 {
		t.Fatalf("expected 1 auth in chain, got %d", len(auths))
	}
	refs := chain["References"].([]any)
	if len(refs) != 1 {
		t.Fatalf("expected 1 reference in chain, got %d", len(refs))
	}
	events := chain["Events"].([]any)
	if len(events) < 6 {
		t.Fatalf("expected at least 6 events in chain, got %d", len(events))
	}
}

func TestAPIReserveOverAuthorizedConflict(t *testing.T) {
	srv, _, fc := newTestServer(t)
	defer srv.Close()
	artID, authID := fullFlow(t, srv, fc, 1)
	deadline := fc.t.Add(24 * time.Hour).Format(time.RFC3339)
	resp, _ := doJSON(t, srv, "POST", "/api/references", map[string]any{
		"artwork_id": artID, "exhibition": "Show1", "authorization_id": authID,
		"usage": "exhibition", "region": "CN", "curation_deadline": deadline, "actor": "curator",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first reserve: status %d", resp.StatusCode)
	}
	resp, out := doJSON(t, srv, "POST", "/api/references", map[string]any{
		"artwork_id": artID, "exhibition": "Show2", "authorization_id": authID,
		"usage": "exhibition", "region": "CN", "curation_deadline": deadline, "actor": "curator",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 conflict, got %d body %v", resp.StatusCode, out)
	}
}

func TestAPIWithdrawRestoreAndRejectFlow(t *testing.T) {
	srv, _, fc := newTestServer(t)
	defer srv.Close()
	artID, authID := fullFlow(t, srv, fc, 1)
	deadline := fc.t.Add(24 * time.Hour).Format(time.RFC3339)
	resp, _ := doJSON(t, srv, "POST", "/api/references", map[string]any{
		"artwork_id": artID, "exhibition": "Show1", "authorization_id": authID,
		"usage": "exhibition", "region": "CN", "curation_deadline": deadline, "actor": "curator",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("reserve: %d", resp.StatusCode)
	}
	// withdraw revokes references
	resp, out := doJSON(t, srv, "POST", "/api/artworks/"+artID+"/withdraw", map[string]any{"actor": "curator"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("withdraw: %d body %v", resp.StatusCode, out)
	}
	revoked := out["RevokedReferences"].([]any)
	if len(revoked) != 1 {
		t.Fatalf("expected 1 revoked reference, got %d", len(revoked))
	}
	// reserve blocked while withdrawn
	resp, _ = doJSON(t, srv, "POST", "/api/references", map[string]any{
		"artwork_id": artID, "exhibition": "Show2", "authorization_id": authID,
		"usage": "exhibition", "region": "CN", "curation_deadline": deadline, "actor": "curator",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 while withdrawn, got %d", resp.StatusCode)
	}
	// restore
	resp, _ = doJSON(t, srv, "POST", "/api/artworks/"+artID+"/restore", map[string]any{"actor": "curator"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore: %d", resp.StatusCode)
	}
	// submit a second authorization and reject it
	resp, out = doJSON(t, srv, "POST", "/api/authorizations", map[string]any{
		"artwork_id": artID, "rights_holder": "Estate", "source": "alt",
		"scope":       map[string]any{"max_concurrent_uses": 1},
		"valid_from":  fc.t.Format(time.RFC3339),
		"valid_until": fc.t.Add(72 * time.Hour).Format(time.RFC3339),
		"actor":       "curator",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("submit alt auth: %d", resp.StatusCode)
	}
	altID := out["ID"].(string)
	resp, out = doJSON(t, srv, "POST", "/api/authorizations/"+altID+"/review", map[string]any{
		"reviewer": "reviewer1", "decision": "reject", "reason": "unverified",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reject: %d body %v", resp.StatusCode, out)
	}
	if out["Status"] != string(domain.AuthStatusRejected) {
		t.Fatalf("expected rejected status, got %v", out["Status"])
	}
}
