package queries

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"university-chatbot/backend/internal/domain"
)

const rerankMaxExcerptRunes = 1200

// Reranker uses an LLM utility client to semantically re-score search candidates while
// preserving UTF-8 rune boundaries, structural breadcrumbs, and calibrated rank signals.
type Reranker struct {
	llm     domain.LLMClient
	enabled bool
}

// NewReranker creates a Reranker. If enabled is false, Rerank() is a no-op passthrough.
func NewReranker(llm domain.LLMClient, enabled bool) *Reranker {
	return &Reranker{llm: llm, enabled: enabled}
}

type rerankResult struct {
	Index int     `json:"index"` // Original position in the results slice.
	Score float64 `json:"score"` // Relevance score 0.0 (irrelevant) – 1.0 (perfect match).
}

type rerankResponse struct {
	Rankings []rerankResult `json:"rankings"`
}

// Rerank sends structural rune-safe excerpts to the LLM for relevance scoring, then blends
// normalized LLM relevance with prior hybrid scores so dense/FTS consensus is calibrated rather
// than blindly discarded on partial JSON responses.
func (r *Reranker) Rerank(ctx context.Context, query string, results []domain.SearchResult) []domain.SearchResult {
	if !r.enabled || r.llm == nil || len(results) <= 1 {
		return results
	}

	var sb strings.Builder
	sb.WriteString("Rate the relevance of each document excerpt to the user's question.\n")
	sb.WriteString("Consider section breadcrumbs, headers, and data rows.\n")
	sb.WriteString("Return JSON: {\"rankings\": [{\"index\": 0, \"score\": 0.95}, ...]}\n")
	sb.WriteString("Score 0.0 = completely irrelevant, 1.0 = directly answers or contains key facts.\n\n")
	sb.WriteString(fmt.Sprintf("Question: %s\n\n", query))

	for i, res := range results {
		excerpt := truncateRunes(strings.TrimSpace(res.Chunk.Text), rerankMaxExcerptRunes)
		sb.WriteString(fmt.Sprintf("--- Excerpt %d ---\nDocument: %s\n", i, res.Chunk.DocumentName))
		if res.Chunk.HeadingPath != "" {
			sb.WriteString(fmt.Sprintf("Section: %s\n", res.Chunk.HeadingPath))
		}
		if res.Chunk.SourceReference != "" {
			sb.WriteString(fmt.Sprintf("Location: %s\n", res.Chunk.SourceReference))
		}
		if res.Chunk.BlockType != "" {
			sb.WriteString(fmt.Sprintf("Type: %s\n", res.Chunk.BlockType))
		}
		sb.WriteString(excerpt)
		sb.WriteString("\n\n")
	}

	var response rerankResponse
	if err := r.llm.GenerateJSON(ctx, sb.String(), &response); err != nil {
		slog.Warn("Reranking failed, using original hybrid order", "error", err)
		return results
	}
	if len(response.Rankings) == 0 {
		return results
	}

	llmScores := make(map[int]float64, len(response.Rankings))
	for _, rr := range response.Rankings {
		if rr.Index >= 0 && rr.Index < len(results) {
			s := rr.Score
			if s < 0 {
				s = 0
			} else if s > 1 {
				s = 1
			}
			llmScores[rr.Index] = s
		}
	}
	if len(llmScores) == 0 {
		return results
	}

	type scoredItem struct {
		result   domain.SearchResult
		combined float64
		origIdx  int
	}
	items := make([]scoredItem, len(results))
	for i, res := range results {
		cp := res
		baseScore := float64(res.Score)
		if baseScore <= 0 && res.DenseScore > 0 {
			baseScore = float64(res.DenseScore)
		}
		if llmScore, rated := llmScores[i]; rated {
			cp.RerankScore = float32(llmScore)
			combined := 0.65*llmScore + 0.35*baseScore
			cp.Score = float32(combined)
			items[i] = scoredItem{result: cp, combined: combined, origIdx: i}
		} else {
			// Unrated item keeps its calibrated base signal discounted gently so missed indices
			// don't catastrophically outrank strong hits or vanish completely.
			combined := 0.35 * baseScore
			cp.Score = float32(combined)
			items[i] = scoredItem{result: cp, combined: combined, origIdx: i}
		}
	}

	sort.SliceStable(items, func(i, j int) bool {
		if items[i].combined != items[j].combined {
			return items[i].combined > items[j].combined
		}
		return items[i].origIdx < items[j].origIdx
	})

	reranked := make([]domain.SearchResult, len(items))
	for i, it := range items {
		reranked[i] = it.result
	}

	slog.Debug("Reranking complete",
		"original_top", results[0].Chunk.DocumentName,
		"reranked_top", reranked[0].Chunk.DocumentName,
		"scored_count", len(llmScores),
	)
	return reranked
}
