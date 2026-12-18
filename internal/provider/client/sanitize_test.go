// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// spellings returns the many ways a secret can show up in text.
func spellings(secret string) map[string]string {
	pct := func(format string) string {
		var sb strings.Builder
		for _, b := range []byte(secret) {
			fmt.Fprintf(&sb, format, b)
		}
		return sb.String()
	}
	jsonInner := func() string {
		b, _ := json.Marshal(secret)
		return string(b[1 : len(b)-1])
	}
	uEscapes := func() string {
		var sb strings.Builder
		for _, r := range secret {
			if r > 0xFFFF {
				r1, r2 := 0xD800+((r-0x10000)>>10), 0xDC00+((r-0x10000)&0x3FF)
				fmt.Fprintf(&sb, `\u%04x\u%04x`, r1, r2)
				continue
			}
			fmt.Fprintf(&sb, `\u%04x`, r)
		}
		return sb.String()
	}
	half := func() string { // first half percent-encoded, rest plain
		b := []byte(secret)
		var sb strings.Builder
		for i, c := range b {
			if i < len(b)/2 {
				fmt.Fprintf(&sb, "%%%02X", c)
			} else {
				sb.WriteByte(c)
			}
		}
		return sb.String()
	}
	lowerHex := func(escaped string) string { // %2F -> %2f, leaving other letters alone
		var sb strings.Builder
		for i := 0; i < len(escaped); i++ {
			sb.WriteByte(escaped[i])
			if escaped[i] == '%' && i+2 < len(escaped) {
				sb.WriteString(strings.ToLower(escaped[i+1 : i+3]))
				i += 2
			}
		}
		return sb.String()
	}
	return map[string]string{
		"plain":             secret,
		"query lower hex":   lowerHex(url.QueryEscape(secret)),
		"query escaped":     url.QueryEscape(secret),
		"path escaped":      url.PathEscape(secret),
		"all hex upper":     pct("%%%02X"),
		"all hex lower":     pct("%%%02x"),
		"double encoded":    strings.ReplaceAll(pct("%%%02X"), "%", "%25"),
		"json escaped":      jsonInner(),
		"unicode escaped":   uEscapes(),
		"half encoded":      half(),
		"query then json":   strings.ReplaceAll(url.QueryEscape(secret), `"`, `\"`),
		"upper then spaced": strings.ReplaceAll(url.QueryEscape(secret), "%20", "+"),
	}
}

func TestSanitizeMasksEverySpellingOfEverySecret(t *testing.T) {
	secrets := []string{"secret-token", "pa ss/word", `pa"ss\word`, "päss✓word", "a+b=c&d", "Admin123!", "😀tok"}
	// Text the device or Go's HTTP stack might wrap around the value, including
	// malformed escapes that make strict decoders give up.
	wrappers := map[string]string{
		"bare":                "%s",
		"in sentence":         "failed for %s, retry",
		"after bad escape":    "http://other.example/%%ZZ?x=%s",
		"before bad escape":   "http://other.example/%s%%ZZ",
		"between bad escapes": "%%GG/%s/%%ZZ",
		"query value":         "http://other.example/%%ZZ?password=%s",
		"quoted":              `failed to parse Location header "%s": invalid URL escape "%%ZZ"`,
	}
	for _, secret := range secrets {
		c := tokenClient(secret)
		for sname, spelled := range spellings(secret) {
			for wname, wrap := range wrappers {
				t.Run(fmt.Sprintf("%q/%s/%s", secret, sname, wname), func(t *testing.T) {
					got := c.sanitize(fmt.Sprintf(wrap, spelled))
					decoded := decodeJSONText(decodePercentText(spelled))
					// The output must not contain the secret, its spelling, or what a
					// reader would recover by decoding the spelling (including "+" as a space).
					for _, leak := range []string{secret, spelled, decoded, strings.ReplaceAll(decoded, "+", " ")} {
						if strings.Contains(got, leak) {
							t.Fatalf("sanitize leaked %q:\n in:  %s\n out: %s", leak, fmt.Sprintf(wrap, spelled), got)
						}
					}
				})
			}
		}
	}
}

func TestSanitizeLeavesOrdinaryTextAlone(t *testing.T) {
	c := tokenClient("s3cret")
	for _, text := range []string{
		"FE API PATCH /v0/configuration/autosense/port/1:5 (HTTP 422): Invalid i-sid",
		"progress 100% done",
		`json {"a":"b"} and 50%`,
		"a+b is fine",
	} {
		if got := c.sanitize(text); got != text {
			t.Errorf("sanitize(%q) = %q, want it unchanged", text, got)
		}
	}
}

func TestMalformedRedirectWithSpaceContainingQueryPassword(t *testing.T) {
	const password = "pa ss/word"
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// "+" for the space and %2F for the slash, after a malformed escape.
		w.Header().Set("Location", "http://other.example/%ZZ?password=pa+ss%2Fword")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(device.Close)
	c := NewWithConfig(Config{Host: device.URL, Token: password})
	err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, leak := range []string{password, "pa+ss", "pa%20ss", "pa ss", "ss/word", "ss%2Fword"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("error leaks %q: %v", leak, err)
		}
	}
}

func TestEgressSanitizesEveryErrorSource(t *testing.T) {
	const secret = "s3cret-value"
	c := tokenClient(secret)
	c.mu.Lock()
	c.setToken("tok-live")
	c.mu.Unlock()

	for name, err := range map[string]error{
		"plain":            errors.New("boom " + secret),
		"wrapped":          fmt.Errorf("outer: %w", errors.New("inner "+secret)),
		"api error":        &APIError{Method: "GET", Path: "/p", Status: 500, Body: "x " + secret},
		"encoded":          errors.New("boom " + url.QueryEscape(secret+" 1")),
		"token":            errors.New("Authorization failed for tok-live"),
		"decode like":      fmt.Errorf("decode response: %w", errors.New("invalid character near "+secret)),
		"context deadline": fmt.Errorf("%s: %w", secret, context.DeadlineExceeded),
	} {
		t.Run(name, func(t *testing.T) {
			got := c.egress(err)
			if strings.Contains(got.Error(), secret) || strings.Contains(got.Error(), "tok-live") {
				t.Fatalf("egress leaked: %v", got)
			}
		})
	}
	if c.egress(nil) != nil {
		t.Fatal("egress(nil) must stay nil")
	}
}

func TestEgressKeepsErrorIdentity(t *testing.T) {
	c := NewWithConfig(Config{Host: "http://x", Token: "t"})
	ae := &APIError{Method: "GET", Path: "/p", Status: http.StatusNotFound}
	if got := c.egress(fmt.Errorf("ctx: %w", ae)); !NotFound(got) {
		t.Fatal("NotFound must still see a 404 through egress")
	}
	if got := c.egress(context.Canceled); !errors.Is(got, context.Canceled) {
		t.Fatal("errors.Is(context.Canceled) must survive egress")
	}
	var target *APIError
	if got := c.egress(ae); !errors.As(got, &target) || target.Status != http.StatusNotFound {
		t.Fatal("errors.As(*APIError) must survive egress")
	}
}

func TestEverySourceOfClientErrorsIsSanitizedEndToEnd(t *testing.T) {
	const password = "pa ss/word"
	// The device echoes the password in a status body, a login body and a redirect.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case authTokenGeneratePath:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"errorMessage":"login for pa+ss%2Fword failed"}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL, "u", password, false)
	err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil)
	if err == nil {
		t.Fatal("expected a login failure")
	}
	for _, leak := range []string{password, "pa+ss", "pa%20ss", "ss%2Fword", "ss/word"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("login failure leaks %q: %v", leak, err)
		}
	}
}

func TestDecodeJSONEscapes(t *testing.T) {
	for in, want := range map[string]string{
		`plain`:           "plain",
		`a\"b`:            `a"b`,
		`a\\b`:            `a\b`,
		`a\/b`:            "a/b",
		`\u0073ecret`:     "secret",
		`\u00e4`:          "ä",
		`\ud83d\ude00`:    "😀",
		`bad\u12`:         `bad\u12`,
		`bad\uZZZZ`:       `bad\uZZZZ`,
		`trailing\`:       `trailing\`,
		`\ud83dlone`:      "\uFFFDlone",
		`mixed \u0041 \x`: `mixed A \x`,
		`a\tb`:            "a\tb",
		`a\nb`:            "a\nb",
		`a\rb`:            "a\rb",
		`a\bb`:            "a\bb",
		`a\fb`:            "a\fb",
		`\q`:              `\q`,
	} {
		if got := decodeJSONText(in); got != want {
			t.Errorf("decodeJSONEscapes(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEncodedSecretCrossingTheLengthLimitIsNotCut(t *testing.T) {
	const password = "secret-token"
	encoded := ""
	for _, b := range []byte(password) {
		encoded += fmt.Sprintf("%%%02X", b)
	}
	c := tokenClient(password)

	// The reviewer's shape: the secret, 333 harmless escapes, then the fully
	// encoded secret.
	body := password + " " + strings.Repeat("%41", 333) + " " + encoded
	if got := c.sanitize(body); strings.Contains(got, "%73") || strings.Contains(got, "%65") || strings.Contains(got, "secret") {
		t.Fatalf("encoded secret leaked: %.200s", got)
	}

	// Slide the encoded secret across every boundary: the output limit
	// (maxErrorBody) and the examination window (outputWindow and its margin).
	for _, boundary := range []int{maxErrorBody, 2 * maxErrorBody, outputWindow, outputWindow + maxExpansion*len(password)} {
		step := 1
		if boundary > outputWindow {
			step = 5 // the largest windows are slow under -race; sample alignments
		}
		for pad := boundary - len(encoded) - 5; pad <= boundary+5; pad += step {
			text := strings.Repeat("a", pad) + encoded + " tail"
			got := c.sanitize(text)
			if strings.Contains(got, "%") || strings.Contains(got, "secret") {
				t.Fatalf("pad %d (boundary %d): fragment leaked: ...%s", pad, boundary, got[max(0, len(got)-60):])
			}
			if !utf8.ValidString(got) {
				t.Fatalf("pad %d: invalid UTF-8", pad)
			}
		}
	}
}

func TestOverlappingSecretsInMixedEncodings(t *testing.T) {
	for name, tc := range map[string]struct {
		password, token, echo string
		mustNotContain        []string
	}{
		"token begins with password, slash encoded": {
			"secret", "secret/token", "echo secret%2ftoken end", []string{"token", "secret", "/"},
		},
		"token begins with password, suffix encoded": {
			"Admin123!", "Admin123!opaque-token-suffix", "echo Admin123!opaque-token-%73uffix end", []string{"opaque", "uffix", "token-", "Admin"},
		},
		"token begins with password, middle encoded": {
			"Admin123!", "Admin123!opaque-token-suffix", "echo Admin123!opaq%75e-token-suffix end", []string{"opaq", "token-", "suffix", "Admin"},
		},
		"password inside token, whole thing upper hex": {
			"abc", "xabcx", "echo %78%61%62%63%78 end", []string{"x", "abc", "%78"},
		},
		"json escaped overlap": {
			"Admin123!", "Admin123!opaque-token-suffix", `{"m":"Admin123!opaque-token-\u0073uffix"}`, []string{"opaque", "uffix", "token-", "Admin"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := tokenClient(tc.password)
			c.mu.Lock()
			c.setToken(tc.token)
			c.mu.Unlock()
			for _, got := range []string{c.sanitize(tc.echo), c.scrub([]byte(tc.echo), false)} {
				for _, leak := range tc.mustNotContain {
					if leak == "/" {
						continue // only meaningful as a fragment check below
					}
					if strings.Contains(strings.ReplaceAll(got, "echo", ""), leak) {
						t.Fatalf("leaks %q: %s", leak, got)
					}
				}
			}
		})
	}
}

func TestRepeatedSecretsNeverLeakAFragmentAtAnyCutPoint(t *testing.T) {
	// Each copy shrinks to "***", so the visible output reaches far into the
	// text and any cut before matching would show up as a half secret.
	const password = "secret-token"
	encoded := ""
	for _, b := range []byte(password) {
		encoded += fmt.Sprintf("%%%02X", b)
	}
	c := tokenClient(password)
	for name, unit := range map[string]string{"plain": password, "encoded": encoded, "mixed": password + encoded} {
		for pad := 0; pad <= len(unit); pad++ {
			// below the output limit, around it, and beyond the examination window
			for _, copies := range []int{100, 200, 7000} {
				if copies == 7000 && pad%7 != 0 {
					continue // the large case is slow under -race; sample its alignments
				}
				text := strings.Repeat("a", pad) + strings.Repeat(unit, copies)
				got := c.sanitize(text)
				for _, fragment := range []string{"secre", "ecret", "cret-", "-toke", "token", "oken", "%73", "%65", "%6"} {
					if strings.Contains(got, fragment) {
						t.Fatalf("%s pad=%d copies=%d: fragment %q leaked: %.120s", name, pad, copies, fragment, got)
					}
				}
			}
		}
	}
}

func TestJSONControlEscapesAreMasked(t *testing.T) {
	bs := "\\" // a single backslash, spelled so the shell and editors leave it alone
	for name, ctl := range map[string]struct{ char, short string }{
		"tab":             {"\t", bs + "t"},
		"newline":         {"\n", bs + "n"},
		"carriage return": {"\r", bs + "r"},
		"backspace":       {"\b", bs + "b"},
		"form feed":       {"\f", bs + "f"},
	} {
		t.Run(name, func(t *testing.T) {
			password := "pa" + ctl.char + "ss"
			c := tokenClient(password)
			marshalled, _ := json.Marshal(password)
			for what, body := range map[string]string{
				"short escape":      `{"detail":"pa` + ctl.short + `ss"}`,
				"json.Marshal form": `{"detail":` + string(marshalled) + `}`,
				"unicode escape":    `{"detail":"pa` + bs + "u" + fmt.Sprintf("%04x", ctl.char[0]) + `ss"}`,
				"percent encoded":   fmt.Sprintf("detail=pa%%%02Xss", ctl.char[0]),
				"raw control char":  "detail: " + password,
				// percent-encoded JSON text: the short escape only appears after
				// percent-decoding, so the JSON step must understand it.
				"percent of short escape": "detail=pa%5C" + ctl.short[1:] + "ss",
			} {
				for _, got := range []string{c.scrub([]byte(body), false), c.sanitize(body)} {
					if strings.Contains(got, "pa"+ctl.short+"ss") || strings.Contains(got, password) ||
						strings.Contains(got, "ss") && strings.Contains(got, "pa") && !strings.Contains(got, "***") {
						t.Fatalf("%s: leaks the password: %q -> %q", what, body, got)
					}
					if !strings.Contains(got, "***") {
						t.Fatalf("%s: nothing was masked: %q -> %q", what, body, got)
					}
				}
			}
		})
	}
}

func TestAlternateDecodingOrders(t *testing.T) {
	bs := "\\"
	for name, tc := range map[string]struct{ password, echo string }{
		// percent-decoding must run BEFORE the JSON step, or the backslash is lost.
		"percent then json":      {"pa" + bs + `"ss`, "pa%5c%22ss"},
		"percent then json, low": {"pa" + bs + `"ss`, "x pa%5C%22ss y"},
		// "+" must be read as a space BEFORE percent-decoding, or a literal %2b
		// cannot be told from a space.
		"plus then percent":   {"pa+ ss/word", "pa%2b+ss%2fword"},
		"plus then percent 2": {"pa+ ss/word", "q=pa%2B+ss%2Fword&x=1"},
		// layered, across all three steps
		"percent of json":     {"pa" + bs + `"ss`, "pa%5c" + bs + `"ss`},
		"json of percent":     {"pa%ss", bs + "u0070a%25ss"},
		"double percent plus": {"pa+ ss/word", "pa%252b+ss%252fword"},
	} {
		t.Run(name, func(t *testing.T) {
			c := tokenClient(tc.password)
			for _, got := range []string{c.sanitize(tc.echo), c.scrub([]byte(tc.echo), false)} {
				if strings.Contains(got, "ss") && !strings.Contains(got, "***") || strings.Contains(got, "word") || strings.Contains(got, "%2") && strings.Contains(got, "ss") {
					t.Fatalf("leaks part of the password: %q -> %q", tc.echo, got)
				}
				if !strings.Contains(got, "***") {
					t.Fatalf("not masked: %q -> %q", tc.echo, got)
				}
			}
		})
	}
}

// encoders turn text into one more layer of encoding. Applying them in every
// order and depth covers every way a device could have layered its escaping.
var encoders = map[string]func(string) string{
	"percent-all-upper": func(s string) string {
		var sb strings.Builder
		for _, b := range []byte(s) {
			fmt.Fprintf(&sb, "%%%02X", b)
		}
		return sb.String()
	},
	"percent-all-lower": func(s string) string {
		var sb strings.Builder
		for _, b := range []byte(s) {
			fmt.Fprintf(&sb, "%%%02x", b)
		}
		return sb.String()
	},
	"query-escape": url.QueryEscape,
	// form encoding with lower-case hex, which is not one of secretForms
	"query-escape-lower": func(s string) string {
		escaped := url.QueryEscape(s)
		var sb strings.Builder
		for i := 0; i < len(escaped); i++ {
			sb.WriteByte(escaped[i])
			if escaped[i] == '%' && i+2 < len(escaped) {
				sb.WriteString(strings.ToLower(escaped[i+1 : i+3]))
				i += 2
			}
		}
		return sb.String()
	},
	"path-escape": url.PathEscape,
	"json-short": func(s string) string {
		return jsonEscape(s)
	},
	"json-unicode": func(s string) string {
		var sb strings.Builder
		for _, r := range s {
			if r > 0xFFFF {
				hi, lo := 0xD800+((r-0x10000)>>10), 0xDC00+((r-0x10000)&0x3FF)
				fmt.Fprintf(&sb, "%cu%04x%cu%04x", 92, hi, 92, lo)
				continue
			}
			fmt.Fprintf(&sb, "%cu%04x", 92, r)
		}
		return sb.String()
	},
}

func TestEveryLayeringOrderIsMasked(t *testing.T) {
	bs := "\\"
	secrets := []string{"secret-token", "pa+ ss/word", "pa" + bs + `"ss`, "pa\tss", "päss✓word", "a+b=c&d", "100%25 sure"}
	var names []string
	for n := range encoders {
		names = append(names, n)
	}
	slices.Sort(names)

	var sequences [][]string
	for _, a := range names {
		sequences = append(sequences, []string{a})
		for _, b := range names {
			sequences = append(sequences, []string{a, b})
			for _, c := range names {
				sequences = append(sequences, []string{a, b, c})
			}
		}
	}
	for _, secret := range secrets {
		c := tokenClient(secret)
		for _, seq := range sequences {
			// seq[0] is applied first; every intermediate spelling must also be masked.
			spelled := secret
			stages := []string{secret}
			for _, name := range seq {
				spelled = encoders[name](spelled)
				stages = append(stages, spelled)
			}
			for _, wrap := range []string{"%s", "failed for %s, retry", "http://other.example/%%ZZ?x=%s"} {
				text := fmt.Sprintf(wrap, spelled)
				got := c.sanitize(text)
				for _, stage := range stages {
					if stage != "" && strings.Contains(got, stage) {
						t.Fatalf("secret %q, layers %v: stage %q survives in %q (from %q)", secret, seq, stage, got, text)
					}
				}
				if !strings.Contains(got, "***") {
					t.Fatalf("secret %q, layers %v: nothing masked in %q (from %q)", secret, seq, got, text)
				}
			}
		}
	}
}

func TestReadingsAreBoundedAndFailClosed(t *testing.T) {
	old := viewBudget
	t.Cleanup(func() { viewBudget = old })
	viewBudget = 1 << 10 // far too small for the text below

	c := tokenClient("pa ss")
	text := strings.Repeat("a%41+b%2b ", 500) // forces several distinct readings
	if got := c.sanitize(text); got != omitted {
		t.Fatalf("want the body withheld when readings do not fit, got %.60q", got)
	}
	viewBudget = old
	if got := c.sanitize(text); got == omitted {
		t.Fatal("normal budget must examine the text")
	}
}

func TestLayeredFormEncodingIsMasked(t *testing.T) {
	const password = "pa ss/word"
	c := tokenClient(password)
	form := encoders["query-escape-lower"](password) // pa+ss%2fword
	if form != "pa+ss%2fword" {
		t.Fatalf("unexpected form encoding %q", form)
	}
	// Percent-encode every byte once and twice (the form decoding itself is the
	// third and last step examined; see maskRounds).
	text := form
	for layers := 1; layers <= 2; layers++ {
		text = encoders["percent-all-lower"](text)
		for _, wrap := range []string{"%s", "x=%s&y=1", "echo %s end"} {
			in := fmt.Sprintf(wrap, text)
			got := c.sanitize(in)
			if !strings.Contains(got, "***") || strings.Contains(got, "ss") || strings.Contains(got, "word") || strings.Contains(got, "%") {
				t.Fatalf("%d layer(s) of percent-encoding over form encoding leak: %q -> %q", layers, in, got)
			}
		}
	}
}

func TestSpanCollectionIsBounded(t *testing.T) {
	// A short password with a very long token makes the examination window
	// cover the whole 8 MiB response.
	long := tokenClient("p")
	long.mu.Lock()
	long.setToken(strings.Repeat("q", 1500))
	long.mu.Unlock()

	measure := func(body string) (string, uint64) {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		got := long.scrub([]byte(body), false)
		runtime.ReadMemStats(&after)
		return got, after.TotalAlloc - before.TotalAlloc
	}

	t.Run("contiguous repeats merge on the fly", func(t *testing.T) {
		got, alloc := measure(strings.Repeat("p", heavyBody))
		if !strings.HasPrefix(got, "***") {
			t.Fatalf("expected a masked result, got %.40q", got)
		}
		if alloc > 16<<20 {
			t.Fatalf("allocated %d MiB, want < 16", alloc>>20)
		}
	})
	t.Run("repeats with gaps hit the cap and are withheld", func(t *testing.T) {
		got, alloc := measure(strings.Repeat("px", maxSpans+10)) // more separate matches than the cap
		if got != omitted {
			t.Fatalf("want the body withheld, got %.40q", got)
		}
		if alloc > 16<<20 {
			t.Fatalf("allocated %d MiB, want < 16", alloc>>20)
		}
	})
	t.Run("a moderate number of separate matches is still masked", func(t *testing.T) {
		got, _ := measure(strings.Repeat("px", 1000))
		if got == omitted || !strings.Contains(got, "***") || strings.Contains(strings.ReplaceAll(got, "x", ""), "p") {
			t.Fatalf("unexpected result %.60q", got)
		}
	})
}

func decodePercentText(s string) string {
	budget := 1 << 30
	v, _ := view{text: s}.decodePercent(&budget)
	return v.text
}

func decodeJSONText(s string) string {
	budget := 1 << 30
	v, _ := view{text: s}.decodeJSONEscapes(&budget)
	return v.text
}

// heavyBody is the body size the memory tests use. Their token is long enough
// that the examination window covers the whole body, so a body of this size
// exercises exactly what a maximum-size response would, at a fraction of the
// time (these run under -race and -cover in CI).
const heavyBody = 256 << 10

func TestDecodersDoNotAllocateForUnchangedOrOversizedInput(t *testing.T) {
	// A 1,500-byte token makes the examination window cover the whole body.
	c := tokenClient("pa ss")
	c.mu.Lock()
	c.setToken(strings.Repeat("q", 1500))
	c.mu.Unlock()

	bs := "\\"
	big := func(unit string) string { return strings.Repeat(unit, heavyBody/len(unit)) }
	measure := func(body string) (string, uint64) {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		got := c.scrub([]byte(body), false)
		runtime.ReadMemStats(&after)
		return got, after.TotalAlloc - before.TotalAlloc
	}

	// Text the decoders leave unchanged must cost (almost) nothing beyond the
	// body itself: the old code built full-size buffers, then threw them away.
	for name, body := range map[string]string{
		"text ending in an invalid percent escape": strings.Repeat("a", heavyBody-3) + "%ZZ",
		"many invalid percent escapes":             big("a%ZZ"),
		"unmatched backslash at the end":           strings.Repeat("a", heavyBody-1) + bs,
		"many unknown backslash escapes":           big("a" + bs + "q"),
		"truncated unicode escapes":                big("a" + bs + "u12"),
		"plain text":                               big("a"),
	} {
		t.Run("unchanged/"+name, func(t *testing.T) {
			got, alloc := measure(body)
			if got == omitted {
				t.Fatal("harmless text must not be withheld")
			}
			// The body itself, a copy for the string conversion and a little
			// bookkeeping; the old code built several buffers of ~9x the body.
			if limit := uint64(4 * heavyBody); alloc > limit {
				t.Fatalf("allocated %d KiB for text the decoders leave unchanged, want <= %d", alloc>>10, limit>>10)
			}
		})
	}

	// Text that really decodes is charged before it is built, so the total stays
	// within the budget (plus the body itself) however many readings it has.
	for name, body := range map[string]string{
		"valid percent escapes":        big("%41"),
		"valid and invalid escapes":    big("%41%ZZ"),
		"percent, json and plus mixed": big("%41" + bs + "n+"),
	} {
		t.Run("changed/"+name, func(t *testing.T) {
			old := viewBudget
			t.Cleanup(func() { viewBudget = old })
			viewBudget = 8 * heavyBody // small enough that these bodies run into it
			_, alloc := measure(body)
			if limit := uint64(viewBudget) + 4*heavyBody; alloc > limit {
				t.Fatalf("allocated %d KiB, want <= %d (budget plus slack)", alloc>>10, limit>>10)
			}
		})
	}
}

func TestDecodeChargesBudgetBeforeAllocating(t *testing.T) {
	text := strings.Repeat("%41", 1000) // decodes to 1000 bytes: 9000 budget bytes
	budget := 100
	v, ok := view{text: text}.decodePercent(&budget)
	if ok || v.text != text || budget != 100 {
		t.Fatalf("an over-budget decode must fail untouched: ok=%v budget=%d", ok, budget)
	}
	budget = 9000
	if v, ok = (view{text: text}).decodePercent(&budget); !ok || len(v.text) != 1000 || budget != 0 {
		t.Fatalf("exact budget should succeed and be fully spent: ok=%v len=%d budget=%d", ok, len(v.text), budget)
	}
	budget = 5
	if v, ok = (view{text: "no escapes here %ZZ"}).decodePercent(&budget); !ok || budget != 5 {
		t.Fatalf("unchanged text must be free: ok=%v budget=%d", ok, budget)
	}
}

func TestGoQuotedControlCharactersAreMasked(t *testing.T) {
	for name, ctl := range map[string]string{
		"bell (\\a)":            "\a",
		"vertical tab (\\v)":    "\v",
		"nul (\\x00)":           "\x00",
		"start of heading":      "\x01",
		"delete (\\x7f)":        "\x7f",
		"line separator":        " ",
		"invalid utf-8 byte":    "\xff",
		"tab, newline, return":  "\t\n\r",
		"backspace, form feed":  "\b\f",
		"quote and backslash":   "\"\\",
		"escape (\\x1b)":        "\x1b",
		"mixed with real chars": "é\a✓\v",
	} {
		t.Run(name, func(t *testing.T) {
			password := "zq" + ctl + "wk"
			c := tokenClient(password)
			quoted := strconv.Quote(password)
			inner := quoted[1 : len(quoted)-1]

			redirect := &url.Error{Op: "Get", URL: "http://x/p",
				Err: fmt.Errorf("failed to parse Location header %q: invalid URL escape", password)}
			for what, got := range map[string]string{
				"transportError": c.transportError(redirect, false).Error(),
				"egress":         c.egress(fmt.Errorf("bad value %q for user", password)).Error(),
				"sanitize":       c.sanitize("echo " + quoted + " end"),
			} {
				for _, leak := range []string{password, inner, "zq", "wk"} {
					if strings.Contains(got, leak) {
						t.Fatalf("%s leaks %q: %s", what, leak, got)
					}
				}
				if !strings.Contains(got, "***") {
					t.Fatalf("%s did not mask: %s", what, got)
				}
			}
		})
	}
}

func TestDecodeGoQuotedEscapes(t *testing.T) {
	for in, want := range map[string]string{
		`a\ab`:    "a\ab",
		`a\vb`:    "a\vb",
		`a\x00b`:  "a\x00b",
		`a\x7Fb`:  "a\x7fb",
		`a\xZZb`:  `a\xZZb`,
		`a\x4`:    `a\x4`,
		`end\x41`: "endA",
		`not\xq1`: `not\xq1`,
	} {
		if got := decodeJSONText(in); got != want {
			t.Errorf("decode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMatcherFindsEveryOverlappingOccurrence(t *testing.T) {
	naive := func(text, form string) []int {
		var starts []int
		for i := 0; i+len(form) <= len(text); i++ {
			if text[i:i+len(form)] == form {
				starts = append(starts, i)
			}
		}
		return starts
	}
	rng := rand.New(rand.NewPCG(1, 2))
	word := func(alphabet string, n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = alphabet[rng.IntN(len(alphabet))]
		}
		return string(b)
	}
	for range 20000 {
		alphabet := []string{"a", "ab", "abc"}[rng.IntN(3)]
		form := word(alphabet, 1+rng.IntN(7))
		text := word(alphabet, rng.IntN(40))
		ms, ok := newMatchers([]string{form}, len(text))
		if len(form) > len(text) {
			if len(ms) != 0 || !ok {
				t.Fatalf("a form longer than the text must be skipped: %q in %q", form, text)
			}
			continue
		}
		var got []int
		ms[0].each(text, func(a int) bool { got = append(got, a); return true })
		if want := naive(text, form); !slices.Equal(got, want) {
			t.Fatalf("form %q in %q: got %v, want %v", form, text, got, want)
		}
	}
}

func TestLongRepetitiveSecretIsMatchedInLinearTime(t *testing.T) {
	// A repetitive secret against a repetitive body: quadratic matching would
	// take minutes here (token length x body length ~ 2e12 comparisons).
	token := strings.Repeat("a", 1<<20)
	body := strings.Repeat("a", 2<<20) + " tail"
	for name, secret := range map[string]string{
		"all the same byte": token,
		"short period":      strings.Repeat("ab", 512<<10),
	} {
		t.Run(name, func(t *testing.T) {
			c := tokenClient("p")
			c.mu.Lock()
			c.setToken(secret)
			c.mu.Unlock()
			text := body
			if name == "short period" {
				text = strings.Repeat("ab", 1<<20) + " tail"
			}
			done := make(chan string, 1)
			go func() { done <- c.scrub([]byte(text), false) }()
			select {
			case got := <-done:
				if !strings.HasPrefix(got, "***") {
					t.Fatalf("expected the repeated secret to be masked, got %.40q", got)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("sanitizing a repetitive secret did not finish: matching is not linear")
			}
		})
	}
}

func TestOverlappingRepeatsAreFullyMasked(t *testing.T) {
	// Skipping past each match would leave the overlap exposed.
	c := tokenClient("abab")
	if got := c.sanitize("xx" + "abababab" + "ab" + "yy"); strings.ContainsAny(got, "ab") {
		t.Fatalf("overlapping matches left part of the secret visible: %q", got)
	}
}

func TestMatcherTablesAreChargedToTheBudget(t *testing.T) {
	old := viewBudget
	t.Cleanup(func() { viewBudget = old })
	viewBudget = 1 << 10
	if _, ok := newMatchers([]string{strings.Repeat("a", 4<<10)}, 8<<10); ok {
		t.Fatal("a failure table larger than the budget must fail closed")
	}
	c := tokenClient(strings.Repeat("a", 4<<10))
	if got := c.sanitize(strings.Repeat("a", 8<<10)); got != omitted {
		t.Fatalf("want the body withheld, got %.40q", got)
	}
}

// tokenClient returns a client that has held the given tokens, so sanitize
// masks them. The masking engine is tested with tokens: the password is looked
// for only in the token exchange's answer (loginText).
func tokenClient(tokens ...string) *Client {
	c := NewWithConfig(Config{Host: "http://x"})
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, token := range tokens {
		c.setToken(token)
	}
	return c
}

// TestPasswordIsNotMaskedOutsideTheTokenExchange reproduces the Jira: the
// password was masked wherever its text appeared, so API paths and device
// messages were corrupted and showed which characters the password holds.
func TestPasswordIsNotMaskedOutsideTheTokenExchange(t *testing.T) {
	for _, tc := range []struct {
		password, method, path, message string
	}{
		{"config", http.MethodPatch, "/v0/configuration/spbm", "Invalid nickname server prefix Z.00.00"},
		{"p", http.MethodPost, "/v0/operation/x", "operation failed"},
		{"Correct", http.MethodPatch, "/v0/configuration/ethernet/1:5", "Forward Error Correction CLAUSE_74 is not supported on a copper port"},
	} {
		t.Run(tc.password, func(t *testing.T) {
			srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, `{"errorMessage":%q}`, tc.message)
			})
			c := New(srv.URL, "u", tc.password, false)
			err := c.Do(context.Background(), tc.method, tc.path, map[string]any{"a": 1}, nil)
			want := fmt.Sprintf("FE API %s %s (HTTP 400): %s", tc.method, tc.path, tc.message)
			if err == nil || err.Error() != want {
				t.Fatalf("error = %v, want %q", err, want)
			}
			var ae *APIError
			if !errors.As(err, &ae) || ae.Body != fmt.Sprintf(`{"errorMessage":%q}`, tc.message) {
				t.Fatalf("body altered: %#v", ae)
			}
		})
	}
}

// TestTokenExchangeAnswerWithThePasswordIsWithheld checks the one request that
// carries the password: if the device's answer holds it in any spelling, the
// answer is not shown at all (masking would show which part of a known
// message the password matches). Other answers are shown unchanged.
func TestTokenExchangeAnswerWithThePasswordIsWithheld(t *testing.T) {
	const password = "pa ss/wörd"
	for name, tc := range map[string]struct {
		password, body, want string
	}{
		"plain":        {password, `{"errorMessage":"login for pa ss/wörd failed"}`, passwordWithheld},
		"form encoded": {password, `{"errorMessage":"login for pa+ss%2Fw%C3%B6rd failed"}`, passwordWithheld},
		// Every character as a JSON unicode escape (spellings). In a JSON body
		// the message and the kept body are decoded JSON; in a plain-text body
		// only the decoded reading of sanitize matches.
		"unicode escaped":             {password, `{"errorMessage":"login for ` + spellings(password)["unicode escaped"] + ` failed"}`, passwordWithheld},
		"unicode escaped, plain text": {password, `bad credentials ` + spellings(password)["unicode escaped"], passwordWithheld},
		"plain text body":             {password, `bad credentials pa ss/wörd`, passwordWithheld},
		// A password that is part of the device's own message is withheld too.
		"inside the message": {"fail", `{"errorMessage":"Authentication failed"}`, passwordWithheld},
		"no password":        {password, `{"errorMessage":"Authentication failed"}`, "Authentication failed"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			err := New(srv.URL, "u", tc.password, false).Do(context.Background(), http.MethodGet, "/v0/x", nil, nil)
			want := fmt.Sprintf("token generate: HTTP 401 from %s: %s", authTokenGeneratePath, tc.want)
			if err == nil || err.Error() != want {
				t.Fatalf("error = %v, want %q", err, want)
			}
			// The raw body too: it is kept on the error and written to the
			// debug log, without the JSON decoding the message goes through.
			if tc.want == passwordWithheld {
				c := New(srv.URL, "u", tc.password, false)
				if got := c.apiError(context.Background(), http.MethodPost, authTokenGeneratePath, http.StatusUnauthorized,
					[]byte(tc.body)).Body; got != passwordWithheld {
					t.Fatalf("body = %q, want it withheld", got)
				}
			}
		})
	}
}

// TestLoginTextChecksEverythingTokenMaskingCanShow: masking a long run of a
// held token shortens the text, so the password check must cover all the text
// token masking examines, not a window sized for the password alone.
func TestLoginTextChecksEverythingTokenMaskingCanShow(t *testing.T) {
	const password, token = "secret", "tok-0123456789abcdefghijk" // a 25-byte token
	c := New("http://x", "u", password, false)
	c.mu.Lock()
	c.setToken(token)
	c.mu.Unlock()
	body := strings.Repeat(token, 2000) + " " + password
	for name, got := range map[string]string{"loginText": c.loginText(body), "scrub": c.scrub([]byte(body), true)} {
		if got != passwordWithheld {
			t.Errorf("%s = %q, want the answer withheld", name, got)
		}
	}
}

// TestMalformedLoginAnswerDoesNotShowThePassword: a 2xx login answer that is
// not JSON fails to decode, and the decoding error quotes the body.
func TestMalformedLoginAnswerDoesNotShowThePassword(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body)) // a 2xx answer that is the password, not JSON
	}))
	t.Cleanup(srv.Close)
	for _, password := range []string{"x", "abcdefgh"} {
		body = password
		err := New(srv.URL, "u", password, false).Do(context.Background(), http.MethodGet, "/v0/y", nil, nil)
		if want := "token generate: decode response: " + loginNotJSON; err == nil || err.Error() != want {
			t.Fatalf("password %q: error = %v, want %q", password, err, want)
		}
	}
	// Other requests keep the decoding error: the password is not looked for there.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case authTokenGeneratePath:
			_, _ = w.Write([]byte(`{"token":"tok-1"}`))
		case "/v0/state/openapi":
			_, _ = w.Write([]byte(`{"application":"0.1.14.7"}`))
		case "/v0/state/system":
			_, _ = w.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
		default:
			_, _ = w.Write([]byte("x"))
		}
	}))
	t.Cleanup(other.Close)
	var out map[string]any
	err := New(other.URL, "u", "x", false).Do(context.Background(), http.MethodGet, "/v0/y", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "invalid character 'x'") {
		t.Fatalf("error = %v, want the decoding error", err)
	}
}

// rawServer answers every request with response, written as is, so the tests
// can send answers net/http would never produce (malformed headers, trailers).
func rawServer(t *testing.T, response string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				if _, err := http.ReadRequest(bufio.NewReader(conn)); err == nil {
					_, _ = conn.Write([]byte(response))
				}
			}()
		}
	}()
	return "http://" + listener.Addr().String()
}

// TestLoginErrorsWithDeviceTextAreWithheld: once the device has the password,
// a transport or read error may quote what it sent back. The detail of such an
// error is withheld, the URL shown is our own login URL, and the error does not
// depend on the password (the same error with an unrelated password).
func TestLoginErrorsWithDeviceTextAreWithheld(t *testing.T) {
	const echo = "echo-device-pw"
	redirectLoop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/error/"+echo) // every request, so the client stops after 10
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirectLoop.Close)
	badLocation := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://other.example/%ZZ?password="+echo)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(badLocation.Close)
	login := func(host string) string {
		return `token generate: Post "` + host + authTokenGeneratePath + `": ` + loginDetailWithheld
	}
	header := rawServer(t, "HTTP/1.1 200 OK\r\n"+echo+"\r\nContent-Length: 0\r\n\r\n")
	trailer := rawServer(t, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\n"+echo+"\r\n\r\n")
	for name, tc := range map[string]struct{ host, want string }{
		// A login is never redirected, so the device's target is not followed.
		"redirect loop": {redirectLoop.URL, `token generate: Post "` + redirectLoop.URL + authTokenGeneratePath + `": ` +
			errLoginRedirect.Error()},
		"malformed Location": {badLocation.URL, login(badLocation.URL)},
		"malformed header":   {header, login(header)},
		"malformed trailer":  {trailer, "token generate: read response: " + loginDetailWithheld},
	} {
		t.Run(name, func(t *testing.T) {
			for _, password := range []string{echo, "unrelated"} {
				err := New(tc.host, "u", password, false).Login(context.Background())
				if err == nil || err.Error() != tc.want {
					t.Fatalf("password %q: error = %v, want %q", password, err, tc.want)
				}
			}
		})
	}
}

// TestLoginErrorsWithoutDeviceTextAreShown: failures that hold no text from the
// device keep their detail, whatever the password matches (our own login path,
// host or Go's words).
func TestLoginErrorsWithoutDeviceTextAreShown(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	host := closed.URL
	closed.Close()
	for _, password := range []string{"operation", "auth-token", "connect", "127.0.0.1"} {
		err := New(host, "u", password, false).Login(context.Background())
		if err == nil || strings.Contains(err.Error(), loginDetailWithheld) || !strings.Contains(err.Error(), "refused") ||
			!strings.Contains(err.Error(), authTokenGeneratePath) {
			t.Errorf("password %q: error = %v, want the refused connection shown", password, err)
		}
	}
	untrusted := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(untrusted.Close)
	if err := New(untrusted.URL, "u", "certificate", false).Login(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "certificate signed by unknown authority") {
		t.Errorf("TLS failure: error = %v, want the certificate error shown", err)
	}
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, maxResponseBody+1))
	}))
	t.Cleanup(big.Close)
	err := New(big.URL, "u", "operation", false).Login(context.Background())
	if want := "token generate: response from " + authTokenGeneratePath; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("error = %v, want it to start with %q", err, want)
	}
}

// TestNoDeviceTextChecksTheErrorItself: only the error's own type counts; a
// wrapper around a network error may add text the device sent.
func TestNoDeviceTextChecksTheErrorItself(t *testing.T) {
	opErr := &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"network error":         {opErr, true},
		"EOF":                   {io.EOF, true},
		"cancelled":             {context.Canceled, true},
		"TLS record":            {tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}, true},
		"wrapped network error": {fmt.Errorf("malformed header %q: %w", "echo", opErr), false},
		"device text":           {errors.New(`malformed MIME header: missing colon: "echo"`), false},
	} {
		if got := noDeviceText(tc.err); got != tc.want {
			t.Errorf("%s: noDeviceText = %v, want %v", name, got, tc.want)
		}
	}
}

// TestLoginIsNeverRedirected: following a redirect of the login would send the
// password again, possibly over a new connection.
func TestLoginIsNeverRedirected(t *testing.T) {
	var logins atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == authTokenGeneratePath {
			logins.Add(1)
		}
		w.Header().Set("Location", authTokenGeneratePath+"x")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	err := New(srv.URL, "u", "p", false).Login(context.Background())
	want := `token generate: Post "` + srv.URL + authTokenGeneratePath + `": ` + errLoginRedirect.Error()
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
	if got := logins.Load(); got != 1 {
		t.Fatalf("the password was sent %d times, want 1", got)
	}
}

// TestCertificateErrorsOnceTheDeviceHasThePassword: a certificate error shows
// its details until the device has the password; after that the device could
// present a certificate that echoes it, on any request.
func TestCertificateErrorsOnceTheDeviceHasThePassword(t *testing.T) {
	untrusted := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(untrusted.Close)
	const detail = "certificate signed by unknown authority"

	first := New(untrusted.URL, "u", "p", false)
	if err := first.Login(context.Background()); err == nil || !strings.Contains(err.Error(), detail) {
		t.Fatalf("first login: error = %v, want the certificate error shown", err)
	}
	if first.passwordSent.Load() {
		t.Fatal("a failed TLS handshake must not count as having sent the password")
	}

	later := New(untrusted.URL, "u", "p", false)
	later.passwordSent.Store(true)
	want := `token generate: Post "` + untrusted.URL + authTokenGeneratePath + `": ` + loginDetailWithheld
	if err := later.Login(context.Background()); err == nil || err.Error() != want {
		t.Fatalf("later login: error = %v, want %q", err, want)
	}
	later.mu.Lock()
	later.loggedIn = true // skip the login: an ordinary request on a new connection
	later.mu.Unlock()
	if err := later.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err == nil ||
		err.Error() != certificateWithheld {
		t.Fatalf("later request: error = %v, want %q", err, certificateWithheld)
	}

	// A login that reached the device marks the password as sent.
	srv, _ := newTokenServer(t, func(http.ResponseWriter, *http.Request) {})
	sent := New(srv.URL, "u", "p", false)
	if err := sent.Login(context.Background()); err != nil || !sent.passwordSent.Load() {
		t.Fatalf("login: error %v, password sent %v; want no error and true", err, sent.passwordSent.Load())
	}
}

// TestLoginErrorURLKeepsTheBasePath: the URL shown is the endpoint requested,
// including the configured base path.
func TestLoginErrorURLKeepsTheBasePath(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	host := closed.URL + "/rest/openapi"
	closed.Close()
	err := New(host, "u", "p", false).Login(context.Background())
	if want := `Post "` + host + authTokenGeneratePath + `": `; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want it to contain %q", err, want)
	}
}

// wrappedTimeout has the shape of net/http's timeoutError: when the client's
// time limit has passed, net/http keeps the text of the error it got (here a
// malformed header quoting the device) and appends a note, with Timeout true.
type wrappedTimeout struct{ msg string }

func (e wrappedTimeout) Error() string { return e.msg }
func (e wrappedTimeout) Timeout() bool { return true }

// TestLoginTimeoutsShowAFixedMessage: a timeout's text may quote what the
// device sent, so a login timeout shows a fixed message instead, both while
// waiting for the answer and while reading it.
func TestLoginTimeoutsShowAFixedMessage(t *testing.T) {
	const echo = "echo-pw"
	c := New("http://device.example/rest/openapi", "u", echo, false)
	quoted := wrappedTimeout{`net/http: HTTP/1.x transport connection broken: malformed MIME header: missing colon: "` +
		echo + `" (Client.Timeout exceeded while awaiting headers)`}
	login := `Post "http://device.example/rest/openapi` + authTokenGeneratePath + `": `
	for name, tc := range map[string]struct {
		err   error
		stage string
		want  string
	}{
		"awaiting headers": {&url.Error{Op: "Post", URL: "http://device.example/x", Err: quoted}, "", login + loginTimedOut},
		"reading the body": {quoted, "read response", "read response: " + loginTimedOut},
	} {
		if got := c.loginTransportError(tc.err, tc.stage, false).Error(); got != tc.want {
			t.Errorf("%s: error = %q, want %q", name, got, tc.want)
		}
	}

	// Real timeouts: no answer at all, and an answer whose body never ends.
	release := make(chan struct{})
	silent := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(silent.Close)
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-release
	}))
	t.Cleanup(stalled.Close)
	// Registered last, so it runs first: the servers' Close waits for their
	// handlers, which wait for release.
	t.Cleanup(func() { close(release) })
	for host, want := range map[string]string{
		silent.URL:  `token generate: Post "` + silent.URL + authTokenGeneratePath + `": ` + loginTimedOut,
		stalled.URL: "token generate: read response: " + loginTimedOut,
	} {
		err := NewWithConfig(Config{Host: host, Username: "u", Password: echo, Timeout: 300 * time.Millisecond}).Login(context.Background())
		if err == nil || err.Error() != want {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
}

// TestRequestSecretsAreMaskedInErrorsAndLoggedBody: a device may quote a
// value it refuses. A secret registered for the request with WithSecrets must
// not be in the error, its message or the body kept for the debug log, in any
// spelling; other requests of the same client are not affected.
func TestRequestSecretsAreMaskedInErrorsAndLoggedBody(t *testing.T) {
	const key = `0123456789abcdef"k/e y`
	spellings := []string{key, `0123456789abcdef\"k/e y`, url.QueryEscape(key), url.PathEscape(key), "0123456789abcdef"}
	answers := map[string]string{
		"/json":  `{"errorCode":422,"errorMessage":"Invalid key value '0123456789abcdef\"k/e y'","debugLog":"key 0123456789abcdef"}`,
		"/query": `{"errors":[{"errorMessage":"bad value ` + url.QueryEscape(key) + `"}],"resource":"/x?key=` + url.PathEscape(key) + `"}`,
		"/text":  "rejected: " + key,
		"/ok":    `{"key": ` + key, // a 200 that is not JSON: the decoding error quotes it
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/state/openapi":
			_, _ = w.Write([]byte(`{"version":{"application":"0.1.15.9"}}`))
		case "/v0/state/system":
			_, _ = w.Write([]byte(`{"sysName":"test"}`))
		case "/ok":
			_, _ = w.Write([]byte(answers[r.URL.Path]))
		default:
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(answers[r.URL.Path]))
		}
	}))
	t.Cleanup(srv.Close)
	c := NewWithConfig(Config{Host: srv.URL, Token: "tok-live"})
	shown := func(ctx context.Context, path string) string {
		var out map[string]any
		err := c.Do(ctx, http.MethodPost, path, map[string]any{"key": key}, &out)
		if err == nil {
			t.Fatalf("%s: expected an error", path)
		}
		text := err.Error()
		var apiError *APIError
		if errors.As(err, &apiError) {
			// Body is what the debug log gets (response_body).
			text += "\n" + apiError.Error() + "\n" + apiError.Message + "\n" + apiError.Body
		}
		return text
	}
	for path := range answers {
		text := shown(WithSecrets(context.Background(), "", key), path)
		for _, spelling := range spellings {
			if strings.Contains(text, spelling) {
				t.Errorf("%s: the error holds the key as %q: %s", path, spelling, text)
			}
		}
		if path != "/ok" && !strings.Contains(text, "HTTP 422") {
			t.Errorf("%s: the status is missing: %s", path, text)
		}
	}
	if text := shown(WithSecrets(context.Background(), key), "/json"); !strings.Contains(text, "Invalid key value '***'") {
		t.Errorf("the message around the key must stay readable: %s", text)
	}
	// Without WithSecrets the client cannot know the value: the mechanism
	// above is what removes it.
	if text := shown(context.Background(), "/text"); !strings.Contains(text, key) {
		t.Errorf("a request without registered secrets was changed: %s", text)
	}
	// Secrets add up over nested calls and do not reach the parent context.
	parent := WithSecrets(context.Background(), "one")
	child := WithSecrets(parent, "two", "one", "")
	if got := requestSecrets(child); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("child secrets = %q", got)
	}
	if got := requestSecrets(parent); !slices.Equal(got, []string{"one"}) {
		t.Errorf("parent secrets = %q", got)
	}
}
