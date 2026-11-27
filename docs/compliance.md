# Crawling Compliance

Per-site record of robots.txt rules, terms, content licensing and planned crawl limits (requirements COMP-1 to COMP-5; report section REP-8).

**A site may only be crawled live after its section here is complete and the user has explicitly authorized it.** Until Milestone 3 adds robots.txt enforcement and the shared per-domain rate limiter, the crawler refuses real-site fetching entirely (D-27).

### Before any live crawling (all sites)

Live fetching stays disabled in code (`FetchEnabled: false`, D-32) until **all** of these hold:

1. robots.txt is fetched and enforced for every URL (POL-1). **Implemented in Milestone 3, Checkpoint B** (D-45, D-46).
2. The per-domain rate limit is shared by all workers through Redis (POL-2). **Implemented in Milestone 3, Checkpoint B** (D-47).
3. `CRAWLER_CONTACT` is set; the crawler refuses live fetching without it (D-33).
4. HTTP 429 and `Retry-After` are handled: no attempt before the server's delay, and backoff on repeated throttling (D-36).
5. The site's section below is complete, and the user has explicitly authorized live crawling of that site.

---

## Site A — bips.dev

**Status: reviewed 2026-11-26. Live crawling NOT yet authorized.** Three test fixtures fetched with explicit authorization on 2026-11-26 (see below).

### How this was checked

Exactly two requests were sent to bips.dev on 2026-11-26 at 13:30 UTC, one at a time, with the project User-Agent `BlockchainGovernanceWatch/0.1 (+https://github.com/LaylaAbboud02/blockchain-governance-watch)`:

| Request | Result |
|---|---|
| `GET https://bips.dev/robots.txt` | 200, `text/plain`, 71 bytes |
| `GET https://bips.dev/` | 200, `text/html`, 67 KB |

Licensing was checked on GitHub, through the GitHub API, not on bips.dev: the [nickmonad/bips.dev](https://github.com/nickmonad/bips.dev) source repository and the [bitcoin/bips](https://github.com/bitcoin/bips) repository.

### robots.txt

```
User-agent: *
Disallow:
Allow: /
Sitemap: https://bips.dev/sitemap.xml
```

- All paths are allowed for all user agents. There is no `Crawl-delay`.
- A sitemap is advertised. (The earlier preliminary note did not mention it.)

### Terms of service

- **No terms of service, usage policy or scraping policy was found.** The home page links only to `/`, `/authors`, `/status`, the GitHub source repository, the author's blog and a donation page. The source repository's README has no usage terms.
- Not finding any terms is not the same as permission. We treat the site conservatively: polite rate, robots.txt honored, no load spikes.
- The site is static (generated with Zola), served through Cloudflare with `cache-control: public, max-age=0, s-maxage=300`. Requests got normal 200 responses with no bot challenge. If a challenge ever appears, the crawler must stop, not bypass it (COMP-5).

### Content ownership and licensing

- Site footer: content is owned and licensed by the respective authors; the website makes no claim of ownership.
- Site code (templates, CSS) is under the **MIT** licence (GitHub: `nickmonad/bips.dev`).
- Content comes from `bitcoin/bips` (a Git submodule). That repository has no single licence; **each BIP declares its own licence** in its `License:` header, per BIP 2.
- Some older BIPs have no `License:` header (for example, BIP 1). Such BIPs are not used as committed test fixtures.

### Planned crawl behavior (Milestone 3, after authorization)

| Setting | Plan |
|---|---|
| Rate limit | **1 request/second** for `bips.dev`, shared across all workers (Redis). |
| robots.txt | Fetched and checked before every URL (POL-1). |
| Conditional requests | Server sends a weak `ETag` and `Last-Modified`; use them on re-crawls (DED-3). |
| Scope | Host `bips.dev`, https only; individual BIP pages (`/<number>/`). The home page lists 219 BIP links, enough for the ≥100 documents requirement (DEL-3). |
| Identification | `BlockchainGovernanceWatch/0.1 (+<repository URL>; <CRAWLER_CONTACT>)`; the contact comes from configuration and is mandatory before live crawling (COMP-3, D-33). |
| Throttling | HTTP 429 and `Retry-After` handled before the first live request (D-36). |

### Test fixtures (fetched 2026-11-26 with explicit authorization)

Three BIP pages, chosen for explicit permissive licences and structural variety. Fetched once each, one at a time, at 13:37 UTC; all returned 200 with no redirects:

| Page | BIP licence | Why |
|---|---|---|
| `https://bips.dev/9/` | PD (public domain) | Contains tables (the extra content type, D-11) |
| `https://bips.dev/173/` | BSD-2-Clause | Tables and code blocks |
| `https://bips.dev/3/` | BSD-2-Clause | Written in Markdown upstream (most BIPs are MediaWiki), so it checks both rendering paths |

Saved unmodified under `internal/sites/bips/testdata/`. Its README records each file's source URL, fetch time, size and BIP licence, plus the MIT notice for the site markup. In total, bips.dev received 5 requests from this project: 2 for the compliance check and 3 fixtures.

---

## Site B — gov.tools

**Status: preliminary only.** See [architecture.md §8](architecture.md) for the preliminary findings and risk R-2. To be completed before its adapter milestone.

## Site C — bitcointalk.org

**Status: preliminary only.** See [architecture.md §8](architecture.md) for the preliminary findings and risk R-3. To be completed before its adapter milestone.
