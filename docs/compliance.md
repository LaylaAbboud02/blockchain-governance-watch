# Crawling Compliance

Per-site record of robots.txt rules, terms, content licensing and planned crawl limits (requirements COMP-1 to COMP-5; report section REP-8).

**A site may only be crawled live after its section here is complete and the user has explicitly authorized it.** Enabling a site in code is its own reviewed change (D-32, D-49); since Checkpoint E2 only bips.dev is enabled, and it is fetched only with `CRAWLER_CONTACT` set and the site-wide stop in place (D-54). Enabling it does not authorize a crawl.

### Before any live crawling (all sites)

A site is enabled in code (`FetchEnabled`, D-32) only once **all** of these hold, and it is crawled live only after explicit authorization. For bips.dev, items 1 to 5 are in place and fetching is enabled since Checkpoint E2 (D-54); item 6 (authorization) is still open:

1. robots.txt is fetched and enforced for every URL (POL-1). **Implemented in Milestone 3, Checkpoint B** (D-45, D-46).
2. The per-domain rate limit is shared by all workers through Redis (POL-2). **Implemented in Milestone 3, Checkpoint B** (D-47).
3. `CRAWLER_CONTACT` is set; the crawler refuses live fetching without it (D-33). **Enforced in code in Milestone 3, Checkpoint D** (D-50): the fetcher refuses any non-local site without a contact before sending a request. Since Checkpoint E2 (D-54) the worker still starts without one, logging a warning, so the local demo runs from a clean checkout; `crawlctl submit` refuses a real site without a contact.
4. HTTP 429 and `Retry-After` are handled: no attempt before the server's delay, and backoff on repeated throttling (D-36). **In place since Milestone 2** (D-39: exponential backoff with jitter, never sooner than `Retry-After`; covered by end-to-end tests). The failure demo is Milestone 4.
5. The crawler stops a site by itself on a 403, a bot challenge, an authentication or legal block, a `Retry-After` over 6 h, or 2 consecutive 429/5xx responses, and only a person resumes it (D-51 to D-53). **Implemented in Milestone 3, Checkpoint E1.**
6. The site's section below is complete, and the user has explicitly authorized live crawling of that site.

---

## Site A — bips.dev

**Status: reviewed 2026-11-26; live-crawl readiness completed 2026-11-27 (Checkpoint D); fetching enabled in code 2026-11-27 (Checkpoint E2); **one authorized live crawl completed 2026-11-27 (Checkpoint E3, crawl 32; results below).** Any further live crawl needs its own explicit authorization.** Three test fixtures fetched with explicit authorization on 2026-11-26 (see below).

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
| Scope | Host `bips.dev`, https only. Seed: the home page `https://bips.dev/` (a listing page: stored with its links, no document). Followed: only BIP pages in canonical form `/<number>/`; every other link is recorded only. Limits: 250 pages, depth 1. The home page lists 219 BIP links, enough for the ≥100 documents requirement (DEL-3). |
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

**Home page fixture: synthetic (2026-11-27).** No copy of the real home page was saved, and none was fetched for Checkpoint D. `internal/sites/bips/testdata/synthetic-home.html` was written for the project: it links only to the three saved BIPs and imitates only what the check above recorded (BIP links, navigation to `/`, `/authors` and `/status`, the source repository, a blog and a donation page). Its markup is an assumption; the preflight checklist below verifies the real page during the authorized crawl.

### Live-crawl readiness (Checkpoints D and E2, 2026-11-27; no request to bips.dev)

| Item | Status | Where it is checked |
|---|---|---|
| Fetching enabled in code (Checkpoint E2) | Yes, in the production registry only (`production.SiteA`); `bips.Site()`, used by tests, stays disabled. A live crawl still needs explicit authorization | `production.TestOnlyApprovedSitesCanBeFetched`, `TestSiteAReadiness`; e2e `TestLiveFetchGate` (disabled definition) |
| `CRAWLER_CONTACT` required, fail closed | Yes (D-50, D-54): no request to a real site without it, checked per request; the worker starts with a warning; `crawlctl submit` refuses a real site; Compose passes it to the worker, dispatcher and crawlctl, with no default | `fetch.TestContactRequiredForRealSites`, `production.TestSiteANeverFetchedWithoutContactOrStop`, `sites.TestRequireContact`, `TestSiteAReadiness`; CI Compose check |
| Seed and scope | `https://bips.dev/`, canonical `/<n>/` BIP links only, on bips.dev only | `TestSiteAReadiness`, `bips.TestSyntheticHomeLinks` |
| Limits | 250 pages, depth 1 | `TestSiteAReadiness`; e2e `TestSiteAPracticeRun` |
| robots.txt | Fetched (rate-limited) and enforced before every page and redirect; the recorded file allows everything | robots tests, e2e politeness tests, `TestSiteAReadiness` |
| Rate limit | 1 request/s for `bips.dev`, shared by all workers through Redis, robots.txt included | `TestEveryProductionSiteIsRateLimited`; e2e `TestSiteAPracticeRun` (production definition, 1 s spacing measured at the server) |
| 429 / `Retry-After` | Retried with backoff, never before `Retry-After` | e2e `TestRetryAfterIsHonored`, `TestRetryAfterLongerThanSixHours` |
| Site-wide stop (Checkpoint E1) | 403, challenges, auth or legal blocks, a `Retry-After` over 6 h and 2 consecutive 429/5xx stop the site; manual resume only | `sitestop` tests; e2e site-stop tests; `TestSiteANeverFetchedWithoutContactOrStop` |
| Conditional re-crawls | `If-None-Match` / `If-Modified-Since` from the latest fetch; 304 stores no version | e2e conditional tests, `TestSiteAPracticeRun` |
| Practice run | Full crawl from the demo home page reaches all three BIPs; incremental re-crawl gets four 304s | `TestSiteAPracticeRun`; Compose demo in the README |

### Preflight checklist for the authorized Site A crawl (Checkpoint E)

Run through this list, in order, on the day of the crawl. Stop at the first "no".

**Before starting**

1. The user has explicitly authorized the live crawl of bips.dev, and the date and scope (seed, 250 pages, depth 1, 1 request/s, full crawl) are recorded in this file.
2. The Checkpoint E2 pull request is reviewed and merged: it sets `FetchEnabled: true` for bips.dev in the production registry and deliberately updates the guard test, and changes nothing else about the site.
3. The practice run passes on the same commit (README, "Run the Site A practice crawl").
4. `CRAWLER_CONTACT` is set in `.env` to an address someone monitors during and after the crawl. The worker logs show `worker started` **without** the warning "CRAWLER_CONTACT is not set: real sites are refused". Rebuild the images first (`docker compose --profile tools build`), so the worker and crawlctl include Checkpoint E2.
5. One manual look at bips.dev in a browser (not the crawler): no terms of service or crawling policy has appeared since 2026-11-26, and the site is reachable. A new policy that restricts crawling means stop.
6. The development data is backed up or disposable; the crawl adds data and deletes nothing.

**Starting**

7. Start one full crawl from the seed only, with the site's limits:
   `docker compose run --rm crawlctl submit https://bips.dev/`
8. Watch it in two terminals:
   `docker compose run --rm crawlctl status <crawl ID>` (repeat), and
   `docker compose logs -f worker | grep -E '"status":(403|429|5[0-9][0-9])|"level":"(WARN|ERROR)"'`
   (worker logs are JSON; every failed or retried crawl URL is logged at WARN with its reason)

**While it runs, check**

9. robots.txt was fetched once and still allows the BIP pages (a "disallowed by robots.txt" failure means the file changed: stop and review).
10. The home page completed as a listing page and added about 219 BIP pages (the status counts grow towards ~220). Far fewer means the synthetic fixture's assumed structure does not match the real page: stop and review the adapter before going on.
11. Requests stay at one per second (`docker compose logs worker` timestamps), with no burst after retries.

**Stop immediately on any of these**

- **HTTP 403** on any page, or on robots.txt.
- **A bot challenge**: a Cloudflare "Just a moment..." or similar interstitial, a CAPTCHA, a `cf-mitigated: challenge` header, or HTML that is not a BIP page where a BIP page was expected. Never try to get past it (COMP-4, COMP-5).
- **HTTP 429**, or repeated 5xx responses, more than once in a row.
- A robots.txt change that disallows our crawler, or any other compliance concern (a terms page, a complaint or a request from the site owner to the contact address).

The crawler **stops the site by itself** on the first three (and on 401, 407, 451, 511 and a `Retry-After` over 6 h; D-51). It logs `site stopped` at WARN, and `crawlctl status <crawl ID>` shows `SITE STOPPED` with the reason, the URL and the response headers kept as evidence. "HTML that is not a BIP page" is not detected automatically unless it carries a challenge marker: such a page fails as an invalid document, so watch for `invalid document` failures. The last item always needs a person.

**How to stop (non-destructive)**

- **Site stop (preferred):** `docker compose run --rm crawlctl stop-site -reason "<why>" bips`. Every worker checks the stop immediately before each request, so nothing new is sent once it is recorded; a request already authorized a moment before may still complete (D-51). Waiting crawl URLs move back to `pending` without using retries; nothing is deleted.
- **Emergency brake, in addition:** `docker compose stop worker dispatcher`. Workers stop taking tasks at once; a request already in flight may finish within the 10 s shutdown window. Crawl URLs and queued tasks stay as they are in PostgreSQL and Redis.
- **Never** run `docker compose down -v`, delete volumes, or reset the database to "clean up" after a stop.
- Record the time, the reason, the last status counts and the relevant log lines here. Do not resume until the cause is understood and the user authorizes it again.

**How to resume (only after that authorization)**

- `docker compose run --rm crawlctl resume-site -note "<what was checked>" bips`. It clears the cached robots.txt result and the throttling state first, then the stop; if that fails, the site stays stopped. The dispatcher then queues the waiting URLs again, and robots.txt is fetched again before any page. If the cause is still there, the site stops again on the first bad response.
- If the workers were stopped too, start them again: `docker compose start worker dispatcher`.


### Live crawl (Checkpoint E3)

**Authorization.** Explicitly authorized by the user on **2026-11-27** for **one monitored live crawl**. The user confirmed that bips.dev was reachable in a browser with no newly discovered crawling restrictions or terms, and that the existing development data may be kept and added to.

**Authorized scope.**

| Item | Value |
|---|---|
| Site | `https://bips.dev/` only, including its robots.txt |
| Mode | full |
| Limits | 250 pages, depth 1 (Site A defaults) |
| Rate | 1 request/s, shared by all workers |
| Crawls | exactly one; no second crawl, no automatic resume |

**Results (crawl 32, 2026-11-27).** One full crawl was submitted with `crawlctl submit https://bips.dev/` and the Site A defaults, and watched until it finished. Nothing was stopped or resumed, and the workers were stopped right after it finished. No second crawl was run.

| Item | Result |
|---|---|
| Timing | Submitted 20:50:29 UTC; robots.txt fetched 20:50:30; last page 20:54:12; about 3 min 42 s |
| Network requests | **221 in total**, from the site's request counter: **1 robots.txt request and 220 page requests**, with no redirects and no retries |
| HTTP status | **220 page responses, all 200** (no 3xx, 4xx or 5xx); the robots.txt response was also 200 |
| robots.txt | 200, allows everything (`User-agent: *`, `Disallow:`, `Allow: /`, plus a `Sitemap` line), the same rules as recorded on 2026-11-26 |
| Bot challenge, CAPTCHA, site-wide stop, robots.txt restriction | None |
| Rate | 221 requests in about 222 s (1.0 per second on average); at most 12 response completions in any 10-second window. Send times are not recorded per request (`fetched_at` is the time the response completed, and the worker's `fetch_ms` includes the rate-limit wait), so **the exact spacing between individual requests was not independently measured** in this crawl. The average rate is consistent with the 1 request/s limit; per-request spacing at the server is covered by the shared limiter's design and its end-to-end test (`TestSiteAPracticeRun`) |
| Home page | Stored as a listing page (no document); found **219** BIP links, all queued at depth 1 (220 crawl URLs) |
| Crawl URLs | 220: **218 completed** (home page and 217 BIPs), **2 extraction failures** |
| Cleaned documents | **217** BIP documents, each with its first version; 1,857 links stored |
| Failures | BIP 32 and BIP 62: "invalid document: preamble not found". The pages are fine (HTTP 200), but their article starts with a note (BIP 32: "RECENT CHANGES"; BIP 62: a "work in progress" notice) before the `<pre>` preamble block, which the adapter expects first. This is a limitation of the adapter, not a compliance issue; the two URLs stay failed (admin retry is Milestone 4) |
| DEL-3, at least 100 cleaned documents for Site A | **Met: 217** (the export file itself is a later deliverable; a document with several versions needs a later, separately authorized incremental re-crawl or the local versioning demo) |

**Deviations:** none from the authorized scope. One observation: the 2 extraction failures stayed under the stop threshold set for this crawl (more than 5 invalid documents), so the crawl was not stopped. Development data and volumes were kept; the crawl only added rows.

---

## Site B — gov.tools

**Status: preliminary only.** See [architecture.md §8](architecture.md) for the preliminary findings and risk R-2. To be completed before its adapter milestone.

## Site C — bitcointalk.org

**Status: preliminary only.** See [architecture.md §8](architecture.md) for the preliminary findings and risk R-3. To be completed before its adapter milestone.
