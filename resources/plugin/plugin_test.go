package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudquery/plugin-sdk/v4/message"
	pluginsdk "github.com/cloudquery/plugin-sdk/v4/plugin"
	"github.com/lavrox/ipwho-integration-cloudquery/internal/ipwho"
	"github.com/rs/zerolog"
)

func TestTablesAndSchema(t *testing.T) {
	p := Plugin()
	if p.Name() != "ipwho" || p.Kind() != pluginsdk.KindSource || p.Team() == "" {
		t.Fatalf("identity: %s %v %q", p.Name(), p.Kind(), p.Team())
	}
	tables := GetTables()
	if len(tables) != 1 || tables[0].Name != "ipwho_ips" {
		t.Fatalf("tables = %v", tables.TableNames())
	}
	if pk := tables[0].PrimaryKeys(); len(pk) != 1 || pk[0] != "ip" {
		t.Fatalf("primary keys = %v", pk)
	}
}

func TestSpecSchemaRejectsUnknownKeysAndBadTypes(t *testing.T) {
	v, err := pluginsdk.JSONSchemaValidator(Plugin().JSONSchema())
	if err != nil {
		t.Fatal(err)
	}
	check := func(spec string) error {
		var doc any
		if err := json.Unmarshal([]byte(spec), &doc); err != nil {
			t.Fatal(err)
		}
		return v.Validate(doc)
	}
	for _, good := range []string{
		`{"ips":["76.102.11.203"],"api_key":"k","concurrency":3}`,
		`{"ips":["76.102.11.203","2001:db8::1"]}`,
	} {
		if err := check(good); err != nil {
			t.Errorf("good spec rejected: %s: %v", good, err)
		}
	}
	for name, bad := range map[string]string{
		"unknown key":    `{"ips":["1.1.1.1"],"api_key":"k","base_url":"http://x"}`,
		"no ips":         `{"api_key":"k"}`,
		"empty ips":      `{"ips":[],"api_key":"k"}`,
		"ips not list":   `{"ips":"1.1.1.1","api_key":"k"}`,
		"concurrency 0":  `{"ips":["1.1.1.1"],"api_key":"k","concurrency":0}`,
		"concurrency 99": `{"ips":["1.1.1.1"],"api_key":"k","concurrency":99}`,
	} {
		if err := check(bad); err == nil {
			t.Errorf("%s: spec was accepted", name)
		}
	}
}

func TestConfigureRejectsUnknownKeys(t *testing.T) {
	_, err := Configure(context.Background(), zerolog.Nop(), []byte(`{"ips":["1.1.1.1"],"api_key":"k","base_url":"http://x"}`), pluginsdk.NewClientOptions{})
	if err == nil {
		t.Fatal("an unknown key must be rejected")
	}
}

func TestClientStringHidesKey(t *testing.T) {
	cl, err := Configure(context.Background(), zerolog.Nop(), []byte(`{"ips":["1.1.1.1"],"api_key":"dummy-print-me"}`), pluginsdk.NewClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{fmt.Sprintf("%v", cl), fmt.Sprintf("%+v", cl), fmt.Sprintf("%#v", cl)} {
		if strings.Contains(out, "dummy-print-me") {
			t.Fatalf("key printed: %s", out)
		}
	}
}

func TestConfigureValidatesSpec(t *testing.T) {
	_, err := Configure(context.Background(), zerolog.Nop(), []byte(`{"ips":["nope"],"api_key":"k"}`), pluginsdk.NewClientOptions{})
	if err == nil {
		t.Fatal("an invalid IP must be rejected")
	}
	c, err := Configure(context.Background(), zerolog.Nop(), []byte(`{"ips":["1.1.1.1"],"api_key":"k"}`), pluginsdk.NewClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tt, err := c.(*Client).Tables(context.Background(), pluginsdk.TableOptions{Tables: []string{"*"}})
	if err != nil || len(tt) != 1 {
		t.Fatalf("tables = %v, err = %v", tt, err)
	}
}

func newTester(t *testing.T, h http.HandlerFunc) (pluginsdk.ConnectionTester, string) {
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return connectionTester(func(key string) (*ipwho.Client, error) {
		return ipwho.NewClient(key, ipwho.WithBaseURL(ts.URL), ipwho.WithMaxRetries(0))
	}), ts.URL
}

func TestConnectionTester(t *testing.T) {
	spec := []byte(`{"ips":["76.102.11.203"],"api_key":"dummy-good"}`)
	ctx := context.Background()

	ok, _ := newTester(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "dummy-good" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":{"ip":"76.102.11.203"}}`))
	})
	if err := ok(ctx, zerolog.Nop(), spec); err != nil {
		t.Fatalf("expected success: %v", err)
	}

	badKey, _ := newTester(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":"invalid_api_key"}`))
	})
	err := badKey(ctx, zerolog.Nop(), spec)
	var tce *pluginsdk.TestConnError
	if !errors.As(err, &tce) || tce.Code != codeInvalidCredentials {
		t.Fatalf("want %s, got %v", codeInvalidCredentials, err)
	}
	if strings.Contains(err.Error(), "dummy-good") {
		t.Fatalf("error leaks the key: %v", err)
	}

	// a reserved first address is "no data", not a failed connection; the sync skips it too
	notFound, _ := newTester(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"success":false,"message":"Reserved range/Invalid IP address"}`))
	})
	if err := notFound(ctx, zerolog.Nop(), []byte(`{"ips":["10.0.0.1"],"api_key":"dummy-good"}`)); err != nil {
		t.Fatalf("a documented 404 should pass: %v", err)
	}

	// 403 is access refused, not a bad key
	refused, _ := newTester(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) })
	err = refused(ctx, zerolog.Nop(), spec)
	if !errors.As(err, &tce) || tce.Code != codeConnectionFailed {
		t.Fatalf("a 403 should be %s, got %v", codeConnectionFailed, err)
	}

	err = ok(ctx, zerolog.Nop(), []byte(`{"ips":["nope"],"api_key":"k"}`))
	if !errors.As(err, &tce) || tce.Code != codeInvalidSpec {
		t.Fatalf("want %s, got %v", codeInvalidSpec, err)
	}
}

func TestSyncReturnsErrorOnInvalidKey(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":"invalid_api_key"}`))
	}))
	defer ts.Close()
	spec := `{"ips":["76.102.11.203","1.1.1.1"],"api_key":"dummy-secret-for-test"}`
	cl, err := Configure(context.Background(), zerolog.Nop(), []byte(spec), pluginsdk.NewClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := cl.(*Client)
	api, _ := ipwho.NewClient("dummy-secret-for-test", ipwho.WithBaseURL(ts.URL), ipwho.WithMaxRetries(0))
	c.api = api
	res := make(chan message.SyncMessage, 100)
	err = c.Sync(context.Background(), pluginsdk.SyncOptions{Tables: []string{"*"}}, res)
	if err == nil {
		t.Fatal("an invalid key must make Sync return an error")
	}
	if strings.Contains(err.Error(), "secret-for-test") {
		t.Fatalf("error leaks the key: %v", err)
	}
}
