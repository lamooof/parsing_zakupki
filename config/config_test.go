package config

import (
	"testing"
	"time"
)

func TestDefault(t *testing.T) {
	c := Default()
	if c.Parser.MaxPages != 10 || c.Parser.DatabaseURL == "" || !c.Parser.Headless {
		t.Fatalf("unexpected defaults: %+v", c.Parser)
	}
	if c.Selectors.PurchaseNumber != ".registry-entry__header-mid__number" {
		t.Fatalf("unexpected selector: %s", c.Selectors.PurchaseNumber)
	}
}

func TestLoadEnvironment(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("ZAKUPKI_SEARCH_STRING", "серверы")
	t.Setenv("ZAKUPKI_MAX_PAGES", "3")
	t.Setenv("ZAKUPKI_HEADLESS", "false")
	t.Setenv("ZAKUPKI_DELAY_MIN", "0.25")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Search.SearchString != "серверы" || c.Parser.MaxPages != 3 || c.Parser.Headless {
		t.Fatalf("environment was not applied: %+v", c)
	}
	if c.Parser.DelayBetweenPagesMin != 250*time.Millisecond {
		t.Fatalf("delay = %s", c.Parser.DelayBetweenPagesMin)
	}
}
