// Package ipwho is a small client for the IPWho.org lookup endpoint (GET /ip/{ip}).
//
// It decodes only location, timezone, flag, currency and network fields. The
// response's security block, connection_type and userAgent block are not part of
// the structs below, so they are discarded on decode and never stored or synced.
package ipwho

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultBaseURL = "https://api.ipwho.org"
	// fields asked from the API with ?get=. Anything not listed here (security,
	// userAgent) is not requested at all.
	requestedFields = "geoLocation,timezone,flag,currency,connection"
	maxBodyBytes    = 1 << 20
)

// Lookup is one successful lookup. Pointer fields are nullable in the API.
type Lookup struct {
	IP          string      `json:"ip"`
	GeoLocation GeoLocation `json:"geoLocation"`
	Timezone    Timezone    `json:"timezone"`
	Flag        Flag        `json:"flag"`
	Currency    Currency    `json:"currency"`
	Connection  Connection  `json:"connection"`
}

type GeoLocation struct {
	Continent      *string  `json:"continent"`
	ContinentCode  *string  `json:"continentCode"`
	Country        *string  `json:"country"`
	CountryCode    *string  `json:"countryCode"`
	Capital        *string  `json:"capital"`
	Region         *string  `json:"region"`
	RegionCode     *string  `json:"regionCode"`
	City           *string  `json:"city"`
	PostalCode     *string  `json:"postal_Code"` // sic: the wire key is mixed case
	DialCode       *string  `json:"dial_code"`
	IsInEU         *bool    `json:"is_in_eu"`
	Latitude       *float64 `json:"latitude"`
	Longitude      *float64 `json:"longitude"`
	AccuracyRadius *float64 `json:"accuracy_radius"`
}

// Timezone leaves out current_time on purpose: it changes on every call, so it
// would make every sync look like a change.
type Timezone struct {
	Name      *string  `json:"time_zone"`
	Abbr      *string  `json:"abbr"`
	Offset    *float64 `json:"offset"`
	IsDST     *bool    `json:"is_dst"`
	UTCOffset *string  `json:"utc"`
}

type Flag struct {
	Icon    *string `json:"flag_Icon"` // sic
	Unicode *string `json:"flag_unicode"`
}

type Currency struct {
	Code       *string `json:"code"`
	Symbol     *string `json:"symbol"`
	Name       *string `json:"name"`
	NamePlural *string `json:"name_plural"`
}

// Connection has no connection_type field on purpose.
type Connection struct {
	ASNNumber *float64 `json:"asn_number"`
	ASNOrg    *string  `json:"asn_org"`
	ISP       *string  `json:"isp"`
	Org       *string  `json:"org"`
	Domain    *string  `json:"domain"`
}

// APIError is a non-2xx answer from the API. Message never contains the API key.
type APIError struct {
	Status  int
	Message string
	// documented is true when the body was the API's own JSON failure shape
	// ({"success":false,"message":"…"}), not a page or JSON from a CDN or gateway.
	documented bool
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("IPWho.org API returned HTTP %d", e.Status)
	}
	return fmt.Sprintf("IPWho.org API returned HTTP %d: %s", e.Status, e.Message)
}

// IsInvalidKey reports a rejected or missing API key (HTTP 401).
func (e *APIError) IsInvalidKey() bool { return e.Status == http.StatusUnauthorized }

// IsAccessRefused reports HTTP 403. The API answers a bad key with 401, so a 403
// more likely comes from a CDN or network rule than from the key.
func (e *APIError) IsAccessRefused() bool { return e.Status == http.StatusForbidden }

// IsNotFound reports an address the API cannot look up (for example a reserved
// or private range): HTTP 404 with the API's own JSON error body. A 404 without
// that body (a gateway or CDN page) is not "no data" and counts as a failure.
func (e *APIError) IsNotFound() bool { return e.Status == http.StatusNotFound && e.documented }

type Client struct {
	baseURL    string
	apiKey     string
	userAgent  string
	httpClient *http.Client
	maxRetries int
	sleep      func(ctx context.Context, d time.Duration) error
}

type Option func(*Client)

func WithBaseURL(u string) Option { return func(c *Client) { c.baseURL = strings.TrimRight(u, "/") } }

// WithHTTPClient supplies the transport. The client is copied and redirects are
// switched off, because Go forwards X-API-Key to the redirect target.
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) {
		hc := *h
		hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		c.httpClient = &hc
	}
}
func WithUserAgent(ua string) Option { return func(c *Client) { c.userAgent = ua } }
func WithMaxRetries(n int) Option    { return func(c *Client) { c.maxRetries = n } }
func withSleep(f func(context.Context, time.Duration) error) Option {
	return func(c *Client) { c.sleep = f }
}

func NewClient(apiKey string, opts ...Option) (*Client, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, errors.New("an IPWho.org API key is required")
	}
	c := &Client{
		baseURL:   DefaultBaseURL,
		apiKey:    apiKey,
		userAgent: "ipwho-integration-cloudquery",
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
			// Go drops Authorization on a cross-host redirect but not X-API-Key, so
			// never follow redirects: a 3xx becomes an error instead of sending the key elsewhere.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		maxRetries: 3,
		sleep:      sleepCtx,
	}
	for _, o := range opts {
		o(c)
	}
	return c, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Lookup fetches one IP address. It retries HTTP 429 and 5xx answers (honouring
// Retry-After, at most 30 s per wait) and gives up with the last *APIError.
func (c *Client) Lookup(ctx context.Context, ip string) (*Lookup, error) {
	u := c.baseURL + "/ip/" + url.PathEscape(ip) + "?get=" + url.QueryEscape(requestedFields)
	var lastErr error
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if attempt > 0 {
			wait := backoff(attempt, lastErr)
			if wait > maxWait {
				return nil, lastErr // the server asked for a longer pause than we will wait
			}
			if err := c.sleep(ctx, wait); err != nil {
				return nil, err
			}
		}
		res, retry, err := c.do(ctx, u)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !retry {
			return nil, err
		}
	}
	return nil, lastErr
}

type retryAfterError struct {
	*APIError
	after time.Duration
}

// parseRetryAfter reads both forms of the header: seconds, or an HTTP date.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs > 0 {
			return time.Duration(secs) * time.Second
		}
		return 0
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

func (e *retryAfterError) Unwrap() error { return e.APIError }

// maxWait is the longest the client waits between two attempts. When the server
// asks for a longer Retry-After the client gives up instead of retrying early.
const maxWait = 30 * time.Second

func backoff(attempt int, err error) time.Duration {
	var ra *retryAfterError
	if errors.As(err, &ra) && ra.after > 0 {
		return ra.after
	}
	d := time.Second << (attempt - 1)
	if d > maxWait {
		d = maxWait
	}
	// up to 25 % jitter so parallel lookups do not retry in lockstep, never above maxWait
	d += time.Duration(rand.Int63n(int64(d/4) + 1))
	if d > maxWait {
		d = maxWait
	}
	return d
}

func (c *Client) do(ctx context.Context, u string) (res *Lookup, retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("X-API-Key", c.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		// network errors can carry the URL but never the key (it is in a header)
		return nil, true, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, true, fmt.Errorf("reading response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		msg, documented := c.errorMessage(body)
		apiErr := &APIError{Status: resp.StatusCode, Message: msg, documented: documented}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			ra := &retryAfterError{APIError: apiErr}
			ra.after = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
			return nil, true, ra
		}
		return nil, false, apiErr
	}

	var env struct {
		Success bool    `json:"success"`
		Message string  `json:"message"`
		Data    *Lookup `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, false, fmt.Errorf("decoding response: %w", err)
	}
	if !env.Success || env.Data == nil {
		return nil, false, fmt.Errorf("IPWho.org API reported failure: %s", c.scrub(env.Message))
	}
	return env.Data, false, nil
}

// errorMessage pulls a short message out of an error body and reports whether the
// body was the API's own JSON error shape. The API uses
// {"success":false,"message":"…"} and {"error":"…"}.
func (c *Client) errorMessage(body []byte) (string, bool) {
	var e struct {
		Success *bool  `json:"success"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil {
		return "", false
	}
	m := e.Message
	if m == "" {
		m = e.Error
	}
	// only the API's own failure shape counts: success present and false, with a message.
	// ({"error":"…"} is the 401 shape; frameworks and gateways also answer unknown routes with it.)
	documented := m != "" && e.Success != nil && !*e.Success
	return c.scrub(m), documented
}

// String and GoString keep the API key out of anything that prints the client.
func (c *Client) String() string   { return "ipwho.Client{apiKey: ***}" }
func (c *Client) GoString() string { return c.String() }

func (c *Client) scrub(s string) string {
	s = strings.ReplaceAll(s, c.apiKey, "***")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
