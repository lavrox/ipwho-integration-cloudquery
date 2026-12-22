package services

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/cloudquery/plugin-sdk/v4/message"
	"github.com/cloudquery/plugin-sdk/v4/scheduler"
	"github.com/cloudquery/plugin-sdk/v4/schema"
	"github.com/lavrox/ipwho-integration-cloudquery/client"
	"github.com/lavrox/ipwho-integration-cloudquery/internal/ipwho"
	"github.com/rs/zerolog"
)

const testKey = "dummy-table-test-key"

func fixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../internal/ipwho/testdata/lookup.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sync runs the table against a fake API and returns the rows as column->value maps.
func syncRows(t *testing.T, ips []string, h http.HandlerFunc) ([]map[string]any, error) {
	t.Helper()
	return syncRowsC(t, ips, 0, h)
}

func syncRowsC(t *testing.T, ips []string, concurrency int, h http.HandlerFunc) ([]map[string]any, error) {
	t.Helper()
	ts := httptest.NewServer(h)
	defer ts.Close()
	api, err := ipwho.NewClient(testKey, ipwho.WithBaseURL(ts.URL), ipwho.WithMaxRetries(0))
	if err != nil {
		t.Fatal(err)
	}
	spec := client.Spec{IPs: ips, APIKey: testKey, Concurrency: concurrency}
	spec.SetDefaults()
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	table := IPsTable()
	tables := schema.Tables{table}
	schema.AddCqIDs(table)
	l := zerolog.New(zerolog.NewTestWriter(t))
	sched := scheduler.NewScheduler(scheduler.WithLogger(l))
	cl := client.New(l, spec, api)
	msgs, err := sched.SyncAll(context.Background(), cl, tables)
	if err == nil {
		err = cl.Err()
	}
	var rows []map[string]any
	for _, m := range msgs {
		ins, ok := m.(*message.SyncInsert)
		if !ok {
			continue
		}
		rec := ins.Record
		for i := 0; i < int(rec.NumRows()); i++ {
			row := map[string]any{}
			for c, f := range rec.Schema().Fields() {
				col := rec.Column(c)
				if col.IsNull(i) {
					row[f.Name] = nil
				} else {
					row[f.Name] = array.NewSlice(col, int64(i), int64(i+1)).(interface{ String() string }).String()
				}
			}
			rows = append(rows, row)
		}
	}
	return rows, err
}

func okHandler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != testKey {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":"invalid_api_key"}`))
			return
		}
		_, _ = w.Write(fixture(t))
	}
}

func TestIPsTableSync(t *testing.T) {
	rows, err := syncRows(t, []string{"76.102.11.203"}, okHandler(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d", len(rows))
	}
	r := rows[0]
	for _, col := range []string{"ip", "country", "country_code", "postal_code", "latitude", "timezone_name", "timezone_offset", "currency_code", "asn_number", "asn_org", "isp", "org", "domain", "flag_icon", "is_in_eu"} {
		if r[col] == nil {
			t.Errorf("column %s is NULL, want a value", col)
		}
	}
	// region and city are null in the API, so they must be NULL in the table
	for _, col := range []string{"region", "region_code", "city"} {
		if v, present := r[col]; !present || v != nil {
			t.Errorf("column %s = %v (present=%v), want NULL", col, v, present)
		}
	}
	if !strings.Contains(r["asn_number"].(string), "7922") || !strings.Contains(r["timezone_offset"].(string), "-28800") {
		t.Errorf("whole-number columns wrong: asn=%v offset=%v", r["asn_number"], r["timezone_offset"])
	}
}

// No column may exist for security signals, connection_type, user agent data or
// the always-changing current_time.
func TestTableHasNoSecurityColumns(t *testing.T) {
	for _, c := range IPsTable().Columns {
		n := strings.ToLower(c.Name)
		for _, banned := range []string{"security", "vpn", "tor", "threat", "proxy", "fraud", "risk", "connection_type", "conn_type", "user_agent", "useragent", "browser", "current_time", "hosting", "datacenter"} {
			if n == banned || strings.Contains(n, banned) && n != "isp" && n != "org" {
				// "tor" is a substring of nothing in our names; flag anything that matches
				t.Errorf("column %q looks like a banned field (%s)", c.Name, banned)
			}
		}
		if strings.Contains(strings.ToLower(c.Description), "threat") || strings.Contains(strings.ToLower(c.Description), "fraud") || strings.Contains(strings.ToLower(c.Description), "datacenter") {
			t.Errorf("column %q description mentions a banned concept: %s", c.Name, c.Description)
		}
	}
}

func TestSyncSkipsUnknownAddressAndKeepsGoing(t *testing.T) {
	rows, err := syncRows(t, []string{"10.0.0.1", "76.102.11.203"}, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/10.0.0.1") {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"success":false,"message":"Reserved range/Invalid IP address"}`))
			return
		}
		okHandler(t)(w, r)
	})
	if err != nil {
		t.Fatalf("a 404 must not fail the sync: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
}

func TestSyncFailsOnInvalidKey(t *testing.T) {
	var calls int32
	var ips []string
	for i := 1; i <= 40; i++ {
		ips = append(ips, "198.51.100."+itoa(i))
	}
	_, err := syncRows(t, ips, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":"invalid_api_key"}`))
	})
	if err == nil {
		t.Fatal("an invalid key must fail the sync")
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatalf("error leaks the key: %v", err)
	}
	// the first 401 cancels the run: only the lookups already in flight (at most the
	// concurrency) may have been sent, not all 40
	if n := atomic.LoadInt32(&calls); n > 8 {
		t.Fatalf("%d requests sent after a rejected key; the run should stop at once", n)
	}
}

func TestOutageStopsAfterConsecutiveFailures(t *testing.T) {
	var calls int32
	var ips []string
	for i := 1; i <= 60; i++ {
		ips = append(ips, "198.51.100."+itoa(i))
	}
	_, err := syncRows(t, ips, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(503)
	})
	if err == nil || !strings.Contains(err.Error(), "in a row") {
		t.Fatalf("want a stop-after-failures error, got %v", err)
	}
	if n := atomic.LoadInt32(&calls); n > 15 {
		t.Fatalf("%d requests sent during an outage; expected the run to stop early", n)
	}
	if len(err.Error()) > 4000 {
		t.Fatalf("error message is %d bytes; it should be capped", len(err.Error()))
	}
}

func TestNon404PageIsAFailureNotNoData(t *testing.T) {
	rows, err := syncRows(t, []string{"76.102.11.203"}, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte("<html>gateway</html>"))
	})
	if err == nil || len(rows) != 0 {
		t.Fatalf("a 404 page from a gateway must fail the sync; rows=%d err=%v", len(rows), err)
	}
}

func TestGenericJSON404IsAFailureNotNoData(t *testing.T) {
	rows, err := syncRows(t, []string{"76.102.11.203"}, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"statusCode":404,"error":"Not Found","message":"Route not found"}`))
	})
	if err == nil || len(rows) != 0 {
		t.Fatalf("a generic JSON 404 must fail the sync; rows=%d err=%v", len(rows), err)
	}
}

func TestRowKeyIsTheRequestedAddress(t *testing.T) {
	var ips []string
	for i := 1; i <= 25; i++ {
		ips = append(ips, "198.51.100."+itoa(i))
	}
	rows, err := syncRows(t, ips, okHandler(t)) // the fake API echoes 76.102.11.203 every time
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r["ip"].(string)] = true
	}
	if len(seen) != 25 {
		t.Fatalf("distinct ip values = %d, want 25", len(seen))
	}
}

func TestSyncManyIPs(t *testing.T) {
	var ips []string
	for i := 1; i <= 25; i++ {
		ips = append(ips, "198.51.100."+itoa(i))
	}
	rows, err := syncRows(t, ips, okHandler(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 25 {
		t.Fatalf("rows = %d, want 25", len(rows))
	}
}

func itoa(i int) string {
	const d = "0123456789"
	if i < 10 {
		return d[i : i+1]
	}
	return itoa(i/10) + d[i%10:i%10+1]
}

func TestOneFailedLookupKeepsOthersAndReportsError(t *testing.T) {
	rows, err := syncRows(t, []string{"1.1.1.1", "76.102.11.203"}, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/1.1.1.1") {
			w.WriteHeader(503)
			return
		}
		okHandler(t)(w, r)
	})
	if err == nil || !strings.Contains(err.Error(), "1.1.1.1") {
		t.Fatalf("want an error naming 1.1.1.1, got %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the one good row", len(rows))
	}
}

// Scattered failures separated by successes must not trip the "failed in a row" stop.
func TestSuccessResetsTheFailureCounter(t *testing.T) {
	var ips []string
	for i := 1; i <= 24; i++ {
		ips = append(ips, "198.51.100."+itoa(i))
	}
	var calls int32
	rows, err := syncRowsC(t, ips, 1, func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n%3 == 0 { // 8 failures, never two in a row
			w.WriteHeader(503)
			return
		}
		okHandler(t)(w, r)
	})
	if got := atomic.LoadInt32(&calls); got != 24 {
		t.Fatalf("%d requests sent, want all 24 (the run stopped early)", got)
	}
	if len(rows) != 16 {
		t.Fatalf("rows = %d, want 16", len(rows))
	}
	if err == nil || strings.Contains(err.Error(), "in a row") {
		t.Fatalf("want a failure error without an early stop, got %v", err)
	}
}

func TestFinalErrorListsAtMostTenFailures(t *testing.T) {
	var ips []string
	for i := 1; i <= 60; i++ {
		ips = append(ips, "198.51.100."+itoa(i))
	}
	var calls int32
	// alternate failure and success so the early stop never fires: 30 failures
	_, err := syncRowsC(t, ips, 1, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1)%2 == 1 {
			w.WriteHeader(503)
			return
		}
		okHandler(t)(w, r)
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	if n := strings.Count(err.Error(), "lookup of"); n != 10 {
		t.Fatalf("error lists %d failures, want 10", n)
	}
	if !strings.Contains(err.Error(), "and 20 more") {
		t.Fatalf("error does not give the remaining count: %v", err)
	}
}
