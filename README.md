# NanoDrop

A streamlined Go rewrite of [xiuluo/DumbDrop](https://github.com/xiuluo/DumbDrop), produced with [NVlabs/nanolize](https://github.com/NVlabs/nanolize) and Antigravity CLI (`agy`, `gemini-4-neon-high`).

All rewritten backend Go code was authored in an isolated workspace against frozen behavior checks and verified with zero regressions or gaps. Static frontend assets under `web/static/` are carried unchanged.

## Verification Summary

- **Frozen behavior checks**: 7/7 passed on the first attempt (`go-test-sanitize`, `go-test-security`, `go-test-server`, `output-web-assets`, `output-cli-smoke`, plus 2 generated `web_embed` contract/scenario checks).
- **Build & consumer check**: 1/1 passed (`go build ./cmd/dumbdrop` and external module import check on `dumbdrop/web`).
- **Source reduction** (`cl100k_base` tokens, Go production files):

| File | Original tokens | NanoDrop tokens | Change | Lines |
| --- | ---: | ---: | ---: | --- |
| `cmd/dumbdrop/main.go` | 856 | 793 | -7.4% | 137 -> 118 |
| `internal/config/config.go` | 1,884 | 1,580 | -16.1% | 239 -> 200 |
| `internal/sanitize/sanitize.go` | 1,657 | 1,192 | -28.1% | 217 -> 171 |
| `internal/security/security.go` | 1,456 | 1,243 | -14.6% | 224 -> 191 |
| `internal/server/server.go` | 4,217 | 3,512 | -16.7% | 504 -> 379 |
| `internal/upload/manager.go` | 6,602 | 5,416 | -18.0% | 901 -> 720 |
| `web/embed.go` | 75 | 63 | -16.0% | 18 -> 17 |
| **Total (Go production)** | **16,747** | **13,799** | **-17.6%** | **2,240 -> 1,796** |

> Deployment configs (`Dockerfile`, `docker-compose.yml`, `.env.example`, `.dockerignore`) are carried over unchanged from `xiuluo/DumbDrop`.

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
