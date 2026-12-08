package parser

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ledongthuc/pdf"
)

// VisionOCRFunc recognizes text from a slice of base64 image data URLs using an LLM Vision model.
type VisionOCRFunc func(ctx context.Context, imageDataURLs []string) (string, error)

// PDFExtractor extracts text from PDF files using a multi-stage strategy:
// 1. Attempt digital text extraction via the pdf library
// 2. Render scanned pages and use configured Vision LLM OCR if available
// 3. Fall back to Tesseract OCR (ukr+eng) when Vision OCR is unavailable or fails
type PDFExtractor struct {
	visionOCR VisionOCRFunc
}

// NewPDFExtractor creates a new PDFExtractor.
func NewPDFExtractor() *PDFExtractor {
	return &PDFExtractor{}
}

// SetVisionOCR attaches an optional Vision LLM callback for scanned PDFs.
func (p *PDFExtractor) SetVisionOCR(fn VisionOCRFunc) {
	p.visionOCR = fn
}

// ExtractText extracts text from a PDF at the given path.
// Returns an error if both digital extraction and OCR fail.
func (p *PDFExtractor) ExtractText(ctx context.Context, path string) (string, error) {
	digitalText, err := extractDigitalText(path)
	if err == nil && len(digitalText) > 100 {
		slog.Debug("Digital text extracted successfully", "path", path)
		return digitalText, nil
	}

	slog.Info("No digital text found, rendering PDF pages for OCR/Vision", "path", path)
	ocrText, err := p.extractTextOCR(ctx, path)
	if err != nil {
		return "", fmt.Errorf("помилка OCR розпізнавання: %w", err)
	}

	if len(ocrText) < 10 {
		return "", fmt.Errorf("неможливо розпізнати текст у PDF (можливо документ порожній або надто поганої якості)")
	}

	return ocrText, nil
}

func extractDigitalText(path string) (string, error) {
	f, r, err := pdf.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	b, err := r.GetPlainText()
	if err != nil {
		return "", err
	}

	buf := new(bytes.Buffer)
	buf.ReadFrom(b)
	return strings.TrimSpace(buf.String()), nil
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
	for _, imgPath := range imagePaths {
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

		fullText.Write(out)
		fullText.WriteString("\n\n")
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
