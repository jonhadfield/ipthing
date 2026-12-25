# AGENTS.md

IPThing shows clients their connection details (IP, headers, TLS). Build/test/run commands live in the `Makefile` and `README.md`.

## Deployment: no reverse proxy

Production runs as a **systemd-managed binary on a public VM**, not in a container or Kubernetes. A Docker image exists for packaging/CI scanning, not as the live deploy path.

Run this service **directly on the public interface** (or with TLS terminated on the process itself via AutoTLS). Do **not** put nginx, Caddy, a cloud LB, or similar in front.

A proxy breaks the product: `RemoteAddr` becomes the proxy, and trusting `X-Forwarded-For` / `X-Real-IP` / `Cf-Connecting-Ip` invites spoofing unless the edge strips client-supplied values. The intended source of truth for the client IP is the TCP peer (`RemoteAddr`), with forwarding headers shown as request metadata only.

When changing IP extraction, middleware, or Echo `IPExtractor`, preserve direct-connection semantics (`echo.ExtractIPDirect()` or equivalent). Do not reintroduce header-first IP trust for “convenience.”

## Protocols

HTTPS serves HTTP/1.1 and HTTP/2 on TCP 443. HTTP/3 (QUIC) listens on **UDP 443** and is advertised via `Alt-Svc`. Allow UDP/443 on both the host firewall and any cloud firewall in front of the VM — host rules alone are not enough if the cloud firewall drops UDP.

## Hostnames and redirects

Every hostname the site serves over HTTPS, including `www.ipthing.net`, `ip.ipthing.net`, `ipv4.ipthing.net`, and `ipv6.ipthing.net`, must be in `IPTHING_HOST_WHITELIST` (`hostWhitelist`). AutoTLS refuses a certificate for any other host, so the TLS handshake fails.

`www.*` gets a 301 to the apex, keeping the scheme (Echo `NonWWWRedirect`). Plain HTTP stays fully available: do not redirect HTTP to HTTPS or send HSTS, as users rely on `http://` (e.g. `curl http://ipthing.net` where TLS is broken). The `rel="canonical"` tag points search engines at `https://ipthing.net/`.

`ipv4.ipthing.net` should be DNS A-only and `ipv6.ipthing.net` AAAA-only (not proxied). The inspector sets `FamilyHost` to `ipv4` or `ipv6` for those Host values so the HTML can label the forced family.

`ip.ipthing.net` is dual-stack (A and AAAA, not proxied). Every path on that host returns the peer address as `text/plain` with a trailing newline — the same body as `/ip` — including for browser User-Agents.

## Hardening (do not weaken casually)

These limits exist to keep a public inspector from being an easy resource sink:

- Rate limit: **5 req/s per IP**, burst **10** (favicon paths skipped); **one shared store** across HTTP + HTTPS/H3 listeners
- Body size: **1 MiB** max; request bodies are inspected for size only and **never stored**
- Async DB persist: bounded queue (**256**) with **4** workers; drops under pressure rather than unbounded goroutines
- Server timeouts: **5s** read headers, **10s** read, **15s** write, **60s** idle (+ HTTP/3 idle 60s)
- Handler bound: Echo `ContextTimeout` **8s**; prefer this over Echo’s discouraged `Timeout` middleware
- ipinfo.io: at most **8** concurrent API fetches; DB geo cache TTL **24h** (stale cache returned on fetch failure)
- XSS: responses use `html/template` escaping plus a tight CSP (inline CSS only, no scripts)
- Operational request logs include the TCP peer IP, method, path, and status so host security tooling can attribute probes. Query strings and User-Agent are omitted from these logs. Forwarding headers are never trusted as the client IP. Analytics still live in the DB when configured
- CI runs tests + `govulncheck`; `make release-docker` scans the image with Trivy before push

Crawl aids: `/robots.txt`, `/sitemap.xml`, `/llms.txt`, and HTML meta/canonical on `/`, `/curl`, `/ipv6`, `/headers`, `/tls`, and `/privacy`. Docs HTML routes accept HEAD (200, empty body) so crawlers that probe with HEAD are not 405'd. `GET`/`HEAD` `/ip` and every path on `ip.ipthing.net` return the peer address as `text/plain` (not an HTML docs page; omit from the sitemap). Register the site in Google Search Console after deploy. Responses include `X-IPThing-Version: <tag>-<sha>` (from build ldflags).

Privacy wording lives in `PRIVACY.md` and `/privacy`. Retention is indefinite by design; do not add automatic purge unless the operator asks.

## Related project

Aggregate traffic charts live at [stats.ipthing.net](https://stats.ipthing.net/), built from the read-only analysis repo [jonhadfield/ipthing-analysis](https://github.com/jonhadfield/ipthing-analysis). That project is separate from this Go service; keep DB credentials for it read-only.
