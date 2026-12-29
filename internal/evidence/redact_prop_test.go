package evidence

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/model"
)

func TestPropertyRedactRemovesCapturedSecretsAndKeepsUTF8(t *testing.T) {
	t.Parallel()
	needle := "aabbccdd"
	urlUser, urlPass := "alice", "qwerty"
	cases := []struct{ in, hidden string }{
		{"password=" + needle, needle},
		{"API_KEY: " + needle, needle},
		{"token = " + needle, needle},
		{"https://" + urlUser + ":" + urlPass + "@example.test/x", urlUser + ":" + urlPass},
	}
	for _, item := range cases {
		got := Redact(item.in)
		if strings.Contains(got, item.hidden) {
			t.Fatalf("secret %q survived in %q", item.hidden, got)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("redaction produced invalid UTF-8: %q", got)
		}
	}
}

func TestPropertyClipNeverSplitsARune(t *testing.T) {
	t.Parallel()
	value := strings.Repeat("é", 100) + strings.Repeat("😀", 50)
	for limit := 0; limit <= 40; limit++ {
		got := clip(value, limit)
		if !utf8.ValidString(got) || len(got) > limit {
			t.Fatalf("limit=%d got len=%d valid=%v", limit, len(got), utf8.ValidString(got))
		}
	}
}

func TestRedactSensitiveFormats(t *testing.T) {
	t.Parallel()
	const secret = "fixture-sensitive-value"
	cases := []string{
		"secret_key=" + secret,
		"token_id=" + secret,
		"password1=" + secret,
		"Authorization: Bearer " + secret,
		"Authorization: [redacted] " + secret,
		"password = correct words " + secret,
		"password = [redacted] words " + secret,
		"Cookie: session=" + secret + "; csrftoken=" + secret,
		"mysql -u root -p" + secret + " database",
		"mysql --password " + secret,
		"GITHUB_TOKEN=" + secret,
		"Bearer " + secret,
		"https://alice:" + secret + "@example.test/",
		"https://example.test/?%74oken=" + secret + "&page=1",
		"https://example.test/#access_token=" + secret,
		"https://example.test/?auth=" + secret,
		`{"auth":"` + secret + `"}`,
		`{"password":"` + secret + `","user":"alice"}`,
		`{"values":[{"apiKey":"` + secret + `"}]}`,
		`{"password":"` + secret + `","password":"[redacted]"}`,
		`curl -d '{"password":"` + secret + `"}'`,
		"Authorization:\n " + secret,
		"-----BEGIN PRIVATE KEY-----\n" + secret + "\n-----END PRIVATE KEY-----",
	}
	for i, value := range cases {
		got := Redact(value)
		if strings.Contains(got, secret) || !utf8.ValidString(got) {
			t.Fatalf("case %d did not redact the fixture", i)
		}
		if Redact(got) != got {
			t.Fatalf("case %d is not idempotent", i)
		}
	}
	if got := Redact(`{"password":"fixture","user":"alice"}`); got != `{"password":"[redacted]","user":"alice"}` {
		t.Fatal("structured redaction lost an unrelated field")
	}
	if got := Redact("mkdir -p /srv/example"); got != "mkdir -p /srv/example" {
		t.Fatal("ordinary shell flag changed")
	}
	const summary = "AI API /v1/models auth=none outcome=model_enumeration messages=0 latency_ms=0"
	if Redact(summary) != summary {
		t.Fatal("normalized API observation metadata changed")
	}
}

func TestRedactStandaloneAndUnlabelledCredentialFormats(t *testing.T) {
	// All credential-shaped values are synthetic test fixtures.
	token := "sk-sahara-" + strings.Repeat("a", 64)
	github := "ghp_" + strings.Repeat("b", 36)
	for _, raw := range []string{
		"client " + token,
		"auth=" + token,
		`{"` + token + `":"private fixture","user":"alice"}`,
		"https://example.test/path/" + token,
		"https://example.test/?q=" + github,
		github,
	} {
		clean := Redact(raw)
		if strings.Contains(clean, token) || strings.Contains(clean, github) || Redact(clean) != clean {
			t.Fatal("credential-shaped text survived or was not idempotently redacted")
		}
	}
	for _, kind := range []string{"none", "planted", "unknown_key"} {
		summary := "AI API /v1/models auth=" + kind + " outcome=models_listed"
		if Redact(summary) != summary {
			t.Fatal("fixed observation metadata was changed")
		}
	}
}

func TestRedactForExportValidatesIndicatorsWithoutChangingRetainedEvidence(t *testing.T) {
	token := "sk-sahara-" + strings.Repeat("b", 32)
	original := []string{"example.test", "192.0.2.7", token + ".example.test", "not a hostname", "example.test"}
	retained := model.Evidence{Indicators: original}
	got := RedactForExport(retained)
	if !slices.Equal(got.Indicators, []string{"example.test", "192.0.2.7"}) {
		t.Fatal("unsafe indicator retained or valid host lost")
	}
	if !slices.Equal(retained.Indicators, original) || retained.Indicators[2] != token+".example.test" {
		t.Fatal("retained evidence was mutated")
	}
}
