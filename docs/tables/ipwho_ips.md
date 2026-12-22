# Table: ipwho_ips

Location, time zone, currency and network data from the IPWho.org API, one row per IP address listed in the plugin spec.

The primary key is `ip`. Every IPWho.org column except `ip` is NULL when the API has no value for the address (for example `region` and `city`). The `_cq_*` columns are added by CloudQuery.

| Name | Type | Description |
| --- | --- | --- |
| `_cq_id` | `uuid` | Internal CQ ID of the row |
| `_cq_parent_id` | `uuid` | Internal CQ ID of the parent row |
| `ip` (PK) | `utf8` | The IP address that was looked up. |
| `continent` | `utf8` | Continent name. |
| `continent_code` | `utf8` | Two-letter continent code. |
| `country` | `utf8` | Country name. |
| `country_code` | `utf8` | ISO 3166-1 alpha-2 country code. |
| `capital` | `utf8` | Capital city of the country. |
| `region` | `utf8` | Region, state or province name. NULL when the API has none. |
| `region_code` | `utf8` | Region code. NULL when the API has none. |
| `city` | `utf8` | City name. NULL when the API has none. |
| `postal_code` | `utf8` | Postal code. |
| `dial_code` | `utf8` | International dialling code of the country. |
| `is_in_eu` | `bool` | Whether the country is in the European Union. |
| `latitude` | `float64` | Approximate latitude in decimal degrees. |
| `longitude` | `float64` | Approximate longitude in decimal degrees. |
| `accuracy_radius` | `float64` | Accuracy radius of the coordinates, as reported by the API. |
| `timezone_name` | `utf8` | IANA time zone name, for example America/Los_Angeles. |
| `timezone_abbr` | `utf8` | Time zone abbreviation, for example PST. |
| `timezone_offset` | `int64` | Offset from UTC in seconds. |
| `timezone_is_dst` | `bool` | Whether daylight saving time was in effect at lookup time. |
| `timezone_utc` | `utf8` | Offset from UTC as text, for example -08:00. |
| `flag_icon` | `utf8` | Flag emoji of the country. |
| `flag_unicode` | `utf8` | Unicode code points of the flag emoji. |
| `currency_code` | `utf8` | ISO 4217 code of the country's currency. |
| `currency_symbol` | `utf8` | Currency symbol. |
| `currency_name` | `utf8` | Currency name. |
| `currency_name_plural` | `utf8` | Plural currency name. |
| `asn_number` | `int64` | Autonomous system number of the network that announces the address. |
| `asn_org` | `utf8` | Organisation that holds the autonomous system. |
| `isp` | `utf8` | Internet service provider, as reported by the network database. |
| `org` | `utf8` | Organisation using the address, as reported by the network database. |
| `domain` | `utf8` | Domain of the network operator. |
