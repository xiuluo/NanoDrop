# NanoDrop

A streamlined rewrite of [xiuluo/DumbDrop](https://github.com/xiuluo/DumbDrop), produced with [NVlabs/nanolize](https://github.com/NVlabs/nanolize) and Antigravity CLI (`agy`, `gemini-4-neon-high`).

Rewrites were authored in isolated workspaces against frozen behavior checks and verified with zero regressions or gaps:
- **Pass 1 (Go backend)**: rewrote all Go production files (`cmd/`, `internal/`, `web/embed.go`).
- **Pass 2 (Frontend static assets)**: rewrote `web/static/index.html`, `web/static/login.html`, `web/static/styles.css`, and `web/static/service-worker.js` against frozen `vitest` + `jsdom` checks, carrying the verified Go backend, `web/static/toastify/`, and `web/static/assets/` unchanged.

## Verification Summary

- **Go backend pass**:
  - Frozen behavior checks: **7/7** passed on attempt 1 (`go-test-sanitize`, `go-test-security`, `go-test-server`, `output-web-assets`, `output-cli-smoke`, plus 2 generated `web_embed` contract/scenario checks).
  - Build & consumer check: **1/1** passed (`go build ./cmd/dumbdrop` and external module import check on `dumbdrop/web`).
- **Frontend pass**:
  - Frozen behavior checks: **8/8** passed on attempt 2 (after 1 targeted repair on `web-frontend` `check-1`), including 4 `vitest` + `jsdom` test suites (29 cases) and carried backend checks.
  - Installation check: **1/1** passed.
  - `nanolize` job report size (`web-frontend` rewrite scope): `19,584 -> 10,319` tokens (`52.69%` retained, advisory 50% target).

## Source Reduction (`cl100k_base` tokens)

| File | Original tokens | NanoDrop tokens | Change | Lines |
| --- | ---: | ---: | ---: | --- |
| `cmd/dumbdrop/main.go` | 856 | 793 | -7.4% | 137 -> 118 |
| `internal/config/config.go` | 1,884 | 1,580 | -16.1% | 239 -> 200 |
| `internal/sanitize/sanitize.go` | 1,657 | 1,192 | -28.1% | 217 -> 171 |
| `internal/security/security.go` | 1,456 | 1,243 | -14.6% | 224 -> 191 |
| `internal/server/server.go` | 4,217 | 3,512 | -16.7% | 504 -> 379 |
| `internal/upload/manager.go` | 6,602 | 5,416 | -18.0% | 901 -> 720 |
| `web/embed.go` | 75 | 63 | -16.0% | 18 -> 17 |
| **Subtotal (Go production)** | **16,747** | **13,799** | **-17.6%** | **2,240 -> 1,796** |
| `web/static/index.html` | 12,848 | 5,912 | -54.0% | 1,598 -> 491 |
| `web/static/login.html` | 1,755 | 1,022 | -41.8% | 247 -> 107 |
| `web/static/styles.css` | 2,433 | 2,263 | -7.0% | 403 -> 102 |
| `web/static/service-worker.js` | 209 | 158 | -24.4% | 32 -> 23 |
| **Subtotal (Frontend static)** | **17,245** | **9,355** | **-45.8%** | **2,280 -> 723** |
| **Total (Go + Frontend)** | **33,992** | **23,154** | **-31.9%** | **4,520 -> 2,519** |

> Deployment configs (`Dockerfile`, `docker-compose.yml`, `.env.example`, `.dockerignore`), `web/static/toastify/`, and `web/static/assets/` are carried over unchanged from `xiuluo/DumbDrop`.

## Quick Start

```bash
go test ./...
go build -o dumbdrop ./cmd/dumbdrop
./dumbdrop
```

Or with Docker Compose:

```bash
cp .env.example .env
docker compose up -d --build
```

## License

Licensed under the terms in `LICENSE` (inherited from `xiuluo/DumbDrop`).
