package services

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync/atomic"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/cloudquery/plugin-sdk/v4/schema"
	"github.com/lavrox/ipwho-integration-cloudquery/client"
	"github.com/lavrox/ipwho-integration-cloudquery/internal/ipwho"
	"golang.org/x/sync/errgroup"
)

// column describes one output column and how to read it from a lookup.
type column struct {
	name string
	typ  arrow.DataType
	desc string
	get  func(*ipwho.Lookup) any
}

var (
	str = arrow.BinaryTypes.String
	i64 = arrow.PrimitiveTypes.Int64
	f64 = arrow.PrimitiveTypes.Float64
	boo = arrow.FixedWidthTypes.Boolean
)

// s, b, f and n turn a nullable API field into a value for the column, or an
// untyped nil (a NULL in the destination) when the API sent null.
func s(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func b(p *bool) any {
	if p == nil {
		return nil
	}
	return *p
}

func f(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

// n is for whole numbers that the API documents as "number" (ASN, UTC offset).
func n(p *float64) any {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return nil
	}
	return int64(math.Round(*p))
}

// columns is the full list of synced fields. Security fields, connection_type,
// the userAgent block and the changing current_time are deliberately absent.
var columns = []column{
	{"continent", str, "Continent name.", func(l *ipwho.Lookup) any { return s(l.GeoLocation.Continent) }},
	{"continent_code", str, "Two-letter continent code.", func(l *ipwho.Lookup) any { return s(l.GeoLocation.ContinentCode) }},
	{"country", str, "Country name.", func(l *ipwho.Lookup) any { return s(l.GeoLocation.Country) }},
	{"country_code", str, "ISO 3166-1 alpha-2 country code.", func(l *ipwho.Lookup) any { return s(l.GeoLocation.CountryCode) }},
	{"capital", str, "Capital city of the country.", func(l *ipwho.Lookup) any { return s(l.GeoLocation.Capital) }},
	{"region", str, "Region, state or province name. NULL when the API has none.", func(l *ipwho.Lookup) any { return s(l.GeoLocation.Region) }},
	{"region_code", str, "Region code. NULL when the API has none.", func(l *ipwho.Lookup) any { return s(l.GeoLocation.RegionCode) }},
	{"city", str, "City name. NULL when the API has none.", func(l *ipwho.Lookup) any { return s(l.GeoLocation.City) }},
	{"postal_code", str, "Postal code.", func(l *ipwho.Lookup) any { return s(l.GeoLocation.PostalCode) }},
	{"dial_code", str, "International dialling code of the country.", func(l *ipwho.Lookup) any { return s(l.GeoLocation.DialCode) }},
	{"is_in_eu", boo, "Whether the country is in the European Union.", func(l *ipwho.Lookup) any { return b(l.GeoLocation.IsInEU) }},
	{"latitude", f64, "Approximate latitude in decimal degrees.", func(l *ipwho.Lookup) any { return f(l.GeoLocation.Latitude) }},
	{"longitude", f64, "Approximate longitude in decimal degrees.", func(l *ipwho.Lookup) any { return f(l.GeoLocation.Longitude) }},
	{"accuracy_radius", f64, "Accuracy radius of the coordinates, as reported by the API.", func(l *ipwho.Lookup) any { return f(l.GeoLocation.AccuracyRadius) }},
	{"timezone_name", str, "IANA time zone name, for example America/Los_Angeles.", func(l *ipwho.Lookup) any { return s(l.Timezone.Name) }},
	{"timezone_abbr", str, "Time zone abbreviation, for example PST.", func(l *ipwho.Lookup) any { return s(l.Timezone.Abbr) }},
	{"timezone_offset", i64, "Offset from UTC in seconds.", func(l *ipwho.Lookup) any { return n(l.Timezone.Offset) }},
	{"timezone_is_dst", boo, "Whether daylight saving time was in effect at lookup time.", func(l *ipwho.Lookup) any { return b(l.Timezone.IsDST) }},
	{"timezone_utc", str, "Offset from UTC as text, for example -08:00.", func(l *ipwho.Lookup) any { return s(l.Timezone.UTCOffset) }},
	{"flag_icon", str, "Flag emoji of the country.", func(l *ipwho.Lookup) any { return s(l.Flag.Icon) }},
	{"flag_unicode", str, "Unicode code points of the flag emoji.", func(l *ipwho.Lookup) any { return s(l.Flag.Unicode) }},
	{"currency_code", str, "ISO 4217 code of the country's currency.", func(l *ipwho.Lookup) any { return s(l.Currency.Code) }},
	{"currency_symbol", str, "Currency symbol.", func(l *ipwho.Lookup) any { return s(l.Currency.Symbol) }},
	{"currency_name", str, "Currency name.", func(l *ipwho.Lookup) any { return s(l.Currency.Name) }},
	{"currency_name_plural", str, "Plural currency name.", func(l *ipwho.Lookup) any { return s(l.Currency.NamePlural) }},
	{"asn_number", i64, "Autonomous system number of the network that announces the address.", func(l *ipwho.Lookup) any { return n(l.Connection.ASNNumber) }},
	{"asn_org", str, "Organisation that holds the autonomous system.", func(l *ipwho.Lookup) any { return s(l.Connection.ASNOrg) }},
	{"isp", str, "Internet service provider, as reported by the network database.", func(l *ipwho.Lookup) any { return s(l.Connection.ISP) }},
	{"org", str, "Organisation using the address, as reported by the network database.", func(l *ipwho.Lookup) any { return s(l.Connection.Org) }},
	{"domain", str, "Domain of the network operator.", func(l *ipwho.Lookup) any { return s(l.Connection.Domain) }},
}

func IPsTable() *schema.Table {
	cols := schema.ColumnList{{
		Name:        "ip",
		Type:        str,
		Description: "The IP address that was looked up.",
		PrimaryKey:  true,
		NotNull:     true,
		Resolver: func(_ context.Context, _ schema.ClientMeta, r *schema.Resource, c schema.Column) error {
			return r.Set(c.Name, r.Item.(*ipwho.Lookup).IP)
		},
	}}
	for _, col := range columns {
		col := col
		cols = append(cols, schema.Column{
			Name:        col.name,
			Type:        col.typ,
			Description: col.desc,
			Resolver: func(_ context.Context, _ schema.ClientMeta, r *schema.Resource, c schema.Column) error {
				return r.Set(c.Name, col.get(r.Item.(*ipwho.Lookup)))
			},
		})
	}
	return &schema.Table{
		Name:        "ipwho_ips",
		Title:       "IPWho.org IPs",
		Description: "Location, time zone, currency and network data from the IPWho.org API, one row per IP address listed in the plugin spec.",
		Resolver:    fetchIPs,
		Columns:     cols,
	}
}

// maxConsecutiveFailures stops a run when this many lookups in a row fail for a
// reason that is not about one address (rate limit, server error, network). It
// avoids retrying thousands of addresses against a spent quota or an outage.
const maxConsecutiveFailures = 5

// fetchIPs looks every listed address up. An address the API does not know (a
// documented HTTP 404) is skipped with a warning. A rejected key (401) or a
// refused request (403) stops the whole run. Any other failure is recorded and
// the remaining addresses still run, until several fail in a row; then the run
// stops. The sync ends with an error listing the failures.
func fetchIPs(ctx context.Context, meta schema.ClientMeta, _ *schema.Resource, res chan<- any) error {
	c := meta.(*client.Client)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		g           errgroup.Group
		consecutive atomic.Int32
	)
	g.SetLimit(c.Spec.Concurrency)
	for _, ip := range c.Spec.IPs {
		ip := ip
		g.Go(func() error {
			if ctx.Err() != nil {
				return nil
			}
			l, err := c.IPWho.Lookup(ctx, ip)
			if err != nil {
				var apiErr *ipwho.APIError
				switch {
				case errors.As(err, &apiErr) && apiErr.IsNotFound():
					consecutive.Store(0)
					c.Logger.Warn().Str("ip", ip).Str("reason", apiErr.Message).Msg("IPWho.org has no data for this address; skipping")
				case errors.As(err, &apiErr) && (apiErr.IsInvalidKey() || apiErr.IsAccessRefused()):
					c.RecordError(fmt.Errorf("lookup of %s: %w", ip, err))
					cancel() // every other lookup would fail the same way
				case ctx.Err() != nil:
					// stopped by the cancel above or by the caller
				default:
					c.Logger.Error().Err(err).Str("ip", ip).Msg("lookup failed")
					c.RecordError(fmt.Errorf("lookup of %s: %w", ip, err))
					if consecutive.Add(1) >= maxConsecutiveFailures {
						c.RecordError(fmt.Errorf("stopping after %d failed lookups in a row", maxConsecutiveFailures))
						cancel()
					}
				}
				return nil
			}
			consecutive.Store(0)
			// the key of the row is the canonical address from the spec, not the API's spelling of it
			l.IP = ip
			select {
			case res <- l:
			case <-ctx.Done():
			}
			return nil
		})
	}
	_ = g.Wait()
	return joinErrors(c.Errors())
}

// joinErrors keeps the first few errors and a count so a long outage does not
// produce a huge error message.
func joinErrors(errs []error) error {
	const keep = 10
	if len(errs) > keep {
		extra := fmt.Errorf("… and %d more", len(errs)-keep)
		errs = append(append([]error(nil), errs[:keep]...), extra)
	}
	return errors.Join(errs...)
}
