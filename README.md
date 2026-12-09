# AI Chatbot

Universal RAG chatbot built with Astro / React / TypeScript frontend and Go backend backed by PostgreSQL (`pgvector` + GIN Full-Text Search), OpenRouter models, and an in-memory epoch-invalidated response cache.

## Structure

- `src/pages/index.astro` — Full-page chatbot interface (`src/components/Chat/ChatApp.tsx`)
- `src/pages/admin.astro` — Password-protected Admin panel (`src/components/Admin/AdminPanel.tsx`) at `/admin`
- `apps/backend/` — Go RAG engine:
  - Per-page digital PDF extraction + selective adaptive OpenRouter OCR
  - Structural `ParentBlock` + contextual `Chunk` parser (`document_parent_blocks`, `document_chunks`)
  - Hybrid dense `pgvector` HNSW + PostgreSQL `tsvector` GIN FTS fused with Reciprocal Rank Fusion (RRF)
  - Table reconstruction, neighbor expansion, token-aware context assembly, and history-first query rewriting
  - Atomic versioned document staging & rollback (`document_versions`)
- `docs/` — Architecture, stabilization plan, regression benchmark report, and testing guide

## Documentation

- [RAG Architecture](docs/RAG_ARCHITECTURE.md)
- [RAG Stabilization Plan](docs/RAG_STABILIZATION_PLAN.md)
- [RAG Regression Report](docs/RAG_REGRESSION_REPORT.md)
- [RAG Testing Guide](docs/RAG_TESTING_GUIDE.md)

## Local Development

### 1. Database (PostgreSQL + pgvector)

```bash
cd apps/backend
docker compose up -d postgres
```

### 2. Backend

```bash
cd apps/backend
cp .env.example .env
# Set OPENROUTER_API_KEY, DATABASE_URL, JWT_SECRET, and ADMIN_PASSWORD
# Optional model roles & persona: EMBEDDING_MODEL, EXTRACTION_MODEL, UTILITY_MODEL, BOT_PROFILE, BOT_CONTACT_INFO
go run ./cmd/api
```

### 3. Frontend

```bash
npm install
npm run dev
```

Open `http://localhost:4321/` for the chatbot and `http://localhost:4321/admin` for the admin login.

## Testing

```powershell
# Backend unit, structural, and universal evaluation benchmarks
cd apps/backend
go test -count=1 ./...
go test -v -count=1 ./internal/testing/eval/...

# Live PostgreSQL + pgvector integration suite (requires running DB)
go test -tags=integration -v -count=1 ./internal/testing/integration/...

# Frontend type-check & production build
cd ../..
npx astro check
npm run build
```
