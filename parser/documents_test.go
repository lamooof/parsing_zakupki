package parser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"zakupki-parser/config"
	"zakupki-parser/database"
)

func TestExtractTenderTabsFor44And223(t *testing.T) {
	tests := []struct {
		name, number, pageURL, html, wantPart string
	}{
		{
			name: "44-FZ", number: "№ 0342200011226000005",
			pageURL: "https://zakupki.gov.ru/epz/order/notice/zk20/view/common-info.html?regNumber=0342200011226000005",
			html: `<a class="tabsNav__item" href="documents.html?regNumber=0342200011226000005">Документы</a>
<a class="tabsNav__item" href="documents.html?regNumber=other">Чужая</a>`,
			wantPart: "documents.html?regNumber=0342200011226000005",
		},
		{
			name: "223-FZ", number: "32616290937",
			pageURL:  "https://zakupki.gov.ru/223/purchase/public/purchase/info/common-info.html?regNumber=32616290937",
			html:     `<li class="tabsNav__item"><a href="/epz/order/notice/notice223/documents.html?purchaseNoticeNumber=32616290937&amp;noticeGuid=x">Документы</a></li>`,
			wantPart: "purchaseNoticeNumber=32616290937",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractTenderTabs(tt.html, tt.pageURL, tt.number)
			if len(got) != 1 || !strings.Contains(got[0].URL, tt.wantPart) {
				t.Fatalf("tabs=%+v", got)
			}
		})
	}
}

func TestExtractFileLinksOnlyRealFilestoreDownloads(t *testing.T) {
	html := `<a data-tooltip="<span>Техническое задание.docx</span>" href="/44fz/filestore/public/1.0/download/priz/file.html?uid=abc">Файл</a>
<a href="/epz/order/notice/signview/view.html?regNumber=1">Подпись</a>
<a href="/epz/order/notice/printForm/view.html?regNumber=1">Печатная форма</a>
<a href="/44fz/filestore/public/1.0/download/priz/file.html?uid=abc">Дубликат</a>`
	got := extractFileLinks(html, "https://zakupki.gov.ru/epz/order/notice/x/documents.html?regNumber=1", "Документы")
	if len(got) != 1 || got[0].Name != "Техническое задание.docx" || got[0].Source != "Документы" {
		t.Fatalf("links=%+v", got)
	}
}

func TestDownloadDocumentsAndSkipExisting(t *testing.T) {
	var requests atomic.Int32
	body := []byte("valid document bytes")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
		w.Header().Set("Content-Disposition", `attachment; filename*=UTF-8''%D0%A2%D0%97.docx`)
		_, _ = w.Write(body)
	}))
	defer server.Close()

	cfg := config.Default()
	cfg.Parser.DocumentsBaseDir = t.TempDir()
	s := New(cfg, nil, nil)
	link := documentLink{Name: "fallback", URL: server.URL + "/44fz/filestore/public/1.0/download/priz/file.html?uid=test-uid", Source: "Документы"}
	first, err := s.downloadDiscoveredDocuments(context.Background(), "№ 0342200011226000005", []documentLink{link}, nil)
	if err != nil || first.Downloaded != 1 || first.Failed != 0 || len(first.Documents) != 1 {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	doc := first.Documents[0]
	if filepath.Base(doc.Path) != "test-uid_ТЗ.docx" || filepath.Base(filepath.Dir(doc.Path)) != "0342200011226000005" {
		t.Fatalf("unexpected path %q", doc.Path)
	}
	wantHash := sha256.Sum256(body)
	if doc.Size != int64(len(body)) || doc.SHA256 != hex.EncodeToString(wantHash[:]) || doc.Status != "downloaded" || doc.DownloadedAt == "" {
		t.Fatalf("metadata=%+v", doc)
	}
	if data, readErr := os.ReadFile(doc.Path); readErr != nil || string(data) != string(body) {
		t.Fatalf("saved file=%q err=%v", data, readErr)
	}
	parts, _ := filepath.Glob(filepath.Join(filepath.Dir(doc.Path), "*.part"))
	if len(parts) != 0 {
		t.Fatalf("temporary files remain: %v", parts)
	}

	second, err := s.downloadDiscoveredDocuments(context.Background(), "0342200011226000005", []documentLink{link}, first.Documents)
	if err != nil || second.Skipped != 1 || second.Downloaded != 0 || requests.Load() != 1 {
		t.Fatalf("second=%+v requests=%d err=%v", second, requests.Load(), err)
	}
}

func TestDocumentsDisabledMakesNoRequests(t *testing.T) {
	cfg := config.Default()
	cfg.Parser.DownloadDocuments = false
	s := New(cfg, nil, nil)
	existing := []database.Document{{Name: "saved.pdf", Status: "downloaded"}}
	got, err := s.maybeDownloadTenderDocuments(context.Background(), database.Tender{PurchaseNumber: "1", URL: ":// invalid and must not be opened"}, existing)
	if err != nil || got.Found != 0 || got.Downloaded != 0 || len(got.Documents) != 1 {
		t.Fatalf("disabled result=%+v err=%v", got, err)
	}
}

func TestFailedDownloadDoesNotDiscardSuccessfulDocument(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "already.pdf")
	if err := os.WriteFile(path, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	existingURL := "https://zakupki.gov.ru/44fz/filestore/public/1.0/download/priz/file.html?uid=good"
	existing := database.Document{Name: "already.pdf", Path: path, URL: existingURL, Status: "downloaded"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusBadGateway) }))
	defer server.Close()
	cfg := config.Default()
	cfg.Parser.DocumentsBaseDir = dir
	s := New(cfg, nil, nil)
	links := []documentLink{
		{Name: "already.pdf", URL: existingURL},
		{Name: "new.pdf", URL: server.URL + "/44fz/filestore/public/1.0/download/priz/file.html?uid=bad"},
	}
	got, err := s.downloadDiscoveredDocuments(context.Background(), "1", links, []database.Document{existing})
	if err == nil || got.Skipped != 1 || got.Failed != 1 || len(got.Documents) != 2 || got.Documents[0].Status != "downloaded" || got.Documents[1].Status != "failed" {
		t.Fatalf("result=%+v err=%v", got, err)
	}
}
