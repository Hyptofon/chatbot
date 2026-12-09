//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/pgvector/pgvector-go"

	"university-chatbot/backend/internal/infrastructure/postgres"
)

type hnswProfileMetrics struct {
	Distribution      string  `json:"distribution"`
	EfSearch          int     `json:"ef_search"`
	ExactLatencyP50Ms float64 `json:"exact_latency_p50_ms"`
	ExactLatencyP95Ms float64 `json:"exact_latency_p95_ms"`
	HNSWLatencyP50Ms  float64 `json:"hnsw_latency_p50_ms"`
	HNSWLatencyP95Ms  float64 `json:"hnsw_latency_p95_ms"`
	RecallAt5         float64 `json:"recall_at_5"`
	RecallAt10        float64 `json:"recall_at_10"`
}

type hnswBenchmarkReport struct {
	CorpusVectors      int                  `json:"corpus_vectors"`
	QueriesEvaluated   int                  `json:"queries_evaluated"`
	Dimension          int                  `json:"dimension"`
	HNSWIndexVerified  bool                 `json:"hnsw_index_verified"`
	ExplainPlanSnippet string               `json:"explain_plan_snippet"`
	Profiles           []hnswProfileMetrics `json:"profiles"`
}

func normalizeVec(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x * x)
	}
	if sum == 0 {
		v[0] = 1
		return v
	}
	inv := float32(1.0 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
	return v
}

func randomNormalizedVec(rng *rand.Rand, dim int) []float32 {
	v := make([]float32, dim)
	for i := 0; i < dim; i++ {
		v[i] = float32(rng.NormFloat64())
	}
	return normalizeVec(v)
}

func clusteredNormalizedVec(rng *rand.Rand, centroids [][]float32, noiseScale float32) []float32 {
	c := centroids[rng.Intn(len(centroids))]
	v := make([]float32, len(c))
	for i := range c {
		v[i] = c[i] + noiseScale*float32(rng.NormFloat64())
	}
	return normalizeVec(v)
}

func TestPostgres_Isolated_HNSW_RecallAndExplainAnalyze(t *testing.T) {
	if os.Getenv("RUN_HNSW_BENCH") != "1" {
		t.Skip("Set RUN_HNSW_BENCH=1 to execute isolated HNSW vs Exact Search benchmark")
	}
	loadDotEnv(t, "../../../.env")
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("DATABASE_URL not configured")
	}

	ctx := context.Background()
	db, err := postgres.InitDB(ctx, dsn)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer db.Close()

	const numVectors = 2000
	const dim = 1024
	const numQueries = 25

	runProfile := func(tableName string, clustered bool, efSearch int) (hnswProfileMetrics, string, bool) {
		_, _ = db.ExecContext(ctx, `DROP TABLE IF EXISTS `+tableName)
		if _, err := db.ExecContext(ctx, `CREATE TABLE `+tableName+` (id INTEGER PRIMARY KEY, embedding vector(1024) NOT NULL)`); err != nil {
			t.Fatalf("create %s: %v", tableName, err)
		}
		defer func() {
			_, _ = db.ExecContext(context.Background(), `DROP TABLE IF EXISTS `+tableName)
		}()

		rng := rand.New(rand.NewSource(42))
		centroids := make([][]float32, 16)
		for i := range centroids {
			centroids[i] = randomNormalizedVec(rng, dim)
		}

		tx, _ := db.BeginTx(ctx, nil)
		stmt, _ := tx.PrepareContext(ctx, `INSERT INTO `+tableName+` (id, embedding) VALUES ($1, $2)`)
		for i := 1; i <= numVectors; i++ {
			var vec []float32
			if clustered {
				vec = clusteredNormalizedVec(rng, centroids, 0.35)
			} else {
				vec = randomNormalizedVec(rng, dim)
			}
			_, _ = stmt.ExecContext(ctx, i, pgvector.NewVector(vec))
		}
		_ = stmt.Close()
		_ = tx.Commit()

		idxName := "idx_" + tableName + "_hnsw"
		if _, err := db.ExecContext(ctx, `CREATE INDEX `+idxName+` ON `+tableName+` USING hnsw (embedding vector_cosine_ops)`); err != nil {
			t.Fatalf("create hnsw index: %v", err)
		}

		probeVec := pgvector.NewVector(randomNormalizedVec(rng, dim))
		planTx, _ := db.BeginTx(ctx, nil)
		_, _ = planTx.ExecContext(ctx, `SET LOCAL enable_seqscan = off`)
		pRows, _ := planTx.QueryContext(ctx, `EXPLAIN ANALYZE SELECT id FROM `+tableName+` ORDER BY embedding <=> $1 LIMIT 10`, probeVec)
		var planLines []string
		for pRows.Next() {
			var l string
			if err := pRows.Scan(&l); err == nil {
				planLines = append(planLines, l)
			}
		}
		pRows.Close()
		_ = planTx.Commit()
		planText := strings.Join(planLines, "\n")
		hnswUsed := strings.Contains(planText, idxName) || strings.Contains(strings.ToLower(planText), "index scan")

		var exactLat, hnswLat []float64
		var r5, r10 float64

		for q := 0; q < numQueries; q++ {
			var qRaw []float32
			if clustered {
				qRaw = clusteredNormalizedVec(rng, centroids, 0.40)
			} else {
				qRaw = randomNormalizedVec(rng, dim)
			}
			qVec := pgvector.NewVector(qRaw)

			etx, _ := db.BeginTx(ctx, nil)
			_, _ = etx.ExecContext(ctx, `SET LOCAL enable_indexscan = off`)
			t0 := time.Now()
			eRows, _ := etx.QueryContext(ctx, `SELECT id FROM `+tableName+` ORDER BY embedding <=> $1 LIMIT 10`, qVec)
			var exactIDs []int
			for eRows.Next() {
				var id int
				if eRows.Scan(&id) == nil {
					exactIDs = append(exactIDs, id)
				}
			}
			eRows.Close()
			exactLat = append(exactLat, float64(time.Since(t0).Microseconds())/1000.0)
			_ = etx.Commit()

			htx, _ := db.BeginTx(ctx, nil)
			_, _ = htx.ExecContext(ctx, `SET LOCAL enable_seqscan = off`)
			_, _ = htx.ExecContext(ctx, `SET LOCAL hnsw.ef_search = `+itoaSafe(efSearch))
			t1 := time.Now()
			hRows, _ := htx.QueryContext(ctx, `SELECT id FROM `+tableName+` ORDER BY embedding <=> $1 LIMIT 10`, qVec)
			var hnswIDs []int
			for hRows.Next() {
				var id int
				if hRows.Scan(&id) == nil {
					hnswIDs = append(hnswIDs, id)
				}
			}
			hRows.Close()
			hnswLat = append(hnswLat, float64(time.Since(t1).Microseconds())/1000.0)
			_ = htx.Commit()

			r5 += setOverlapRecall(exactIDs[:5], hnswIDs[:5])
			r10 += setOverlapRecall(exactIDs, hnswIDs)
		}
		sort.Float64s(exactLat)
		sort.Float64s(hnswLat)
		distName := "uniform_isotropic"
		if clustered {
			distName = "clustered_semantic_like"
		}
		return hnswProfileMetrics{
			Distribution:      distName,
			EfSearch:          efSearch,
			ExactLatencyP50Ms: exactLat[len(exactLat)/2],
			ExactLatencyP95Ms: exactLat[(len(exactLat)*95)/100],
			HNSWLatencyP50Ms:  hnswLat[len(hnswLat)/2],
			HNSWLatencyP95Ms:  hnswLat[(len(hnswLat)*95)/100],
			RecallAt5:         r5 / float64(numQueries),
			RecallAt10:        r10 / float64(numQueries),
		}, planText, hnswUsed
	}

	mUni, _, ok1 := runProfile("bench_hnsw_uni", false, 64)
	mClustDefault, planClust, ok2 := runProfile("bench_hnsw_clust_dflt", true, 40)
	mClustTuned, _, ok3 := runProfile("bench_hnsw_clust_128", true, 128)

	rep := hnswBenchmarkReport{
		CorpusVectors:      numVectors,
		QueriesEvaluated:   numQueries,
		Dimension:          dim,
		HNSWIndexVerified:  ok1 && ok2 && ok3,
		ExplainPlanSnippet: planClust,
		Profiles:           []hnswProfileMetrics{mUni, mClustDefault, mClustTuned},
	}

	outPath := filepath.Join("..", "..", "..", "..", "..", "docs", "artifacts", "hnsw_benchmark_report.json")
	if raw, err := json.MarshalIndent(rep, "", "  "); err == nil {
		_ = os.WriteFile(outPath, raw, 0644)
	}

	for _, p := range rep.Profiles {
		t.Logf("HNSW (%s, ef_search=%d): Recall@5=%.3f Recall@10=%.3f | Exact p50=%.2fms | HNSW p50=%.2fms",
			p.Distribution, p.EfSearch, p.RecallAt5, p.RecallAt10, p.ExactLatencyP50Ms, p.HNSWLatencyP50Ms)
	}
	if !rep.HNSWIndexVerified {
		t.Fatalf("HNSW Index Scan not verified in EXPLAIN ANALYZE:\n%s", planClust)
	}
	if mClustTuned.RecallAt10 < 0.90 {
		t.Errorf("expected clustered HNSW Recall@10 >= 0.90, got %.3f", mClustTuned.RecallAt10)
	}
}

func itoaSafe(n int) string {
	return string(rune('0'+n/100)) + string(rune('0'+(n/10)%10)) + string(rune('0'+n%10))
}

func setOverlapRecall(truth, pred []int) float64 {
	if len(truth) == 0 {
		return 1
	}
	seen := make(map[int]bool, len(pred))
	for _, x := range pred {
		seen[x] = true
	}
	hits := 0
	for _, x := range truth {
		if seen[x] {
			hits++
		}
	}
	return float64(hits) / float64(len(truth))
}
