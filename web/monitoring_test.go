package web

import (
	"bytes"
	"testing"
)

func TestNormalizeSpec(t *testing.T) {
	got, err := normalizeSpec(SearchSpec{
		Keywords:        []string{" LLM ", "", "LLM", "нейросеть"},
		Depth:           25,
		Stages:          []string{"af", "bad", "af", "pc"},
		PublishDateFrom: "2026-08-01",
		PublishDateTo:   "2026-08-28",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Keywords) != 2 || got.Keywords[0] != "LLM" || len(got.Stages) != 2 {
		t.Fatalf("unexpected normalized spec: %+v", got)
	}
}

func TestNormalizeSpecValidation(t *testing.T) {
	cases := []SearchSpec{
		{Depth: 1, Stages: []string{"af"}},
		{Keywords: []string{"LLM"}, Depth: 0, Stages: []string{"af"}},
		{Keywords: []string{"LLM"}, Depth: 1},
		{Keywords: []string{"LLM"}, Depth: 1, Stages: []string{"af"}, PublishDateFrom: "2026-09-01", PublishDateTo: "2026-08-01"},
	}
	for i, spec := range cases {
		if _, err := normalizeSpec(spec); err == nil {
			t.Fatalf("case %d was accepted", i)
		}
	}
}

func TestTokenEncryption(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	sealed, nonce, err := sealToken(key, "123456:secret")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("secret")) {
		t.Fatal("ciphertext contains plaintext")
	}
	opened, err := openToken(key, sealed, nonce)
	if err != nil || opened != "123456:secret" {
		t.Fatalf("opened=%q err=%v", opened, err)
	}
	if _, err := openToken(bytes.Repeat([]byte{8}, 32), sealed, nonce); err == nil {
		t.Fatal("wrong key was accepted")
	}
}

func TestFormatEISDate(t *testing.T) {
	if got := formatEISDate("2026-08-28"); got != "28.08.2026" {
		t.Fatalf("got %q", got)
	}
}
