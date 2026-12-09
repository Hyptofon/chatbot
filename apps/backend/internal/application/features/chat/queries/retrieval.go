package queries

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"university-chatbot/backend/internal/domain"
)

// QueryIntent captures universal structural retrieval requirements inferred from the query.
type QueryIntent string

const (
	IntentFact            QueryIntent = "fact"
	IntentExhaustiveList  QueryIntent = "exhaustive_list"
	IntentMultiDocCompare QueryIntent = "multi_doc_compare"
	IntentExactCode       QueryIntent = "exact_code"
	IntentSectionOverview QueryIntent = "section_overview"
)

// QueryPlan describes adaptive retrieval parameters derived from the query.
type QueryPlan struct {
	Intent              QueryIntent
	FetchK              int
	NeedFullStructure   bool
	NeedMultiDocBalance bool
	ExpandNeighbors     bool
	ShouldRerank        bool
}

// RetrievalDiagnostics records pipeline stage metrics without leaking sensitive content.
type RetrievalDiagnostics struct {
	Strategy            string
	InitialCandidates   int
	DenseCandidates     int
	LexicalCandidates   int
	TablesReconstructed int
	ParentsExpanded     int
	NeighborsExpanded   int
	DurationMs          int64
}

var (
	reCodeLike     = regexp.MustCompile(`\b(?:[A-Za-z]{1,4}\d{1,4}|\d{1,3}\.\d{1,4}(?:\.\d{1,4})?)\b`)
	reTableSep     = regexp.MustCompile(`^\|?\s*:?-{2,}:?\s*(?:\|\s*:?-{2,}:?\s*)+\|?$`)
	reListQuestion = regexp.MustCompile(`(?i)(?:^|[\s,?!:;.(])(?:які|який|яка|яке)\s+(?:\S+\s+){0,4}(?:доступн\S*|наявн\S*|передбачен\S*|входять|містяться|виклада\S*|існують|є)(?:$|[\s,?!:;.)])|\b(?:what|which)\s+(?:\S+\s+){0,4}(?:are\s+available|exist|included|offered|listed|covered)\b`)
)

// ClassifyQueryIntent analyzes universal syntactic/structural cues (never domain terms)
// to choose appropriate candidate headroom, table reconstruction, and reranking policy.
func ClassifyQueryIntent(query string) QueryPlan {
	lower := strings.ToLower(strings.TrimSpace(query))

	plan := QueryPlan{
		Intent:          IntentFact,
		FetchK:          16,
		ExpandNeighbors: true,
		ShouldRerank:    true,
	}

	// Universal multi-item / exhaustive list & table cues across languages/domains.
	listCues := []string{
		"всі ", "усі ", "всіх ", "усіх ", "повний", "повна", "повне", "перелік", "список",
		"таблиц", "які є", "які бувають", "які доступні", "для кожн", "по кожн",
		"all ", "every ", "complete list", "full list", "list all", "what are all",
		"table", "schedule", "for each", "breakdown",
	}
	matchedList := reListQuestion.MatchString(lower)
	if !matchedList {
		for _, cue := range listCues {
			if strings.Contains(lower, cue) {
				matchedList = true
				break
			}
		}
	}
	if matchedList {
		plan.Intent = IntentExhaustiveList
		plan.NeedFullStructure = true
		plan.FetchK = 36
	}

	// Multi-document / comparative structure cues (prefix "кожн" covers кожна/кожної/кожній/кожного).
	multiCues := []string{
		"кожн", "обох", "обидв", "порівняй", "різниця між", "відмінност",
		"compare", "difference between", "versus", "vs ", "each ", "both ", "across all",
	}
	for _, cue := range multiCues {
		if strings.Contains(lower, cue) {
			plan.NeedMultiDocBalance = true
			if plan.Intent == IntentFact {
				plan.Intent = IntentMultiDocCompare
			}
			if plan.FetchK < 36 {
				plan.FetchK = 36
			}
			break
		}
	}

	// Overview / summary cues.
	overviewCues := []string{
		"загальн", "коротко про", "огляд", "що містить", "структура документа",
		"overview", "summary of", "describe the", "what is in",
	}
	for _, cue := range overviewCues {
		if strings.Contains(lower, cue) && plan.Intent == IntentFact {
			plan.Intent = IntentSectionOverview
			plan.FetchK = 24
			break
		}
	}

	// Exact code / clause / numeric identifier lookup.
	if reCodeLike.MatchString(query) {
		if plan.Intent == IntentFact {
			plan.Intent = IntentExactCode
		}
		if plan.FetchK < 24 {
			plan.FetchK = 24
		}
	}

	// Disable destructive LLM reranking override on exhaustive list/table reconstruction
	// when structural expansion already recovers complete target blocks cleanly, or keep selective.
	if plan.NeedFullStructure {
		plan.ShouldRerank = false
	}

	return plan
}

// RetrieveStructuralCandidates executes hybrid search (with fallback for basic VectorStore mocks),
// reconstructs relevant multi-page tables deterministically, expands parent blocks / neighbors,
// and performs optional adaptive reranking without dropping low-scoring table rows.
func RetrieveStructuralCandidates(
	ctx context.Context,
	store domain.VectorStore,
	reranker *Reranker,
	query string,
) ([]domain.SearchResult, RetrievalDiagnostics, error) {
	start := time.Now()
	plan := ClassifyQueryIntent(query)
	diag := RetrievalDiagnostics{Strategy: string(plan.Intent)}

	rawResults, err := store.HybridSearch(ctx, query, plan.FetchK)
	if err != nil {
		return nil, diag, err
	}
	diag.InitialCandidates = len(rawResults)
	for _, r := range rawResults {
		switch r.Channel {
		case "hybrid":
			diag.DenseCandidates++
			diag.LexicalCandidates++
		case "dense":
			diag.DenseCandidates++
		case "lexical":
			diag.LexicalCandidates++
		}
	}
	if len(rawResults) == 0 {
		diag.DurationMs = time.Since(start).Milliseconds()
		return nil, diag, nil
	}

	// Deduplicate raw results stably by document+chunk identity (FIX-14).
	candidates := dedupResultsByIdentity(rawResults)

	// Optional adaptive reranking on non-exhaustive factual queries BEFORE structural expansion
	// so parent/table reconstruction preserves full coherent units rather than chopping rows.
	if plan.ShouldRerank && reranker != nil && len(candidates) > 2 {
		topSlice := candidates
		if len(topSlice) > 12 {
			topSlice = topSlice[:12]
		}
		reranked := reranker.Rerank(ctx, query, topSlice)
		if len(candidates) > len(topSlice) {
			candidates = append(reranked, candidates[len(topSlice):]...)
		} else {
			candidates = reranked
		}
	}

	// Structural expansion requires StructuralVectorStore (no-op gracefully for simple mocks).
	structStore, hasStruct := store.(domain.StructuralVectorStore)
	if hasStruct {
		candidates = expandStructuralResults(ctx, structStore, candidates, plan, &diag)
	}

	diag.DurationMs = time.Since(start).Milliseconds()
	return candidates, diag, nil
}

func expandStructuralResults(
	ctx context.Context,
	store domain.StructuralVectorStore,
	candidates []domain.SearchResult,
	plan QueryPlan,
	diag *RetrievalDiagnostics,
) []domain.SearchResult {
	if len(candidates) == 0 {
		return candidates
	}

	topScore := candidates[0].Score
	seedLimit := 6
	if plan.NeedFullStructure || plan.NeedMultiDocBalance {
		seedLimit = 16
	}
	if seedLimit > len(candidates) {
		seedLimit = len(candidates)
	}

	// When multi-doc balance is requested, pick seeds across distinct relevant DocumentIDs
	// (filtering strictly to documents whose best candidate is within meaningful relevance range).
	seeds := selectExpansionSeeds(candidates, seedLimit, topScore, plan.NeedMultiDocBalance)

	expanded := make([]domain.SearchResult, 0, len(candidates)+16)
	seenKeys := make(map[string]bool, len(candidates)+16)
	reconstructedTables := make(map[string]bool)

	addIfUnique := func(r domain.SearchResult) {
		k := stableResultKey(r.Chunk)
		if seenKeys[k] {
			return
		}
		seenKeys[k] = true
		expanded = append(expanded, r)
	}

	// 1. Expand tables & parent blocks for high-signal structural seeds.
	var parentIDs []string
	parentSeedScores := make(map[string]domain.SearchResult)

	for _, seed := range seeds {
		ch := seed.Chunk
		if ch.TableID != "" && ch.DocumentID != "" {
			tblKey := fmt.Sprintf("%s|%d|%s", ch.DocumentID, ch.DocumentVersion, ch.TableID)
			if reconstructedTables[tblKey] {
				continue
			}
			reconstructedTables[tblKey] = true

			tblChunks, err := store.GetChunksByTableID(ctx, ch.DocumentID, ch.DocumentVersion, ch.TableID)
			if err == nil && len(tblChunks) > 0 {
				reconstructed := ReconstructTableChunks(tblChunks)
				if reconstructed.Text != "" {
					diag.TablesReconstructed++
					addIfUnique(domain.SearchResult{
						Chunk:      reconstructed,
						Score:      seed.Score,
						DenseScore: seed.DenseScore,
						RRFScore:   seed.RRFScore,
						Channel:    "table_reconstructed",
					})
					// Mark member child chunks so we don't duplicate the same table twice.
					for _, mc := range tblChunks {
						seenKeys[stableResultKey(mc)] = true
					}
					continue
				}
			}
		}

		addIfUnique(seed)

		// Collect non-table list/section ParentIDs when NeedFullStructure is active.
		if ch.ParentID != "" && (plan.NeedFullStructure || ch.BlockType == "list") {
			if _, ok := parentSeedScores[ch.ParentID]; !ok {
				parentIDs = append(parentIDs, ch.ParentID)
				parentSeedScores[ch.ParentID] = seed
			}
		}

		// Expand ±1 neighbor chunks for narrative prose within the same section.
		if plan.ExpandNeighbors && ch.BlockType != "table" && ch.DocumentID != "" && ch.ChunkIndex > 0 {
			neighbors, err := store.GetNeighborChunks(ctx, ch.DocumentID, ch.DocumentVersion, ch.ChunkIndex, 1, ch.SectionID)
			if err == nil {
				for _, nb := range neighbors {
					if seenKeys[stableResultKey(nb)] {
						continue
					}
					diag.NeighborsExpanded++
					nbScore := seed.Score * 0.94
					addIfUnique(domain.SearchResult{
						Chunk:   nb,
						Score:   nbScore,
						Channel: "neighbor",
					})
				}
			}
		}
	}

	// Fetch missing parent list/section blocks cleanly.
	if len(parentIDs) > 0 {
		parents, err := store.GetParentBlocksByIDs(ctx, parentIDs)
		if err != nil {
			slog.Warn("Parent block expansion failed", "error", err)
		} else {
			for _, pb := range parents {
				// Avoid replacing concise child chunks with huge 8k+ prose parents unless needed;
				// always expand structured lists or compact sections (<= 5500 chars).
				if pb.BlockType != "list" && len([]rune(pb.Text)) > 5500 {
					continue
				}
				seed := parentSeedScores[pb.ID]
				pbChunk := domain.Chunk{
					ID:              "parent-" + pb.ID,
					DocumentID:      pb.DocumentID,
					DocumentVersion: pb.DocumentVersion,
					DocumentName:    pb.DocumentName,
					Text:            pb.Text,
					PageNumber:      pb.PageStart,
					PageStart:       pb.PageStart,
					PageEnd:         pb.PageEnd,
					SectionID:       pb.SectionID,
					ParentID:        pb.ID,
					TableID:         pb.TableID,
					BlockType:       pb.BlockType,
					HeadingPath:     pb.HeadingPath,
					Language:        string(pb.Language),
					SourceReference: pb.SourceReference,
				}
				if !seenKeys[stableResultKey(pbChunk)] {
					diag.ParentsExpanded++
					addIfUnique(domain.SearchResult{
						Chunk:   pbChunk,
						Score:   seed.Score * 0.98,
						Channel: "parent_block",
					})
				}
			}
		}
	}

	// Append remaining original candidates preserving tail diversity.
	for _, r := range candidates {
		// If this chunk belongs to an already-reconstructed full table, skip duplicate fragment.
		if r.Chunk.TableID != "" && r.Chunk.DocumentID != "" {
			tblKey := fmt.Sprintf("%s|%d|%s", r.Chunk.DocumentID, r.Chunk.DocumentVersion, r.Chunk.TableID)
			if reconstructedTables[tblKey] {
				continue
			}
		}
		addIfUnique(r)
	}

	return expanded
}

func selectExpansionSeeds(candidates []domain.SearchResult, limit int, topScore float32, multiDoc bool) []domain.SearchResult {
	if !multiDoc {
		return candidates[:limit]
	}

	// Group by DocumentID preserving document quality floor (at least 45% of topScore).
	docOrder := []string{}
	byDoc := make(map[string][]domain.SearchResult)
	floor := topScore * 0.45
	for _, c := range candidates {
		if c.Score < floor && len(docOrder) > 0 {
			continue
		}
		key := c.Chunk.DocumentID
		if key == "" {
			key = c.Chunk.DocumentName
		}
		if _, ok := byDoc[key]; !ok {
			docOrder = append(docOrder, key)
		}
		byDoc[key] = append(byDoc[key], c)
	}

	// Round-robin across qualifying documents so no single doc hogs all table expansions.
	var seeds []domain.SearchResult
	for round := 0; len(seeds) < limit; round++ {
		added := false
		for _, docKey := range docOrder {
			list := byDoc[docKey]
			if round < len(list) {
				seeds = append(seeds, list[round])
				added = true
				if len(seeds) >= limit {
					break
				}
			}
		}
		if !added {
			break
		}
	}
	return seeds
}

// ReconstructTableChunks merges sequentially ordered chunks of a single TableID back into
// a complete logical table, stripping duplicated page headers and boundary overlap rows while
// strictly preserving genuine duplicate data rows across distinct table positions.
func ReconstructTableChunks(chunks []domain.Chunk) domain.Chunk {
	if len(chunks) == 0 {
		return domain.Chunk{}
	}
	ordered := make([]domain.Chunk, len(chunks))
	copy(ordered, chunks)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].ChunkIndex != ordered[j].ChunkIndex {
			return ordered[i].ChunkIndex < ordered[j].ChunkIndex
		}
		return ordered[i].ID < ordered[j].ID
	})

	first := ordered[0]
	var linesOut []string
	var headerNorm string
	seenHeader := false
	pageStart := first.PageStart
	pageEnd := first.PageEnd

	for cIdx, ch := range ordered {
		if ch.PageStart > 0 && (pageStart == 0 || ch.PageStart < pageStart) {
			pageStart = ch.PageStart
		}
		if ch.PageEnd > pageEnd {
			pageEnd = ch.PageEnd
		}

		rawLines := strings.Split(strings.ReplaceAll(ch.Text, "\r\n", "\n"), "\n")
		dataLines := make([]string, 0, len(rawLines))
		for lIdx, line := range rawLines {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			norm := strings.Join(strings.Fields(trimmed), " ")
			if cIdx == 0 && !seenHeader {
				linesOut = append(linesOut, line)
				if lIdx == 0 && !reTableSep.MatchString(trimmed) {
					headerNorm = norm
					seenHeader = true
				}
				continue
			}
			// Keep initial separator line on chunk 0 immediately after header.
			if cIdx == 0 && len(linesOut) == 1 && reTableSep.MatchString(trimmed) {
				linesOut = append(linesOut, line)
				continue
			}

			// Strip repeated column header & separator rows across split chunks.
			if seenHeader && norm == headerNorm {
				continue
			}
			if reTableSep.MatchString(trimmed) && cIdx > 0 {
				continue
			}
			dataLines = append(dataLines, line)
		}

		// Strip boundary overlap ONLY (suffix of accumulated data lines == prefix of new dataLines)
		// without deduplicating genuinely repeated rows deeper in the table.
		overlap := 0
		if len(linesOut) > 0 && len(dataLines) > 0 {
			maxCheck := len(linesOut)
			if len(dataLines) < maxCheck {
				maxCheck = len(dataLines)
			}
			if maxCheck > 3 {
				maxCheck = 3
			}
			for k := maxCheck; k >= 1; k-- {
				match := true
				for m := 0; m < k; m++ {
					a := strings.Join(strings.Fields(linesOut[len(linesOut)-k+m]), " ")
					b := strings.Join(strings.Fields(dataLines[m]), " ")
					if a != b {
						match = false
						break
					}
				}
				if match {
					overlap = k
					break
				}
			}
		}
		linesOut = append(linesOut, dataLines[overlap:]...)
	}

	mergedText := strings.Join(linesOut, "\n")
	srcRef := first.SourceReference
	if pageStart > 0 {
		if pageEnd > pageStart {
			srcRef = fmt.Sprintf("pp. %d-%d", pageStart, pageEnd)
		} else {
			srcRef = fmt.Sprintf("p. %d", pageStart)
		}
		if first.HeadingPath != "" {
			srcRef += " | " + first.HeadingPath
		}
	}

	return domain.Chunk{
		ID:              "table-" + first.DocumentID + "-" + first.TableID,
		DocumentID:      first.DocumentID,
		DocumentVersion: first.DocumentVersion,
		DocumentName:    first.DocumentName,
		Text:            mergedText,
		PageNumber:      pageStart,
		PageStart:       pageStart,
		PageEnd:         pageEnd,
		ChunkIndex:      first.ChunkIndex,
		SectionID:       first.SectionID,
		ParentID:        first.ParentID,
		TableID:         first.TableID,
		BlockType:       "table",
		HeadingPath:     first.HeadingPath,
		Language:        first.Language,
		SourceReference: srcRef,
		Metadata:        first.Metadata,
	}
}

func dedupResultsByIdentity(results []domain.SearchResult) []domain.SearchResult {
	seen := make(map[string]int, len(results))
	out := make([]domain.SearchResult, 0, len(results))
	for _, r := range results {
		k := stableResultKey(r.Chunk)
		if idx, ok := seen[k]; ok {
			if r.Score > out[idx].Score {
				out[idx] = r
			}
			continue
		}
		seen[k] = len(out)
		out = append(out, r)
	}
	return out
}

func stableResultKey(ch domain.Chunk) string {
	if ch.ID != "" {
		return fmt.Sprintf("%s|v%d|%s", ch.DocumentID, ch.DocumentVersion, ch.ID)
	}
	return fmt.Sprintf("%s|%s|%d|%s", ch.DocumentID, ch.DocumentName, ch.ChunkIndex, ch.Text)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	cut := maxRunes
	for j := cut; j > (maxRunes*4)/5; j-- {
		if unicode.IsSpace(runes[j]) {
			cut = j
			break
		}
	}
	return strings.TrimSpace(string(runes[:cut])) + "..."
}
