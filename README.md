# Kafedra.AI — академія у діалозі

Вебзастосунок AI-асистента (RAG — Retrieval-Augmented Generation) із лендингом, публічним чатом, потоковою передачею відповідей через SSE та захищеною адмін-панеллю (`/admin`). Відповіді використовують базу знань; список файлів-джерел приховано в інтерфейсі.

Проєкт працює на зв'язці **Go + PostgreSQL (`pgvector` + GIN Full-Text Search) + OpenRouter + Astro / React / TypeScript** без зовнішніх векторних чи кеш-серверів (Qdrant, SQLite, Redis не потрібні).

---

## Що вміє система

- **Універсальний пошук по документах (Hybrid RAG):**
  - Підтримувані формати: **PDF** (цифрові, скановані та змішані), **DOCX**, **XLSX**, **TXT**.
  - Посторінкова перевірка текстового шару PDF: цифрові сторінки читаються локально й детерміновано, а скановані автоматично направляються на селективний OCR (через OpenRouter або локальні `pdftoppm` + `tesseract`).
  - Структурний чанкінг (`ParentBlock -> Chunk`): розпізнає ієрархію заголовків (`HeadingPath`), зберігає реальні номери сторінок, склеює багатосторінкові таблиці без дублювання перенесених шапок і розділяє чистий текст від контекстних метаданих пошуку (`RetrievalText`).
  - Поєднання векторного пошуку (**pgvector HNSW cosine**) та повнотекстового пошуку (**PostgreSQL `tsvector` GIN `'simple'`**) через **Reciprocal Rank Fusion (RRF)** з балансуванням по `document_id`, реконструкцією таблиць, розширенням сусідніх блоків та адаптивним токен-бюджетом контексту.
  - Діалогова пам'ять (переписування уточнюючих запитань до пошуку) і крос-лінгвальний пошук українською та англійською мовами.
- **Надійна адмін-панель (`/admin`):**
  - Завантаження, перейменування, видалення й безпечне **атомарне версіоноване переіндексування** документів (`v+1` спочатку будується та перевіряється у фоні, і лише потім перемикається — у разі збою попередня версія залишається доступною).
  - Налаштування моделей OpenRouter (розділення ролей відповідей, екстракції, ембедингів та утиліт), перевірка їх доступності (`probe`).
  - Управління A/B-варіантами системних промптів, стартовими підказками, перегляд аналітики запитів, фідбеку й журналу аудиту.
- **Стійкість та безпека:**
  - JWT-аутентифікація адмінки, CORS-фільтрація, rate limiter із захистом від перевантаження, фільтр prompt-injection / off-topic запитів, захист від SSRF/traversal, in-memory кеш з автоматичною інвалідацією по епохах (`BumpEpoch`) при зміні документів, моделей чи промптів.

---

## Стек та структура репозиторію

- **Frontend:** `Astro 5` + `React 19` + `TypeScript` + `Tailwind CSS 4`
  - [src/pages/index.astro](src/pages/index.astro) — публічний чат (`src/components/Chat/ChatApp.tsx`)
  - [src/pages/admin.astro](src/pages/admin.astro) — панель адміністратора (`src/components/Admin/AdminPanel.tsx`)
  - [astro.config.mjs](astro.config.mjs) — конфіг сервера Astro та Vite-проксі на backend (`http://localhost:8280`)
- **Backend (`apps/backend/`):** `Go 1.26` + `chi` + `pgx/v5` + `pgvector-go`
  - `apps/backend/cmd/api/main.go` — точка входу, конфіг, життєвий цикл HTTP-сервера і сервісів
  - `apps/backend/internal/domain/` — сутності, порти (`VectorStore`, `StructuralVectorStore`), базові промпти
  - `apps/backend/internal/application/` — RAG-оркестрація (`AskBotHandler`, `RetrieveStructuralCandidates`, `AssembleContext`, `Reranker`, `PromptSelector`)
  - `apps/backend/internal/infrastructure/` — PostgreSQL (міграції, HNSW, GIN FTS, RRF, репозиторії), OpenRouter клієнт, PDF/DOCX/XLSX парсер, структурний чанкер, кеш, безпека, JWT
  - `apps/backend/internal/presentation/http/` — HTTP-маршрути, SSE-стрімінг із keepalive, завантаження/індексація та адмін-ендпоінти
  - `apps/backend/docker-compose.yml` і `apps/backend/Dockerfile` — контейнери PostgreSQL та backend
- **Документація (`docs/`):**
  - [docs/RAG_ARCHITECTURE.md](docs/RAG_ARCHITECTURE.md) — детальна архітектура, схеми Mermaid та потоки даних
  - [docs/RAG_STABILIZATION_PLAN.md](docs/RAG_STABILIZATION_PLAN.md) — перелік виправлень та етапів стабілізації
  - [docs/RAG_REGRESSION_REPORT.md](docs/RAG_REGRESSION_REPORT.md) — аналіз регресій та метрики покращення
  - [docs/RAG_LIVE_ACCEPTANCE_REPORT.md](docs/RAG_LIVE_ACCEPTANCE_REPORT.md) — результати живої перевірки `GATE-01`..`GATE-08`
  - [docs/RAG_TESTING_GUIDE.md](docs/RAG_TESTING_GUIDE.md) — гід із запуску unit, integration, benchmark тестів і діагностики

---

## Передумови (Prerequisites)

Для локального запуску розробки вам знадобляться:

1. **Docker Desktop** (або встановлений локальний **PostgreSQL 16+** з розширенням **`pgvector`**).
2. **Go** версії **1.26+** (`go version`).
3. **Node.js** версії **20+** (`node -v`) та **npm**.
4. Ключ **OpenRouter API Key** (отримати на [openrouter.ai](https://openrouter.ai)) для викликів чат-моделей, OCR-екстракції PDF та ембедингів (`baai/bge-m3`).
5. *(Опціонально для локального OCR сканів без AI-екстрактора)*: `poppler-utils` (`pdftoppm`) і `tesseract` (у продакшн `apps/backend/Dockerfile` вони вже встановлюються автоматично).

---

## Крок за кроком: Локальне розгортання та запуск

### Крок 1. Клонування репозиторію

```bash
git clone https://github.com/Hyptofon/chatbot.git
cd chatbot
```

### Крок 2. Запуск бази даних (PostgreSQL + pgvector)

Запустіть контейнер PostgreSQL із `pgvector`:

```powershell
cd apps/backend
docker compose up -d postgres
```

Переконайтесь, що контейнер перейшов у стан `healthy`:

```powershell
docker compose ps
```

За замовчуванням БД доступна за адресою:
`postgres://postgres:postgres@localhost:5432/chatbot?sslmode=disable`

> При першому запуску Go backend автоматично виконає міграції схеми PostgreSQL (`schema_version` v1 та v2 — усі таблиці, HNSW та GIN-індекси).

### Крок 3. Налаштування змінних середовища (`.env`)

Створіть файл конфігурації бекенду з шаблону:

**Windows PowerShell:**
```powershell
cd apps/backend
Copy-Item .env.example .env
```

**Linux / macOS / Git Bash:**
```bash
cd apps/backend
cp .env.example .env
```

Відкрийте `apps/backend/.env` і заповніть обов'язкові параметри:

| Змінна | Обов'язкова | Опис / Приклад |
|---|---|---|
| `OPENROUTER_API_KEY` | **Так** | Ваш ключ OpenRouter (`sk-or-v1-...`) |
| `DATABASE_URL` | **Так** | `postgres://postgres:postgres@localhost:5432/chatbot?sslmode=disable` |
| `ADMIN_PASSWORD` | **Так** | Пароль для входу в `/admin` (у dev можна змінити на свій) |
| `JWT_SECRET` | **Так** | Секретний ключ **мінімум 32 символи** (генерація нижче) |
| `PORT` | Ні (дефолт `8080`) | Порт HTTP-сервера Go; для сумісності з проксі фронтенду ставте **`8280`** |
| `ALLOWED_ORIGINS` | Ні | Дозволені Origin для CORS, напр. `http://localhost:4321,http://localhost:3000` |
| `RATE_LIMIT_PER_MIN` | Ні (дефолт `10`) | Ліміт запитів чату на 1 хв з одного IP (`1..1000`) |
| `ENABLE_RERANKING` | Ні (`false`) | `true` — вмикає адаптивний LLM-reranker поверх гібридного пошуку |
| `LOG_LEVEL` | Ні (`info`) | `info` або `debug` (додає детальну RAG-діагностику в JSON-логи) |
| `EMBEDDING_MODEL` | Ні | Модель ембедингів (за замовчуванням `baai/bge-m3`, 1024-dim) |
| `EXTRACTION_MODEL` | Ні | Окрема модель для OCR/читання PDF (щоб не залежати від вибору чат-моделі) |
| `UTILITY_MODEL` | Ні | Окрема модель для перекладу/переписування запитів і реранкінгу |
| `BOT_PROFILE` | Ні | Додатковий текстовий опис ролі/домену чатбота поверх універсальних правил |
| `BOT_CONTACT_INFO` | Ні | Офіційні контакти (показуються лише коли даних бракує; без вигаданих заглушок) |
| `COOKIE_SAME_SITE_NONE` | Ні (`false`) | `true` — лише коли frontend і backend на різних HTTPS-доменах |
| `METRICS_TOKEN` | Ні | Bearer-токен для захисту `/metrics` Prometheus (якщо потрібно) |

**Як згенерувати `JWT_SECRET` (мінімум 32 символи):**
- OpenSSL / Git Bash / Linux: `openssl rand -hex 32`
- Windows PowerShell: `-join ((1..32) | ForEach-Object { '{0:x2}' -f (Get-Random -Max 256) })`

#### Налаштування фронтенду (опціонально)
У режимі розробки (`npm run dev`) Astro автоматично проксує `/api/*` та `/admin/*` на `http://localhost:8280` (налаштовано в [astro.config.mjs](astro.config.mjs)).  
Якщо фронтенд і бекенд деплояться на різних адресах у production, задайте в кореневому `.env`:

```env
PUBLIC_API_URL=https://api.your-domain.com
```

### Крок 4. Запуск Backend (Go)

У першому терміналі з каталогу `apps/backend`:

```powershell
cd apps/backend
go run ./cmd/api
```

Або скомпілюйте й запустіть бінарник:
```powershell
cd apps/backend
go build -o .\bin\chatbot-api.exe ./cmd/api
.\bin\chatbot-api.exe
```

При успішному запуску ви побачите JSON-логи:
- `"PostgreSQL ready"`
- `"pgvector store ready"`
- `"Server listening"` `"addr":"http://0.0.0.0:8280"`

> **Пакетна індексація з CLI (опціонально):**  
> `go run ./cmd/api --index ./path/to/docs` — проіндексує підтримувані файли з теки напряму через атомарний пайплайн і завершить роботу.

### Крок 5. Запуск Frontend (Astro + React)

У **другому терміналі** з кореня проєкту (`e:\botangl` або `./chatbot`):

```powershell
npm install
npm run dev
```

Відкрийте у браузері:
- **Чатбот:** `http://localhost:4321/`
- **Адмін-панель:** `http://localhost:4321/admin` (введіть `ADMIN_PASSWORD` з `apps/backend/.env`)

### Крок 6. Завантаження документів та перевірка роботи

1. Перейдіть на `http://localhost:4321/admin` і увійдіть із паролем `ADMIN_PASSWORD`.
2. У розділі **Моделі** переконайтесь, що обрано активну робочу модель OpenRouter (рекомендується перевірити доступність через кнопку перевірки / `probe`).
3. У розділі **Документи** завантажте PDF / DOCX / XLSX / TXT файли. Система автоматично визначить сторінки, виконає OCR для сканів, розіб'є таблиці й збереже індекс у PostgreSQL.
4. Перейдіть на `http://localhost:4321/` і задайте запитання за завантаженими документами (українською чи англійською, включно з уточненнями в тій самій сесії).

---

## Production-розгортання через Docker

### Варіант 1: PostgreSQL + Go Backend через Docker Compose

У директорії `apps/backend/` переконайтеся, що створено `apps/backend/.env` (з `PORT=8280`, `OPENROUTER_API_KEY`, `JWT_SECRET`, `ADMIN_PASSWORD`, `ALLOWED_ORIGINS`), та запустіть:

```bash
cd apps/backend
docker compose up -d --build
```

Це збере образ бекенду (`apps/backend/Dockerfile` з `poppler-utils` та `tesseract-ocr` для локального OCR), запустить `chatbot-postgres` (`pgvector/pgvector:pg16`), дочекається `healthcheck` та підніме API на порту **`8280`**.  
Дані БД зберігаються у Docker volume `postgres_data`, а завантажені сирі файли — у `backend_data` (`/app/data`).

### Варіант 2: Production-збірка Frontend (Astro SSR Node)

У корені репозиторію:

```bash
npm ci
PUBLIC_API_URL=https://api.your-domain.com npm run build
node dist/server/entry.mjs
```

> За замовчуванням [astro.config.mjs](astro.config.mjs) використовує `@astrojs/node` (standalone-сервер), а при змінній `VERCEL=1` автоматично перемикається на `@astrojs/vercel`.

---

## Тестування та перевірка якості

### 1. Модульні тести та офлайн RAG-оцінка (без БД і API-ключів)
```powershell
cd apps/backend
go test -count=1 ./...
go test -v -count=1 ./internal/testing/eval/...
```

### 2. Інтеграційні тести з реальним PostgreSQL + pgvector
```powershell
cd apps/backend
$env:TEST_DATABASE_URL = "postgres://postgres:postgres@localhost:5432/chatbot?sslmode=disable"
go test -tags=integration -v -count=1 ./internal/testing/integration/...
```

Додаткові прапорці живої діагностики та ізольованого HNSW-бенчмарку:
- `$env:RUN_LIVE_DIAG="1"` — трасування пошуку та контексту для запиту (`TestDiagGate05_LiveTrace`)
- `$env:RUN_GATE07_LIVE="1"` — жива перевірка DOCX, Digital PDF, таблиць УКР і однакових імен файлів на `BGE-M3`
- `$env:RUN_HNSW_BENCH="1"` — ізольований замір HNSW Recall@K vs Exact Search та `EXPLAIN ANALYZE` на `2,000` векторах

### 3. Перевірка типів та збірка фронтенду
```powershell
npx astro check
npm run build
```

---

## Типові проблеми при запуску та як їх вирішити

- **`open //./pipe/dockerDesktopLinuxEngine: The system cannot find the file specified`** або **`127.0.0.1:5432: connectex: No connection could be made`**:
  Не запущено Docker Desktop або контейнер `chatbot-postgres`. Запустіть Docker Desktop і виконайте `cd apps/backend; docker compose up -d postgres`.
- **Помилка `JWT_SECRET must be at least 32 bytes long`**:
  Додайте у `apps/backend/.env` випадковий 32+ символьний рядок для `JWT_SECRET`.
- **Помилка CORS чи `Failed to fetch` при вході в `/admin`**:
  Перевірте, що Go backend працює на порту `8280` (`PORT=8280` у `apps/backend/.env`), а в `ALLOWED_ORIGINS` присутня точна адреса вашого браузера (`http://localhost:4321`).
- **401 від OpenRouter (`User not found`)**:
  Невалідний або порожній `OPENROUTER_API_KEY` у `apps/backend/.env`.
- **429 `Rate limit exceeded` у чаті**:
  Спрацював антиспам-лімітер (`RATE_LIMIT_PER_MIN`, за замовчуванням 10 запитів/хв на IP) або ліміт обраної безкоштовної моделі OpenRouter. Повторіть запит через хвилину або оберіть іншу модель у `/admin`.
## Оновлений фронтенд Kafedra.AI

Локальна гілка: `feat/kafedra-academy-frontend`.

- `/` — лендинг, мобільна навігація, інтерактивний SVG-портал, тематичні запитання, FAQ і чат у бічній панелі.
- `/chat` — повноекранний чат із тим самим API та історією поточної вкладки.
- `/admin` — наявна адміністративна панель.

Залишено **Astro + React**: Astro віддає вміст лендингу без клієнтського рендерингу сторінки, React відповідає за діалог. Код чату завантажується при першому відкритті панелі. Перехід на інший фреймворк для цих задач не потрібний.

Палітра узгоджена з [презентацією Kafedra.AI](https://kafedraaipresentation.vercel.app/): `#0B1020`, `#151C2F`, `#4F8CFF`, `#7BE7FF`, `#F4F7FB`, `#AEB9CC`. Спільні кольори винесено в `src/styles/brand.css`; для читабельності кнопок використовується темніший синій `#3569DA`. Фонові контури та світлові штрихи — власна SVG-графіка з окремими траєкторіями й ритмом; сцена презентації не переносилася. Векторна графіка та монограма зберігаються в коді. Анімації враховують `prefers-reduced-motion` і призупиняються поза екраном та в неактивній вкладці; панель чату підтримує Escape, утримання фокусу та повернення фокусу до кнопки відкриття.

### Локальний запуск фронтенду

Потрібен Node.js 20. У корені репозиторію:

```sh
npm ci
npm run dev
```

Astro покаже локальну адресу, зазвичай `http://localhost:4321`. Для справжніх відповідей запустіть Go-бекенд на `localhost:8280` за інструкцією вище або задайте `PUBLIC_API_URL` у `.env`. Лендинг працює без бекенду; чат повідомляє про недоступність сервера. Зразок діалогу на лендингу — ілюстрація, позначена як приклад.

### Перевірка фронтенду

```sh
npm run build
npm exec astro check
python -m pip install playwright
python -m playwright install chromium
python scripts/frontend-smoke.py http://localhost:4321
```

Браузерна перевірка використовує перехоплений тестовий API: це перевірка інтеграції інтерфейсу, а не перевірка точності живих AI-відповідей. Вона охоплює адаптивність, панель чату, клавіатуру, тематичні запитання, SSE, приховані джерела, оцінювання, мови, помилки, ліміт запитів, нову розмову та відновлення історії. Знімки зберігаються в локальній папці `artifacts/`.

Список документів вилучено з компонента відповіді. Події `sources` залишені сумісними з API, але не відображаються і не зберігаються у браузері. Пошук у базі знань на бекенді продовжує працювати.

Шрифти Manrope і Source Serif 4 завантажуються з локальної збірки через Fontsource. Компонент `src/components/KnowledgeArch.tsx` малює арку на головній і в чаті. Чернетка зберігається у `sessionStorage` до надсилання, початку нового чату або закриття вкладки.

Чат має світлу й темну теми, текстову подачу відповідей без аватарів, зупинку генерації та компактні стани помилок. Відповіді HTML від проксі чи сервера не потрапляють у повідомлення користувачу. Для standalone Node-збірки `/api/v1/*` передається на `http://127.0.0.1:8280`; іншу адресу бекенду можна задати серверною змінною `API_URL` при запуску. За відсутності бекенду API повертає коротку JSON-помилку 503.

---
