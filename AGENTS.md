# AGENTS.md

Project guidance for coding agents working in this repository. Keep changes within the existing Go/Gin, React/TypeScript, MongoDB, and Docker Compose architecture unless the task explicitly calls for a redesign.

## Project overview

This application manages ACA-Py wallets and DIDs, OID4VCI credential definitions and issuance offers, and OID4VP presentation requests and verification records.

- Backend: Go, Gin, MongoDB driver. The backend owns ACA-Py communication and durable application state.
- Frontend: React 18, TypeScript, Vite. The UI calls this app's API using relative `/api/...` URLs.
- Deployment: Docker Compose runs MongoDB, the Go backend, and an Nginx-served frontend. In production the backend can also serve `frontend/dist` when present.

## Repository map

- `backend/main.go`: Mongo startup, Gin middleware, API route registration, optional static serving.
- `backend/config.go`: Mongo models, database setup, environment lookup, active configuration.
- `backend/acapy.go`: authenticated ACA-Py HTTP client and error formatting.
- `backend/handlers.go`: API handlers, webhook processing, and event streaming. Keep handlers here unless the project has clearly outgrown the file.
- `backend/*_test.go`: Go tests.
- `frontend/src/App.tsx`: application navigation and shared state.
- `frontend/src/components/`: feature views (config, credential creation, stored credentials, DIDs, exchanges/history, and presentations).
- `frontend/vite.config.ts`: Vite dev server on port 3000 and `/api` proxy to port 5000.
- `frontend/nginx.conf`, `frontend/Dockerfile`, `backend/Dockerfile`, `docker-compose.yml`: container build and runtime wiring.
- `.env_example`: documented optional Compose/backend environment settings. Never read, copy, or expose `.env` secrets.

## Architecture rules

1. **ACA-Py calls stay in the backend.** Use `getAcapyClient()` and `AcapyClient.DoRequest()` from backend code; never call ACA-Py directly from browser code.
2. **Keep frontend API URLs relative.** Use `/api/...`; do not hardcode hostnames, ports, tokens, or ACA-Py URLs in frontend code.
3. **Register routes in `backend/main.go`.** Follow the existing `/api` group and route naming. Preserve webhook and SSE compatibility routes unless a task explicitly changes them.
4. **Persist durable state in MongoDB.** Reuse/add models in `backend/config.go`, keep BSON/JSON field names compatible, and use the existing collection naming. Current collections include `configs`, `supported_credentials`, `exchange_records`, `did_records`, and `presentation_records`.
5. **Make writes retry-safe where appropriate.** Use a stable external identifier and Mongo upsert (`FindOneAndUpdate` with `SetUpsert(true)`) for ACA-Py-created records. Do not report a successful durable write if persistence failed; return a useful error and log enough operational context without secrets.
6. **Reads should fail gracefully.** For data that has a Mongo cache, return it when an optional live ACA-Py lookup is unavailable. Distinguish an upstream error from an empty result; do not make list views crash on ACA-Py outages.
7. **Preserve existing Mongo documents.** New fields should be optional or have sensible defaults. Avoid renaming/removing fields or changing collection semantics without a migration or explicit request.
8. **Keep feature state scoped sensibly.** Use component-local state unless multiple views need the same value; then lift it through `App.tsx` and pass typed props.
9. **Keep dependencies lean.** Prefer the current libraries and standard library. Ask only when a dependency is truly needed by the requested feature.
10. **Protect credentials and personal data.** Do not log bearer tokens, admin keys, tenant secrets, credential subject values, or full sensitive payloads. Avoid adding secrets to source, examples, screenshots, or test fixtures.

## Configuration and networking

- Backend defaults are read through `getEnv()` and `getActiveConfig()` in `backend/config.go`. Database configuration may take precedence; inspect the merge behavior before changing it.
- Relevant settings include `PORT`, `MONGODB_URI`, `ACAPY_URL`, `BEARER_TOKEN`, `WEBHOOK_URL`, auth-server variables, and the optional tunnel discovery settings. Check `.env_example` and `docker-compose.yml` before adding or changing an environment variable; document it in both where applicable.
- Local defaults/documentation and Compose defaults differ. In Docker, Mongo is reached as `mongodb:27017`; ACA-Py on the host is reached through `host.docker.internal` (port depends on the configured service). Do not substitute container `localhost` for another service.
- The Compose frontend publishes container port 80; the external port is controlled by `EXTERNAL_FRONTEND_PORT`.
- Do not expand or alter the tunnel/entrypoint startup behavior unless the task concerns auth-server discovery or startup configuration.

## Implementation guidance

### Backend

- Bind and validate request bodies before making upstream calls. Return clear client errors for invalid input and appropriate errors for upstream/database failures.
- Respect request contexts and use the existing ACA-Py client's timeout and auth handling.
- Check ACA-Py status codes as well as transport errors. Use `formatErrorMsg()` for user-facing upstream errors where it fits.
- After an ACA-Py write, persist the resulting record before returning success. Keep upserts keyed by stable IDs such as `did`, `supported_cred_id`, `exchange_id`, or `presentation_id`.
- For webhook updates, update the matching durable exchange or presentation record and keep event-stream behavior compatible.
- Avoid handler-to-handler calls. Extract shared logic into a helper when needed.

### Frontend

- Use TypeScript types for API payloads and responses. Avoid `any`; if an untyped boundary is unavoidable, use `unknown` and narrow it.
- Keep requests on the same-origin `/api/...` path so Vite and Nginx can proxy them.
- Match the existing component organization and styling conventions. Keep API/business flow understandable and show actionable errors to users.
- Do not add polling or direct live ACA-Py state management in the browser; request state from the backend when the user opens or refreshes a view.

## Build and verification

Run checks relevant to the change; do not start external services unless the change requires an integration check.

```bash
# Backend (from backend/)
go test ./...
go build ./...

# Frontend (from frontend/)
npm run typecheck
npm run build
```

For changes to Docker, proxying, environment wiring, or static serving, inspect the affected Dockerfiles, Nginx config, and Compose configuration. End-to-end checks may require MongoDB and a reachable ACA-Py instance; state clearly when those dependencies were unavailable.

## Change hygiene

- Keep the requested change focused; do not reformat or revert unrelated work.
- Before editing, inspect the relevant code and current worktree. The worktree may contain user changes; preserve them.
- Do not run destructive Git commands or overwrite local data.
- Update README or `.env_example` when behavior or configuration changes make the existing documentation inaccurate.
- In the final response, summarize the change and list checks actually run, including any limitations.
