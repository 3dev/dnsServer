# dnsServer — Local DNS Simulator & Embedded Web UI

A lightweight, self-contained DNS server (UDP + TCP) with an embedded web UI and Cobra-powered CLI, built for **local development, QA/integration testing, and simulating domains, subdomains, and DNS zone records** without modifying `/etc/hosts` or external DNS providers.

Define a zone (such as `example.com`), attach records for the apex (`@`), subdomains (`dl`, `api.v1`), wildcards (`*`, `*.dev`), or service labels (`_http._tcp`), click **Save**, and any DNS client querying the server immediately resolves the new records. All changes persist atomically to a local JSON file.

## Features

- **Domain & Subdomain Simulation** — Simulate root domains, nested subdomains, wildcard records, CNAME chains, and RFC 4592 empty non-terminals for testing apps, microservices, reverse proxies, and multi-tenant routing.
- **Standard DNS Record Support** — `A`, `AAAA`, `CNAME` (per-host exclusivity per RFC 1034), `TXT` (automatic 255-byte chunking), `MX`, `NS`, `SRV`, and `PTR` with per-record TTL.
- **Instant Live Updates** — Saving or editing a record in the web UI or REST API updates the in-memory FQDN index immediately and persists atomically to disk.
- **Configurable Forwarding or Authoritative-Only Mode** — Forward unknown domains to an upstream resolver (e.g. `1.1.1.1:53`, UDP with automatic TCP fallback on truncation), or disable forwarding to return authoritative `NXDOMAIN`.
- **Embedded Web UI** — Single-binary frontend with live FQDN preview, search/filter, runtime upstream settings modal, built-in DNS lookup tester with copyable `dig` command, and automatic/manual light & dark mode toggle.
- **Cobra CLI** — Built-in commands (`serve`, `lookup`, `config`, `version`) and flags with full `flags > env > YAML > defaults` precedence.

## Installation

Install the binary directly with `go install`:

```bash
go install github.com/3dev/dnsServer@latest
```

Make sure Go's bin directory (`$(go env GOPATH)/bin` or `$GOBIN`) is on your `PATH`.

Or run from a local clone:

```bash
git clone https://github.com/3dev/dnsServer.git
cd dnsServer
go run .
```

## Running & Command-Line Usage

The CLI is built with [`github.com/spf13/cobra`](https://github.com/spf13/cobra). Running `dnsServer` with no subcommand starts the server (equivalent to `dnsServer serve`).

### Subcommands

| Command | Description |
| --- | --- |
| `dnsServer` / `dnsServer serve` | Start the DNS server (UDP + TCP) and embedded web UI |
| `dnsServer lookup <domain> [type]` | Query a running DNS server (defaults to type `A` and local `--dns-addr`) |
| `dnsServer config` | Print the effective resolved configuration as JSON |
| `dnsServer version` | Print the `dnsServer` version |
| `dnsServer help [command]` | Show help for any command or flag |

### Examples

```bash
# Start with defaults (or ./config/config.yaml if present)
dnsServer

# Start explicitly with custom ports and a dedicated test data file
dnsServer serve --dns-addr 127.0.0.1:5353 --http-addr 127.0.0.1:8080 --data-file ./test-records.json

# Authoritative-only simulation mode (no upstream forwarding; unknown domains return NXDOMAIN)
dnsServer serve --upstream-enabled=false --log-level debug

# Load a specific YAML config file and override one flag
dnsServer serve -c ./config/config.yaml --log-format json

# Inspect the effective configuration after merging defaults, YAML, env vars, and flags
dnsServer config

# Query your running simulator using the built-in CLI client
dnsServer lookup dl.example.com
dnsServer lookup example.com TXT --tcp
dnsServer lookup dl.example.com A --server 127.0.0.1:5354

# Show all available flags
dnsServer --help
```

> **Note:** Binding to standard DNS port `:53` on Linux requires root privileges or granting the capability to the binary:
> ```bash
> sudo setcap cap_net_bind_service=+ep "$(command -v dnsServer)"
> ```

### Configuration & Precedence

Settings resolve in strict order from highest to lowest priority:

**CLI flags > Environment variables > YAML config file (`-c` / `./config/config.yaml`) > Built-in defaults**

| CLI Flag | YAML Key | Env Var | Default | Description |
| --- | --- | --- | --- | --- |
| `-c, --config` | — | — | `./config/config.yaml` | Path to YAML config file |
| `--dns-addr` | `dns_addr` | `DNS_ADDR` | `:5353` | Listen address for DNS server (UDP & TCP) |
| `--http-addr` | `http_addr` | `HTTP_ADDR` | `:8080` | Listen address for web UI & REST API |
| `-d, --data-file` | `data_file` | `DATA_FILE` | `./data/records.json` | JSON persistence file path |
| `--upstream-enabled` | `upstream_enabled` | `UPSTREAM_ENABLED` | `true` | Forward unknown domains upstream (`false` = `NXDOMAIN`) |
| `--upstream-addr` | `upstream_addr` | `UPSTREAM_ADDR` | `1.1.1.1:53` | Default upstream DNS resolver (`host:port`) |
| `--default-ttl` | `default_ttl` | `DEFAULT_TTL` | `300` | Default TTL in seconds when omitted on a record |
| `--log-level` | `log_level` | `LOG_LEVEL` | `info` | Log level: `debug`, `info`, `warn`, or `error` |
| `--log-format` | `log_format` | `LOG_FORMAT` | `text` | Log format: `text` or `json` |

*(Note: this repository's sample [config/config.yaml](config/config.yaml) currently sets `dns_addr: ":5354"` and `http_addr: ":8484"`, so running inside the repo picks up those ports unless overridden by env vars or CLI flags.)*

## Simulating Domains & Subdomains

Create a root zone (e.g. `example.com`) and attach records with an optional `host`:

| Host | Resolved FQDN | Example |
| --- | --- | --- |
| `` (blank) or `@` | `example.com` | `A 10.0.0.1` |
| `dl` | `dl.example.com` | `A 10.0.9.1` |
| `api.v1` | `api.v1.example.com` | `AAAA 2001:db8::1` |
| `*` | `*.example.com` | `A 10.0.0.99` |
| `*.dev` | `*.dev.example.com` | `A 10.0.2.99` |
| `_http._tcp` | `_http._tcp.example.com` | `SRV 10 5 8080 app.example.com` |

- Entering a full name such as `dl.example.com` in the `host` field automatically normalizes it to `dl`.
- RFC 1034 `CNAME` exclusivity is enforced **per host** (so `@` can have an `A` record while `www` has a `CNAME`).
- RFC 4592 empty non-terminals are honored (if `api.dev.example.com` exists, querying `dev.example.com` returns `NOERROR` NODATA instead of matching `*.example.com`).
- Sub-zones deterministically take precedence over parent zones if both define the same FQDN.

## REST API

- `GET /api/v1/health` — Server status, DNS listen address, domain count, upstream mode
- `GET /api/v1/domains?q=...` — List/filter configured domains (matches zone name, notes, host, FQDN, record type, or value)
- `GET /api/v1/domains/:id` — Get a domain by ID
- `POST /api/v1/domains` — Create a domain (immediately resolvable)
- `PUT /api/v1/domains/:id` — Update a domain (immediately resolvable)
- `DELETE /api/v1/domains/:id` — Delete a domain
- `GET /api/v1/settings/upstream` — Get active upstream forwarding settings
- `PUT /api/v1/settings/upstream` — Update upstream forwarding settings
- `GET /api/v1/lookup?name=dl.example.com&type=A` — Run a live DNS query test

## Query Examples

```bash
# Built-in CLI lookup
dnsServer lookup dl.example.com A

# Standard DNS tools
dig @127.0.0.1 -p 5353 example.com A
dig @127.0.0.1 -p 5353 dl.example.com A
dig @127.0.0.1 -p 5353 example.com TXT
dig @127.0.0.1 -p 5353 anything.example.com A
nslookup -port=5353 dl.example.com 127.0.0.1
```

## Development & Testing

```bash
go test -race -cover ./...
go vet ./...
```
