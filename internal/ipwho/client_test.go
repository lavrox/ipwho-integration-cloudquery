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

const testKey = "sk.test-key-0123456789"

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
		name      string
		status    int
		body      string
		wantKey   bool
		wantNF    bool
		wantInKey bool
	}{
		{"invalid key", 401, `{"error":"invalid_api_key"}`, false, false, true},
		{"forbidden", 403, `{"success":false,"message":"forbidden"}`, false, false, true},
		{"reserved range", 404, `{"success":false,"message":"Reserved range/Invalid IP address"}`, false, true, false},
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
			if apiErr.IsInvalidKey() != tc.wantInKey || apiErr.IsNotFound() != tc.wantNF {
				t.Fatalf("classification wrong for %v", apiErr)
			}
			if calls != 1 {
				t.Fatalf("a %d must not be retried; calls = %d", tc.status, calls)
			}
		})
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

func TestBackoffIsCapped(t *testing.T) {
	if d := backoff(10, nil); d != 30*time.Second {
		t.Fatalf("backoff = %v", d)
	}
	err := &retryAfterError{APIError: &APIError{Status: 429}, after: time.Hour}
	if d := backoff(1, err); d != 30*time.Second {
		t.Fatalf("retry-after not capped: %v", d)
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
