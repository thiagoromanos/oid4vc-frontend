# AGENTS.md

Keep changes focused and preserve the existing Go/Gin, React/TypeScript, MongoDB, and Docker Compose architecture. Inspect relevant code and existing work before editing; preserve user changes and avoid destructive Git operations.

## Project map

- `backend/main.go`: startup, middleware, routes, optional static serving.
- `backend/config.go`: Mongo models/setup, environment lookup, active config.
- `backend/acapy.go`: authenticated ACA-Py client.
- `backend/handlers.go`: API handlers, webhooks, SSE.
- `backend/*_test.go`: Go tests.
- `frontend/src/App.tsx`: navigation/shared state; `frontend/src/components/`: feature views.
- `frontend/vite.config.ts`: Vite port 3000; `/api` proxy to backend port 5000.
- Docker/runtime: `docker-compose.yml`, `backend/Dockerfile`, `frontend/Dockerfile`, `frontend/nginx.conf`, `entrypoint.sh`.
- `.env_example` documents settings. Never read, copy, or expose `.env` secrets.

## Architecture and safety

- ACA-Py requests belong in the backend; use `getAcapyClient()` and `AcapyClient.DoRequest()`. Never call ACA-Py from browser code.
- Frontend API requests must use same-origin relative `/api/...` URLs. Register routes in `backend/main.go`; preserve webhook/SSE compatibility unless explicitly changing it.
- Persist durable state in MongoDB using existing models, collection names, and compatible BSON/JSON fields. Keep new fields optional/defaulted; avoid schema/collection changes without migration.
- For ACA-Py-created records, persist before reporting success. Use stable IDs and Mongo upserts where appropriate; surface persistence errors. List reads should use cached data when optional live ACA-Py lookup fails and distinguish errors from empty results.
- Validate request bodies before upstream calls; respect context, client timeouts/auth, and HTTP status codes. Use `formatErrorMsg()` where suitable. Avoid handler-to-handler calls.
- Keep frontend state local unless shared; use typed props/API payloads, avoid `any`, show actionable errors, and follow existing component/style patterns. Do not add browser polling or live ACA-Py management.
- Never log tokens, admin keys, tenant secrets, subject data, or sensitive payloads. Keep dependencies lean.
- Configuration uses `getEnv()` / `getActiveConfig()` in `backend/config.go`; inspect precedence before changing it. Check `.env_example` and Compose before adding settings; document changes in both. In Compose, Mongo is `mongodb:27017`, host ACA-Py uses `host.docker.internal`, and frontend external port is `EXTERNAL_FRONTEND_PORT`. Do not change tunnel/entrypoint behavior unless relevant.

## Checks

Run relevant checks; do not start external services unless needed:

```sh
(cd backend && go test ./... && go build ./...)
(cd frontend && npm run typecheck && npm run build)
```

For deployment/proxy changes, inspect affected Docker, Nginx, and Compose files. Update README or `.env_example` if behavior/configuration changes. In your final response, summarize changes and report checks actually run and limitations.
