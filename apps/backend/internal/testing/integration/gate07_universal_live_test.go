//go:build integration

package integration_test

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"university-chatbot/backend/internal/application/features/chat/queries"
	"university-chatbot/backend/internal/domain"
	"university-chatbot/backend/internal/infrastructure/chunker"
	"university-chatbot/backend/internal/infrastructure/openrouter"
	"university-chatbot/backend/internal/infrastructure/parser"
	"university-chatbot/backend/internal/infrastructure/postgres"
)

func buildMinimalDOCX(t *testing.T, paragraphs []string) string {
	t.Helper()
	tmpPath := filepath.Join(t.TempDir(), "contract_sla.docx")
	f, err := os.Create(tmpPath)
	if err != nil {
		t.Fatalf("create docx: %v", err)
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatalf("zip create word/document.xml: %v", err)
	}
	var xml strings.Builder
	xml.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	xml.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)
	for _, p := range paragraphs {
		xml.WriteString(`<w:p><w:r><w:t>`)
		xml.WriteString(p)
		xml.WriteString(`</w:t></w:r></w:p>`)
	}
	xml.WriteString(`</w:body></w:document>`)
	_, _ = w.Write([]byte(xml.String()))
	_ = zw.Close()
	return tmpPath
}

func buildMinimalDigitalPDF(t *testing.T, pageTexts []string) string {
	t.Helper()
	// Minimal deterministic ASCII PDF 1.4 with one object stream per page (readable by pdf.Open).
	tmpPath := filepath.Join(t.TempDir(), "digital_policy.pdf")
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")

	offsets := []int{0}
	addObj := func(num int, body string) {
		offsets = append(offsets, buf.Len())
		buf.WriteString(fmt.Sprintf("%d 0 obj\n%s\nendobj\n", num, body))
	}

	// 1: Catalog, 2: Pages, 3: Font
	pageObjStart := 4
	var kids []string
	for i := range pageTexts {
		kids = append(kids, fmt.Sprintf("%d 0 R", pageObjStart+i*2))
	}
	addObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	addObj(2, fmt.Sprintf(`<< /Type /Pages /Kids [ %s ] /Count %d >>`, strings.Join(kids, " "), len(pageTexts)))
	addObj(3, `<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>`)

	for i, txt := range pageTexts {
		pNum := pageObjStart + i*2
		cNum := pNum + 1
		esc := strings.ReplaceAll(strings.ReplaceAll(txt, "(", "\\("), ")", "\\)")
		stream := fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET", esc)
		addObj(pNum, fmt.Sprintf(`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>`, cNum))
		addObj(cNum, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	}

	xrefOffset := buf.Len()
	buf.WriteString(fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(offsets)))
	for i := 1; i < len(offsets); i++ {
		buf.WriteString(fmt.Sprintf("%010d 00000 n \n", offsets[i]))
	}
	buf.WriteString(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), xrefOffset))

	if err := os.WriteFile(tmpPath, buf.Bytes(), 0644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	return tmpPath
}

func TestGate07_UniversalMultiFormat_LiveEmbeddings_Postgres(t *testing.T) {
	if os.Getenv("RUN_GATE07_LIVE") != "1" {
		t.Skip("Set RUN_GATE07_LIVE=1 to execute live GATE-07 multi-format universal validation")
	}
	loadDotEnv(t, "../../../.env")
	dsn := os.Getenv("DATABASE_URL")
	apiKey := os.Getenv("OPENROUTER_API_KEY")
	if dsn == "" || apiKey == "" {
		t.Skip("DATABASE_URL or OPENROUTER_API_KEY not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	db, err := postgres.InitDB(ctx, dsn)
	if err != nil {
		t.Fatalf("db init: %v", err)
	}
	defer db.Close()

	orClient := openrouter.NewClient(apiKey)
	vs := postgres.NewVectorStore(db, orClient)
	ch := chunker.NewChunker()

	ts := time.Now().Format("150405")
	docIDs := []string{
		"g7-docx-" + ts,
		"g7-pdf-" + ts,
		"g7-txt-a-" + ts,
		"g7-txt-b-" + ts,
	}
	defer func() {
		for _, id := range docIDs {
			_ = vs.DeleteByDocumentID(context.Background(), id)
		}
	}()

	// 1. Real DOCX extraction & indexing (SaaS Contract)
	docxPath := buildMinimalDOCX(t, []string{
		"# 1. Enterprise SLA Schedule",
		"Platinum tier guarantees 99.99 percent uptime with 25 percent SLA credit on breach.",
		"Termination notice requires 45 calendar days written notice to billing@acme-cloud.example.",
	})
	docxText, err := parser.ExtractText(docxPath)
	if err != nil {
		t.Fatalf("DOCX extract failed: %v", err)
	}

	// 2. Real Digital PDF extraction (no OCR needed!)
	pdfPath := buildMinimalDigitalPDF(t, []string{
		"Incident Escalation Matrix: SEV-0 outage page VP Security within 10 minutes.",
		"Vault backup key rotation policy occurs every 90 days across production clusters.",
	})
	tot, dig, ocrN, _, err := parser.InspectPDFDigitalLayer(pdfPath)
	if err != nil || tot != 2 || dig != 2 || ocrN != 0 {
		t.Fatalf("digital PDF check failed: tot=%d dig=%d ocr=%d err=%v", tot, dig, ocrN, err)
	}
	pdfReport, err := parser.NewPDFExtractor().ExtractDetailed(ctx, pdfPath)
	if err != nil {
		t.Fatalf("digital PDF ExtractDetailed failed: %v", err)
	}

	// 3. Same-filename collision test + Multi-page pipe table (Ukrainian + English)
	txtA := "[[PAGE 1]]\n# Політика відряджень (Версія Альфа)\n| Країна | Ліміт EUR | Коментар |\n|---|---|---|\n| Іспанія | 65 | Мадрид/Барселона |\n[[PAGE 2]]\n| Країна | Ліміт EUR | Коментар |\n|---|---|---|\n| Австрія | 75 | Відень |"
	txtB := "[[PAGE 1]]\n# Vendor Compliance Policy (Same Filename Doc B)\nAnnual SOC2 Type II audit report is mandatory for sub-processors handling EU PII."

	docsToIndex := []struct {
		id, name, docType, lang, text string
	}{
		{docIDs[0], "contract_sla.docx", "contract", "en", docxText},
		{docIDs[1], "digital_policy.pdf", "policy", "en", pdfReport.Text},
		{docIDs[2], "compliance.txt", "policy", "uk", txtA},
		{docIDs[3], "compliance.txt", "policy", "en", txtB}, // Identical filename, distinct DocumentID!
	}

	for _, d := range docsToIndex {
		chunks, parents := ch.ChunkStructured(d.id, d.name, 1, d.docType, d.lang, d.text)
		if len(chunks) == 0 {
			t.Fatalf("0 chunks produced for %s", d.name)
		}
		if err := vs.StageDocumentVersion(ctx, d.id, d.name, 1, chunks, parents, orClient.EmbeddingModelName()); err != nil {
			t.Fatalf("stage %s: %v", d.id, err)
		}
		if err := vs.ActivateDocumentVersion(ctx, d.id, 1, true); err != nil {
			t.Fatalf("activate %s: %v", d.id, err)
		}
	}

	// Verify live BGE-M3 + FTS RRF queries recover every non-university domain fact cleanly:
	checks := []struct {
		query    string
		wantID   string
		mustText string
	}{
		{"What is the Platinum tier SLA uptime credit in the contract?", docIDs[0], "99.99 percent uptime"},
		{"How often does Vault backup key rotation occur?", docIDs[1], "every 90 days"},
		{"Який ліміт витрат для Австрії у політиці відряджень?", docIDs[2], "Австрія | 75"},
		{"Which audit report is mandatory for sub-processors?", docIDs[3], "SOC2 Type II"},
	}

	for _, ck := range checks {
		res, _, err := queries.RetrieveStructuralCandidates(ctx, vs, nil, ck.query)
		if err != nil {
			t.Fatalf("retrieve %q failed: %v", ck.query, err)
		}
		assembled := queries.AssembleContext(res, nil, 32768, domain.SystemPromptEN, ck.query, queries.ClassifyQueryIntent(ck.query))
		if !strings.Contains(assembled.ContextText, ck.mustText) {
			t.Errorf("query %q missed expected text %q inside assembled context", ck.query, ck.mustText)
		}
		foundDoc := false
		for _, src := range assembled.Sources {
			if src.DocumentID == ck.wantID {
				foundDoc = true
			}
		}
		if !foundDoc {
			t.Errorf("query %q did not attribute expected DocumentID %s (sources=%+v)", ck.query, ck.wantID, assembled.Sources)
		}
	}
	t.Log("GATE-07 PASS: DOCX, Digital PDF (2/2 digital pages, 0 OCR), Multi-Page Table UK, Same-Filename EN all verified with live BGE-M3 + PostgreSQL!")
}

