package queries

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"university-chatbot/backend/internal/domain"
)

const (
	defaultModelContextTokens = 32768
	maxDocBudgetTokens        = 22000
	minDocBudgetTokens        = 4000
	minRemainingChunkTokens   = 350
)

// AssembledContext holds the budgeted document context text, provenance sources,
// context digest hash (for cache keys), and token metrics.
type AssembledContext struct {
	ContextText       string
	Sources           []domain.Source
	ContextDigest     string
	EstimatedTokens   int
	DocBudgetTokens   int
	SkippedChunks     int
	IncludedChunks    int
}

// EstimateTokens provides a conservative rune-based token estimate valid across both
// multi-byte Cyrillic (Ukrainian ~2.3-2.6 runes/token) and Latin (English ~3.5-4 runes/token).
func EstimateTokens(text string) int {
	if text == "" {
		return 0
	}
	runes := utf8.RuneCountInString(text)
	// Conservative ceiling: 2.5 runes per token.
	tokens := (runes*10 + 24) / 25
	if tokens < 1 {
		return 1
	}
	return tokens
}

// AssembleContext packs retrieved structural candidates within the model's available
// token budget using provenance-aware deduplication, balanced multi-document interleaving
// where requested, and non-halting bin packing (never dropping subsequent smaller chunks
// just because an earlier large chunk exceeded remaining budget).
func AssembleContext(
	candidates []domain.SearchResult,
	history []domain.Message,
	modelContextTokens int,
	systemPrompt string,
	userQuery string,
	plan QueryPlan,
) AssembledContext {
	if modelContextTokens <= 0 {
		modelContextTokens = defaultModelContextTokens
	}

	reserveOutput := modelContextTokens / 4
	if reserveOutput < 4096 {
		reserveOutput = 4096
	}
	if reserveOutput > 12000 {
		reserveOutput = 12000
	}

	overheadTokens := EstimateTokens(systemPrompt) + EstimateTokens(userQuery) + 512
	for _, m := range history {
		overheadTokens += EstimateTokens(m.Content) + 16
	}

	docBudget := modelContextTokens - reserveOutput - overheadTokens
	if docBudget < minDocBudgetTokens {
		docBudget = minDocBudgetTokens
	}
	if docBudget > maxDocBudgetTokens {
		docBudget = maxDocBudgetTokens
	}

	ordered := candidates
	if plan.NeedMultiDocBalance || plan.NeedFullStructure {
		ordered = interleaveByDocumentID(candidates)
	}

	var buf strings.Builder
	var sources []domain.Source
	seenProvenance := make(map[string]bool, len(ordered))
	seenSourceDocs := make(map[string]bool, 16)
	var digestParts []string

	usedTokens := 0
	included := 0
	skipped := 0

	for _, r := range ordered {
		trimmedText := strings.TrimSpace(r.Chunk.Text)
		if trimmedText == "" {
			continue
		}

		provKey := provenanceDedupKey(r.Chunk, trimmedText)
		if seenProvenance[provKey] {
			continue
		}

		header := formatContextBlockHeader(r.Chunk)
		entry := header + trimmedText + "\n\n"
		entryTokens := EstimateTokens(entry)

		if usedTokens+entryTokens > docBudget {
			remaining := docBudget - usedTokens
			// For high-priority reconstructed tables on first inclusion or large narrative blocks,
			// try fitting at least a substantial clean slice if nothing else was included yet,
			// otherwise skip ONLY this oversized block and continue packing remaining chunks!
			if included == 0 && remaining >= minRemainingChunkTokens {
				clipped := clipCleanLinesToTokens(trimmedText, remaining-EstimateTokens(header)-20)
				if clipped != "" {
					seenProvenance[provKey] = true
					buf.WriteString(header)
					buf.WriteString(clipped)
					buf.WriteString("\n\n")
					usedTokens += EstimateTokens(header + clipped + "\n\n")
					included++
					digestParts = append(digestParts, provKey)
					addSourceDoc(&sources, seenSourceDocs, r)
					continue
				}
			}
			skipped++
			if remaining < minRemainingChunkTokens {
				break
			}
			continue
		}

		seenProvenance[provKey] = true
		buf.WriteString(entry)
		usedTokens += entryTokens
		included++
		digestParts = append(digestParts, provKey)
		addSourceDoc(&sources, seenSourceDocs, r)
	}

	digestSum := sha256.Sum256([]byte(strings.Join(digestParts, "|")))
	return AssembledContext{
		ContextText:     buf.String(),
		Sources:         sources,
		ContextDigest:   hex.EncodeToString(digestSum[:12]),
		EstimatedTokens: usedTokens,
		DocBudgetTokens: docBudget,
		SkippedChunks:   skipped,
		IncludedChunks:  included,
	}
}

func formatContextBlockHeader(ch domain.Chunk) string {
	var meta []string
	if ch.SourceReference != "" {
		meta = append(meta, ch.SourceReference)
	} else {
		if ch.PageStart > 0 {
			if ch.PageEnd > ch.PageStart {
				meta = append(meta, fmt.Sprintf("pp. %d-%d", ch.PageStart, ch.PageEnd))
			} else {
				meta = append(meta, fmt.Sprintf("p. %d", ch.PageStart))
			}
		}
		if ch.HeadingPath != "" {
			meta = append(meta, ch.HeadingPath)
		}
	}
	if len(meta) > 0 {
		return fmt.Sprintf("--- %s [%s] ---\n", ch.DocumentName, strings.Join(meta, " | "))
	}
	return fmt.Sprintf("--- %s ---\n", ch.DocumentName)
}

func provenanceDedupKey(ch domain.Chunk, cleanText string) string {
	docKey := ch.DocumentID
	if docKey == "" {
		docKey = ch.DocumentName
	}
	sum := sha256.Sum256([]byte(cleanText))
	contentDigest := hex.EncodeToString(sum[:8])
	if ch.TableID != "" {
		return fmt.Sprintf("%s|v%d|tbl:%s|%s", docKey, ch.DocumentVersion, ch.TableID, contentDigest)
	}
	return fmt.Sprintf("%s|v%d|p:%s|%s", docKey, ch.DocumentVersion, ch.ParentID, contentDigest)
}

func addSourceDoc(sources *[]domain.Source, seenDocs map[string]bool, r domain.SearchResult) {
	docKey := r.Chunk.DocumentID
	if docKey == "" {
		docKey = r.Chunk.DocumentName
	}
	if seenDocs[docKey] || len(*sources) >= 15 {
		return
	}
	seenDocs[docKey] = true
	pNum := r.Chunk.PageStart
	if pNum == 0 {
		pNum = r.Chunk.PageNumber
	}
	*sources = append(*sources, domain.Source{
		DocumentID:      r.Chunk.DocumentID,
		DocumentVersion: r.Chunk.DocumentVersion,
		DocumentName:    r.Chunk.DocumentName,
		Score:           r.Score,
		PageNumber:      pNum,
		PageEnd:         r.Chunk.PageEnd,
		ChunkIndex:      r.Chunk.ChunkIndex,
		HeadingPath:     r.Chunk.HeadingPath,
		SourceReference: r.Chunk.SourceReference,
	})
}

func clipCleanLinesToTokens(text string, budgetTokens int) string {
	if budgetTokens <= 50 {
		return ""
	}
	lines := strings.Split(text, "\n")
	var sb strings.Builder
	used := 0
	for _, line := range lines {
		lt := EstimateTokens(line) + 1
		if used+lt > budgetTokens {
			break
		}
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(line)
		used += lt
	}
	return strings.TrimSpace(sb.String())
}

// interleaveByDocumentID distributes candidates evenly across distinct DocumentIDs
// (without collapsing distinct documents that share identical filenames).
func interleaveByDocumentID(items []domain.SearchResult) []domain.SearchResult {
	if len(items) <= 1 {
		return items
	}
	var docOrder []string
	buckets := make(map[string][]domain.SearchResult)
	for _, item := range items {
		key := item.Chunk.DocumentID
		if key == "" {
			key = item.Chunk.DocumentName
		}
		if _, exists := buckets[key]; !exists {
			docOrder = append(docOrder, key)
		}
		buckets[key] = append(buckets[key], item)
	}
	if len(docOrder) <= 1 {
		return items
	}
	out := make([]domain.SearchResult, 0, len(items))
	idx := 0
	for len(out) < len(items) {
		progressed := false
		for _, docKey := range docOrder {
			if idx < len(buckets[docKey]) {
				out = append(out, buckets[docKey][idx])
				progressed = true
			}
		}
		if !progressed {
			break
		}
		idx++
	}
	return out
}

// mergeCrossLingualRRF combines primary and secondary search result lists symmetrically
// using Reciprocal Rank Fusion so neither language order automatically dominates.
func mergeCrossLingualRRF(listA, listB []domain.SearchResult) []domain.SearchResult {
	if len(listB) == 0 {
		return listA
	}
	if len(listA) == 0 {
		return listB
	}
	const k = 60.0
	type entry struct {
		res   domain.SearchResult
		score float64
	}
	byKey := make(map[string]*entry, len(listA)+len(listB))

	addList := func(list []domain.SearchResult) {
		for rank, r := range list {
			key := stableResultKey(r.Chunk)
			contrib := 1.0 / (k + float64(rank+1))
			if e, ok := byKey[key]; ok {
				e.score += contrib
				if r.Score > e.res.Score {
					e.res = r
				}
			} else {
				cp := r
				byKey[key] = &entry{res: cp, score: contrib}
			}
		}
	}
	addList(listA)
	addList(listB)

	maxRRF := 2.0 / (k + 1.0)
	out := make([]domain.SearchResult, 0, len(byKey))
	for _, e := range byKey {
		res := e.res
		res.RRFScore = float32(e.score)
		norm := float32(e.score / maxRRF)
		if norm > res.Score {
			res.Score = norm
		}
		out = append(out, res)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RRFScore != out[j].RRFScore {
			return out[i].RRFScore > out[j].RRFScore
		}
		return out[i].Score > out[j].Score
	})
	return out
}

// IsContextDependentQuery detects universal elliptical/anaphoric follow-ups in Ukrainian or English
// without relying on any topic-specific keywords.
func IsContextDependentQuery(query string) bool {
	lower := strings.ToLower(strings.TrimSpace(query))
	if lower == "" {
		return false
	}
	markers := []string{
		"перш", "друг", "трет", "останн", "попередн", "інш", "решт", "обох", "кожн",
		"нього", "неї", "них", "цього", "цієї", "цьому", "там ", "ще ", "також ", "детальніше",
		"а які", "а що", "а де", "а скільки", "а коли", "про неї", "про нього", "про це", "про них",
		"first one", "second one", "third one", "last one", "previous", "former", "latter",
		"both", "about it", "about them", "that one", "these", "those", "what else", "tell me more",
		"and on ", "and for ", "details on",
	}
	for _, m := range markers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	words := strings.Fields(lower)
	return len(words) <= 3
}

// formatHistoryForPrompt serializes clean dialogue history concisely as user/assistant turns.
func formatHistoryForPrompt(history []domain.Message) string {
	if len(history) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, m := range history {
		role := "User"
		if m.Role == "assistant" {
			role = "Assistant"
		}
		sb.WriteString(role)
		sb.WriteString(": ")
		sb.WriteString(strings.TrimSpace(m.Content))
		sb.WriteByte('\n')
	}
	return sb.String()
}

