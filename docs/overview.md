This CloudQuery source plugin looks up IP addresses with the [IPWho.org](https://www.ipwho.org) IP geolocation API and loads the results into any CloudQuery destination (PostgreSQL, BigQuery, Snowflake, S3 and others). You list the addresses in the plugin config, and each one becomes a row with its location, time zone, currency and network details.

Typical uses: add a country, city and network owner to the public IPs you already store, join them against other CloudQuery data in SQL, or keep a snapshot of where a list of addresses sits.

## What is synced

One table, `ipwho_ips`, with one row per address:

- Location: continent, country, region, city, postal code, latitude, longitude, accuracy radius, capital, dialling code and whether the country is in the EU. Region and city can be empty for some addresses.
- Time zone: IANA name, abbreviation, UTC offset and daylight saving flag.
- Flag and currency of the country.
- Network: autonomous system number and organisation, ISP, organisation and domain.

The plugin does not sync the API's security fields, the connection type or the user agent block, and the time zone's "current time" is left out because it changes on every call.

## Requirements

An IPWho.org API key. Create one at [ipwho.org](https://www.ipwho.org/signup) and keep it in an environment variable. The plugin sends it in the `X-API-Key` header, never in the URL.

## Configuration

A sync needs a source and a destination. This example loads two addresses into PostgreSQL (the destination block is trimmed to its essentials; see the [PostgreSQL destination](https://www.cloudquery.io/hub/plugins/destination/cloudquery/postgresql) for its options):

```yaml
kind: source
spec:
  name: ipwho
  path: lavrox/ipwho
  registry: cloudquery
  version: "v1.0.0"
  tables: ["ipwho_ips"]
  destinations: ["postgresql"]
  spec:
    ips:
      - 76.102.11.203
      - 2606:4700:4700::1111
    api_key: "${IPWHO_API_KEY}"
---
kind: destination
spec:
  name: postgresql
  path: cloudquery/postgresql
  registry: cloudquery
  version: "VERSION_FROM_THE_HUB"
  spec:
    connection_string: "${POSTGRESQL_CONNECTION_STRING}"
```

Run it with the key in the environment:

```bash
export IPWHO_API_KEY=...   # your IPWho.org API key
cloudquery sync config.yml
```

### Source spec options

| Option | Type | Description |
| --- | --- | --- |
| `ips` | list of strings, required | IPv4 or IPv6 addresses to look up. Duplicates are removed and IPv6 is written in its canonical form. CIDR ranges and IPv6 zones are not accepted. |
| `api_key` | string | Your IPWho.org API key. Write `"${IPWHO_API_KEY}"` so the CLI reads it from the environment. If left out, the plugin reads the `IPWHO_API_KEY` environment variable. |
| `concurrency` | integer, default `4` (1 to 50) | Lookups in flight at once. |

Other keys in the source `spec` are rejected.

### Behaviour worth knowing

- One API request is made per address on each sync, plus any retries. The `ip` column holds the address as written in `ips` (canonical form).
- Reserved and private addresses (for example `10.0.0.1`) are not known to the API. The plugin logs a warning for them and carries on.
- Rate-limit (429) and server (5xx) answers are retried a few times with a pause between attempts. If the API asks for a pause longer than 30 seconds (in `Retry-After`, as seconds or a date), the lookup fails instead of retrying early.
- A rejected API key (401) or a refused request (403) stops the sync with an error. Any other failed lookup is reported when the sync ends, and the remaining addresses are still looked up, until five lookups in a row fail; then the sync stops.
- By default CloudQuery writes in `overwrite-delete-stale` mode, so rows for addresses you remove from `ips` are deleted on the next sync. Destinations that cannot delete rows (for example the file destination) need `write_mode: append` in the destination block. The table's primary key is `ip`, so destinations such as PostgreSQL update a row in place on the next sync.
