// Package chunker splits extracted document text into overlapping chunks
// suitable for embedding and vector storage. Uses a paragraph-aware strategy
// with configurable target size (~1400 chars) and overlap (~200 chars).
package chunker

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode"

	"university-chatbot/backend/internal/domain"
)

const (
	TargetChunkChars = 1400
	OverlapChars     = 200
	MinChunkChars    = 100
)

// Chunker splits document text into overlapping chunks for vector indexing.
type Chunker struct{}

// NewChunker creates a new Chunker instance.
func NewChunker() *Chunker { return &Chunker{} }

// Chunk splits the given text into overlapping domain.Chunk slices.
// Each chunk gets a deterministic SHA-256-based ID from (documentID + text).
// Chunks smaller than MinChunkChars (100) are discarded.
//
// Params:
//   - documentID: UUID of the parent document
//   - documentName: human-readable filename
//   - docType: one of "rules", "syllabus", "schedule", "faq", "order", "general"
//   - language: "uk" or "en"
//   - text: full extracted text to split
func (c *Chunker) Chunk(documentID, documentName, docType, language, text string) []domain.Chunk {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return r == '\r'
	}), "")
	paragraphs := splitParagraphs(text)
	chunks := buildChunks(paragraphs, TargetChunkChars, OverlapChars)

	result := make([]domain.Chunk, 0, len(chunks))
	for i, chunkText := range chunks {
		chunkText = strings.TrimSpace(chunkText)
		if len(chunkText) < MinChunkChars {
			continue
		}

		hash := sha256.Sum256([]byte(documentID + chunkText))
		id := fmt.Sprintf("%x", hash[:16])

		result = append(result, domain.Chunk{
			ID:           id,
			DocumentID:   documentID,
			DocumentName: documentName,
			Text:         chunkText,
			PageNumber:   i + 1,
			Metadata: map[string]string{
				"doc_type": docType,
				"language": language,
			},
		})
	}
	return result
}

// splitParagraphs splits text on blank lines ("\n\n"), trims whitespace,
// removes empty segments, and subdivides oversized blocks (> TargetChunkChars)
// along line boundaries (preserving markdown table headers across splits).
func splitParagraphs(text string) []string {
	raw := strings.Split(text, "\n\n")
	var out []string
	for _, p := range raw {
		p = strings.TrimFunc(p, unicode.IsSpace)
		if p == "" {
			continue
		}
		if len(p) <= TargetChunkChars {
			out = append(out, p)
			continue
		}
		out = append(out, splitOversizedBlock(p, TargetChunkChars)...)
	}
	return out
}

func splitOversizedBlock(block string, maxSize int) []string {
	lines := strings.Split(block, "\n")
	if len(lines) <= 1 {
		return splitByRunes(block, maxSize)
	}

	var tableHeader string
	if len(lines) >= 2 && strings.HasPrefix(strings.TrimSpace(lines[0]), "|") && strings.Contains(lines[1], "---") {
		tableHeader = lines[0] + "\n" + lines[1]
	}

	var parts []string
	var cur strings.Builder
	for _, line := range lines {
		line = strings.TrimRight(line, " \t")
		if cur.Len()+len(line)+1 > maxSize && cur.Len() > 0 {
			parts = append(parts, strings.TrimSpace(cur.String()))
			cur.Reset()
			if tableHeader != "" && strings.HasPrefix(strings.TrimSpace(line), "|") {
				cur.WriteString(tableHeader)
			}
		}
		if cur.Len() > 0 {
			cur.WriteByte('\n')
		}
		cur.WriteString(line)
	}
	if cur.Len() > 0 {
		parts = append(parts, strings.TrimSpace(cur.String()))
	}
	return parts
}

func splitByRunes(s string, maxSize int) []string {
	runes := []rune(s)
	if len(runes) <= maxSize {
		return []string{s}
	}
	var out []string
	for i := 0; i < len(runes); i += maxSize {
		end := i + maxSize
		if end > len(runes) {
			end = len(runes)
		}
		out = append(out, strings.TrimSpace(string(runes[i:end])))
	}
	return out
}

// buildChunks accumulates paragraphs into chunks up to targetSize bytes,
// prepending an overlap window from the previous chunk cleanly on UTF-8 rune boundaries.
func buildChunks(paragraphs []string, targetSize, overlapSize int) []string {
	var chunks []string
	var current strings.Builder

	flush := func() {
		if current.Len() > 0 {
			chunks = append(chunks, current.String())
		}
	}

	for _, para := range paragraphs {
		if current.Len()+len(para)+2 > targetSize && current.Len() > 0 {
			flush()
			overlapRunes := []rune(current.String())
			overlap := ""
			if len(overlapRunes) > overlapSize {
				overlap = string(overlapRunes[len(overlapRunes)-overlapSize:])
				if idx := strings.Index(overlap, " "); idx >= 0 {
					overlap = overlap[idx+1:]
				}
			} else {
				overlap = string(overlapRunes)
			}
			current.Reset()
			current.WriteString(overlap)
			if current.Len() > 0 {
				current.WriteString("\n\n")
			}
		}

		if current.Len() > 0 {
			current.WriteString("\n\n")
		}
		current.WriteString(para)
	}
	flush()
	return chunks
}
