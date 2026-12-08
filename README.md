# AI Chatbot

Minimal full-page RAG chatbot with password-protected `/admin` panel, PostgreSQL (`pgvector`), and Go in-memory TTL response cache.

## Structure

- `src/pages/index.astro` — Full-page chatbot interface (`src/components/Chat/ChatApp.tsx`)
- `src/pages/admin.astro` — Admin panel (`src/components/Admin/AdminPanel.tsx`) at `/admin`
- `apps/backend/` — Go RAG backend (PostgreSQL + `pgvector` + OpenRouter + in-memory cache + JWT password auth)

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
go run ./cmd/api
```

### 3. Frontend

```bash
npm install
npm run dev
```

Open `http://localhost:4321/` for the chatbot and `http://localhost:4321/admin` for the admin login.
