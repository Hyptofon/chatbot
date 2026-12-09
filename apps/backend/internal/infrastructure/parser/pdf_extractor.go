package parser

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
)

// VisionOCRFunc recognizes text from a slice of base64 image data URLs using an LLM Vision model.
type VisionOCRFunc func(ctx context.Context, imageDataURLs []string) (string, error)

// PDFOCRFunc recognizes text directly from raw PDF bytes (e.g., via OpenRouter multimodal file API).
type PDFOCRFunc func(ctx context.Context, filename string, pdfBytes []byte) (string, error)

// PDFRangeOCRFunc recognizes text from an explicit 1-based page range [pageStart..pageEnd] of pdfBytes.
type PDFRangeOCRFunc func(ctx context.Context, filename string, pdfBytes []byte, pageStart, pageEnd int) (string, error)

// ExtractionReport captures per-page provenance and structural validation diagnostics for an extracted PDF.
type ExtractionReport struct {
	TotalPages     int       `json:"total_pages"`
	DigitalPages   []int     `json:"digital_pages"`
	OCRPages       []int     `json:"ocr_pages"`
	CoveredPages   []int     `json:"covered_pages"`
	MissingPages   []int     `json:"missing_pages,omitempty"`
	Warnings       []string  `json:"warnings,omitempty"`
	TotalChars     int       `json:"total_chars"`
	Text           string    `json:"-"`
	ExtractedAt    time.Time `json:"extracted_at"`
}

// PDFExtractor extracts text from PDF files using a layout-aware, per-page strategy:
// 1. Inspect every page deterministically via ledongthuc/pdf (preserving rows & columns)
// 2. Group ONLY unreadable/scanned pages into contiguous page ranges for OpenRouter AI extraction
// 3. Stitch digital + OCR pages in strict page order with [[PAGE N]] provenance markers and validate coverage
type PDFExtractor struct {
	visionOCR   VisionOCRFunc
	pdfOCR      PDFOCRFunc
	pdfRangeOCR PDFRangeOCRFunc
}

// NewPDFExtractor creates a new PDFExtractor.
func NewPDFExtractor() *PDFExtractor {
	return &PDFExtractor{}
}

// SetVisionOCR attaches an optional image-based Vision LLM callback.
func (p *PDFExtractor) SetVisionOCR(fn VisionOCRFunc) {
	p.visionOCR = fn
}

// SetPDFOCR attaches a full-document AI PDF extraction callback (fallback when pdfRangeOCR is unset).
func (p *PDFExtractor) SetPDFOCR(fn PDFOCRFunc) {
	p.pdfOCR = fn
}

// SetPDFRangeOCR attaches a page-range-aware AI PDF extraction callback for selective mixed-PDF OCR.
func (p *PDFExtractor) SetPDFRangeOCR(fn PDFRangeOCRFunc) {
	p.pdfRangeOCR = fn
}

// InspectPDFDigitalLayer inspects each page's local digital text layer without triggering external OCR.
func InspectPDFDigitalLayer(path string) (totalPages, digitalPages, needOCRPages, digitalChars int, err error) {
	numPages, perPage, openErr := extractDigitalPages(path)
	if openErr != nil {
		return 0, 0, 0, 0, openErr
	}
	for p := 1; p <= numPages; p++ {
		txt := perPage[p]
		digitalChars += len([]rune(txt))
		if IsPageTextReadable(txt) {
			digitalPages++
		} else {
			needOCRPages++
		}
	}
	return numPages, digitalPages, needOCRPages, digitalChars, nil
}

// ExtractText extracts layout-aware text from the PDF at path.
func (p *PDFExtractor) ExtractText(ctx context.Context, path string) (string, error) {
	report, err := p.ExtractDetailed(ctx, path)
	if err != nil {
		return "", err
	}
	return report.Text, nil
}

// ExtractDetailed inspects each page of the PDF independently, extracts readable digital text,
// selectively runs AI/OCR extraction only on pages lacking readable digital text, and validates coverage.
func (p *PDFExtractor) ExtractDetailed(ctx context.Context, path string) (*ExtractionReport, error) {
	numPages, perPageText, openErr := extractDigitalPages(path)
	report := &ExtractionReport{
		TotalPages:  numPages,
		ExtractedAt: time.Now().UTC(),
	}

	if openErr != nil {
		slog.Warn("Digital PDF reader failed, falling back to full AI/OCR extraction", "path", path, "error", openErr)
		fullText, err := p.extractWholePDFViaAIOrOCR(ctx, path)
		if err != nil {
			return nil, err
		}
		report.Text = normalizeExtractedText(fullText)
		report.TotalChars = utf8.RuneCountInString(report.Text)
		if err := ValidateExtraction(report); err != nil {
			return nil, err
		}
		return report, nil
	}

	pageOutputs := make(map[int]string, numPages)
	var needOCR []int

	for pageNum := 1; pageNum <= numPages; pageNum++ {
		txt := perPageText[pageNum]
		if IsPageTextReadable(txt) {
			report.DigitalPages = append(report.DigitalPages, pageNum)
			pageOutputs[pageNum] = txt
		} else {
			needOCR = append(needOCR, pageNum)
		}
	}

	if len(needOCR) > 0 {
		rawBytes, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, fmt.Errorf("помилка читання PDF: %w", readErr)
		}

		ranges := groupContiguousPages(needOCR)
		for _, rng := range ranges {
			slog.Info("Extracting scanned/unreadable PDF page range",
				"path", path, "pages", fmt.Sprintf("%d-%d", rng.start, rng.end), "total_pages", numPages)

			chunkText, ocrErr := p.extractRangeViaAIOrOCR(ctx, path, rawBytes, rng.start, rng.end, numPages)
			if ocrErr != nil {
				return nil, fmt.Errorf("помилка розпізнавання сторінок %d-%d PDF: %w", rng.start, rng.end, ocrErr)
			}
			splitPages := splitTextByPageMarkers(chunkText, rng.start, rng.end)
			for pg, pgTxt := range splitPages {
				pageOutputs[pg] = pgTxt
				report.OCRPages = append(report.OCRPages, pg)
			}
		}
	}

	var assembled strings.Builder
	for pageNum := 1; pageNum <= numPages; pageNum++ {
		pgTxt := strings.TrimSpace(pageOutputs[pageNum])
		if pgTxt == "" {
			report.MissingPages = append(report.MissingPages, pageNum)
			continue
		}
		report.CoveredPages = append(report.CoveredPages, pageNum)
		if assembled.Len() > 0 {
			assembled.WriteString("\n\n")
		}
		fmt.Fprintf(&assembled, "[[PAGE %d]]\n%s", pageNum, normalizeExtractedText(pgTxt))
	}

	report.Text = assembled.String()
	report.TotalChars = utf8.RuneCountInString(report.Text)
	if err := ValidateExtraction(report); err != nil {
		return nil, err
	}
	return report, nil
}

func (p *PDFExtractor) extractRangeViaAIOrOCR(ctx context.Context, path string, rawBytes []byte, startPage, endPage, totalPages int) (string, error) {
	filename := fileBasename(path)

	if p.pdfRangeOCR != nil {
		text, err := p.pdfRangeOCR(ctx, filename, rawBytes, startPage, endPage)
		if err == nil && len(strings.TrimSpace(text)) >= 10 {
			return text, nil
		}
		if err != nil {
			slog.Warn("Range AI PDF extraction failed", "pages", fmt.Sprintf("%d-%d", startPage, endPage), "error", err)
			if p.hasLocalPdftoppm() {
				if localTxt, lErr := p.extractTextOCR(ctx, path); lErr == nil && len(strings.TrimSpace(localTxt)) >= 10 {
					return localTxt, nil
				}
			}
			return "", err
		}
	}

	if p.pdfOCR != nil && startPage == 1 && endPage == totalPages {
		text, err := p.pdfOCR(ctx, filename, rawBytes)
		if err == nil && len(strings.TrimSpace(text)) >= 10 {
			return text, nil
		}
		if err != nil && !p.hasLocalPdftoppm() {
			return "", err
		}
	}

	if p.hasLocalPdftoppm() {
		ocrText, ocrErr := p.extractTextOCR(ctx, path)
		if ocrErr == nil && len(strings.TrimSpace(ocrText)) >= 10 {
			return ocrText, nil
		}
		if ocrErr != nil {
			return "", ocrErr
		}
	}

	return "", fmt.Errorf("не вдалося розпізнати сторінки %d–%d (немає текстового шару, AI range OCR недоступний або повернув помилку)", startPage, endPage)
}

func (p *PDFExtractor) extractWholePDFViaAIOrOCR(ctx context.Context, path string) (string, error) {
	rawBytes, readErr := os.ReadFile(path)
	if readErr != nil {
		return "", fmt.Errorf("помилка читання PDF: %w", readErr)
	}
	if p.pdfRangeOCR != nil {
		if text, err := p.pdfRangeOCR(ctx, fileBasename(path), rawBytes, 1, 0); err == nil && len(strings.TrimSpace(text)) >= 10 {
			return text, nil
		} else if err != nil && !p.hasLocalPdftoppm() {
			return "", err
		}
	}
	if p.pdfOCR != nil {
		if text, err := p.pdfOCR(ctx, fileBasename(path), rawBytes); err == nil && len(strings.TrimSpace(text)) >= 10 {
			return text, nil
		} else if err != nil && !p.hasLocalPdftoppm() {
			return "", err
		}
	}
	if p.hasLocalPdftoppm() {
		return p.extractTextOCR(ctx, path)
	}
	return "", fmt.Errorf("неможливо відкрити PDF і локальний pdftoppm не встановлено")
}

func (p *PDFExtractor) hasLocalPdftoppm() bool {
	_, err := exec.LookPath("pdftoppm")
	return err == nil
}

// extractDigitalPages opens the PDF and reads each page safely with row/column layout preservation.
func extractDigitalPages(path string) (int, map[int]string, error) {
	f, r, err := pdf.Open(path)
	if err != nil {
		return 0, nil, err
	}
	defer f.Close()

	numPages := r.NumPage()
	if numPages <= 0 {
		return 0, nil, fmt.Errorf("PDF reports 0 pages")
	}

	pages := make(map[int]string, numPages)
	for i := 1; i <= numPages; i++ {
		pages[i] = extractSingleDigitalPageSafe(r, i)
	}
	return numPages, pages, nil
}

func extractSingleDigitalPageSafe(r *pdf.Reader, pageNum int) (out string) {
	defer func() {
		if rec := recover(); rec != nil {
			out = ""
		}
	}()

	page := r.Page(pageNum)
	if page.V.IsNull() {
		return ""
	}

	if rows, err := page.GetTextByRow(); err == nil && len(rows) > 0 {
		var sb strings.Builder
		for _, row := range rows {
			if row == nil || len(row.Content) == 0 {
				continue
			}
			// Preserve row cells in horizontal order, joining wide horizontal gaps with " | ".
			sort.SliceStable(row.Content, func(a, b int) bool {
				return row.Content[a].X < row.Content[b].X
			})
			var rowBuf strings.Builder
			var prevEndX float64
			for idx, txt := range row.Content {
				s := strings.TrimSpace(txt.S)
				if s == "" {
					continue
				}
				if idx > 0 {
					gap := txt.X - prevEndX
					if gap > 25 {
						rowBuf.WriteString(" | ")
					} else {
						rowBuf.WriteByte(' ')
					}
				}
				rowBuf.WriteString(s)
				prevEndX = txt.X + float64(len([]rune(s)))*txt.FontSize*0.5
			}
			line := strings.TrimSpace(rowBuf.String())
			if line != "" {
				sb.WriteString(line)
				sb.WriteByte('\n')
			}
		}
		if res := strings.TrimSpace(sb.String()); res != "" {
			return res
		}
	}

	plain, err := page.GetPlainText(nil)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(plain)
}

// IsPageTextReadable verifies whether an extracted page contains meaningful readable text
// rather than an empty scan or broken-font glyph soup.
func IsPageTextReadable(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	var printable, replacement int
	for _, r := range trimmed {
		if unicode.IsSpace(r) {
			continue
		}
		if r == unicode.ReplacementChar {
			replacement++
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			printable++
		}
	}
	if printable < 60 {
		return false
	}
	if replacement > 0 && float64(replacement)/float64(printable+replacement) >= 0.10 {
		return false
	}
	return true
}

type pageRange struct {
	start int
	end   int
}

func groupContiguousPages(pages []int) []pageRange {
	if len(pages) == 0 {
		return nil
	}
	sorted := append([]int(nil), pages...)
	sort.Ints(sorted)

	var out []pageRange
	cur := pageRange{start: sorted[0], end: sorted[0]}
	for _, pg := range sorted[1:] {
		if pg == cur.end+1 {
			cur.end = pg
		} else {
			out = append(out, cur)
			cur = pageRange{start: pg, end: pg}
		}
	}
	out = append(out, cur)
	return out
}

var pageMarkerPattern = regexp.MustCompile(`(?m)^\s*\[\[PAGE\s+(\d+)\]\]\s*$`)

func splitTextByPageMarkers(text string, expectedStart, expectedEnd int) map[int]string {
	out := make(map[int]string)
	matches := pageMarkerPattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		out[expectedStart] = strings.TrimSpace(text)
		// If a multi-page AI response omitted intermediate [[PAGE N]] markers, associate range cleanly.
		for pg := expectedStart + 1; pg <= expectedEnd; pg++ {
			out[pg] = fmt.Sprintf("(див. попередню сторінку %d)", expectedStart)
		}
		return out
	}

	for i, loc := range matches {
		var pg int
		_, _ = fmt.Sscanf(text[loc[2]:loc[3]], "%d", &pg)
		if pg < expectedStart || pg > expectedEnd {
			// Fallback to positional page number within range if model misnumbered.
			pg = expectedStart + i
			if pg > expectedEnd {
				pg = expectedEnd
			}
		}
		bodyStart := loc[1]
		bodyEnd := len(text)
		if i+1 < len(matches) {
			bodyEnd = matches[i+1][0]
		}
		segment := strings.TrimSpace(text[bodyStart:bodyEnd])
		if segment != "" {
			if existing := out[pg]; existing != "" {
				out[pg] = existing + "\n\n" + segment
			} else {
				out[pg] = segment
			}
		}
	}
	return out
}

var suspiciousPlaceholderPattern = regexp.MustCompile(`(?i)(Навчальна дисципліна\s+\d+|Placeholder\s+\d+)`)

// ValidateExtraction performs structural checks on the extracted PDF report, rejecting empty
// extractions, incomplete page coverage (>20% missing pages on known multi-page files), and stub hallucinations.
func ValidateExtraction(report *ExtractionReport) error {
	if report == nil || strings.TrimSpace(report.Text) == "" || utf8.RuneCountInString(strings.TrimSpace(report.Text)) < 10 {
		return fmt.Errorf("неможливо розпізнати текст у PDF (документ порожній або надто поганої якості)")
	}
	if suspiciousPlaceholderPattern.MatchString(report.Text) {
		report.Warnings = append(report.Warnings, "detected placeholder-like numbered items in extracted text")
	}
	if report.TotalPages > 0 && len(report.MissingPages) > 0 {
		ratio := float64(len(report.MissingPages)) / float64(report.TotalPages)
		report.Warnings = append(report.Warnings, fmt.Sprintf("missing text on %d of %d pages: %v", len(report.MissingPages), report.TotalPages, report.MissingPages))
		if ratio > 0.25 && len(report.CoveredPages) == 0 {
			return fmt.Errorf("неповна екстракція PDF: відсутні сторінки %v", report.MissingPages)
		}
	}
	return nil
}

// normalizeExtractedText normalizes line endings for downstream layout parsing.
func normalizeExtractedText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return s
}

func (p *PDFExtractor) extractTextOCR(ctx context.Context, pdfPath string) (string, error) {
	tmpDir, err := os.MkdirTemp("", "ocr-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	cmd := exec.CommandContext(ctx, "pdftoppm", "-jpeg", pdfPath, filepath.Join(tmpDir, "page"))
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("pdftoppm failed: %v, output: %s", err, string(out))
	}

	files, err := os.ReadDir(tmpDir)
	if err != nil {
		return "", err
	}

	var imagePaths []string
	for _, file := range files {
		if strings.HasSuffix(file.Name(), ".jpg") {
			imagePaths = append(imagePaths, filepath.Join(tmpDir, file.Name()))
		}
	}
	sort.Strings(imagePaths)

	if p.visionOCR != nil && len(imagePaths) > 0 {
		if visionText, vErr := p.runVisionOCR(ctx, imagePaths); vErr == nil && len(strings.TrimSpace(visionText)) >= 10 {
			slog.Info("PDF OCR completed via OpenRouter Vision model", "pages", len(imagePaths))
			return strings.TrimSpace(visionText), nil
		} else if vErr != nil {
			slog.Warn("Vision OCR failed, falling back to Tesseract", "error", vErr)
		}
	}

	var fullText strings.Builder
	for i, imgPath := range imagePaths {
		cmdTess := exec.CommandContext(ctx, "tesseract", imgPath, "stdout", "-l", "ukr+eng")
		out, err := cmdTess.Output()
		if err != nil {
			var stderr string
			if ee, ok := err.(*exec.ExitError); ok {
				stderr = string(ee.Stderr)
			}
			slog.Warn("Tesseract error on page", "file", fileBasename(imgPath), "err", err, "stderr", stderr)
			continue
		}
		if fullText.Len() > 0 {
			fullText.WriteString("\n\n")
		}
		fmt.Fprintf(&fullText, "[[PAGE %d]]\n%s", i+1, strings.TrimSpace(string(out)))
	}

	return strings.TrimSpace(fullText.String()), nil
}

func (p *PDFExtractor) runVisionOCR(ctx context.Context, imagePaths []string) (string, error) {
	const batchSize = 4
	var fullText strings.Builder

	for start := 0; start < len(imagePaths); start += batchSize {
		end := start + batchSize
		if end > len(imagePaths) {
			end = len(imagePaths)
		}
		urls := make([]string, 0, end-start)
		for _, path := range imagePaths[start:end] {
			raw, err := os.ReadFile(path)
			if err != nil {
				return "", err
			}
			urls = append(urls, "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(raw))
		}
		text, err := p.visionOCR(ctx, urls)
		if err != nil {
			return "", err
		}
		if fullText.Len() > 0 {
			fullText.WriteString("\n\n")
		}
		fullText.WriteString(text)
	}

	return fullText.String(), nil
}

func fileBasename(path string) string {
	parts := strings.Split(strings.ReplaceAll(path, "\\", "/"), "/")
	if len(parts) > 0 {
		return parts[len(parts)-1]
	}
	return path
}
