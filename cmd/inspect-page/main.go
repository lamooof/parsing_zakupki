// Command inspect-page saves rendered HTML and reports matching elements.
// It replaces the former Python debug_page.py and debug_tender.py helpers.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/chromedp/chromedp"
)

func main() {
	pageURL := flag.String("url", "https://zakupki.gov.ru/epz/order/extendedsearch/results.html?searchString=разработка", "URL страницы")
	out := flag.String("out", "debug_page.html", "файл для HTML")
	selector := flag.String("selector", ".registry-entry__form, .registry-entry", "CSS-селектор для подсчёта")
	chrome := flag.String("browser", "", "путь к Chrome/Chromium")
	ignoreCert := flag.Bool("ignore-cert-errors", false, "игнорировать ошибки TLS-сертификата")
	flag.Parse()
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.Flag("headless", true), chromedp.Flag("no-sandbox", true))
	if *chrome != "" {
		opts = append(opts, chromedp.ExecPath(*chrome))
	}
	if *ignoreCert {
		opts = append(opts, chromedp.Flag("ignore-certificate-errors", true))
	}
	alloc, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	ctx, cancel := chromedp.NewContext(alloc)
	defer cancel()
	ctx, timeout := context.WithTimeout(ctx, 90*time.Second)
	defer timeout()
	var html string
	var count int
	if err := chromedp.Run(ctx, chromedp.Navigate(*pageURL), chromedp.WaitReady("body", chromedp.ByQuery), chromedp.Sleep(2*time.Second), chromedp.OuterHTML("html", &html, chromedp.ByQuery), chromedp.Evaluate(fmt.Sprintf("document.querySelectorAll(%q).length", *selector), &count)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, []byte(html), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("Сохранено %s; элементов %q: %d\n", *out, *selector, count)
}
