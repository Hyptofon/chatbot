package postgres

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"university-chatbot/backend/internal/domain"
)

// universalStopwords holds grammatical function words in Ukrainian and English
// (never domain-specific terms) that add noise to OR-combined FTS queries.
var universalStopwords = map[string]bool{
	// Ukrainian grammatical words
	"які": true, "який": true, "яка": true, "яке": true, "яких": true, "яким": true,
	"для": true, "про": true, "при": true, "або": true, "чи": true, "але": true,
	"що": true, "щодо": true, "це": true, "цих": true, "цієї": true, "цього": true,
	"де": true, "коли": true, "як": true, "куди": true, "звідки": true, "чому": true,
	"під": true, "над": true, "між": true, "без": true, "через": true, "після": true,
	"до": true, "від": true, "із": true, "зі": true, "на": true, "за": true, "по": true,
	"та": true, "не": true, "ні": true, "так": true, "ще": true, "вже": true, "тут": true,
	"там": true, "туди": true, "бути": true, "є": true, "був": true, "була": true, "було": true,
	"були": true, "буде": true, "будуть": true, "можна": true, "треба": true, "потрібно": true,
	"саме": true, "якісь": true, "кожній": true, "кожної": true, "кожного": true, "кожний": true,
	"всі": true, "усі": true, "всіх": true, "усіх": true, "доступні": true, "доступних": true,
	"наявні": true, "розкажи": true, "скажи": true, "покажи": true, "назви": true, "перелічи": true,
	// English grammatical words
	"the": true, "and": true, "for": true, "are": true, "was": true, "were": true,
	"what": true, "which": true, "who": true, "whom": true, "where": true, "when": true,
	"why": true, "how": true, "this": true, "that": true, "these": true, "those": true,
	"with": true, "from": true, "into": true, "about": true, "between": true, "after": true,
	"before": true, "all": true, "each": true, "every": true, "any": true, "some": true,
	"tell": true, "show": true, "give": true, "list": true, "available": true, "can": true,
	"could": true, "would": true, "should": true, "does": true, "have": true, "has": true,
}

// BuildPostgresTSQuery converts a natural-language user query into a safe PostgreSQL
// 'simple' tsquery string combining exact terms, numeric/alphanumeric codes, and
// algorithmic prefix stems (:*) so Ukrainian and English inflections match reliably.
func BuildPostgresTSQuery(query string) string {
	rawTokens := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		// Keep letters, digits, and internal dots/hyphens only temporarily to detect dotted codes.
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '-'
	})

	seen := make(map[string]bool)
	var clauses []string

	addClause := func(clause string) {
		if clause != "" && !seen[clause] && len(clauses) < 16 {
			seen[clause] = true
			clauses = append(clauses, clause)
		}
	}

	for _, raw := range rawTokens {
		// Clean leading/trailing punctuation.
		clean := strings.Trim(raw, ".-")
		if clean == "" {
			continue
		}

		// Dotted/hyphenated codes (e.g. "05.265", "iso-9001"): split subparts into adjacent/AND sub-clause.
		if strings.ContainsAny(clean, ".-") {
			sub := strings.FieldsFunc(clean, func(r rune) bool {
				return !unicode.IsLetter(r) && !unicode.IsDigit(r)
			})
			var validSub []string
			for _, s := range sub {
				if sanitizeTSToken(s) != "" {
					validSub = append(validSub, sanitizeTSToken(s))
				}
			}
			if len(validSub) >= 2 {
				addClause("(" + strings.Join(validSub, " & ") + ")")
				continue
			} else if len(validSub) == 1 {
				clean = validSub[0]
			} else {
				continue
			}
		}

		token := sanitizeTSToken(clean)
		if token == "" {
			continue
		}
		if universalStopwords[token] {
			continue
		}

		runeLen := utf8.RuneCountInString(token)
		hasDigit := strings.ContainsFunc(token, unicode.IsDigit)

		// Short 1-char non-code words carry too much ambiguity unless numeric/code (e.g. F3, 5).
		if runeLen < 2 && !hasDigit {
			continue
		}
		if hasDigit || runeLen < 5 {
			addClause(token)
			continue
		}

		// Algorithmic prefix matching (no domain dictionaries): strips 1-2 suffix runes
		// on longer words so Slavic & English inflections match PostgreSQL 'simple' lexemes.
		runes := []rune(token)
		cut := 1
		if len(runes) >= 7 {
			cut = 2
		}
		stem := string(runes[:len(runes)-cut])
		if utf8.RuneCountInString(stem) >= 4 && stem != token {
			addClause(fmt.Sprintf("(%s | %s:*)", token, stem))
		} else {
			addClause(fmt.Sprintf("%s:*", token))
		}
	}

	return strings.Join(clauses, " | ")
}

func sanitizeTSToken(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			sb.WriteRune(unicode.ToLower(r))
		}
	}
	return sb.String()
}

// FuseRRF merges dense semantic and lexical PostgreSQL FTS search results using
// Reciprocal Rank Fusion:
//
//	RRF(d) = denseWeight / (k + rank_dense(d)) + lexWeight / (k + rank_lex(d))
//
// Each result preserves its raw DenseScore and LexicalScore alongside RRFScore and
// channel provenance ("hybrid", "dense", or "lexical"), avoiding arbitrary score scale mixing.
func FuseRRF(
	dense []domain.SearchResult,
	lexical []domain.SearchResult,
	k int,
	denseWeight, lexWeight float64,
	topK int,
) []domain.SearchResult {
	if k <= 0 {
		k = 60
	}
	if denseWeight <= 0 {
		denseWeight = 1.0
	}
	if lexWeight < 0 {
		lexWeight = 0
	}

	type acc struct {
		result   domain.SearchResult
		inDense  bool
		inLex    bool
		rrfScore float64
	}

	merged := make(map[string]*acc, len(dense)+len(lexical))

	for rank, res := range dense {
		r := float64(rank + 1)
		contrib := denseWeight / (float64(k) + r)
		item, ok := merged[res.Chunk.ID]
		if !ok {
			cp := res
			cp.DenseScore = res.Score
			item = &acc{result: cp}
			merged[res.Chunk.ID] = item
		} else if res.Score > item.result.DenseScore {
			item.result.DenseScore = res.Score
		}
		if !item.inDense {
			item.inDense = true
			item.rrfScore += contrib
		}
	}

	for rank, res := range lexical {
		r := float64(rank + 1)
		contrib := lexWeight / (float64(k) + r)
		item, ok := merged[res.Chunk.ID]
		if !ok {
			cp := res
			cp.LexicalScore = res.Score
			cp.DenseScore = 0
			item = &acc{result: cp}
			merged[res.Chunk.ID] = item
		} else if res.Score > item.result.LexicalScore {
			item.result.LexicalScore = res.Score
		}
		if !item.inLex {
			item.inLex = true
			item.rrfScore += contrib
		}
	}

	maxPossibleRRF := (denseWeight + lexWeight) / float64(k+1)
	if maxPossibleRRF <= 0 {
		maxPossibleRRF = 1.0
	}

	out := make([]domain.SearchResult, 0, len(merged))
	for _, item := range merged {
		res := item.result
		res.RRFScore = float32(item.rrfScore)
		norm := item.rrfScore / maxPossibleRRF
		if norm > 1.0 {
			norm = 1.0
		}
		res.Score = float32(norm)
		switch {
		case item.inDense && item.inLex:
			res.Channel = "hybrid"
		case item.inDense:
			res.Channel = "dense"
		default:
			res.Channel = "lexical"
		}
		out = append(out, res)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].RRFScore != out[j].RRFScore {
			return out[i].RRFScore > out[j].RRFScore
		}
		if out[i].DenseScore != out[j].DenseScore {
			return out[i].DenseScore > out[j].DenseScore
		}
		if out[i].Chunk.DocumentID != out[j].Chunk.DocumentID {
			return out[i].Chunk.DocumentID < out[j].Chunk.DocumentID
		}
		if out[i].Chunk.ChunkIndex != out[j].Chunk.ChunkIndex {
			return out[i].Chunk.ChunkIndex < out[j].Chunk.ChunkIndex
		}
		return out[i].Chunk.ID < out[j].Chunk.ID
	})

	if topK > 0 && len(out) > topK {
		out = out[:topK]
	}
	return out
}
