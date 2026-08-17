# museum-authz

A self-contained Go 1.26 HTTP backend that coordinates high-resolution image
authorization for an art museum's digitalization workflow. It lets the collection
team upload and archive images, copyright reviewers verify authorizations
before curation deadlines, and curators reserve concurrent exhibition
references while the system enforces authorization scope, blocks
over-authorization and duplicate lending, and keeps every public display
authorization chain complete and traceable.

## Features

- Chunked high-resolution image upload with **breakpoint resume** and idempotent
  retransmission (transfer interruption → resume without data loss).
- Automatic archiving that links a complete image to **member academic
  materials** and **past exhibition records**.
- Copyright review workflow with **策展截止日 (review deadline)** enforcement:
  approvals enable exhibition references; rejections allow resubmission.
- **Concurrent reference locking** by authorization scope — `MaxConcurrentUses`,
  allowed usages and regions — atomically blocking over-authorization and
  duplicate lending.
- **Automatic re-authorization** when an authorization expires or the rights
  holder changes; active references are revoked and a new pending version is
  created for re-confirmation.
- **State rollback** for temporary withdrawal (revokes active references) and
  restore; scheduler revokes references past their curation deadline.
- **Immutable audit events** assembled into a per-artwork authorization chain
  for full traceability.

## Configuration

The service is configured through environment variables; no external accounts,
databases or cloud resources are required (state is held in-process).

| Variable     | Default    | Description                          |
|--------------|------------|--------------------------------------|
| `MUSEUM_ADDR` | `:47956`  | Listen address for the HTTP server. |

## Running locally

```
go run .
# -> museum image-authorization service listening on :47956
```

## Docker

Build the image (multi-stage, static binary):

```
docker build -t museum-authz .
```

Run and map the port:

```
docker run --rm -p 47956:47956 museum-authz
```

Build for both common architectures with buildx:

```
docker buildx build --platform linux/amd64,linux/arm64 -t museum-authz .
```

## HTTP API

All request/response bodies are JSON. Base URL: `http://localhost:47956`.

| Method | Path | Purpose |
|--------|------|---------|
| `GET`  | `/api/healthz` | Health check. |
| `POST` | `/api/artworks` | Create a draft artwork (`title`, `artist`, `heir`, `actor`). |
| `GET`  | `/api/artworks/{id}` | Fetch an artwork. |
| `POST` | `/api/artworks/{id}/transfers` | Start/resume an image transfer (`upload_id`, `total_bytes`, `digest`, `uploaded_by`). |
| `POST` | `/api/transfers/{uploadID}/chunks` | Append a chunk (`offset`, base64 `data`, `actor`); resumes after interruption. |
| `POST` | `/api/transfers/{uploadID}/abort` | Mark a transfer interrupted for later resume. |
| `POST` | `/api/artworks/{id}/archive` | Archive after a complete image, linking `materials` and `exhibitions`. |
| `POST` | `/api/authorizations` | Submit a pending authorization (`scope`, `valid_from`, `valid_until`, `review_deadline`). |
| `POST` | `/api/authorizations/{id}/review` | Approve/reject (`reviewer`, `decision`, `reason`). |
| `POST` | `/api/authorizations/{id}/rights-holder` | Change rights holder; triggers re-authorization. |
| `POST` | `/api/references` | Reserve a concurrent exhibition reference within scope. |
| `POST` | `/api/references/{id}/release` | Release a locked reference. |
| `POST` | `/api/references/{id}/revoke` | Revoke a reference (rollback). |
| `POST` | `/api/artworks/{id}/withdraw` | Temporarily withdraw; revokes active references. |
| `POST` | `/api/artworks/{id}/restore` | Restore a withdrawn artwork. |
| `GET`  | `/api/artworks/{id}/chain` | Full authorization chain (images, materials, exhibitions, authorizations, references, events). |

### Example flow

```
# 1. create artwork
curl -s -XPOST localhost:47956/api/artworks \
  -H 'content-type: application/json' \
  -d '{"title":"Starry Night","artist":"van Gogh","heir":"Estate","actor":"collector"}'

# 2. upload image in chunks (upload_id is the idempotency/resume key)
curl -s -XPOST localhost:47956/api/artworks/<id>/transfers \
  -H 'content-type: application/json' \
  -d '{"upload_id":"up-1","total_bytes":16,"digest":"sha256:abc","uploaded_by":"collector"}'
curl -s -XPOST localhost:47956/api/transfers/up-1/chunks \
  -H 'content-type: application/json' \
  -d '{"offset":0,"data":"AAAAAAAAAAAAAAAA","actor":"collector"}'

# 3. archive, then authorize, review and reserve a reference
curl -s -XPOST localhost:47956/api/artworks/<id>/archive -H 'content-type: application/json' \
  -d '{"actor":"curator","materials":[{"author":"Dr. Stone","title":"Analysis","source":"journal"}],"exhibitions":[]}'
curl -s -XPOST localhost:47956/api/authorizations -H 'content-type: application/json' \
  -d '{"artwork_id":"<id>","rights_holder":"Estate","source":"license","scope":{"max_concurrent_uses":2,"usages":["exhibition"],"regions":["CN"]},"valid_from":"2026-06-01T12:00:00Z","valid_until":"2026-06-04T12:00:00Z","review_deadline":"2026-06-03T12:00:00Z","actor":"curator"}'
curl -s -XPOST localhost:47956/api/authorizations/<auth_id>/review -H 'content-type: application/json' \
  -d '{"reviewer":"reviewer1","decision":"approve"}'
curl -s -XPOST localhost:47956/api/references -H 'content-type: application/json' \
  -d '{"artwork_id":"<id>","exhibition":"Summer","authorization_id":"<auth_id>","usage":"exhibition","region":"CN","curation_deadline":"2026-06-02T12:00:00Z","actor":"curator"}'

# 4. inspect the full authorization chain
curl -s localhost:47956/api/artworks/<id>/chain
```

## Testing

```
go test -timeout=120s -count=1 ./...
```

## Project layout

```
main.go                      HTTP service entrypoint (port 47956)
internal/domain              domain models, state machines, scope rules
internal/store               concurrency-safe in-memory persistence + atomic reservation
internal/orchestrator        application workflows, reference coordinator, transfer manager
internal/tasks               background scheduler (expiry, re-authorization, deadline sweeps)
internal/api                 HTTP routing, handlers, error mapping
```
