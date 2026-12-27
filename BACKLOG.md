# Session backlog

Living list from mix what’s-next passes. Not a commitment; reorder or drop freely.

## Done recently

- Drop docs-page `FAQPage` JSON-LD; keep visible FAQ and BreadcrumbList.
- Use same-origin relative URLs in `site.webmanifest`.
- Run CI tests with `-race`.
- Refresh sitemap `lastmod` after the docs HTML change.
- Ship `main` to production on 2026-12-27 with `ip.ipthing.net` plaintext.
- Point crawlers and the curl FAQ at `ip.ipthing.net`; `make test` honors `-race`.
- Log the TCP peer IP in request logs so CrowdSec can attribute HTTP probes.
- Remove leftover `/opt/ipthing/ipthing.bak.*` binaries on bob (2026-12-27).
- DuckDuckGo snippet: drop homepage `FAQPage` JSON-LD; `data-nosnippet` on FAQ (visible FAQ unchanged).
- Bump `github.com/go-sql-driver/mysql` to 1.11.0.
- Cover `altSvcMiddleware` (QUIC Alt-Svc header wiring).
- Refresh `make setup` to `go install …@latest` (drop `go get -u` / cover install).
- Raise `logger.go` coverage (syslog write / Echo logger arms).
- OWASP ZAP in CI: optional local baseline only; do not full-scan production (investigated 2026-11-28).

## Open

_(none)_
