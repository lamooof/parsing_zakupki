// Command inspect-page saves HTTP HTML and reports matching elements.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

func main() {
	pageURL := flag.String("url", "https://zakupki.gov.ru/epz/order/extendedsearch/results.html?searchString=разработка", "URL страницы")
	out := flag.String("out", "debug_page.html", "файл для HTML")
	selector := flag.String("selector", ".registry-entry__form, .registry-entry", "CSS-селектор для подсчёта")
	ignoreCert := flag.Bool("ignore-cert-errors", false, "игнорировать ошибки TLS-сертификата")
	flag.Parse()
	if err := inspect(*pageURL, *out, *selector, *ignoreCert); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func inspect(target, path, selector string, insecure bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecure} //nolint:gosec
	client := &http.Client{Transport: transport}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if err != nil {
		return err
	}
	if len(body) > 8<<20 || !strings.Contains(strings.ToLower(string(body)), "</html>") {
		return fmt.Errorf("неполная или слишком большая HTML-страница")
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		return err
	}
	fmt.Printf("Сохранено %s; URL %s; элементов %q: %d\n", path, resp.Request.URL, selector, doc.Find(selector).Length())
	return nil
}
