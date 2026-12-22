// Package ipwho is a small client for the IPWho.org lookup endpoint (GET /ip/{ip}).
//
// It decodes only location, timezone, flag, currency and network fields. The
// response's security block, connection_type and userAgent block are not part of
// the structs below, so they are never read, stored or synced.
package ipwho

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("ipwho API returned HTTP %d", e.Status)
	}
	return fmt.Sprintf("ipwho API returned HTTP %d: %s", e.Status, e.Message)
}

// IsInvalidKey reports a rejected or missing API key (HTTP 401 or 403).
func (e *APIError) IsInvalidKey() bool {
	return e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden
}

// IsNotFound reports an address the API cannot look up (HTTP 404, e.g. a reserved or private range).
func (e *APIError) IsNotFound() bool { return e.Status == http.StatusNotFound }

type Client struct {
	baseURL    string
	apiKey     string
	userAgent  string
	httpClient *http.Client
	maxRetries int
	sleep      func(ctx context.Context, d time.Duration) error
}

type Option func(*Client)

func WithBaseURL(u string) Option          { return func(c *Client) { c.baseURL = strings.TrimRight(u, "/") } }
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.httpClient = h } }
func WithUserAgent(ua string) Option       { return func(c *Client) { c.userAgent = ua } }
func WithMaxRetries(n int) Option          { return func(c *Client) { c.maxRetries = n } }
func withSleep(f func(context.Context, time.Duration) error) Option {
	return func(c *Client) { c.sleep = f }
}

func NewClient(apiKey string, opts ...Option) (*Client, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, errors.New("an IPWho API key is required")
	}
	c := &Client{
		baseURL:    DefaultBaseURL,
		apiKey:     apiKey,
		userAgent:  "ipwho-integration-cloudquery",
		httpClient: &http.Client{Timeout: 30 * time.Second},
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
			if err := c.sleep(ctx, backoff(attempt, lastErr)); err != nil {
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

func (e *retryAfterError) Unwrap() error { return e.APIError }

func backoff(attempt int, err error) time.Duration {
	var ra *retryAfterError
	if errors.As(err, &ra) && ra.after > 0 {
		if ra.after > 30*time.Second {
			return 30 * time.Second
		}
		return ra.after
	}
	d := time.Second << (attempt - 1)
	if d > 30*time.Second {
		d = 30 * time.Second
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
		apiErr := &APIError{Status: resp.StatusCode, Message: c.errorMessage(body)}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			ra := &retryAfterError{APIError: apiErr}
			if s, perr := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); perr == nil && s > 0 {
				ra.after = time.Duration(s) * time.Second
			}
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
		return nil, false, &APIError{Status: resp.StatusCode, Message: c.scrub(env.Message)}
	}
	return env.Data, false, nil
}

// errorMessage pulls a short message out of an error body. The API uses
// {"success":false,"message":"…"} and {"error":"invalid_api_key"}.
func (c *Client) errorMessage(body []byte) string {
	var e struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(body, &e)
	m := e.Message
	if m == "" {
		m = e.Error
	}
	return c.scrub(m)
}

func (c *Client) scrub(s string) string {
	s = strings.ReplaceAll(s, c.apiKey, "***")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
