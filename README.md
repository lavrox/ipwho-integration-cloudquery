# IPWho.org source plugin for CloudQuery

A [CloudQuery](https://www.cloudquery.io) source plugin that takes a list of IP addresses from its config, looks each one up with the [IPWho.org](https://www.ipwho.org) API and writes location, time zone, currency and network data to any CloudQuery destination.

- Table: [`ipwho_ips`](docs/tables/ipwho_ips.md), primary key `ip`
- API reference: [IPWho.org docs](https://www.ipwho.org/docs)
- Author: Lavrox
- Licence: MIT

## Quick start

A sync needs a source and a destination:

```yaml
kind: source
spec:
  name: ipwho
  path: ipwho/ipwho
  registry: cloudquery
  version: "v1.0.0"
  tables: ["ipwho_ips"]
  destinations: ["postgresql"]
  spec:
    ips:
      - 76.102.11.203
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

```bash
export IPWHO_API_KEY=...   # your IPWho.org API key
cloudquery sync config.yml
```

Full options and behaviour: [docs/overview.md](docs/overview.md).

## What it syncs, and what it does not

Synced: location (continent to city, postal code, coordinates, accuracy radius), time zone, flag, currency, and network (ASN number and organisation, ISP, organisation, domain).

Not synced, by design: the API's security fields, the connection type, the user agent block and the time zone's `current_time`. The plugin asks the API only for the location, time zone, flag, currency and connection objects. The connection object also carries `connection_type`; the plugin's response structs have no field for it, so it is discarded on decode and never stored or synced.

The API key travels in the `X-API-Key` header only. It is never put in a URL, logged or included in an error message, and the `Spec` type prints a redacted key.

## Build and test

Needs Go 1.27 or newer.

```bash
make test                  # go test -race ./...
go build -o ipwho-integration-cloudquery .   # plugin binary
make gen-docs              # regenerate docs/tables from the table definition
```

Run it against the real API with a local build (the key stays in the environment). [`test/config.yml`](test/config.yml) is a ready config that writes JSON files with the file destination:

```bash
go build -o ipwho-integration-cloudquery .
export IPWHO_API_KEY=...
cloudquery sync test/config.yml
```

## Publishing to the CloudQuery Hub

Publishing needs a CloudQuery account and a team on the Hub, and is done by a maintainer. The steps, from the [Hub publishing guide](https://www.cloudquery.io/docs/cli/integrations/creating-new-integration/publishing):

1. Create the integration definition on the Hub (kind `source`, name `ipwho`, team `ipwho`, matching `Team` in `plugin/plugin.go`).
2. `git tag v1.0.0 && git push origin v1.0.0`
3. `go run main.go package --docs-dir docs -m 'feat: initial release' v1.0.0 .`
4. `cloudquery login`, then `cloudquery plugin publish` (a draft, mutable version).
5. `cloudquery plugin publish -f` to finalise it (immutable, and listed on the Hub when the integration is public).

## Licence

MIT. See [LICENSE](LICENSE).
