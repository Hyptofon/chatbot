package parser

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestIsPageTextReadable(t *testing.T) {
	if IsPageTextReadable("") {
		t.Fatal("empty text must not be readable")
	}
	if IsPageTextReadable("Short title") {
		t.Fatal("too-short text must not pass readability threshold")
	}
	garbled := strings.Repeat("\uFFFD", 40) + strings.Repeat("a", 40)
	if IsPageTextReadable(garbled) {
		t.Fatal("high replacement-character text must not be readable")
	}
	valid := "Розділ 1. Загальні умови користування системою та технічні вимоги до серверної інфраструктури."
	if !IsPageTextReadable(valid) {
		t.Fatalf("valid Ukrainian text rejected: %q", valid)
	}
}

func TestGroupContiguousPages(t *testing.T) {
	ranges := groupContiguousPages([]int{8, 2, 3, 4, 9, 12})
	if len(ranges) != 3 {
		t.Fatalf("expected 3 contiguous ranges, got %+v", ranges)
	}
	if ranges[0] != (pageRange{2, 4}) || ranges[1] != (pageRange{8, 9}) || ranges[2] != (pageRange{12, 12}) {
		t.Fatalf("unexpected ranges: %+v", ranges)
	}
}

func TestSplitTextByPageMarkers(t *testing.T) {
	raw := "[[PAGE 3]]\nFirst scanned page body\n[[PAGE 4]]\nSecond scanned page body"
	pages := splitTextByPageMarkers(raw, 3, 4)
	if pages[3] != "First scanned page body" {
		t.Fatalf("unexpected page 3: %q", pages[3])
	}
	if pages[4] != "Second scanned page body" {
		t.Fatalf("unexpected page 4: %q", pages[4])
	}
}

func TestValidateExtraction_RejectsEmptyAndFlagsStubs(t *testing.T) {
	if err := ValidateExtraction(&ExtractionReport{Text: "tiny"}); err == nil {
		t.Fatal("expected error for tiny/empty report")
	}
	rep := &ExtractionReport{
		TotalPages:   4,
		CoveredPages: []int{1, 2, 3, 4},
		Text:         "[[PAGE 1]]\nReal table row | 1\nНавчальна дисципліна 5\n",
	}
	if err := ValidateExtraction(rep); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	if len(rep.Warnings) == 0 {
		t.Fatal("expected warning for placeholder pattern")
	}
}

func TestMixedPDFExtractionOnRealAndMalformedInput(t *testing.T) {
	ext := NewPDFExtractor()
	calledRange := false
	ext.SetPDFRangeOCR(func(_ context.Context, _ string, _ []byte, start, end int) (string, error) {
		calledRange = true
		return "[[PAGE 1]]\n" + strings.Repeat("Контент сторінки. ", 8), nil
	})

	// Non-PDF file triggers clean fallback via extractWholePDFViaAIOrOCR rather than crashing.
	tmp := t.TempDir() + "/fake.pdf"
	if err := os.WriteFile(tmp, []byte("not-a-valid-pdf-header"), 0644); err != nil {
		t.Fatal(err)
	}
	out, err := ext.ExtractText(context.Background(), tmp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !calledRange || !strings.Contains(out, "Контент сторінки") {
		t.Fatalf("expected range OCR fallback to be invoked cleanly, got %q", out)
	}
}
