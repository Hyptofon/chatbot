# AI Chatbot

Minimal full-page RAG chatbot with password-protected `/admin` panel.

## Structure

- `src/pages/index.astro` — Full-page chatbot interface (`src/components/Chat/ChatApp.tsx`)
- `src/pages/admin.astro` — Admin panel (`src/components/Admin/AdminPanel.tsx`) at `/admin`
- `apps/backend/` — Go RAG backend (Qdrant + OpenRouter + SQLite + JWT password auth)

## Local Development

### Backend

```bash
cd apps/backend
cp .env.example .env
# Set OPENROUTER_API_KEY, QDRANT_URL, JWT_SECRET, and ADMIN_PASSWORD
go run ./cmd/api
```

### Frontend

```bash
npm install
npm run dev
```

Open `http://localhost:4321/` for the chatbot and `http://localhost:4321/admin` for the admin login.
