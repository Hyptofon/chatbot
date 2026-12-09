package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"university-chatbot/backend/internal/application/features/chat/commands"
	"university-chatbot/backend/internal/application/features/chat/queries"
	"university-chatbot/backend/internal/domain"
	"university-chatbot/backend/internal/infrastructure/auth"
	"university-chatbot/backend/internal/infrastructure/cache"
	"university-chatbot/backend/internal/infrastructure/chunker"
	"university-chatbot/backend/internal/infrastructure/memory"
	"university-chatbot/backend/internal/infrastructure/openrouter"
	"university-chatbot/backend/internal/infrastructure/parser"
	"university-chatbot/backend/internal/infrastructure/postgres"
	"university-chatbot/backend/internal/infrastructure/security"
	chathttp "university-chatbot/backend/internal/presentation/http"
)

// main is the entry point of the application.
// It sets up PostgreSQL (with pgvector), in-memory response cache, JWT auth,
// chunker, PDF extractor, metadata extractor, prompt selector, reranker, and HTTP router.
func main() {
	indexDir := flag.String("index", "", "Index .txt files from this directory and exit")
	flag.Parse()

	logLevel := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		logLevel = slog.LevelDebug
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: logLevel,
	}))
	slog.SetDefault(logger)

	if err := godotenv.Load(); err != nil {
		slog.Info("No .env file found, using environment variables")
	}

	cfg := loadConfig()
	if err := cfg.Validate(); err != nil {
		log.Fatalf("Invalid configuration: %v", err)
	}

	serverCtx, serverStop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer serverStop()

	if cfg.OpenRouterAPIKey == "" {
		log.Fatalf("OpenRouter API Key is required")
	}
	slog.Info("Initialising OpenRouter client...")
	orClient := openrouter.NewClient(cfg.OpenRouterAPIKey)
	var llmClient domain.LLMClient = orClient

	slog.Info("Connecting to PostgreSQL...")
	db, err := postgres.InitDB(serverCtx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("PostgreSQL init: %v", err)
	}
	defer db.Close()
	slog.Info("PostgreSQL ready")

	vectorStore := postgres.NewVectorStore(db, llmClient)
	if err := vectorStore.EnsureCollection(serverCtx); err != nil {
		log.Fatalf("pgvector ensure collection: %v", err)
	}
	slog.Info("pgvector store ready")

	rawAnalyticsRepo, err := postgres.NewAnalyticsRepo(db)
	if err != nil {
		log.Fatalf("PostgreSQL analytics repo init: %v", err)
	}
	analyticsRepo := postgres.NewBatchAnalyticsWriter(serverCtx, rawAnalyticsRepo, db)

	jobsRepo := postgres.NewJobRepository(db)
	auditRepo := postgres.NewAuditRepo(db)
	documentRepo := postgres.NewDocumentRepo(db)
	promptRepo := postgres.NewPromptRepo(db)
	suggestionsRepo := postgres.NewSuggestionsRepo(db)
	settingsRepo := postgres.NewAdminSettingsRepo(db)
	chathttp.LoadPersistedSelection(serverCtx, settingsRepo, orClient)

	cacheStore := cache.NewMemoryCache(serverCtx, 1000)
	rateLimiter := security.NewRateLimiter(serverCtx, cfg.RateLimitPerMin, 5*time.Minute, 3)
	adminRateLimiter := security.NewRateLimiter(serverCtx, 100, time.Minute, 1)
	offTopicFilter := security.NewOffTopicFilter()
	chatMem := memory.NewChatMemory(serverCtx, 24*time.Hour)
	jwtSvc := auth.NewJWTService(cfg.JWTSecret)

	chunkr := chunker.NewChunker()
	pdfExtractor := parser.NewPDFExtractor()
	pdfExtractor.SetPDFOCR(orClient.ExtractPDFText)
	pdfExtractor.SetPDFRangeOCR(orClient.ExtractPDFRange)
	pdfExtractor.SetVisionOCR(func(ctx context.Context, imageDataURLs []string) (string, error) {
		return orClient.CompleteVision(
			ctx,
			"",
			"Transcribe all readable text from these document page images accurately in the original language. Return only the extracted text without commentary.",
			imageDataURLs,
		)
	})
	metaExtractor := openrouter.NewMetadataExtractor(orClient)

	if *indexDir != "" {
		slog.Info("Indexing documents", "dir", *indexDir)
		ih := chathttp.NewIndexHandler(vectorStore, chunkr, pdfExtractor, jobsRepo, metaExtractor)
		if err := ih.IndexDocumentsFromDir(serverCtx, *indexDir); err != nil {
			log.Fatalf("Indexing failed: %v", err)
		}
		slog.Info("Indexing complete")
		return
	}

	promptSelector := queries.NewPromptSelector(promptRepo)
	reranker := queries.NewReranker(llmClient, cfg.EnableReranking)
	orClient.SetRoleModels(
		os.Getenv("EXTRACTION_MODEL"),
		os.Getenv("UTILITY_MODEL"),
		os.Getenv("EMBEDDING_MODEL"),
	)

	askBotHandler := queries.NewAskBotHandler(vectorStore, llmClient, analyticsRepo).
		WithCache(cacheStore).
		WithMemory(chatMem).
		WithPromptSelector(promptSelector).
		WithReranker(reranker).
		WithBotProfile(os.Getenv("BOT_PROFILE"), os.Getenv("BOT_CONTACT_INFO"))
	feedbackHandler := commands.NewSubmitFeedbackHandler(analyticsRepo)

	chatHttp := chathttp.NewChatHandler(askBotHandler, feedbackHandler, rateLimiter.Ban, offTopicFilter, analyticsRepo)
	indexHandler := chathttp.NewIndexHandlerFull(serverCtx, vectorStore, chunkr, pdfExtractor, jobsRepo, metaExtractor, documentRepo, auditRepo)
	slog.Info("Admin panel mounted", "path", "/admin")

	adminHandler := chathttp.NewAdminHandler(
		jwtSvc, cfg.AdminPassword, analyticsRepo, auditRepo, documentRepo,
		promptRepo, suggestionsRepo, vectorStore, settingsRepo, cfg.CookieSameSiteNone,
		"/admin/auth/refresh",
	)
	modelsHandler := chathttp.NewModelsHandler(orClient, settingsRepo, auditRepo)
	invalidateCache := func() { cacheStore.BumpEpoch() }
	adminHandler.SetOnCacheInvalidate(invalidateCache)
	modelsHandler.SetOnCacheInvalidate(invalidateCache)
	indexHandler.SetOnCacheInvalidate(invalidateCache)

	router := chathttp.NewRouter(chathttp.RouterDeps{
		ChatHandler:      chatHttp,
		AdminHandler:     adminHandler,
		IndexHandler:     indexHandler,
		ModelsHandler:    modelsHandler,
		RateLimiter:      rateLimiter,
		AdminRateLimiter: adminRateLimiter,
		AuditRepo:        auditRepo,
		JWTService:       jwtSvc,
		AllowedOrigins:   cfg.AllowedOrigins,
		DB:               db,
		AdminSettings:    settingsRepo,
		MetricsToken:     cfg.MetricsToken,
		HealthChecks: map[string]func(context.Context) error{
			"postgres": func(ctx context.Context) error { return db.PingContext(ctx) },
		},
	})

	go func() {
		ticker := time.NewTicker(12 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-serverCtx.Done():
				return
			case <-ticker.C:
				if err := settingsRepo.CleanupExpiredJTIs(context.Background()); err != nil {
					slog.Error("Failed to cleanup expired JTIs", "error", err)
				} else {
					slog.Debug("Cleaned up expired JTIs from database")
				}
			}
		}
	}()

	addr := fmt.Sprintf(":%d", cfg.Port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0, // Managed per-handler via http.ResponseController so long SSE streams never abort at 60s.
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		slog.Info("Server listening", "addr", "http://0.0.0.0"+addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server: %v", err)
		}
	}()

	<-serverCtx.Done()
	slog.Info("Received shutdown signal, starting graceful shutdown...")
	serverStop()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("Forced shutdown", "error", err)
	}

	slog.Info("Server stopped gracefully")
}

type config struct {
	DatabaseURL        string
	Port               int
	AllowedOrigins     []string
	RateLimitPerMin    int
	OpenRouterAPIKey   string
	JWTSecret          string
	AdminPassword      string
	EnableReranking    bool
	CookieSameSiteNone bool
	MetricsToken       string
}

func loadConfig() config {
	port, _ := strconv.Atoi(getEnvOr("PORT", "8080"))
	rateLimit, _ := strconv.Atoi(getEnvOr("RATE_LIMIT_PER_MIN", "10"))

	return config{
		DatabaseURL:        os.Getenv("DATABASE_URL"),
		Port:               port,
		AllowedOrigins:     strings.Split(getEnvOr("ALLOWED_ORIGINS", "http://localhost:4321,http://localhost:3000"), ","),
		RateLimitPerMin:    rateLimit,
		OpenRouterAPIKey:   os.Getenv("OPENROUTER_API_KEY"),
		JWTSecret:          os.Getenv("JWT_SECRET"),
		AdminPassword:      os.Getenv("ADMIN_PASSWORD"),
		EnableReranking:    os.Getenv("ENABLE_RERANKING") == "true",
		CookieSameSiteNone: os.Getenv("COOKIE_SAME_SITE_NONE") == "true",
		MetricsToken:       os.Getenv("METRICS_TOKEN"),
	}
}

func (c *config) Validate() error {
	if strings.TrimSpace(c.DatabaseURL) == "" {
		return fmt.Errorf("DATABASE_URL is required (e.g. postgres://postgres:postgres@localhost:5432/chatbot?sslmode=disable)")
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("PORT must be 1-65535, got %d", c.Port)
	}
	if len(c.AllowedOrigins) == 0 || (len(c.AllowedOrigins) == 1 && c.AllowedOrigins[0] == "") {
		return fmt.Errorf("ALLOWED_ORIGINS must not be empty")
	}
	if c.RateLimitPerMin < 1 || c.RateLimitPerMin > 1000 {
		return fmt.Errorf("RATE_LIMIT_PER_MIN must be 1-1000, got %d", c.RateLimitPerMin)
	}
	if len(c.JWTSecret) < 32 {
		return fmt.Errorf("JWT_SECRET must be at least 32 bytes long (got %d); generate one with: openssl rand -hex 32", len(c.JWTSecret))
	}
	if strings.TrimSpace(c.AdminPassword) == "" {
		return fmt.Errorf("ADMIN_PASSWORD is required")
	}
	return nil
}

func getEnvOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
