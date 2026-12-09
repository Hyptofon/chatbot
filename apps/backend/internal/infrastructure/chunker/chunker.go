// Package chunker implements layout-aware, structural, hierarchical, and contextual
// document chunking for universal RAG indexing.
//
// Design highlights:
//   - Tracks true physical page boundaries via `[[PAGE N]]` markers (leaves PageStart=0
//     and PageEnd=0 for unpaginated formats instead of synthesizing fake page numbers).
//   - Parses Document -> Section/Subsection -> Block (table | list | text) hierarchy.
//   - Keeps tables intact at whole-row boundaries, avoids overlap duplication inside table
//     chunks, links multi-page table continuations to the same TableID/ParentBlock, and
//     separates clean source Text from context-enriched RetrievalText (breadcrumbs + columns).
//   - Measures all limits and overlaps in Unicode runes so multi-byte UTF-8 text (e.g.
//     Ukrainian Cyrillic) is never corrupted or miscounted.
//   - Emits collision-free deterministic Chunk IDs incorporating document, version, chunk
//     index, and clean content hash.
package chunker

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"university-chatbot/backend/internal/domain"
)

const (
	// TargetChunkChars is the target child chunk length in Unicode characters.
	// Safe across multilingual embedding models (e.g., BGE-M3 ~8192 token limit) while
	// keeping retrieval granular.
	TargetChunkChars = 1400

	// OverlapChars is the contextual rune overlap between consecutive narrative
	// chunks inside the same logical section.
	OverlapChars = 180

	// MinChunkChars is the threshold below which tiny adjacent prose segments
	// inside the same section may be merged, never discarding standalone sections/tables.
	MinChunkChars = 100

	// maxParentProseRunes caps oversized prose parent blocks so ParentBlock retrieval stays bounded.
	maxParentProseRunes = 8000
)

var (
	rePageMarker      = regexp.MustCompile(`^\[\[PAGE\s+(\d+)\]\]$`)
	reMarkdownHeading = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*$`)
	reNumberedHeading = regexp.MustCompile(`^(\d+(?:\.\d+){0,3}\.?)\s+([^\d].{2,140})$`)
	reRomanHeading    = regexp.MustCompile(`^([IVXLCDM]+\.)\s+(.{3,140})$`)
	reBulletItem      = regexp.MustCompile(`^\s*(?:[-*•▪◦]|(?:\d{1,3}|[a-zA-Zа-яА-ЯіІїЇєЄґҐ])[.)])\s+(.+)$`)
	reTableSep        = regexp.MustCompile(`^\|?\s*:?-{2,}:?\s*(?:\|\s*:?-{2,}:?\s*)+\|?$`)
)

// Chunker splits extracted document text into structural ParentBlocks and child Chunks.
type Chunker struct {
	TargetChunkChars int // Rune target size per child chunk.
	OverlapChars     int // Rune overlap for narrative text within the same section.
	MinChunkChars    int // Minimum rune target when merging small prose fragments.
}

// NewChunker creates a Chunker with balanced structural defaults.
func NewChunker() *Chunker {
	return &Chunker{
		TargetChunkChars: TargetChunkChars,
		OverlapChars:     OverlapChars,
		MinChunkChars:    MinChunkChars,
	}
}

// New creates an alias to NewChunker with balanced structural defaults.
func New() *Chunker {
	return NewChunker()
}

// NewWithConfig creates a Chunker with custom rune thresholds.
func NewWithConfig(target, overlap, min int) *Chunker {
	if target <= 0 {
		target = TargetChunkChars
	}
	if overlap < 0 {
		overlap = OverlapChars
	}
	if min < 0 {
		min = MinChunkChars
	}
	return &Chunker{
		TargetChunkChars: target,
		OverlapChars:     overlap,
		MinChunkChars:    min,
	}
}

// Chunk splits text using default DocumentVersion = 1, returning child chunks with full
// structural metadata and RetrievalText populated.
func (c *Chunker) Chunk(documentID, documentName, docType, lang, text string) []domain.Chunk {
	chunks, _ := c.ChunkStructured(documentID, documentName, 1, docType, lang, text)
	return chunks
}

// ChunkStructured parses text into logical ParentBlocks (sections, full tables, lists)
// and child Chunks linked by ParentID, SectionID, TableID, and real page bounds.
func (c *Chunker) ChunkStructured(
	documentID, docName string,
	version int,
	docType, lang, text string,
) ([]domain.Chunk, []domain.ParentBlock) {
	if version <= 0 {
		version = 1
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	if utf8.RuneCountInString(strings.TrimSpace(normalized)) < 10 {
		return nil, nil
	}

	target := c.TargetChunkChars
	if target <= 0 {
		target = TargetChunkChars
	}
	overlap := c.OverlapChars
	if overlap < 0 {
		overlap = OverlapChars
	}
	if overlap >= target {
		overlap = target / 4
	}

	defaultLang := strings.TrimSpace(lang)
	meta := map[string]string{
		"doc_type": docType,
		"language": defaultLang,
	}

	lines := parsePagedLines(normalized)
	blocks := parseStructuralBlocks(lines)
	if len(blocks) == 0 {
		return nil, nil
	}

	var parentBlocks []domain.ParentBlock
	var chunks []domain.Chunk
	chunkIdx := 0

	for blockIdx, blk := range blocks {
		blockText := strings.TrimSpace(blk.rawText())
		if blockText == "" {
			continue
		}

		lang := defaultLang
		if lang == "" {
			lang = detectTextLanguage(blockText)
		}

		parentID := deterministicHash(documentID, strconv.Itoa(version), "parent", strconv.Itoa(blockIdx+1), blk.tableID, shaHex(blockText))
		srcRef := formatSourceReference(blk.pageStart, blk.pageEnd, blk.headingPath, blockIdx+1)

		parent := domain.ParentBlock{
			ID:              parentID,
			DocumentID:      documentID,
			DocumentVersion: version,
			DocumentName:    docName,
			SectionID:       blk.sectionID,
			TableID:         blk.tableID,
			BlockType:       blk.blockType,
			HeadingPath:     blk.headingPath,
			PageStart:       blk.pageStart,
			PageEnd:         blk.pageEnd,
			OrderIndex:      len(parentBlocks) + 1,
			Text:            blockText,
			Language:        domain.Language(lang),
			SourceReference: srcRef,
		}
		parentBlocks = append(parentBlocks, parent)

		childParts := splitBlockIntoChildParts(blk, target, overlap)
		for _, part := range childParts {
			cleanText := strings.TrimSpace(part.text)
			if cleanText == "" {
				continue
			}
			chunkIdx++
			contentHash := shaHex(cleanText)
			chunkID := deterministicHash(
				documentID,
				strconv.Itoa(version),
				strconv.Itoa(chunkIdx),
				contentHash,
			)

			chunkLang := lang
			if partLang := detectTextLanguage(cleanText); partLang != "" && defaultLang == "" {
				chunkLang = partLang
			}

			retrievalText := buildRetrievalContext(docName, blk.headingPath, blk.tableHeader, cleanText)
			chunkMeta := copyMeta(meta)
			chunkMeta["block_type"] = blk.blockType
			if blk.headingPath != "" {
				chunkMeta["heading_path"] = blk.headingPath
			}
			if blk.tableID != "" {
				chunkMeta["table_id"] = blk.tableID
			}
			if blk.tableHeader != "" {
				chunkMeta["table_header"] = blk.tableHeader
			}
			if part.rowRange != "" {
				chunkMeta["row_range"] = part.rowRange
			}
			chunkMeta["content_hash"] = contentHash
			if chunkLang != "" {
				chunkMeta["language"] = chunkLang
			}

			chunks = append(chunks, domain.Chunk{
				ID:              chunkID,
				DocumentID:      documentID,
				DocumentVersion: version,
				DocumentName:    docName,
				Text:            cleanText,
				RetrievalText:   retrievalText,
				PageNumber:      part.pageStart,
				PageStart:       part.pageStart,
				PageEnd:         part.pageEnd,
				ChunkIndex:      chunkIdx,
				SectionID:       blk.sectionID,
				ParentID:        parentID,
				TableID:         blk.tableID,
				BlockType:       blk.blockType,
				HeadingPath:     blk.headingPath,
				Language:        chunkLang,
				ContentHash:     contentHash,
				SourceReference: formatSourceReference(part.pageStart, part.pageEnd, blk.headingPath, chunkIdx),
				Metadata:        chunkMeta,
			})
		}
	}

	return chunks, parentBlocks
}

type pagedLine struct {
	text string
	page int // 0 if unpaginated
}

func parsePagedLines(text string) []pagedLine {
	rawLines := strings.Split(text, "\n")
	out := make([]pagedLine, 0, len(rawLines))
	currentPage := 0
	for _, raw := range rawLines {
		trimmed := strings.TrimSpace(raw)
		if m := rePageMarker.FindStringSubmatch(trimmed); len(m) == 2 {
			if p, err := strconv.Atoi(m[1]); err == nil && p > 0 {
				currentPage = p
			}
			continue
		}
		out = append(out, pagedLine{
			text: raw,
			page: currentPage,
		})
	}
	return out
}

type headingEntry struct {
	level int
	title string
}

type structuralBlock struct {
	blockType   string // table | list | text
	sectionID   string
	tableID     string
	tableHeader string
	headingPath string
	pageStart   int
	pageEnd     int
	lines       []pagedLine
}

func (b *structuralBlock) rawText() string {
	var sb strings.Builder
	for i, l := range b.lines {
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(strings.TrimRight(l.text, " \t"))
	}
	return sb.String()
}

type childPart struct {
	text      string
	pageStart int
	pageEnd   int
	rowRange  string
}

func parseStructuralBlocks(lines []pagedLine) []structuralBlock {
	var blocks []structuralBlock
	var headings []headingEntry
	currentHeadingPath := ""
	currentSectionID := deterministicHash("section", "root")
	tableSeq := 0

	pushHeading := func(level int, title string) {
		title = strings.TrimSpace(title)
		if title == "" {
			return
		}
		for len(headings) > 0 && headings[len(headings)-1].level >= level {
			headings = headings[:len(headings)-1]
		}
		headings = append(headings, headingEntry{level: level, title: title})
		parts := make([]string, 0, len(headings))
		for _, h := range headings {
			parts = append(parts, h.title)
		}
		currentHeadingPath = strings.Join(parts, " > ")
		currentSectionID = deterministicHash("section", currentHeadingPath)
	}

	i := 0
	for i < len(lines) {
		trimmed := strings.TrimSpace(lines[i].text)
		if trimmed == "" {
			i++
			continue
		}

		// 1. Check structural heading
		if lvl, title, isHead := detectHeading(trimmed); isHead {
			pushHeading(lvl, title)
			// Keep heading line attached as prose opener inside the new section so headings
			// themselves are preserved in source text.
			startIdx := i
			i++
			for i < len(lines) {
				nextTrim := strings.TrimSpace(lines[i].text)
				if nextTrim == "" {
					// Peek past blank lines; stop if next block is a heading, table, or list.
					k := i + 1
					for k < len(lines) && strings.TrimSpace(lines[k].text) == "" {
						k++
					}
					if k >= len(lines) {
						break
					}
					peek := strings.TrimSpace(lines[k].text)
					if _, _, h := detectHeading(peek); h || isTableRowLine(peek) || reBulletItem.MatchString(peek) {
						break
					}
					i++
					continue
				}
				if _, _, h := detectHeading(nextTrim); h || isTableRowLine(nextTrim) || reBulletItem.MatchString(nextTrim) {
					break
				}
				i++
			}
			slice := trimBlankEdges(lines[startIdx:i])
			if len(slice) > 0 {
				blocks = appendTextBlocks(blocks, slice, currentSectionID, currentHeadingPath)
			}
			continue
		}

		// 2. Check table block (can seamlessly absorb continuation pages if columns repeat or continue)
		if isTableRowLine(trimmed) {
			tableLines := []pagedLine{}
			for i < len(lines) {
				curTrim := strings.TrimSpace(lines[i].text)
				if isTableRowLine(curTrim) || reTableSep.MatchString(curTrim) {
					tableLines = append(tableLines, lines[i])
					i++
					continue
				}
				// Allow single blank line ONLY if the immediately following non-blank line
				// is another table row within the same section (e.g. page break gap inside a table).
				if curTrim == "" {
					k := i + 1
					for k < len(lines) && strings.TrimSpace(lines[k].text) == "" {
						k++
					}
					if k < len(lines) && (isTableRowLine(strings.TrimSpace(lines[k].text)) || reTableSep.MatchString(strings.TrimSpace(lines[k].text))) {
						i = k
						continue
					}
				}
				break
			}
			headerSig := extractTableHeader(tableLines)
			tableLines = stripRepeatedPageHeaders(tableLines, headerSig)
			if merged, ok := tryMergeTableContinuation(blocks, tableLines, headerSig, currentSectionID); ok {
				blocks = merged
			} else {
				tableSeq++
				pStart, pEnd := pageBounds(tableLines)
				blocks = append(blocks, structuralBlock{
					blockType:   "table",
					sectionID:   currentSectionID,
					tableID:     deterministicHash("table", currentSectionID, strconv.Itoa(tableSeq), headerSig),
					tableHeader: headerSig,
					headingPath: currentHeadingPath,
					pageStart:   pStart,
					pageEnd:     pEnd,
					lines:       tableLines,
				})
			}
			continue
		}

		// 3. Check list block
		if reBulletItem.MatchString(trimmed) {
			listStart := i
			i++
			for i < len(lines) {
				curTrim := strings.TrimSpace(lines[i].text)
				if curTrim == "" {
					k := i + 1
					for k < len(lines) && strings.TrimSpace(lines[k].text) == "" {
						k++
					}
					if k < len(lines) && reBulletItem.MatchString(strings.TrimSpace(lines[k].text)) {
						i = k
						continue
					}
					break
				}
				if _, _, h := detectHeading(curTrim); h || isTableRowLine(curTrim) {
					break
				}
				i++
			}
			listSlice := trimBlankEdges(lines[listStart:i])
			pStart, pEnd := pageBounds(listSlice)
			blocks = append(blocks, structuralBlock{
				blockType:   "list",
				sectionID:   currentSectionID,
				headingPath: currentHeadingPath,
				pageStart:   pStart,
				pageEnd:     pEnd,
				lines:       listSlice,
			})
			continue
		}

		// 4. Narrative / prose block inside current section
		proseStart := i
		i++
		for i < len(lines) {
			curTrim := strings.TrimSpace(lines[i].text)
			if curTrim != "" {
				if _, _, h := detectHeading(curTrim); h || isTableRowLine(curTrim) || reBulletItem.MatchString(curTrim) {
					break
				}
			}
			i++
		}
		proseSlice := trimBlankEdges(lines[proseStart:i])
		if len(proseSlice) > 0 {
			blocks = appendTextBlocks(blocks, proseSlice, currentSectionID, currentHeadingPath)
		}
	}

	return blocks
}

func appendTextBlocks(blocks []structuralBlock, slice []pagedLine, sectionID, headingPath string) []structuralBlock {
	// Keep consecutive small prose slices within the same section under bounded parent blocks
	// (up to maxParentProseRunes) so ParentBlock retrieval restores full section prose cleanly.
	var acc []pagedLine
	accRunes := 0
	flush := func() {
		trimmed := trimBlankEdges(acc)
		if len(trimmed) == 0 {
			acc = nil
			accRunes = 0
			return
		}
		pStart, pEnd := pageBounds(trimmed)
		blocks = append(blocks, structuralBlock{
			blockType:   "text",
			sectionID:   sectionID,
			headingPath: headingPath,
			pageStart:   pStart,
			pageEnd:     pEnd,
			lines:       trimmed,
		})
		acc = nil
		accRunes = 0
	}

	for _, l := range slice {
		lr := utf8.RuneCountInString(l.text) + 1
		if accRunes > 0 && accRunes+lr > maxParentProseRunes && strings.TrimSpace(l.text) == "" {
			flush()
			continue
		}
		acc = append(acc, l)
		accRunes += lr
	}
	flush()
	return blocks
}

func tryMergeTableContinuation(blocks []structuralBlock, newRows []pagedLine, newHeader, sectionID string) ([]structuralBlock, bool) {
	if len(blocks) == 0 {
		return blocks, false
	}
	last := &blocks[len(blocks)-1]
	if last.blockType != "table" {
		return blocks, false
	}
	// Merge when the immediately previous block was a table in the same section AND either
	// has an identical column header (multi-page table repeating its header row) OR spans
	// adjacent pages with same column count.
	sameSection := last.sectionID == sectionID
	if !sameSection {
		return blocks, false
	}
	lastCols := countPipeColumns(last.lines[0].text)
	newCols := countPipeColumns(newRows[0].text)
	if lastCols < 2 || lastCols != newCols {
		return blocks, false
	}

	headerMatches := newHeader != "" && last.tableHeader != "" && normalizeSpaces(newHeader) == normalizeSpaces(last.tableHeader)
	pNewStart, _ := pageBounds(newRows)
	consecutivePages := last.pageEnd > 0 && pNewStart > 0 && (pNewStart == last.pageEnd || pNewStart == last.pageEnd+1)

	if !headerMatches && !consecutivePages {
		return blocks, false
	}

	// Skip duplicate repeated header row + separator at the start of the continuation page.
	appendRows := newRows
	if headerMatches {
		skip := 1
		if len(appendRows) > 1 && reTableSep.MatchString(strings.TrimSpace(appendRows[1].text)) {
			skip = 2
		}
		if skip < len(appendRows) {
			appendRows = appendRows[skip:]
		} else {
			return blocks, true
		}
	}

	last.lines = append(last.lines, appendRows...)
	_, last.pageEnd = pageBounds(last.lines)
	return blocks, true
}

func splitBlockIntoChildParts(blk structuralBlock, targetRunes, overlapRunes int) []childPart {
	switch blk.blockType {
	case "table":
		return splitTableLines(blk.lines, targetRunes)
	case "list":
		return splitListLines(blk.lines, targetRunes)
	default:
		return splitProseLines(blk.lines, targetRunes, overlapRunes)
	}
}

func splitTableLines(lines []pagedLine, targetRunes int) []childPart {
	if len(lines) == 0 {
		return nil
	}
	// Identify header lines (row 0 + optional markdown separator row 1).
	headerCount := 0
	if len(lines) >= 2 && reTableSep.MatchString(strings.TrimSpace(lines[1].text)) {
		headerCount = 2
	} else if len(lines) >= 1 && isLikelyHeaderRow(lines[0].text) {
		headerCount = 1
	}

	headerText := ""
	headerRunes := 0
	if headerCount > 0 {
		var hb strings.Builder
		for i := 0; i < headerCount; i++ {
			if i > 0 {
				hb.WriteByte('\n')
			}
			hb.WriteString(strings.TrimRight(lines[i].text, " \t"))
		}
		headerText = hb.String()
		headerRunes = utf8.RuneCountInString(headerText)
	}

	dataLines := lines[headerCount:]
	// Degenerate single/header-only table.
	if len(dataLines) == 0 {
		pStart, pEnd := pageBounds(lines)
		return []childPart{{
			text:      joinPagedLines(lines),
			pageStart: pStart,
			pageEnd:   pEnd,
			rowRange:  "0",
		}}
	}

	// Budget remaining after prepending headerText once per child chunk (so every table
	// chunk is self-contained without duplicating data rows!).
	effectiveBudget := targetRunes - headerRunes - 2
	if effectiveBudget < 300 {
		effectiveBudget = 300
	}

	var parts []childPart
	var curRows []pagedLine
	curRunes := 0
	startRowNum := 1

	flush := func(endRowNum int) {
		if len(curRows) == 0 {
			return
		}
		pStart, pEnd := pageBounds(curRows)
		var body strings.Builder
		if headerText != "" {
			body.WriteString(headerText)
			body.WriteByte('\n')
		}
		body.WriteString(joinPagedLines(curRows))
		parts = append(parts, childPart{
			text:      body.String(),
			pageStart: pStart,
			pageEnd:   pEnd,
			rowRange:  fmt.Sprintf("%d-%d", startRowNum, endRowNum),
		})
		curRows = nil
		curRunes = 0
		startRowNum = endRowNum + 1
	}

	for idx, row := range dataLines {
		rowText := strings.TrimRight(row.text, " \t")
		rr := utf8.RuneCountInString(rowText) + 1
		if curRunes > 0 && curRunes+rr > effectiveBudget {
			flush(idx)
		}
		// Even if a single row exceeds targetRunes, keep the row whole rather than corrupting columns.
		curRows = append(curRows, row)
		curRunes += rr
	}
	flush(len(dataLines))
	return parts
}

func splitListLines(lines []pagedLine, targetRunes int) []childPart {
	// Group wrapped continuation lines into whole list items.
	type listItem struct {
		lines []pagedLine
		runes int
	}
	var items []listItem
	for _, l := range lines {
		trimmed := strings.TrimSpace(l.text)
		if trimmed == "" {
			continue
		}
		lr := utf8.RuneCountInString(l.text)
		if reBulletItem.MatchString(trimmed) || len(items) == 0 {
			items = append(items, listItem{lines: []pagedLine{l}, runes: lr})
		} else {
			last := &items[len(items)-1]
			last.lines = append(last.lines, l)
			last.runes += lr + 1
		}
	}

	var parts []childPart
	var cur []pagedLine
	curRunes := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		pStart, pEnd := pageBounds(cur)
		parts = append(parts, childPart{
			text:      joinPagedLines(cur),
			pageStart: pStart,
			pageEnd:   pEnd,
		})
		cur = nil
		curRunes = 0
	}

	for _, item := range items {
		if curRunes > 0 && curRunes+item.runes+1 > targetRunes {
			flush()
		}
		if item.runes > targetRunes {
			flush()
			// Split oversized single list item by sentence/rune without crossing items.
			sub := splitProseLines(item.lines, targetRunes, 0)
			parts = append(parts, sub...)
			continue
		}
		cur = append(cur, item.lines...)
		curRunes += item.runes + 1
	}
	flush()
	return parts
}

func splitProseLines(lines []pagedLine, targetRunes, overlapRunes int) []childPart {
	type paraUnit struct {
		text      string
		runes     int
		pageStart int
		pageEnd   int
	}

	var paras []paraUnit
	var cur []pagedLine
	flushPara := func() {
		trimmed := trimBlankEdges(cur)
		if len(trimmed) == 0 {
			cur = nil
			return
		}
		joined := joinPagedLines(trimmed)
		pStart, pEnd := pageBounds(trimmed)
		for _, piece := range splitOversizedRunes(joined, targetRunes) {
			paras = append(paras, paraUnit{
				text:      piece,
				runes:     utf8.RuneCountInString(piece),
				pageStart: pStart,
				pageEnd:   pEnd,
			})
		}
		cur = nil
	}

	for _, l := range lines {
		if strings.TrimSpace(l.text) == "" {
			flushPara()
			continue
		}
		cur = append(cur, l)
	}
	flushPara()

	if len(paras) == 0 {
		return nil
	}

	var parts []childPart
	var accTexts []string
	var accPages []pagedLine
	accRunes := 0

	flushChunk := func(withOverlap bool) {
		if len(accTexts) == 0 {
			return
		}
		chunkText := strings.Join(accTexts, "\n\n")
		pStart, pEnd := pageBounds(accPages)
		parts = append(parts, childPart{
			text:      chunkText,
			pageStart: pStart,
			pageEnd:   pEnd,
		})
		accTexts = nil
		accPages = nil
		accRunes = 0

		if withOverlap && overlapRunes > 0 {
			ov := extractTailOverlap(chunkText, overlapRunes)
			if ov != "" {
				accTexts = append(accTexts, ov)
				accRunes = utf8.RuneCountInString(ov)
				if pEnd > 0 {
					accPages = append(accPages, pagedLine{page: pEnd})
				}
			}
		}
	}

	for _, p := range paras {
		added := p.runes
		if len(accTexts) > 0 {
			added += 2
		}
		if accRunes > 0 && accRunes+added > targetRunes {
			flushChunk(true)
			// If overlap + incoming para still exceeds targetRunes, clear overlap to obey hard cap.
			if accRunes > 0 && accRunes+2+p.runes > targetRunes {
				accTexts = nil
				accPages = nil
				accRunes = 0
			}
		}
		if len(accTexts) > 0 {
			accRunes += 2
		}
		accTexts = append(accTexts, p.text)
		accRunes += p.runes
		if p.pageStart > 0 {
			accPages = append(accPages, pagedLine{page: p.pageStart})
		}
		if p.pageEnd > 0 && p.pageEnd != p.pageStart {
			accPages = append(accPages, pagedLine{page: p.pageEnd})
		}
	}
	flushChunk(false)
	return parts
}

func splitOversizedRunes(text string, maxRunes int) []string {
	if utf8.RuneCountInString(text) <= maxRunes {
		return []string{text}
	}
	// First split at sentence boundaries (`. `, `! `, `? `).
	sentences := splitSentences(text)
	var out []string
	var cur strings.Builder
	curRunes := 0

	flush := func() {
		if cur.Len() > 0 {
			s := strings.TrimSpace(cur.String())
			if s != "" {
				out = append(out, s)
			}
			cur.Reset()
			curRunes = 0
		}
	}

	for _, sent := range sentences {
		sr := utf8.RuneCountInString(sent)
		if sr > maxRunes {
			flush()
			out = append(out, splitRunesClean(sent, maxRunes)...)
			continue
		}
		sep := 0
		if curRunes > 0 {
			sep = 1
		}
		if curRunes > 0 && curRunes+sep+sr > maxRunes {
			flush()
		}
		if cur.Len() > 0 {
			cur.WriteByte(' ')
			curRunes++
		}
		cur.WriteString(sent)
		curRunes += sr
	}
	flush()
	return out
}

func splitSentences(text string) []string {
	runes := []rune(text)
	var sentences []string
	start := 0
	for i := 0; i < len(runes); i++ {
		if (runes[i] == '.' || runes[i] == '!' || runes[i] == '?' || runes[i] == '\n') && i+1 < len(runes) && unicode.IsSpace(runes[i+1]) {
			seg := strings.TrimSpace(string(runes[start : i+1]))
			if seg != "" {
				sentences = append(sentences, seg)
			}
			start = i + 1
		}
	}
	if start < len(runes) {
		seg := strings.TrimSpace(string(runes[start:]))
		if seg != "" {
			sentences = append(sentences, seg)
		}
	}
	if len(sentences) == 0 && strings.TrimSpace(text) != "" {
		return []string{strings.TrimSpace(text)}
	}
	return sentences
}

func splitRunesClean(s string, maxRunes int) []string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return []string{strings.TrimSpace(s)}
	}
	var out []string
	for i := 0; i < len(runes); {
		end := i + maxRunes
		if end >= len(runes) {
			part := strings.TrimSpace(string(runes[i:]))
			if part != "" {
				out = append(out, part)
			}
			break
		}
		// Snap back to whitespace boundary inside the last 20% of the window if possible.
		minSnap := i + (maxRunes*4)/5
		splitAt := end
		for j := end; j > minSnap; j-- {
			if unicode.IsSpace(runes[j]) {
				splitAt = j
				break
			}
		}
		part := strings.TrimSpace(string(runes[i:splitAt]))
		if part != "" {
			out = append(out, part)
		}
		for splitAt < len(runes) && unicode.IsSpace(runes[splitAt]) {
			splitAt++
		}
		if splitAt <= i {
			splitAt = end
		}
		i = splitAt
	}
	return out
}

func extractTailOverlap(chunkText string, overlapRunes int) string {
	runes := []rune(chunkText)
	if len(runes) <= overlapRunes {
		return strings.TrimSpace(chunkText)
	}
	tail := runes[len(runes)-overlapRunes:]
	// Advance to next word boundary so we don't slice mid-word.
	for idx, r := range tail {
		if unicode.IsSpace(r) {
			trimmed := strings.TrimSpace(string(tail[idx+1:]))
			if trimmed != "" {
				return trimmed
			}
			break
		}
	}
	return strings.TrimSpace(string(tail))
}

func detectHeading(line string) (int, string, bool) {
	if m := reMarkdownHeading.FindStringSubmatch(line); len(m) == 3 {
		return len(m[1]), strings.TrimSpace(m[2]), true
	}
	if strings.Contains(line, "|") {
		return 0, "", false
	}
	if m := reNumberedHeading.FindStringSubmatch(line); len(m) == 3 {
		// Distinguish numbered heading from ordinary numbered list sentences:
		// headings do not end with sentence-final period followed by long body, and are short.
		title := strings.TrimSpace(line)
		runes := utf8.RuneCountInString(title)
		if runes <= 140 && !strings.HasSuffix(title, ";") {
			dots := strings.Count(strings.TrimSuffix(m[1], "."), ".")
			lvl := 1 + dots
			if lvl > 4 {
				lvl = 4
			}
			return lvl, title, true
		}
	}
	if m := reRomanHeading.FindStringSubmatch(line); len(m) == 3 {
		if utf8.RuneCountInString(line) <= 120 {
			return 2, strings.TrimSpace(line), true
		}
	}
	return 0, "", false
}

func isTableRowLine(line string) bool {
	if line == "" {
		return false
	}
	pipes := strings.Count(line, "|")
	if strings.HasPrefix(line, "|") && pipes >= 2 {
		return true
	}
	return pipes >= 2
}

func countPipeColumns(line string) int {
	trimmed := strings.Trim(strings.TrimSpace(line), "|")
	if trimmed == "" {
		return 0
	}
	return strings.Count(trimmed, "|") + 1
}

func isLikelyHeaderRow(line string) bool {
	return countPipeColumns(line) >= 2 && !reTableSep.MatchString(strings.TrimSpace(line))
}

func extractTableHeader(rows []pagedLine) string {
	if len(rows) == 0 {
		return ""
	}
	first := strings.TrimSpace(rows[0].text)
	if reTableSep.MatchString(first) {
		return ""
	}
	return first
}

// stripRepeatedPageHeaders removes repeated table header rows (and their separator line)
// that re-appear at the top of continuation pages inside a multi-page table.
func stripRepeatedPageHeaders(rows []pagedLine, headerSig string) []pagedLine {
	if len(rows) < 2 || headerSig == "" {
		return rows
	}
	normHdr := normalizeSpaces(headerSig)
	out := make([]pagedLine, 0, len(rows))
	out = append(out, rows[0])
	i := 1
	// Keep initial separator row right after header row 0.
	if i < len(rows) && reTableSep.MatchString(strings.TrimSpace(rows[i].text)) {
		out = append(out, rows[i])
		i++
	}
	for i < len(rows) {
		curTrim := strings.TrimSpace(rows[i].text)
		prevPage := out[len(out)-1].page
		pageChanged := rows[i].page > 0 && prevPage > 0 && rows[i].page != prevPage
		nextIsSep := i+1 < len(rows) && reTableSep.MatchString(strings.TrimSpace(rows[i+1].text))
		if normalizeSpaces(curTrim) == normHdr && (pageChanged || nextIsSep) {
			i++
			if i < len(rows) && reTableSep.MatchString(strings.TrimSpace(rows[i].text)) {
				i++
			}
			continue
		}
		out = append(out, rows[i])
		i++
	}
	return out
}

func buildRetrievalContext(docName, headingPath, tableHeader, cleanText string) string {
	var sb strings.Builder
	if docName != "" {
		sb.WriteString("Document: ")
		sb.WriteString(docName)
		sb.WriteByte('\n')
	}
	if headingPath != "" {
		sb.WriteString("Section: ")
		sb.WriteString(headingPath)
		sb.WriteByte('\n')
	}
	if tableHeader != "" && !strings.HasPrefix(cleanText, tableHeader) {
		sb.WriteString("Table Columns: ")
		sb.WriteString(tableHeader)
		sb.WriteByte('\n')
	}
	if sb.Len() > 0 {
		sb.WriteByte('\n')
	}
	sb.WriteString(cleanText)
	return sb.String()
}

func formatSourceReference(pageStart, pageEnd int, headingPath string, fallbackOrdinal int) string {
	var parts []string
	if pageStart > 0 {
		if pageEnd > pageStart {
			parts = append(parts, fmt.Sprintf("pp. %d-%d", pageStart, pageEnd))
		} else {
			parts = append(parts, fmt.Sprintf("p. %d", pageStart))
		}
	} else if fallbackOrdinal > 0 {
		parts = append(parts, fmt.Sprintf("chunk %d", fallbackOrdinal))
	}
	if headingPath != "" {
		parts = append(parts, headingPath)
	}
	return strings.Join(parts, " | ")
}

func pageBounds(lines []pagedLine) (int, int) {
	minP, maxP := 0, 0
	for _, l := range lines {
		if l.page <= 0 {
			continue
		}
		if minP == 0 || l.page < minP {
			minP = l.page
		}
		if l.page > maxP {
			maxP = l.page
		}
	}
	return minP, maxP
}

func trimBlankEdges(lines []pagedLine) []pagedLine {
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start].text) == "" {
		start++
	}
	end := len(lines)
	for end > start && strings.TrimSpace(lines[end-1].text) == "" {
		end--
	}
	if start >= end {
		return nil
	}
	return lines[start:end]
}

func joinPagedLines(lines []pagedLine) string {
	var sb strings.Builder
	for i, l := range lines {
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(strings.TrimRight(l.text, " \t"))
	}
	return sb.String()
}

func normalizeSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func detectTextLanguage(s string) string {
	var cyr, lat int
	for _, r := range s {
		switch {
		case (r >= 'А' && r <= 'я') || r == 'І' || r == 'і' || r == 'Ї' || r == 'ї' || r == 'Є' || r == 'є' || r == 'Ґ' || r == 'ґ':
			cyr++
		case (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z'):
			lat++
		}
	}
	if cyr == 0 && lat == 0 {
		return ""
	}
	if cyr >= lat {
		return string(domain.LangUk)
	}
	return string(domain.LangEn)
}

func copyMeta(meta map[string]string) map[string]string {
	out := make(map[string]string, len(meta)+4)
	for k, v := range meta {
		out[k] = v
	}
	return out
}

func shaHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func deterministicHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:16])
}
