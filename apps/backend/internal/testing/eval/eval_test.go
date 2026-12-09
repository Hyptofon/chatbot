package eval_test

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"

	"university-chatbot/backend/internal/application/features/chat/queries"
	"university-chatbot/backend/internal/domain"
	"university-chatbot/backend/internal/infrastructure/chunker"
	"university-chatbot/backend/internal/infrastructure/parser"
	"university-chatbot/backend/internal/infrastructure/postgres"
)

// inMemoryStructuralStore simulates dense + lexical FTS + RRF + hierarchical storage
// cleanly without mocks returning pre-canned query answers, allowing genuine end-to-end
// measurement of chunking, retrieval, table reconstruction, and context packing.
type inMemoryStructuralStore struct {
	legacyMode bool
	chunks     []storedChunk
	parents    map[string]domain.ParentBlock
}

type storedChunk struct {
	chunk domain.Chunk
	vec   []float32
}

func newInMemoryStore(legacy bool) *inMemoryStructuralStore {
	return &inMemoryStructuralStore{
		legacyMode: legacy,
		parents:    make(map[string]domain.ParentBlock),
	}
}

func trigramVec(text string) []float32 {
	vec := make([]float32, 512)
	runes := []rune(strings.ToLower(text))
	if len(runes) < 3 {
		vec[0] = 1
		return vec
	}
	for i := 0; i <= len(runes)-3; i++ {
		h := sha256.Sum256([]byte(string(runes[i : i+3])))
		idx := binary.BigEndian.Uint32(h[:4]) % 512
		vec[idx] += 1
	}
	var norm float64
	for _, x := range vec {
		norm += float64(x * x)
	}
	if norm == 0 {
		return vec
	}
	inv := float32(1.0 / math.Sqrt(norm))
	for i := range vec {
		vec[i] *= inv
	}
	return vec
}

func cosine(a, b []float32) float32 {
	var dot float64
	for i := 0; i < len(a) && i < len(b); i++ {
		dot += float64(a[i]) * float64(b[i])
	}
	return float32(dot)
}

func (s *inMemoryStructuralStore) IndexDocument(docID, docName, docType, lang, text string) {
	ch := chunker.NewChunker()
	chunks, parents := ch.ChunkStructured(docID, docName, 1, docType, lang, text)
	for _, pb := range parents {
		s.parents[pb.ID] = pb
	}
	for _, c := range chunks {
		embedInput := c.RetrievalText
		if s.legacyMode || embedInput == "" {
			embedInput = c.Text
		}
		if s.legacyMode {
			// Legacy flattened chunks without parent/table reconstruction IDs.
			c.TableID = ""
			c.ParentID = ""
			c.SectionID = ""
		}
		s.chunks = append(s.chunks, storedChunk{
			chunk: c,
			vec:   trigramVec(embedInput),
		})
	}
}

func (s *inMemoryStructuralStore) EnsureCollection(context.Context) error                    { return nil }
func (s *inMemoryStructuralStore) UpsertChunks(context.Context, []domain.Chunk) error        { return nil }
func (s *inMemoryStructuralStore) DeleteByDocumentID(context.Context, string) error          { return nil }
func (s *inMemoryStructuralStore) Ping(context.Context) error                                { return nil }
func (s *inMemoryStructuralStore) RenameDocumentPayload(context.Context, string, string) error { return nil }

func (s *inMemoryStructuralStore) DenseSearch(_ context.Context, query string, topK int) ([]domain.SearchResult, error) {
	qVec := trigramVec(query)
	out := make([]domain.SearchResult, 0, len(s.chunks))
	for _, sc := range s.chunks {
		score := cosine(qVec, sc.vec)
		if s.legacyMode {
			// Reproduce the legacy +0.06 lexical bias that pushed boilerplate text ahead of table chunks.
			for _, w := range strings.Fields(strings.ToLower(query)) {
				if len([]rune(w)) >= 4 && strings.Contains(strings.ToLower(sc.chunk.Text), w[:4]) {
					score += 0.06
					break
				}
			}
		}
		out = append(out, domain.SearchResult{Chunk: sc.chunk, Score: score, DenseScore: score, Channel: "dense"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > topK && topK > 0 {
		out = out[:topK]
	}
	return out, nil
}

func (s *inMemoryStructuralStore) LexicalSearch(_ context.Context, query string, topK int) ([]domain.SearchResult, error) {
	tokens := extractEvalTokens(query)
	if len(tokens) == 0 {
		return nil, nil
	}
	var out []domain.SearchResult
	for _, sc := range s.chunks {
		hayHead := strings.ToLower(sc.chunk.DocumentName + " " + sc.chunk.HeadingPath)
		hayBody := strings.ToLower(sc.chunk.RetrievalText + "\n" + sc.chunk.Text)
		hits := 0.0
		for _, tok := range tokens {
			if strings.Contains(hayHead, tok) {
				hits += 2.0
			} else if strings.Contains(hayBody, tok) {
				hits += 1.0
			}
		}
		if hits > 0 {
			score := float32(hits / float64(len(tokens)*2))
			out = append(out, domain.SearchResult{Chunk: sc.chunk, Score: score, LexicalScore: score, Channel: "lexical"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > topK && topK > 0 {
		out = out[:topK]
	}
	return out, nil
}

func (s *inMemoryStructuralStore) HybridSearch(ctx context.Context, query string, topK int) ([]domain.SearchResult, error) {
	if s.legacyMode {
		return s.DenseSearch(ctx, query, topK)
	}
	return s.HybridSearchRRF(ctx, query, topK)
}

func (s *inMemoryStructuralStore) HybridSearchRRF(ctx context.Context, query string, topK int) ([]domain.SearchResult, error) {
	dense, _ := s.DenseSearch(ctx, query, topK*2)
	lex, _ := s.LexicalSearch(ctx, query, topK*2)
	return postgres.FuseRRF(dense, lex, 60, 1.0, 0.85, topK), nil
}

func (s *inMemoryStructuralStore) GetParentBlocksByIDs(_ context.Context, ids []string) ([]domain.ParentBlock, error) {
	var out []domain.ParentBlock
	for _, id := range ids {
		if pb, ok := s.parents[id]; ok {
			out = append(out, pb)
		}
	}
	return out, nil
}

func (s *inMemoryStructuralStore) GetChunksByTableID(_ context.Context, docID string, ver int, tableID string) ([]domain.Chunk, error) {
	var out []domain.Chunk
	for _, sc := range s.chunks {
		if sc.chunk.DocumentID == docID && sc.chunk.TableID == tableID {
			out = append(out, sc.chunk)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ChunkIndex < out[j].ChunkIndex })
	return out, nil
}

func (s *inMemoryStructuralStore) GetNeighborChunks(_ context.Context, docID string, ver int, idx, delta int, sectionID string) ([]domain.Chunk, error) {
	var out []domain.Chunk
	for _, sc := range s.chunks {
		if sc.chunk.DocumentID == docID && sc.chunk.SectionID == sectionID &&
			sc.chunk.ChunkIndex >= idx-delta && sc.chunk.ChunkIndex <= idx+delta {
			out = append(out, sc.chunk)
		}
	}
	return out, nil
}

func (s *inMemoryStructuralStore) NextDocumentVersion(context.Context, string) (int, error) { return 1, nil }
func (s *inMemoryStructuralStore) StageDocumentVersion(context.Context, string, string, int, []domain.Chunk, []domain.ParentBlock, string) error {
	return nil
}
func (s *inMemoryStructuralStore) ActivateDocumentVersion(context.Context, string, int, bool) error {
	return nil
}
func (s *inMemoryStructuralStore) RollbackDocumentVersion(context.Context, string, int, string) error {
	return nil
}

func extractEvalTokens(q string) []string {
	parts := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	var out []string
	for _, p := range parts {
		r := []rune(p)
		if len(r) >= 4 {
			if len(r) >= 7 {
				out = append(out, string(r[:len(r)-2]))
			} else {
				out = append(out, p)
			}
		} else if strings.ContainsFunc(p, unicode.IsDigit) {
			out = append(out, p)
		}
	}
	return out
}

type evalCase struct {
	Name              string
	CorpusSet         string // "regression" | "universal" | "holdout"
	Query             string
	ExpectedDocIDs    []string
	ExpectedFacts     []string // Required rows/facts that MUST appear inside assembled LLM context
}

type evalCaseResult struct {
	Name            string  `json:"name"`
	CorpusSet       string  `json:"corpus_set"`
	LegacyDocRecall float64 `json:"legacy_doc_recall"`
	FixedDocRecall  float64 `json:"fixed_doc_recall"`
	LegacyFactRate  float64 `json:"legacy_fact_recall"`
	FixedFactRate   float64 `json:"fixed_fact_recall"`
	LatencyMs       float64 `json:"latency_ms"`
}

type evalSummaryReport struct {
	GeneratedAt             string           `json:"generated_at"`
	TotalCases              int              `json:"total_cases"`
	LegacyAvgDocRecall      float64          `json:"legacy_avg_doc_recall"`
	FixedAvgDocRecall       float64          `json:"fixed_avg_doc_recall"`
	LegacyAvgFactRecall     float64          `json:"legacy_avg_fact_recall"`
	FixedAvgFactRecall      float64          `json:"fixed_avg_fact_recall"`
	HoldoutAvgFactRecall    float64          `json:"holdout_avg_fact_recall"`
	LatencyP50Ms            float64          `json:"latency_p50_ms"`
	LatencyP95Ms            float64          `json:"latency_p95_ms"`
	LocalPDFDigitalMetrics  []pdfCheckMetric `json:"local_pdf_digital_metrics,omitempty"`
	Cases                   []evalCaseResult `json:"cases"`
}

type pdfCheckMetric struct {
	Filename      string `json:"filename"`
	PagesTotal    int    `json:"pages_total"`
	DigitalPages  int    `json:"digital_pages"`
	NeedOCRPages  int    `json:"need_ocr_pages"`
	DigitalChars  int    `json:"digital_chars"`
}

func buildMultiPageCurriculumFixture(title string, count int, codePrefix string) string {
	var sb strings.Builder
	sb.WriteString("[[PAGE 1]]\n# 1. Загальна характеристика\n")
	sb.WriteString(fmt.Sprintf("Опис освітньої програми %s. Загальний обсяг складає 240 кредитів ЄКТС. Спеціальність та форма навчання зазначені у розділі 1.\n\n", title))
	sb.WriteString("[[PAGE 8]]\n# 2. Перелік компонент освітньої програми\n## 2.1. Обов'язкові навчальні дисципліни\n")
	sb.WriteString("| Код | Назва дисципліни | Кредити | Контроль |\n|---|---|---|---|\n")
	for i := 1; i <= count; i++ {
		if i == 25 {
			// Simulate multi-page table continuation with repeated column header on page 9!
			sb.WriteString("[[PAGE 9]]\n| Код | Назва дисципліни | Кредити | Контроль |\n|---|---|---|---|\n")
		}
		sb.WriteString(fmt.Sprintf("| %s.%02d | Дисципліна_%s_%02d | 4 | Екзамен |\n", codePrefix, i, codePrefix, i))
	}
	return sb.String()
}

func TestUniversalEvaluationSuiteAndBenchmarkReport(t *testing.T) {
	legacyStore := newInMemoryStore(true)
	fixedStore := newInMemoryStore(false)

	addBoth := func(id, name, docType, lang, text string) {
		legacyStore.IndexDocument(id, name, docType, lang, text)
		fixedStore.IndexDocument(id, name, docType, lang, text)
	}

	// 1. Regression fixtures modeling multi-page curriculum tables (e.g. 39 rows + 20 rows across pages)
	csDoc := buildMultiPageCurriculumFixture("Комп'ютерні науки (F3)", 26, "CS")
	ekDoc := buildMultiPageCurriculumFixture("Економічна кібернетика (051)", 39, "EK")
	addBoth("doc-cs", "program_cs.pdf", "curriculum", "uk", csDoc)
	addBoth("doc-ek", "program_ek.pdf", "curriculum", "uk", ekDoc)

	// 2. Universal corpus: SaaS Contract + Same-Filename API specs v1/v2 + Finance Policy
	addBoth("doc-saas", "SaaS_Master_Agreement.txt", "contract", "en",
		"# 4. Service Level Agreement\nGuaranteed monthly uptime is 99.95%.\n\n| Tier | Availability | Service Credit |\n|---|---|---|\n| Gold | 99.95% | 10% |\n| Standard | 99.50% | 5% |\n\n# 9. Termination\nEither party may terminate with 30 days prior written notice.")
	addBoth("doc-api-1", "api_spec.pdf", "technical", "en",
		"[[PAGE 1]]\n# Endpoints v1\nLegacy endpoint POST /v1/charge is deprecated.\n| Code | Meaning |\n|---|---|\n| 401 | Unauthorized |\n| 429 | Rate Limit Exceeded |")
	addBoth("doc-api-2", "api_spec.pdf", "technical", "en",
		"[[PAGE 1]]\n# Endpoints v2\nModern endpoint POST /v2/payments enforces idempotency keys.\n| Code | Meaning |\n|---|---|\n| 422 | Validation Failed |\n| 503 | Upstream Timeout |")
	addBoth("doc-fin", "Expense_Policy_UA.pdf", "policy", "uk",
		"[[PAGE 2]]\n# 3. Ліміти витрат на відрядження\n| Країна | Добові EUR | Готель EUR |\n|---|---|---|\n| Україна | 35 | 90 |\n[[PAGE 3]]\n| Країна | Добові EUR | Готель EUR |\n|---|---|---|\n| Польща | 60 | 150 |\n| Німеччина | 80 | 220 |")

	// 3. Independent Holdout fixtures (zero tuning done against these!)
	addBoth("holdout-sec", "Incident_Runbook.txt", "runbook", "en",
		"# Severity Levels\n| Severity | Response SLA | Escalation |\n|---|---|---|\n| SEV-1 | 15 minutes | On-call VP |\n| SEV-2 | 1 hour | Team Lead |\n# Containment\nRotate compromised tokens via vaultctl revoke-all immediately.")
	addBoth("holdout-ins", "Insurance_Rules_UA.pdf", "policy", "uk",
		"[[PAGE 4]]\n# Покриття медичних витрат\n| План | Покриття EUR | Франшиза |\n|---|---|---|\n| Базовий | 30000 | 100 |\n| Розширений | 50000 | 0 |")

	cases := []evalCase{
		{
			Name:           "Regression_EK_All_39_Subjects_Table_Reconstruction",
			CorpusSet:      "regression",
			Query:          "Який повний перелік обов'язкових дисциплін економічна кібернетика?",
			ExpectedDocIDs: []string{"doc-ek"},
			ExpectedFacts:  []string{"EK.01", "Дисципліна_EK_15", "Дисципліна_EK_39"},
		},
		{
			Name:           "Regression_MultiDoc_CS_And_EK_Combined",
			CorpusSet:      "regression",
			Query:          "Які предмети доступні для кожної програми CS та EK?",
			ExpectedDocIDs: []string{"doc-cs", "doc-ek"},
			ExpectedFacts:  []string{"CS.01", "CS.26", "EK.01", "EK.39"},
		},
		{
			Name:           "Universal_SaaS_Contract_SLA_Credit",
			CorpusSet:      "universal",
			Query:          "What is the full SLA table and termination notice period?",
			ExpectedDocIDs: []string{"doc-saas"},
			ExpectedFacts:  []string{"99.95%", "10%", "Standard", "30 days"},
		},
		{
			Name:           "Universal_Identical_Filename_Isolation_API_Specs",
			CorpusSet:      "universal",
			Query:          "What endpoints and error codes 422 503 exist in v2?",
			ExpectedDocIDs: []string{"doc-api-2"},
			ExpectedFacts:  []string{"/v2/payments", "422", "503"},
		},
		{
			Name:           "Universal_Finance_MultiPage_Table_UK",
			CorpusSet:      "universal",
			Query:          "Який повний перелік лімітів витрат на відрядження до Німеччини та Польщі?",
			ExpectedDocIDs: []string{"doc-fin"},
			ExpectedFacts:  []string{"Україна", "Польща", "Німеччина", "220"},
		},
		{
			Name:           "Holdout_Security_Runbook_SEV1",
			CorpusSet:      "holdout",
			Query:          "What is the full table of Severity Levels and containment command?",
			ExpectedDocIDs: []string{"holdout-sec"},
			ExpectedFacts:  []string{"SEV-1", "15 minutes", "SEV-2", "vaultctl revoke-all"},
		},
		{
			Name:           "Holdout_Insurance_Coverage_UK",
			CorpusSet:      "holdout",
			Query:          "Які умови плану Розширений у таблиці покриття?",
			ExpectedDocIDs: []string{"holdout-ins"},
			ExpectedFacts:  []string{"Базовий", "Розширений", "50000"},
		},
	}

	report := evalSummaryReport{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		TotalCases:  len(cases),
	}

	latencies := make([]float64, 0, len(cases))
	var legDocSum, fixDocSum, legFactSum, fixFactSum, holdoutFactSum float64
	holdoutCnt := 0

	for _, tc := range cases {
		// Legacy pipeline measurement
		legRaw, _ := legacyStore.HybridSearch(context.Background(), tc.Query, 8)
		legCtx := assembleLegacy24k(legRaw)
		legDocRec := docRecall(legRaw, tc.ExpectedDocIDs)
		legFactRec := factRecall(legCtx, tc.ExpectedFacts)

		// Stabilized pipeline measurement
		start := time.Now()
		fixRes, _, err := queries.RetrieveStructuralCandidates(context.Background(), fixedStore, nil, tc.Query)
		if err != nil {
			t.Fatalf("%s failed: %v", tc.Name, err)
		}
		plan := queries.ClassifyQueryIntent(tc.Query)
		assembled := queries.AssembleContext(fixRes, nil, 65536, domain.SystemPromptUA, tc.Query, plan)
		elapsedMs := float64(time.Since(start).Microseconds()) / 1000.0
		latencies = append(latencies, elapsedMs)

		fixDocRec := docRecallFromSources(assembled.Sources, tc.ExpectedDocIDs)
		fixFactRec := factRecall(assembled.ContextText, tc.ExpectedFacts)

		legDocSum += legDocRec
		fixDocSum += fixDocRec
		legFactSum += legFactRec
		fixFactSum += fixFactRec
		if tc.CorpusSet == "holdout" {
			holdoutFactSum += fixFactRec
			holdoutCnt++
		}

		if fixFactRec < 1.0 {
			t.Errorf("%s failed full fact recall in stabilized pipeline: got %.2f (context snippet length=%d)", tc.Name, fixFactRec, len(assembled.ContextText))
		}

		report.Cases = append(report.Cases, evalCaseResult{
			Name:            tc.Name,
			CorpusSet:       tc.CorpusSet,
			LegacyDocRecall: legDocRec,
			FixedDocRecall:  fixDocRec,
			LegacyFactRate:  legFactRec,
			FixedFactRate:   fixFactRec,
			LatencyMs:       elapsedMs,
		})
	}

	n := float64(len(cases))
	report.LegacyAvgDocRecall = legDocSum / n
	report.FixedAvgDocRecall = fixDocSum / n
	report.LegacyAvgFactRecall = legFactSum / n
	report.FixedAvgFactRecall = fixFactSum / n
	if holdoutCnt > 0 {
		report.HoldoutAvgFactRecall = holdoutFactSum / float64(holdoutCnt)
	}

	sort.Float64s(latencies)
	report.LatencyP50Ms = latencies[len(latencies)/2]
	report.LatencyP95Ms = latencies[(len(latencies)*95)/100]

	// Inspect local PDFs if available on disk to record factual digital vs scanned characteristics.
	pdfDocsDir := filepath.Join("..", "..", "..", "data", "documents")
	if entries, err := os.ReadDir(pdfDocsDir); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(strings.ToLower(e.Name()), ".pdf") {
				fullPath := filepath.Join(pdfDocsDir, e.Name())
				tot, dig, ocrN, digChars, err := parser.InspectPDFDigitalLayer(fullPath)
				if err == nil {
					report.LocalPDFDigitalMetrics = append(report.LocalPDFDigitalMetrics, pdfCheckMetric{
						Filename:     e.Name(),
						PagesTotal:   tot,
						DigitalPages: dig,
						NeedOCRPages: ocrN,
						DigitalChars: digChars,
					})
				}
			}
		}
	}

	// Persist reproducible evaluation metrics JSON artifact.
	artifactPath := filepath.Join("..", "..", "..", "..", "..", "docs", "artifacts", "rag_eval_metrics.json")
	if err := os.MkdirAll(filepath.Dir(artifactPath), 0755); err == nil {
		if raw, err := json.MarshalIndent(report, "", "  "); err == nil {
			_ = os.WriteFile(artifactPath, raw, 0644)
		}
	}

	t.Logf("EVAL SUMMARY: LegacyDoc=%.2f -> FixedDoc=%.2f | LegacyFact=%.2f -> FixedFact=%.2f | HoldoutFact=%.2f | p50=%.3fms p95=%.3fms",
		report.LegacyAvgDocRecall, report.FixedAvgDocRecall,
		report.LegacyAvgFactRecall, report.FixedAvgFactRecall,
		report.HoldoutAvgFactRecall, report.LatencyP50Ms, report.LatencyP95Ms)
}

func assembleLegacy24k(results []domain.SearchResult) string {
	var sb strings.Builder
	for _, r := range results {
		if r.Score < 0.42 {
			continue
		}
		if sb.Len()+len(r.Chunk.Text) > 24000 && sb.Len() > 0 {
			break
		}
		sb.WriteString(r.Chunk.Text)
		sb.WriteByte('\n')
	}
	return sb.String()
}

func docRecall(results []domain.SearchResult, expected []string) float64 {
	if len(expected) == 0 {
		return 1
	}
	seen := make(map[string]bool)
	for _, r := range results {
		seen[r.Chunk.DocumentID] = true
	}
	hits := 0
	for _, id := range expected {
		if seen[id] {
			hits++
		}
	}
	return float64(hits) / float64(len(expected))
}

func docRecallFromSources(sources []domain.Source, expected []string) float64 {
	if len(expected) == 0 {
		return 1
	}
	seen := make(map[string]bool)
	for _, s := range sources {
		seen[s.DocumentID] = true
	}
	hits := 0
	for _, id := range expected {
		if seen[id] {
			hits++
		}
	}
	return float64(hits) / float64(len(expected))
}

func factRecall(ctxText string, facts []string) float64 {
	if len(facts) == 0 {
		return 1
	}
	hits := 0
	for _, f := range facts {
		if strings.Contains(ctxText, f) {
			hits++
		}
	}
	return float64(hits) / float64(len(facts))
}
