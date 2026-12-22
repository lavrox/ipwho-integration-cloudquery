package ipwho

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testKey = "dummy-test-key-0123456789"

func fixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/lookup.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newTestClient(t *testing.T, h http.HandlerFunc, opts ...Option) *Client {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	var slept []time.Duration
	opts = append([]Option{WithBaseURL(ts.URL), withSleep(func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	})}, opts...)
	c, err := NewClient(testKey, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLookupSendsKeyInHeaderOnly(t *testing.T) {
	var gotKey, gotUA, gotPath, gotQuery string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotUA, gotPath, gotQuery = r.Header.Get("X-API-Key"), r.Header.Get("User-Agent"), r.URL.Path, r.URL.RawQuery
		_, _ = w.Write(fixture(t))
	})
	if _, err := c.Lookup(context.Background(), "76.102.11.203"); err != nil {
		t.Fatal(err)
	}
	if gotKey != testKey {
		t.Fatalf("X-API-Key header = %q", gotKey)
	}
	if strings.Contains(gotQuery, testKey) || strings.Contains(gotPath, testKey) || strings.Contains(strings.ToLower(gotQuery), "apikey") {
		t.Fatalf("key leaked into URL: %s?%s", gotPath, gotQuery)
	}
	if gotPath != "/ip/76.102.11.203" {
		t.Fatalf("path = %q", gotPath)
	}
	if strings.Contains(gotQuery, "security") || strings.Contains(gotQuery, "userAgent") {
		t.Fatalf("security fields requested: %s", gotQuery)
	}
	if gotUA == "" || strings.HasPrefix(gotUA, "Go-http-client") {
		t.Fatalf("user agent = %q", gotUA)
	}
}

func TestLookupDecodesAndKeepsNulls(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(fixture(t)) })
	l, err := c.Lookup(context.Background(), "76.102.11.203")
	if err != nil {
		t.Fatal(err)
	}
	if l.IP != "76.102.11.203" || *l.GeoLocation.Country != "United States" || *l.GeoLocation.PostalCode != "94022" {
		t.Fatalf("unexpected lookup: %+v", l.GeoLocation)
	}
	if l.GeoLocation.Region != nil || l.GeoLocation.City != nil || l.GeoLocation.RegionCode != nil {
		t.Fatal("null region/city/regionCode should decode to nil")
	}
	if *l.Connection.ASNNumber != 7922 || *l.Connection.Domain != "comcast.net" || *l.Timezone.Offset != -28800 {
		t.Fatalf("unexpected connection/timezone: %+v %+v", l.Connection, l.Timezone)
	}
	if *l.Flag.Icon != "🇺🇸" {
		t.Fatalf("flag = %q", *l.Flag.Icon)
	}
}

// The structs are the only thing the plugin can sync from. Marshal one and make
// sure no security, connection_type, userAgent or current_time field exists.
func TestDecodedStructHasNoSecurityFields(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(fixture(t)) })
	l, err := c.Lookup(context.Background(), "76.102.11.203")
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(l)
	for _, banned := range []string{"security", "isVpn", "isTor", "isThreat", "connection_type", "Cable/DSL", "userAgent", "current_time", "2026-12-21"} {
		if strings.Contains(string(out), banned) {
			t.Errorf("decoded lookup contains %q: %s", banned, out)
		}
	}
}

func TestLookupErrors(t *testing.T) {
	cases := []struct {
		name         string
		status       int
		body         string
		wantInvalid  bool
		wantRefused  bool
		wantNotFound bool
	}{
		{"invalid key", 401, `{"error":"invalid_api_key"}`, true, false, false},
		{"forbidden json", 403, `{"success":false,"message":"forbidden"}`, false, true, false},
		{"forbidden html from a CDN", 403, `<html>blocked</html>`, false, true, false},
		{"reserved range", 404, `{"success":false,"message":"Reserved range/Invalid IP address"}`, false, false, true},
		{"404 html from a gateway is not 'no data'", 404, `<html>not found</html>`, false, false, false},
		{"404 empty body is not 'no data'", 404, ``, false, false, false},
		{"404 generic JSON from a framework is not 'no data'", 404, `{"statusCode":404,"error":"Not Found","message":"Route not found"}`, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls int32
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&calls, 1)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := c.Lookup(context.Background(), "10.0.0.1")
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Status != tc.status {
				t.Fatalf("err = %v", err)
			}
			if apiErr.IsInvalidKey() != tc.wantInvalid || apiErr.IsAccessRefused() != tc.wantRefused || apiErr.IsNotFound() != tc.wantNotFound {
				t.Fatalf("classification wrong for %v", apiErr)
			}
			if calls != 1 {
				t.Fatalf("a %d must not be retried; calls = %d", tc.status, calls)
			}
		})
	}
}

// Go strips Authorization on a cross-host redirect but keeps custom headers, so the
// client must not follow redirects at all.
func TestRedirectIsNeverFollowed(t *testing.T) {
	var otherCalls int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&otherCalls, 1)
		if r.Header.Get("X-API-Key") != "" {
			t.Error("the key reached another host")
		}
	}))
	defer other.Close()
	for name, mk := range map[string]func(base string) *Client{
		"default client": func(base string) *Client {
			c, _ := NewClient(testKey, WithBaseURL(base))
			return c
		},
		"caller-supplied client": func(base string) *Client {
			c, _ := NewClient(testKey, WithBaseURL(base), WithHTTPClient(&http.Client{}))
			return c
		},
	} {
		t.Run(name, func(t *testing.T) {
			first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, other.URL+"/ip/1.1.1.1", http.StatusFound)
			}))
			defer first.Close()
			_, err := mk(first.URL).Lookup(context.Background(), "1.1.1.1")
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Status != http.StatusFound {
				t.Fatalf("want an APIError for the 302, got %v", err)
			}
			if atomic.LoadInt32(&otherCalls) != 0 {
				t.Fatal("the redirect target was called")
			}
		})
	}
}

func TestNullOrMissingObjectsDecode(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"ip":"1.1.1.1","geoLocation":null,"connection":{"asn_number":13335,"asn_org":"Cloudflare, Inc.","domain":null}}}`))
	})
	l, err := c.Lookup(context.Background(), "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}
	if l.GeoLocation.Country != nil || l.Timezone.Name != nil || l.Connection.Domain != nil || *l.Connection.ASNNumber != 13335 {
		t.Fatalf("unexpected lookup: %+v", l)
	}
}

func TestIPv6PathAndStringRedaction(t *testing.T) {
	var path string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = w.Write(fixture(t))
	})
	if _, err := c.Lookup(context.Background(), "2606:4700:4700::1111"); err != nil {
		t.Fatal(err)
	}
	if path != "/ip/2606:4700:4700::1111" {
		t.Fatalf("path = %q", path)
	}
	for _, out := range []string{c.String(), c.GoString()} {
		if strings.Contains(out, testKey) {
			t.Fatalf("client prints the key: %s", out)
		}
	}
}

func TestErrorMessageNeverContainsKey(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":"bad key ` + testKey + `"}`))
	})
	_, err := c.Lookup(context.Background(), "1.1.1.1")
	if err == nil || strings.Contains(err.Error(), testKey) {
		t.Fatalf("error must exist and not contain the key: %v", err)
	}
}

func TestRetryOn429HonoursRetryAfter(t *testing.T) {
	var calls int32
	var slept []time.Duration
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) < 3 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(429)
			_, _ = w.Write([]byte(`{"success":false,"message":"Rate limit exceeded"}`))
			return
		}
		_, _ = w.Write(fixture(t))
	}))
	defer ts.Close()
	c, _ := NewClient(testKey, WithBaseURL(ts.URL), withSleep(func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}))
	if _, err := c.Lookup(context.Background(), "76.102.11.203"); err != nil {
		t.Fatal(err)
	}
	if calls != 3 || len(slept) != 2 || slept[0] != 2*time.Second {
		t.Fatalf("calls=%d slept=%v", calls, slept)
	}
}

func TestRetriesGiveUp(t *testing.T) {
	var calls int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(503)
	}, WithMaxRetries(2))
	_, err := c.Lookup(context.Background(), "76.102.11.203")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 503 {
		t.Fatalf("err = %v", err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
}

func TestBackoffIsCappedAndJittered(t *testing.T) {
	for i := 0; i < 200; i++ {
		if d := backoff(10, nil); d > maxWait || d < maxWait*3/4 {
			t.Fatalf("backoff = %v, want between %v and %v", d, maxWait*3/4, maxWait)
		}
	}
	if d := backoff(1, nil); d < time.Second || d > 1250*time.Millisecond {
		t.Fatalf("first backoff = %v", d)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Duration{
		"":                              0,
		"  7 ":                          7 * time.Second,
		"0":                             0,
		"-3":                            0,
		"soon":                          0,
		"Tue, 22 Dec 2026 10:00:20 GMT": 20 * time.Second,
		"Tue, 22 Dec 2026 09:00:00 GMT": 0,
	} {
		if got := parseRetryAfter(in, now); got != want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", in, got, want)
		}
	}
}

// When the server asks for a longer pause than the client will wait, the client
// gives up at once instead of retrying early.
func TestLongRetryAfterGivesUpWithoutRetrying(t *testing.T) {
	var calls int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"success":false,"message":"quota"}`))
	})
	_, err := c.Lookup(context.Background(), "1.1.1.1")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 429 || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestContextCancelStopsRetries(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(429) }))
	defer ts.Close()
	c, _ := NewClient(testKey, WithBaseURL(ts.URL), withSleep(func(ctx context.Context, d time.Duration) error {
		cancel()
		return ctx.Err()
	}))
	if _, err := c.Lookup(ctx, "1.1.1.1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestSuccessFalseIsAnError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":false,"message":"nope"}`))
	})
	if _, err := c.Lookup(context.Background(), "1.1.1.1"); err == nil {
		t.Fatal("expected an error")
	}
}

func TestEmptyKeyRejected(t *testing.T) {
	if _, err := NewClient("   "); err == nil {
		t.Fatal("expected an error for an empty key")
	}
}
