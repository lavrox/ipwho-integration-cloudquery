This CloudQuery source plugin looks up IP addresses with the [IPWho.org](https://www.ipwho.org) IP geolocation API and loads the results into any CloudQuery destination (PostgreSQL, BigQuery, Snowflake, S3 and others). You list the addresses in the plugin config, and each one becomes a row with its location, time zone, currency and network details.

Typical uses: add a country, city and network owner to the public IPs you already store, join them against other CloudQuery data in SQL, or keep a snapshot of where a list of addresses sits.

## What is synced

One table, [`ipwho_ips`](tables/ipwho_ips.md), with one row per address:

- Location: continent, country, region, city, postal code, latitude, longitude, accuracy radius, capital, dialling code and whether the country is in the EU. Region and city can be empty for some addresses.
- Time zone: IANA name, abbreviation, UTC offset and daylight saving flag.
- Flag and currency of the country.
- Network: autonomous system number and organisation, ISP, organisation and domain.

The plugin does not sync the API's security fields, the connection type or the user agent block, and the time zone's "current time" is left out because it changes on every call.

## Requirements

An IPWho.org API key. Create one at [ipwho.org](https://www.ipwho.org/signup) and keep it in an environment variable. The plugin sends it in the `X-API-Key` header, never in the URL.

## Configuration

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
```

Run it with the key in the environment:

```bash
export IPWHO_API_KEY=...   # your IPWho.org API key
cloudquery sync config.yml
```

### Source spec options

| Option | Type | Description |
| --- | --- | --- |
| `ips` | list of strings, required | IPv4 or IPv6 addresses to look up. Duplicates are removed. CIDR ranges and IPv6 zones are not accepted. |
| `api_key` | string | Your IPWho.org API key. Write `"${IPWHO_API_KEY}"` so the CLI reads it from the environment. If left out, the plugin reads the `IPWHO_API_KEY` environment variable. |
| `concurrency` | integer, default `4` (1 to 50) | Lookups in flight at once. |

### Behaviour worth knowing

- One API request is made per address on each sync.
- Reserved and private addresses (for example `10.0.0.1`) are not known to the API. The plugin logs a warning for them and carries on.
- A rejected API key stops the sync with an error. A failed lookup of a single address (after retries on rate limits and server errors) is reported at the end of the sync, and the other addresses still load.
- With destinations that cannot delete rows, set `write_mode: append` on the source. The table's primary key is `ip`, so overwrite destinations such as PostgreSQL update the row on the next sync.
