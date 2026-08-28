package parser

import (
	"net/url"
	"strings"
	"testing"

	"zakupki-parser/config"
)

func TestBuildPageURL(t *testing.T) {
	cfg := config.Default()
	cfg.Search.SearchString = "тестовый запрос"
	u := BuildPageURL(5, cfg)
	for _, part := range []string{"pageNumber=5", "fz44=on", "fz223=on", "searchString="} {
		if !strings.Contains(u, part) {
			t.Errorf("URL %q does not contain %q", u, part)
		}
	}
}

func TestBuildPageURLAdvancedFilters(t *testing.T) {
	cfg := config.Default()
	cfg.Search.AF = ""
	cfg.Search.CA = "on"
	cfg.Search.PC = ""
	cfg.Search.PA = "on"
	cfg.Search.PublishDateFrom = "01.08.2026"
	cfg.Search.PublishDateTo = "28.08.2026"
	u, err := url.Parse(BuildPageURL(2, cfg))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("ca") != "on" || q.Get("pa") != "on" || q.Has("af") || q.Has("pc") {
		t.Fatalf("unexpected stages: %s", u.RawQuery)
	}
	if q.Get("publishDateFrom") != "01.08.2026" || q.Get("publishDateTo") != "28.08.2026" {
		t.Fatalf("unexpected dates: %s", u.RawQuery)
	}
}

func TestParseCardHTML(t *testing.T) {
	html := `<div class="registry-entry__form"><div class="registry-entry__header-mid__number">0373100000123000001</div><div class="registry-entry__body-value">Разработка ПО</div><div class="customer-name">ООО Ромашка</div><div class="price-block__value">1 500,50 ₽</div><div class="publish-date">01.01.2026</div><div class="registry-entry__status">Опубликовано</div><a href="/epz/order/notice/view.html?regNumber=0373100000123000001">Открыть</a></div>`
	got, err := ParseCardHTML(html, 2, config.Default().Selectors)
	if err != nil {
		t.Fatal(err)
	}
	if got.PurchaseNumber != "0373100000123000001" || got.Title != "Разработка ПО" || got.Customer != "ООО Ромашка" || got.Price != 1500.50 || got.Status != "Опубликовано" || got.PageNumber != 2 || got.ProcedureID != "0373100000123000001" {
		t.Fatalf("unexpected tender: %+v", got)
	}
	if !strings.HasPrefix(got.URL, "https://zakupki.gov.ru/") {
		t.Fatalf("URL=%q", got.URL)
	}
}

func TestParseCardHTMLPrefersCanonicalTenderLink(t *testing.T) {
	html := `<div class="registry-entry__form">
<a data-modalup href="/epz/order/notice/printForm/listModal.html?regNumber=0342200011226000005">Подпись</a>
<a href="/epz/order/notice/printForm/view.html?regNumber=0342200011226000005">Печатная форма</a>
<div class="registry-entry__header-mid__number"><a href="https://zakupki.gov.ru/epz/order/notice/zk20/view/common-info.html?regNumber=0342200011226000005">№ 0342200011226000005</a></div>
<div class="registry-entry__body-value">Поставка книг</div>
<a href="/epz/order/notice/zkp20/view/documents.html?regNumber=0342200011226000005">Документы</a>
</div>`
	got, err := ParseCardHTML(html, 1, config.Default().Selectors)
	if err != nil {
		t.Fatal(err)
	}
	want := "https://zakupki.gov.ru/epz/order/notice/zk20/view/common-info.html?regNumber=0342200011226000005"
	if got.URL != want {
		t.Fatalf("URL=%q, want %q", got.URL, want)
	}
}

func TestParseCardHTMLFallsBackToPrintForm(t *testing.T) {
	html := `<div class="registry-entry__form">
<div class="registry-entry__header-mid__number">№ 0342200011226000005</div>
<div class="registry-entry__body-value">Поставка книг</div>
<a href="/epz/order/notice/printForm/listModal.html?regNumber=0342200011226000005">Подпись</a>
<a href="/epz/order/notice/printForm/view.html?regNumber=0342200011226000005">Печатная форма</a>
</div>`
	got, err := ParseCardHTML(html, 1, config.Default().Selectors)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.URL, "/printForm/view.html") {
		t.Fatalf("unexpected fallback URL: %q", got.URL)
	}
}

func TestParseCardHTMLRejectsServiceAndForeignLinks(t *testing.T) {
	html := `<div class="registry-entry__form">
<div class="registry-entry__header-mid__number">№ 12345</div><div class="registry-entry__body-value">Тест</div>
<a href="/epz/order/notice/printForm/listModal.html?regNumber=12345">Подпись</a>
<a href="/epz/order/notice/ea20/view/documents.html?regNumber=12345">Документы</a>
<a href="https://example.com/view/common-info.html?regNumber=12345">Чужой сайт</a>
</div>`
	got, err := ParseCardHTML(html, 1, config.Default().Selectors)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != "" {
		t.Fatalf("service URL was accepted: %q", got.URL)
	}
}

func TestParseCardHTMLKeeps223Link(t *testing.T) {
	html := `<div class="registry-entry__form"><div class="registry-entry__header-mid__number"><a href="https://zakupki.gov.ru/223/purchase/public/purchase/info/common-info.html?regNumber=32616290937">№ 32616290937</a></div><div class="registry-entry__body-value">LLM</div></div>`
	got, err := ParseCardHTML(html, 1, config.Default().Selectors)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.URL, "/223/purchase/public/purchase/info/common-info.html") {
		t.Fatalf("223 URL changed: %q", got.URL)
	}
}

func TestParseCardHTMLMissingFields(t *testing.T) {
	got, err := ParseCardHTML(`<div class="registry-entry"></div>`, 1, config.Default().Selectors)
	if err != nil {
		t.Fatal(err)
	}
	if got.Price != 0 || got.Status != "active" || got.PurchaseNumber != "" {
		t.Fatalf("unexpected tender: %+v", got)
	}
}

func TestSanitizeFilename(t *testing.T) {
	got := sanitizeFilename(`Документ: ТЗ/версия*1.pdf`)
	if strings.ContainsAny(got, `:/\*`) {
		t.Fatalf("unsafe name %q", got)
	}
}
