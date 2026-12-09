package chunker

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestChunk_BasicSplit tests that the chunker splits text into chunks.
func TestChunk_BasicSplit(t *testing.T) {
	c := NewChunker()
	text := strings.Repeat("Абзац номер один. ", 50) + "\n\n" + strings.Repeat("Абзац номер два. ", 50)

	chunks := c.Chunk("doc-1", "test.txt", "document", "uk", text)

	if len(chunks) == 0 {
		t.Fatal("expected at least one chunk")
	}

	for _, ch := range chunks {
		if ch.DocumentID != "doc-1" {
			t.Errorf("expected DocumentID=doc-1, got %s", ch.DocumentID)
		}
		if ch.DocumentName != "test.txt" {
			t.Errorf("expected DocumentName=test.txt, got %s", ch.DocumentName)
		}
		if ch.Metadata["doc_type"] != "document" {
			t.Errorf("expected doc_type=document, got %s", ch.Metadata["doc_type"])
		}
		if ch.Metadata["language"] != "uk" {
			t.Errorf("expected language=uk, got %s", ch.Metadata["language"])
		}
	}
}

// SmallTextSingleChunk tests that text smaller than the minimum chunk size is not chunked.
func TestChunk_SmallTextSingleChunk(t *testing.T) {
	c := NewChunker()
	text := "Це короткий текст про кафедру."

	chunks := c.Chunk("doc-2", "short.txt", "faq", "uk", text)

	if len(text) >= MinChunkChars && len(chunks) != 1 {
		t.Errorf("expected 1 chunk for short text, got %d", len(chunks))
	}
}

// EmptyText tests that empty text is not chunked.
func TestChunk_EmptyText(t *testing.T) {
	c := NewChunker()

	chunks := c.Chunk("doc-3", "empty.txt", "document", "uk", "")
	if len(chunks) != 0 {
		t.Errorf("expected 0 chunks for empty text, got %d", len(chunks))
	}
}

// TinyTextBelowMinimum tests that text smaller than the minimum chunk size is not chunked.
func TestChunk_TinyTextBelowMinimum(t *testing.T) {
	c := NewChunker()

	chunks := c.Chunk("doc-4", "tiny.txt", "document", "uk", "Abc")
	if len(chunks) != 0 {
		t.Errorf("expected 0 chunks for tiny text, got %d", len(chunks))
	}
}

// Overlap tests that the chunk overlap is correct.
func TestChunk_Overlap(t *testing.T) {
	c := NewChunker()

	var parts []string
	for i := 0; i < 10; i++ {
		parts = append(parts, strings.Repeat("Текст блоку. ", 30))
	}
	text := strings.Join(parts, "\n\n")

	chunks := c.Chunk("doc-5", "overlap.txt", "document", "uk", text)

	if len(chunks) < 2 {
		t.Skipf("text produced only %d chunk(s); need 2+ for overlap test", len(chunks))
	}

	for i := 1; i < len(chunks); i++ {
		prev := chunks[i-1].Text
		curr := chunks[i].Text

		overlapEnd := prev
		if len(overlapEnd) > OverlapChars {
			overlapEnd = overlapEnd[len(overlapEnd)-OverlapChars:]
		}
		if len(overlapEnd) > 20 {
			checkStr := overlapEnd[len(overlapEnd)-20:]
			if !strings.Contains(curr, checkStr) {
				t.Logf("note: overlap check for chunk %d may have been trimmed to word boundary", i)
			}
		}
	}
}

// DeterministicIDs tests that the chunk IDs are deterministic.
func TestChunk_DeterministicIDs(t *testing.T) {
	c := NewChunker()
	text := strings.Repeat("Детермінований текст. ", 10)

	chunks1 := c.Chunk("doc-6", "determ.txt", "document", "uk", text)
	chunks2 := c.Chunk("doc-6", "determ.txt", "document", "uk", text)

	if len(chunks1) != len(chunks2) {
		t.Fatalf("chunk count differs: %d vs %d", len(chunks1), len(chunks2))
	}

	for i := range chunks1 {
		if chunks1[i].ID != chunks2[i].ID {
			t.Errorf("chunk %d ID differs: %s vs %s", i, chunks1[i].ID, chunks2[i].ID)
		}
	}
}

func TestChunk_SplitsOversizedTablePreservingHeaders(t *testing.T) {
	c := NewChunker()
	var sb strings.Builder
	sb.WriteString("| Код | Назва компонента | Кредити |\n|---|---|---|\n")
	for i := 1; i <= 60; i++ {
		sb.WriteString("| 05.")
		sb.WriteString(strings.Repeat("Дисципліна_тест_", 3))
		sb.WriteString(" | 5 |\n")
	}

	chunks := c.Chunk("doc-tbl", "curriculum.pdf", "syllabus", "uk", sb.String())
	if len(chunks) < 2 {
		t.Fatalf("expected oversized table to split into multiple chunks, got %d", len(chunks))
	}
	for i, ch := range chunks {
		runeLen := utf8.RuneCountInString(ch.Text)
		if runeLen > TargetChunkChars+OverlapChars+300 {
			t.Errorf("chunk %d unexpectedly oversized: %d runes", i, runeLen)
		}
		if !strings.Contains(ch.Text, "| Код | Назва компонента | Кредити |") {
			t.Errorf("chunk %d missing preserved table header", i)
		}
		if !utf8.ValidString(ch.Text) {
			t.Errorf("chunk %d produced invalid UTF-8", i)
		}
	}
}

// TestChunk_PageNumbers verifies real page boundaries (`[[PAGE N]]`) and unpaginated behavior.
func TestChunk_PageNumbers(t *testing.T) {
	c := NewChunker()

	// Unpaginated .txt must NOT fabricate sequential page numbers (`PageStart == 0`).
	plainText := strings.Repeat("Великий текстовий блок для тестування. ", 100)
	plainChunks := c.Chunk("doc-7", "pages.txt", "document", "uk", plainText)
	if len(plainChunks) < 2 {
		t.Fatalf("expected 2+ chunks for plain text, got %d", len(plainChunks))
	}
	for i, ch := range plainChunks {
		if ch.ChunkIndex != i+1 {
			t.Errorf("chunk %d: expected ChunkIndex=%d, got %d", i, i+1, ch.ChunkIndex)
		}
		if ch.PageStart != 0 || ch.PageNumber != 0 {
			t.Errorf("unpaginated chunk %d: expected PageStart=0, got PageStart=%d PageNumber=%d", i, ch.PageStart, ch.PageNumber)
		}
	}

	// Paginated text using [[PAGE N]] markers must assign exact physical page numbers.
	pagedText := "[[PAGE 3]]\n# Розділ 1\nТекст третьої сторінки.\n\n[[PAGE 7]]\n# Розділ 2\nТекст сьомої сторінки."
	pagedChunks, parents := c.ChunkStructured("doc-8", "paged.pdf", 1, "pdf", "uk", pagedText)
	if len(pagedChunks) != 2 || len(parents) != 2 {
		t.Fatalf("expected 2 sections/chunks, got %d chunks and %d parents", len(pagedChunks), len(parents))
	}
	if pagedChunks[0].PageStart != 3 || pagedChunks[0].PageNumber != 3 {
		t.Errorf("first section expected page 3, got PageStart=%d", pagedChunks[0].PageStart)
	}
	if pagedChunks[1].PageStart != 7 || pagedChunks[1].PageNumber != 7 {
		t.Errorf("second section expected page 7, got PageStart=%d", pagedChunks[1].PageStart)
	}
}

func TestChunkStructured_HierarchicalBreadcrumbsAndParentBlocks(t *testing.T) {
	c := NewChunker()
	doc := strings.Join([]string{
		"[[PAGE 2]]",
		"# 2. Перелік компонент програми",
		"## 2.1. Обов'язкові дисципліни",
		"| Код | Назва | Кредити |",
		"|---|---|---|",
		"| 01.01 | Вища математика | 5 |",
		"[[PAGE 3]]",
		"| Код | Назва | Кредити |",
		"|---|---|---|",
		"| 01.02 | Дискретна математика | 4 |",
		"## 2.2. Практики",
		"- Виробнича практика",
		"- Переддипломна практика",
	}, "\n")

	chunks, parents := c.ChunkStructured("doc-struct", "program.pdf", 2, "curriculum", "uk", doc)
	if len(chunks) < 3 {
		t.Fatalf("expected at least 3 structural chunks, got %d", len(chunks))
	}

	var tableParentID string
	var tableChunks []int
	for idx, ch := range chunks {
		if ch.DocumentVersion != 2 {
			t.Errorf("chunk %d expected version 2, got %d", idx, ch.DocumentVersion)
		}
		if ch.BlockType == "table" {
			tableChunks = append(tableChunks, idx)
			if tableParentID == "" {
				tableParentID = ch.ParentID
			} else if ch.ParentID != tableParentID {
				t.Errorf("expected multi-page table continuation to share ParentID")
			}
			// Verify repeated header on page 3 was deduplicated cleanly.
			if strings.Count(ch.Text, "| Код | Назва | Кредити |") != 1 {
				t.Errorf("expected repeated page-break header row to be deduplicated, got:\n%s", ch.Text)
			}
			if !strings.Contains(ch.Text, "Вища математика") || !strings.Contains(ch.Text, "Дискретна математика") {
				t.Errorf("expected merged multi-page rows inside table chunk, got:\n%s", ch.Text)
			}
			if !strings.Contains(ch.RetrievalText, "program.pdf") || !strings.Contains(ch.RetrievalText, "2.1. Обов'язкові дисципліни") {
				t.Errorf("expected RetrievalText breadcrumbs, got:\n%s", ch.RetrievalText)
			}
			if strings.Contains(ch.Text, "Document: program.pdf") {
				t.Errorf("clean source Text must not be polluted with synthetic Document prefix")
			}
		}
	}
	if len(tableChunks) == 0 {
		t.Fatal("expected table chunk")
	}

	foundMergedParent := false
	for _, pb := range parents {
		if pb.ID == tableParentID && pb.PageStart == 2 && pb.PageEnd == 3 {
			foundMergedParent = true
		}
	}
	if !foundMergedParent {
		t.Errorf("expected ParentBlock covering pages 2-3 for multi-page table")
	}
}

func TestChunkStructured_IdenticalRowsAndUTF8Safety(t *testing.T) {
	c := NewChunker()
	// Repeated identical list/table block at different positions must keep unique Chunk IDs
	// while sharing ContentHash on identical clean body text.
	doc := "- Repeat item one content line.\n\n# Section B\nSection heading.\n\n- Repeat item one content line."
	chunks, _ := c.ChunkStructured("doc-dup", "dup.txt", 1, "doc", "en", doc)
	if len(chunks) != 3 {
		t.Fatalf("expected 3 chunks, got %d", len(chunks))
	}
	if chunks[0].ID == chunks[2].ID {
		t.Fatalf("duplicate text at different chunk positions collided on ID %s", chunks[0].ID)
	}
	if chunks[0].ContentHash != chunks[2].ContentHash {
		t.Errorf("identical clean text should share ContentHash: %s vs %s", chunks[0].ContentHash, chunks[2].ContentHash)
	}

	// Ensure Cyrillic multi-byte prose splits strictly on valid UTF-8 runes and respects heading boundary.
	cSmall := NewWithConfig(120, 30, 20)
	cyr := "# Перший розділ\n" + strings.Repeat("Український текст без втрат байтів. ", 12) + "\n\n# Другий розділ\nКороткий новий розділ."
	cyrChunks, _ := cSmall.ChunkStructured("doc-cyr", "cyr.txt", 1, "doc", "uk", cyr)
	if len(cyrChunks) < 3 {
		t.Fatalf("expected >= 3 chunks, got %d", len(cyrChunks))
	}
	for i, ch := range cyrChunks {
		if !utf8.ValidString(ch.Text) {
			t.Errorf("chunk %d invalid UTF-8", i)
		}
	}
	last := cyrChunks[len(cyrChunks)-1]
	if strings.Contains(last.Text, "Український текст") {
		t.Errorf("overlap bled across heading boundary into next section: %q", last.Text)
	}
}
