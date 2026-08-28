package database

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func testTender() Tender {
	return Tender{PurchaseNumber: "0373100000123000001", Title: "Разработка ПО", Customer: "ООО Ромашка", Price: 1500000, URL: "https://zakupki.gov.ru/?regNumber=0373100000123000001", Documents: []Document{{Name: "ТЗ.pdf"}}}
}

func TestMonitoringStore(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	s, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Init(ctx); err != nil {
		t.Fatal(err)
	}
	_, _ = s.db.ExecContext(ctx, "TRUNCATE notification_deliveries,profile_tenders,search_runs,search_profiles,tenders RESTART IDENTITY CASCADE")
	p, err := s.CreateProfile(ctx, SearchProfile{Name: "LLM", Keywords: []string{"LLM", "нейросеть"}, Depth: 12, Stages: []string{"af", "ca"}, IntervalMinutes: 60, Active: true, NotificationMode: "digest"})
	if err != nil || p.ID == 0 || len(p.Keywords) != 2 {
		t.Fatalf("profile=%+v err=%v", p, err)
	}
	request := map[string]any{"keywords": p.Keywords, "depth": p.Depth, "stages": p.Stages}
	runID, err := s.CreateRun(ctx, &p.ID, "monitor_initial", request)
	if err != nil || runID == 0 {
		t.Fatalf("run=%d err=%v", runID, err)
	}
	run, err := s.RunByID(ctx, runID)
	if err != nil || !json.Valid(run.Request) {
		t.Fatalf("run=%+v err=%v", run, err)
	}
	if err = s.StartRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishRun(ctx, runID, map[string]int{"inserted": 2}, nil, 2); err != nil {
		t.Fatal(err)
	}
	p, err = s.ProfileByID(ctx, p.ID)
	if err != nil || p.LastNewCount != 2 || p.LastRunAt == nil {
		t.Fatalf("profile=%+v err=%v", p, err)
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE search_profiles SET next_run_at=now()-interval '1 minute' WHERE id=$1", p.ID); err != nil {
		t.Fatal(err)
	}
	due, err := s.ClaimDueProfiles(ctx, 10)
	if err != nil || len(due) != 1 || due[0].ID != p.ID {
		t.Fatalf("due=%+v err=%v", due, err)
	}
	if err = s.CreateDelivery(ctx, p.ID, runID, "webhook", map[string]string{"hello": "world"}); err != nil {
		t.Fatal(err)
	}
	deliveries, err := s.PendingDeliveries(ctx, 10)
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("deliveries=%+v err=%v", deliveries, err)
	}
}
func TestNormalizePrice(t *testing.T) {
	for in, want := range map[string]float64{"1 000,50 ₽": 1000.5, "1000.00": 1000} {
		got, e := NormalizePrice(in)
		if e != nil || got != want {
			t.Errorf("%q: %v %v", in, got, e)
		}
	}
}
func TestValidate(t *testing.T) {
	v := testTender()
	v.Price = -1
	if Validate(v) == nil {
		t.Fatal("negative price accepted")
	}
}
func TestPostgresStore(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	s, e := Open(dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = s.Init(ctx); e != nil {
		t.Fatal(e)
	}
	_, _ = s.db.ExecContext(ctx, "TRUNCATE tenders RESTART IDENTITY")
	id, e := s.Insert(ctx, testTender())
	if e != nil || id == 0 {
		t.Fatalf("insert %d: %v", id, e)
	}
	badURL := "https://zakupki.gov.ru/epz/order/notice/printForm/listModal.html?regNumber=0373100000123000001"
	if _, e = s.db.ExecContext(ctx, "UPDATE tenders SET url=$1 WHERE id=$2", badURL, id); e != nil {
		t.Fatal(e)
	}
	if e = s.Init(ctx); e != nil {
		t.Fatal(e)
	}
	repaired, e := s.ByID(ctx, id)
	if e != nil || strings.Contains(repaired.URL, "listModal") || !strings.Contains(repaired.URL, "printForm/view.html") {
		t.Fatalf("URL migration failed: %q, %v", repaired.URL, e)
	}
	canonicalURL := "https://zakupki.gov.ru/epz/order/notice/zk20/view/common-info.html?regNumber=0373100000123000001"
	promoted, e := s.PromoteCanonicalURL(ctx, "0373100000123000001", canonicalURL)
	if e != nil || !promoted {
		t.Fatalf("canonical URL was not promoted: %v, %v", promoted, e)
	}
	repaired, e = s.ByID(ctx, id)
	if e != nil || repaired.URL != canonicalURL {
		t.Fatalf("canonical URL mismatch: %q, %v", repaired.URL, e)
	}
	documents := []Document{{Name: "ТЗ.docx", Path: "/tmp/ТЗ.docx", URL: "https://zakupki.gov.ru/file", Source: "Документы", Size: 42, ContentType: "application/test", SHA256: "abc", DownloadedAt: "2026-08-28T10:00:00Z", Status: "downloaded"}}
	if e = s.UpdateDocuments(ctx, "№ 0373100000123000001", documents); e != nil {
		t.Fatal(e)
	}
	repaired, e = s.ByPurchaseNumber(ctx, "№ 0373100000123000001")
	if e != nil || len(repaired.Documents) != 1 || repaired.Documents[0].SHA256 != "abc" || repaired.Documents[0].Size != 42 {
		t.Fatalf("documents were not updated: %+v, %v", repaired.Documents, e)
	}
	n, e := s.Count(ctx, "")
	if e != nil || n != 1 {
		t.Fatalf("count %d: %v", n, e)
	}
	items, e := s.List(ctx, Filters{Query: "Разработка"})
	if e != nil || len(items) != 1 {
		t.Fatalf("list %d: %v", len(items), e)
	}
	summary, e := s.Summary(ctx)
	if e != nil || summary.Total != 1 {
		t.Fatalf("summary: %+v %v", summary, e)
	}
}
