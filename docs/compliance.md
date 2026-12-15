# Crawling Compliance

Per-site record of robots.txt rules, terms, content licensing and planned crawl limits (requirements COMP-1 to COMP-5; report section REP-8).

**A site may only be crawled live after its section here is complete and the user has explicitly authorized it.** Enabling a site in code is its own reviewed change (D-32, D-49); all three real sites are enabled: bips.dev since Checkpoint E2 (D-54), bitcointalk.org (D-75) and forkcast.org (D-79), the last two pilot-only (every request needs a stage with a request budget). Each is fetched only with `CRAWLER_CONTACT` set and the site-wide stop in place; enabling a site does not authorize a crawl. The browser-worker container refuses real sites (D-85); real Site B crawls use the authorized host browser worker.

### Before any live crawling (all sites)

A site is enabled in code (`FetchEnabled`, D-32) only once **all** of these hold, and it is crawled live only after explicit authorization. For all three sites items 1 to 5 are in place, and every live crawl so far had its own explicit authorization (item 6):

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

## Site B — forkcast.org, AllCoreDevs calls (selected 2026-12-01, D-79)

**Status: implemented and tested on saved pages and a synthetic site; registered pilot-only. The fourth authorized pilot attempt (crawl 39, 2026-12-01) passed the pilot gate and was accepted; the three before it did not (see "Pilot attempts"). The authorized full crawl (crawl 40, 2026-12-01) stopped after 56 valid call documents on the second connection failure; the 56 documents are accepted as a partial dataset, crawl 40 is not accepted as a completed full crawl, and it was closed by hand with authorization. The continuation of the 62 calls crawl 40 never requested, with the D-84 script cache, was authorized and run in two steps on 2026-12-02: step A (crawl 41) 3 of 3 and step B (crawl 42) 59 of 59 valid call documents, 50 + 646 requests, no failure (see "Continuation results"). **Site B now holds 118 call documents** (56 + 3 + 59). Site B is stopped (stop 13).** Replaces GovTool, whose robots.txt issue (D-60) stayed unresolved; contacting operators was ruled out by the user. GovTool's record below is kept as history.

Forkcast is an Ethereum upgrade tracker whose source is the `ethereum/forkcast` repository in the Ethereum GitHub organization (its analytics are the Ethereum Foundation's). Its call pages hold the AllCoreDevs meetings where client teams decide which EIPs go into network upgrades: a header (title, date, agenda link to `ethereum/pm`), an editorial summary and key decisions (recent calls), the transcript and the chat log.

### How this was checked: the feasibility probe (2026-12-01, 14:45–14:51 EET)

The user authorized "limited preliminary website inspection, not a crawl". Requests to forkcast.org, about **92** in total:

- with curl, 2 s apart: `/robots.txt`, `/sitemap-index.xml`, `/sitemap-0.xml`, `/calls/aa/003/`, `/eips/7702` (301) and `/eips/7702/`, `/llms.txt`, `/terms/` (404);
- three headless renders (local Chrome through chromedp, a probe program outside the repository) with the crawler's browser policy: same-origin GET documents, scripts, XHR and fetch only; other origins, images, fonts and stylesheets failed without a request. `/calls/aa/003/` (31 requests: the page, 23 `/_astro/*.js`, 7 `/artifacts/aa/2026-09-01_003/*`), `/eips/7702/` (34), `/calls/` (19). Blocked, never sent: Matomo analytics, the YouTube player, api.github.com (upcoming calls), the stylesheet and images.

All answers were HTTP 200 (one 301, one 404 for `/terms/`), with no challenge, throttling or redirect off the site.

**Deviations from the crawler's rules, recorded honestly; not to be repeated:**

1. **Rate:** the curl requests were 2 s apart, but **inside each render the probe did not rate-limit**: 19–34 same-origin requests in about 8 s per render. The crawler spaces every request, scripts and data files included, 2 s apart on the shared limiter and counts each against the stage's budget.
2. **Contact:** the probe's User-Agent was `BlockchainGovernanceWatch/0.1 (+<repository URL>)`, **without the contact address** (left out to keep personal data out of third-party logs during an informal check). The crawler always sends `CRAWLER_CONTACT` and refuses real sites without it (D-50).
3. The probe ran outside the crawler: robots.txt was read first and allowed everything, but the robots.txt gate, the site-wide stop and the pilot budget did not apply.

The same probe also sent a few requests to the rejected candidates (robots.txt, sitemaps and one or two pages each of bipexplorer.com, eip.tools, proposals.decred.org, dao.lido.fi, govtool.cardanoapi.io and www.catalystexplorer.com, plus unthrottled renders of one Decred and one Lido page), with the same User-Agent. **No request has been sent to any of these sites since**, and this branch adds none: every result here comes from those responses, saved locally, and from tests on local servers.

### robots.txt

Recorded 2026-12-01 (`internal/sites/forkcast/testdata/robots.txt`): HTTP 200, `text/plain; charset=utf-8`, 826 bytes. `User-agent: *` / `Allow: /`; `Googlebot` and `Bingbot` are asked not to fetch three bulk JSON files (`/search-corpus.json`, `/search-corpus.meta.json`, `/eip-spec-index.json`), which the crawler never requests anyway (outside both scopes); `Sitemap: https://forkcast.org/sitemap-index.xml`. A comment says `/artifacts/` must stay crawlable because pages fetch it while rendering. Our parser allows every page and resource in scope for `BlockchainGovernanceWatch` (`forkcast.TestRobotsAllowsTheScope`).

**Runtime requirement (D-80):** Site B is refused unless `/robots.txt` is HTTP 2xx `text/plain` and not HTML (`Site.RequireRobotsTxt`): a 404 or an HTML page (as at gov.tools) fails every page with `no valid robots.txt` and nothing else is sent (`e2e.TestSiteBRequiresAValidRobotsTxt`). robots.txt is fetched once per crawl and cached for 24 h; it is enforced for every request, scripts and data files included.

### Terms of service

No terms of service found: `/terms/` answers 404, and the rendered pages link to no terms, privacy or legal page. `/llms.txt` (8 KB, recorded 2026-12-01) explains that page bodies render client-side and points agents to JSON indexes and static artifacts "for agents and data consumers"; it states no restriction on automated access. **We render the pages instead of reading the JSON indexes, because SITE-3 requires content obtained through a headless browser;** at one request every 2 s the load is small. As for bips.dev and bitcointalk.org, the absence of terms is not a permission: robots.txt, the slow shared rate, the identified User-Agent and the stop rules are what this crawl relies on.

### Content reuse (separate from the software licence) — checked 2026-12-01 from public documentation

Read on GitHub, without contacting anyone and without any request to forkcast.org: the `ethereum/forkcast` README, LICENSE and `docs/acdbot-forkcast-asset-pipeline.md`; the `ethereum/pm` README and LICENSE and `.github/ACDbot`'s README and LICENSE; the `nixorokish/eth-protocol-transcripts` repository's metadata and README.

**Where the content comes from** (Forkcast's asset-pipeline documentation): ACDbot, in `ethereum/pm`, downloads each call's Zoom transcript (`.vtt`) and chat log from the Zoom API, applies **LLM-generated corrections** to the transcript (`transcript_corrected.vtt`, the file call pages render), and generates the summary **with an LLM** (`tldr.json`). Forkcast classifies the key decisions from that summary with an LLM (`key_decisions.json`) and copies the files into its own repository (`public/artifacts/`). The recordings are on the @EthereumProtocol YouTube channel, and ACDbot also posts the transcripts to Ethereum Magicians. So **the summary and key decisions are AI-generated, and the transcript is a machine transcript with AI corrections, not a verbatim record.** The adapter states both (`editorial_provenance`, `transcript_provenance`).

| Source | Licence found | What it covers |
|---|---|---|
| `ethereum/forkcast` | AGPL-3.0 (repository LICENSE) | The site's software. The copied artifacts sit in the same repository, but the licence is a software licence and names no terms for call content. |
| `ethereum/pm` | CC BY-SA 3.0 Unported (repository LICENSE) | The repository's meeting notes and agendas. |
| `ethereum/pm/.github/ACDbot` | GPL-3.0 (its own LICENSE) | The bot's software. The artifacts directory is inside it. |
| `nixorokish/eth-protocol-transcripts` ("automatic uploads of chats & transcripts") | None | Raw transcripts and chats; no licence means no reuse grant. |
| Forkcast site | No terms page; `llms.txt` invites agents and data consumers to use the data | Not a licence. |

**Verdict: the reuse terms for the transcripts and summaries are not stated explicitly.** They are published openly and by design (Forkcast, YouTube, Ethereum Magicians). The licences that are present are software licences, plus CC BY-SA 3.0 for `ethereum/pm`'s content in general, which is the most specific content licence found.

**Handling (from 2026-12-01):**

- Crawled transcripts, chats and summaries are kept **private**: only in the development database and the private, permission-restricted evidence directories outside the repository. **Nothing from a real transcript, chat or summary is committed to Git.** The committed fixtures hold placeholders only (`forkcast.TestSnapshotsHoldNoRealTranscript`), and the operations script refuses evidence directories inside the repository.
- The DEL-3 sample export for Site B is handed in privately, not committed.
- The report and Phase 2 outputs quote briefly. Each quote carries attribution (the call, `ethereum/pm`, Forkcast) and is marked machine-generated where it comes from a summary. If anything is ever shared publicly, follow CC BY-SA 3.0 (attribution, share-alike) as the strictest licence found.
- Speaker names appear only as the transcripts label them, names only. The chat log is never extracted.

### Scope, limits and politeness

| Item | Setting |
|---|---|
| Pages | `/calls/` (listing, depth 0) and `/calls/{acde,acdc,acdt}/{number}/` (documents, depth 1), canonical form only. Followed: only the ACD calls in the listing's "previous calls" section (147 on 2026-12-01, newest first); today's and upcoming calls, breakouts and other series, EIP pages and everything else are recorded only. |
| Resources | Same-origin GET `/_astro/*.js` and `/artifacts/{acde,acdc,acdt}/{date}_{number}/{file}.{json,vtt,txt}`, no query. Any other same-origin script or data request ends the page's render (permanent failure); other origins, stylesheets, images, fonts and media are never requested. |
| Limits | 121 pages (the listing and the 120 newest past ACD calls), depth 1; at most 40 requests per page besides the page. |
| Rate | 1 request every 2 s for robots.txt, pages, scripts and data files alike, shared by all workers. One browser worker, one tab. |
| Budget | Pilot-only (D-77, D-78, D-80): every request is released by a scope-mode stage within its budget; without a stage nothing is sent. Pilot 124, full crawl 4,200 (cap 121 × 41 + 1 = 4,962); continuation step A 124 (3 calls), step B 1,000 (59 calls); `crawl.sh` refuses a continuation budget above robots.txt + 41 per seed. |
| Retries | None (`CRAWL_MAX_RETRY=0`). |
| Rendering | `RENDER_TIMEOUT=180s` for the worker and the dispatcher. The worker keeps `FETCH_TIMEOUT=30s` (50 s for Forkcast with D-82's handshake allowance); the dispatcher alone gets `FETCH_TIMEOUT=110s`, so a browser task's bound is 110 s + 180 s + 30 s = 320 s, enough for robots.txt (50 s), the page (50 s), the render (180 s) and the rate-limit waits (`scripts/siteb/crawl.sh` sets and checks it). The site requires at least 120 s. The DOM is read once no request has been in flight for 1 s, after the collapsed summary is expanded. A page that does not become ready is checked for a challenge before it fails. |
| Re-crawls | Never conditional: every page is rendered again and the content hash decides about a new version (D-80). |
| Expected | Measured in the accepted pilot: 31 requests per call page and 20 for the listing with robots.txt, so about 1 + 19 + 120 × 31 = 3,740 requests for the full crawl; a call page took about 64 s, so about **2 h 10 min** (at most 2 h 20 min with the budget). 110–120 substantive documents expected (120 calls with transcripts; summaries and key decisions only on recent ACDE/ACDC calls, per `llms.txt`). |

### Readiness (implemented; live checks from the accepted pilot, crawl 39)

| Safeguard | Status | Evidence |
|---|---|---|
| Registered pilot-only, enabled; `forkcast.Site()` disabled | Implemented | `production.TestOnlyApprovedSitesCanBeFetched`, `TestOnlySiteBUsesTheBrowser`, `TestSiteBIsPilotOnlyAndFailsClosed` (no stage: page, script and robots.txt refused, no request) |
| Browser worker in its own container (D-85) for local demonstration and testing only: it **refuses real sites** (`BROWSER_REAL_SITES` pinned to false); the live crawls used the host worker, kept as the authorized fallback (`BROWSER_REAL_SITES=true` set by `crawl.sh`) | Implemented; validated on the local synthetic site only (no request to forkcast.org) | `scripts/demo/browser.sh` (CI job "Browser worker container"): same safeguards, Chrome's sandbox on, real sites off; `cmd/worker` `TestBrowserWorkerRefusesRealSitesByDefault`; `crawl.sh` refuses the host fallback while the container runs (`crawl_test.sh` case 17) |
| Contact, site-wide stop, robots.txt gate, shared limiter on every browser request | Implemented (D-50, D-51, D-59) | browser and fetch tests; `e2e.TestSiteBPracticeRun` (one User-Agent) |
| Script cache: header-based freshness, checks before reuse, crawl-scoped, bounded (D-84) | Implemented; verified live (crawls 41, 42) | `browser.TestScriptCache*`, `TestCachedScriptPassesTheStopAndRobotsChecks`, `fetch.TestAuthorizeCachedChecksWithoutSending`; live: `max-age=600` honored, 22 hits per later page, expiry waves every ~10 min |
| Continuation seed guard and hash binding, dispatcher started only after the seed check, seed-list and connection-failure watchdog rules (D-84) | Implemented; used live (crawls 41, 42) | `scripts/siteb/crawl_test.sh` cases 9–16, `scripts/sitec/pilot-watchdog_test.sh` |
| Valid plain-text robots.txt required | Implemented (D-80) | `robots.TestValidRobotsTxt`, `TestRequiredRobotsTxtFailsClosed`, `e2e.TestSiteBRequiresAValidRobotsTxt` |
| Budget counts every request (robots.txt, page, scripts, data) | Implemented (D-77, D-78, D-80) | `e2e.TestSiteBPracticeRun` (released = received), `TestSiteBBudgetBoundsEveryBrowserRequest` (exactly the budget) |
| Page scope and resource scope separate; out-of-scope resource fails the page | Implemented (D-80) | `fetch.TestResourceFetchUsesTheResourceScope`, `browser.TestPageScopeDoesNotBlockResources`, `TestOutOfScopeResourceEndsTheRender`, `forkcast.TestClassifyAndScopes` |
| Challenge before readiness | Implemented (D-80) | `browser.TestChallengeBeforeReadinessStopsTheSite`, `TestUnreadyPageWithoutChallengeTimesOut` |
| Render bound and request limit per site | Implemented (D-80) | `browser.TestRenderTimeoutBelowTheSiteNeedIsRefused`, `TestSiteRequestLimitOverridesTheDefault`, `sites.TestRenderSettingsAndRequestBudget` |
| No conditional requests for browser sites | Implemented (D-80) | `worker.TestBrowserSitesAreNeverFetchedConditionally` |
| Saved real pages are not taken for challenges | Verified locally | `forkcast.TestSnapshotsAreNotBotChallenges` |
| Expanded summary and key decisions on a real ACD page | Verified in the pilot (crawl 39): both summaries expanded; the decisions are a subsection of the summary, not a separate card | Pilot attempt 4 below |
| Decisions not duplicated; distinct decisions and the transcript kept | Fixed after the pilot: the stored pilot versions repeated the blocks after the summary's "Decisions" heading as a second section. A heading inside a section already taken is no longer a card of its own; `key_decisions` is set when the editorial content has a decisions heading | `forkcast.TestSnapshotACDCalls` (sanitized pilot pages; fails on the old extractor); the two private pilot pages re-extracted offline: identical to the stored versions minus the 5 duplicated blocks |
| Live accessibility under the crawler's User-Agent with the contact | Verified (crawl 39): every page response 200, no challenge, no serious response to any request | Pilot attempt 4 below |
| Content reuse conditions | Checked 2026-12-01 from public documentation: no explicit terms for the transcripts and summaries; kept private and out of Git | Content reuse section above; `forkcast.TestSnapshotsHoldNoRealTranscript` |
| A serious response to any request (robots.txt, page, script, data file) stops the site at once and ends the render | Implemented (D-51 for 401/403/407/451/511 and challenges; D-81 for the first 429 or 5xx) | `sitestop.TestFirstServerErrorStopsAStrictSite`, `e2e.TestSiteBStopsOnTheFirstSeriousResponse` (robots.txt 503, script 500, data file 429 and 403, call index 502: one stop, nothing more sent, URL parked, no document) |
| Readiness deadline taken from the render's own deadline, so an unready page is always checked for a challenge | Fixed after the 2026-12-01 CI failure | `browser.TestReadinessEndsBeforeAnEarlierDeadline` |
| Operations: stopped helper container replaced, running images and binaries verified, every setup or submit failure leaves everything stopped | Implemented | `scripts/siteb/crawl_test.sh` (8 cases, stub docker and go, including the dispatcher's `FETCH_TIMEOUT`) |

### Pilot (needs an explicit pilot authorization)

Prerequisites, once, by hand (no data is removed; `setup` verifies each one again and refuses otherwise): rebuild the dispatcher and crawlctl images from this branch, one at a time (`docker compose build dispatcher`, then `docker compose build crawlctl`; the ~2 GB Docker VM cannot build in parallel); publish PostgreSQL and Redis on loopback for the host worker (recreates the two containers, **volumes kept**): `docker compose -f docker-compose.yml -f docker-compose.host-browser.yml up -d postgres redis`. Re-read `https://forkcast.org/robots.txt` in a browser on the day.

1. `scripts/siteb/crawl.sh check` (read-only; requires a clean checkout, because the browser worker is built from HEAD; reports a stopped `bgw-pilot-ctl` container, which setup removes, and refuses a running helper on an older image)
2. `AUTHORIZATION="<who, date, Site B pilot>" ROBOTS_REVIEWED=<today UTC> scripts/siteb/crawl.sh setup pilot <evidence dir outside the repo>`: budget **124** requests (robots.txt + 3 pages × 41), at most 3 crawl URLs, no failure allowed.
3. `scripts/siteb/crawl.sh submit <dir>`: the listing with `-max-pages 3 -max-depth 1`, so the listing and the two newest past ACD calls (on 2026-12-01: `acdt/105`, `acdc/192`).
4. `scripts/siteb/crawl.sh finish <dir>`.

**Pilot gate (all must hold before a full-crawl authorization is requested):** 3 crawl URLs done, no site stop, no failure; the listing stored with about 147 distinct followed call links; 2 call documents with title, date, series, number and a substantive transcript, no chat text; for the ACDC call, the stored rendered body (`fetches.body`) contains `id="call-summary-content"` and the document has `summary = true`, or the absence of a summary in the DOM is explained; if the DOM has a key-decisions card the document has `key_decisions = true` (otherwise the adapter is fixed on the pilot's stored page, as a new sanitized fixture, before the full crawl); requests released ≤ 124 and, per call page, ≤ 41 (stage counter); `initial_body` without the call content. Report and wait for review.

### Pilot attempts (2026-12-01) and connection reliability (D-82)

| Attempt | What happened | Requests released | Stored |
|---|---|---|---|
| 1 | Setup stopped: Compose v2.2.1 rejects `up --no-build` (script fixed in PR #29) | 0 | nothing |
| 2 (crawl 37) | Listing done (200; initial HTML 22 KB without the call list, rendered 433 KB with it). On the call `acdt/105`, the script `/_astro/CallPage.*.js` hit the 10 s TLS handshake timeout; with no retries the URL failed and the watchdog stopped Site B (stop 8). `acdc/192` was never requested; it was later closed by hand, with authorization (marked `failed`, crawl finished, backup first). | 30 of 124 | the listing's fetch only |
| 3 (crawl 38) | The listing's script `/_astro/searchShortcuts.*.js` hit the same 10 s TLS handshake timeout; the watchdog stopped Site B (stop 9) | 13 of 124 | nothing |
| 4 (crawl 39) | **Accepted.** With D-82 merged (`19d3960`) and the dispatcher's `FETCH_TIMEOUT=110s`: 3 of 3 crawl URLs done, no failure, no stop by the site, no challenge, no retry, no redirect. `finish` stopped Site B (stop 10) | **82 of 124** (limiter 43 → 125): listing 20 with robots.txt, each call page 31 | the listing and 2 call documents |

There was no 429/5xx response, no challenge and no redirect, and every stop rule worked. Sites A and C were unchanged after each attempt. Transcripts, summaries, key decisions and provenance have **not** been verified live.

**Hypothesis (not established):** pilot-only sites open a fresh HTTP/1.1 TLS connection for every request (D-77), so one page costs about 30–40 full TLS handshakes, one every 2 s. Twice, after 12–29 good requests, a handshake did not finish within 10 s. The stall may come from the site's hosting or CDN throttling repeated handshakes from one client, from the local network, or from chance. Nothing recorded tells these apart.

**Changes (D-82), smallest first, each tested locally:**
- **30 s TLS handshake timeout for Forkcast** (`Site.TLSHandshakeTimeout`). The whole fetch's bound grows by the extra 20 s (`FETCH_TIMEOUT` 30 s gives 50 s for Forkcast), and the site's render bound must leave room for one such handshake: 40 requests × 2 s + 30 s = 110 s, within `RenderTimeout` 120 s (operations use 180 s). Trade-off: a stalled connection can now hold a render 20 s longer before failing.
- **TLS session resumption on pilot connections.** Each request still gets a fresh connection (no keep-alive, no HTTP/2), so Go's transport still never retries by itself, and Go never sends TLS 1.3 early data, so nothing is replayed. Resumed handshakes skip the certificate exchange and are cheaper for the server. Trade-off: the server can link our connections, which our User-Agent already identifies. This does not help if the stall happens before the server's first reply.
- **Unchanged:** the atomic pilot budget (one claim per request), the shared 2 s limiter, zero retries, no redirects, the resource scope, every stop rule (D-51, D-81), and the zero-failure pilot rule. A required resource that fails still fails the page.

**Evaluated then, implemented after crawl 40 (D-84): a crawl-scoped cache for content-hashed scripts.** A call page made 31 requests: 23 content-hashed `/_astro/*.js` scripts, 7 per-call data files and the page. See "Script cache (D-84)" below.

**Attempt 4 (crawl 39), accepted by the user on 2026-12-01.** Every point of the pilot gate held:
- **Listing:** 200; initial HTML 22 KB without the call list, rendered 435 KB with it; 368 links, 147 past ACD calls to follow (2 queued, 145 over the pilot's 3-page limit).
- **`acdt/105`** ("AllCoreDevs - Testing #105", 2026-11-30) and **`acdc/192`** ("AllCoreDevs - Consensus #192", 2026-11-26): title, date, series, number and agenda link; summaries expanded (`id="call-summary-content"` in the stored body; 15 and 11 highlights, 4 decisions and 3 action items each); `summary` and `key_decisions` true; transcripts of 727 and 645 lines (182 and 135 turns, 26 and 27 speakers), matching the page's rows, in time order; none of the 186 and 257 chat messages and no page chrome in the documents; both provenance fields; the AI label on the editorial heading.
- **Initial HTML:** no transcript container or rows.
- **One defect, fixed afterwards (D-83):** each stored document repeated its summary's Action Items and Targets as a second "Decisions" section (5 blocks). The stored pilot versions are kept as they are; the next crawl stores corrected versions.
- **TLS:** no handshake timed out; a call page took 62–64 s. Handshake times and session resumption are not logged, so the earlier stalls' cause is still **not established**, and one success does not prove D-82 fixed them.
- **Task bound:** the dispatcher alone ran with `FETCH_TIMEOUT=110s` (320 s per browser task); the worker kept 30 s and 180 s. Stale-task recovery stays safe: the dispatcher re-enqueues only a queued row whose task is missing; an active task is left alone, and the task-ID rule blocks duplicates.
- **After `finish`:** services stopped, stage cleared, Site B stopped, Sites A and C unchanged (same fingerprints before and after).

Evidence (private, mode 700, outside the repository): `bgw-siteb-pilot-20261201d/` holds the pre-pilot backup with its SHA-256, the operations, watchdog and worker logs, the Sites A and C fingerprints, the task-bound calculation, the stored pages and documents, and `acceptance.txt`; attempts 2 and 3 are in `…-20261201b/` and `…-20261201c/`.

### Full crawl (needs a separate authorization after the pilot review)

Same configuration as the accepted pilot: one host browser worker (one tab, `FETCH_TIMEOUT=30s`, `RENDER_TIMEOUT=180s`, no retries), the dispatcher with `FETCH_TIMEOUT=110s`, `RENDER_TIMEOUT=180s` and no retries (all set and checked by the script), the 2 s shared rate, no redirects. Export `COMPOSE_FILE=docker-compose.yml:docker-compose.host-browser.yml` before running the script, so the dispatcher's start keeps PostgreSQL and Redis on loopback. Before `setup`: rebuild the dispatcher and crawlctl images from the merged branch, one at a time; review stop 10 and resume Site B (`crawlctl resume-site`).

`setup full` (budget **4,200**, at most 121 crawl URLs, up to 5 ordinary failures), `submit` (the listing, `-max-pages 121 -max-depth 1`), `finish`. Expected: the listing and the 120 newest past ACD calls, about 3,740 requests (pilot: 31 per call page), about 2 h 10 min; target **110–120 substantive documents**. If the budget runs out first, the remaining calls fail as `pilot request budget exhausted` and the crawl ends; it is not resumed or repeated without a new authorization.

### Full crawl attempt (crawl 40, 2026-12-01): partial dataset accepted

Authorized once by the user on 2026-12-01 under D-79 to D-83 (budget 4,200, 121 crawl URLs, one worker and tab, 2 s, no retries or redirects, at most 5 ordinary failures, stop on repeated connection or render failures). Run 20:21–21:22 UTC on main `57dae6b`.

- **Outcome:** the listing and **56 call documents** done, 2 calls failed, 62 never requested. The operator's monitor stopped Site B (stop 11) at the **second connection failure**, the authorization's "repeated connection failures" rule; the 5-failure limit was not reached. **1,810 of 4,200** requests, limiter 125 → 1,935 (equal). No non-200 response, serious response, challenge, retry or redirect.
- **Failures:** both TCP connect timeouts before any response (`dial tcp 185.199.109.153:443: i/o timeout`), not TLS handshake timeouts: `acdt/090` at 20:55 (script `timestamp.Dr5iloD1.js`) and `acdt/078` at 21:22 (data file `config.json`), about 900 requests apart. D-82 does not address a connect timeout.
- **Documents (56/56):** Testing 26, Execution 15, Consensus 15, dated 2026-04-23 to 2026-11-30; URL = series and number; title, date, agenda and both provenance fields; transcript lines = the page's transcript rows (28,099 lines, 140–871 per call), in time order; 0 of 8,621 chat messages and no page chrome in the documents; initial HTML without a transcript; editorial sections `[Summary]` only and Decisions, Action Items and Targets at most once (D-83 verified live). About 31 requests per call page, as in the pilot.
- **Versions:** pilot versions 764 and 765 unchanged; 766 and 767 appended for the two pilot calls, each 5 blocks shorter (the D-83 correction); the other 54 are first versions.
- **Accepted** by the user on 2026-12-01 as a **partial dataset** (56 documents); **crawl 40 is not accepted as a completed full crawl**.
- **Cleanup (authorized, 2026-12-01):** after checking that the services were stopped, stop 11 active, the stage cleared and no queue task left, and that each of the 62 pending URLs had only been parked by the stop (no fetch, no task): a fresh verified backup, then one guarded transaction marked the 62 URLs `failed` ("not requested: … candidate for a targeted continuation") and finished crawl 40. The 57 done URLs, all documents, fetches and versions, the 2 failures and their archived tasks are kept; no Redis task needed deleting. Sites A, B and C fingerprints and the Asynq keys were unchanged.

Evidence (private, outside the repository): `bgw-siteb-full-20261201/` (backup, logs, fingerprints, stored pages and documents, `acceptance.txt`; `pre-close/` with the cleanup backup and before/after state).

### Script cache (D-84)

The browser fetcher reuses Forkcast's content-hashed scripts within one crawl, so a later call page sends its HTML and data files (about 8 requests) instead of 31. Fewer connections is the only lever on crawl 40's connect timeouts that keeps D-77's guarantees.

- **Candidates:** script requests whose path matches `Site.CacheableScript` (Forkcast: `/_astro/<name>.<8-character hash>.js`, no query), in a crawl (crawl ID known), without `Cache-Control` or `Pragma` on the request. Never: call HTML, `/artifacts/` data files, XHR or fetch requests, robots.txt, other sites.
- **Stored only if the response allows it (RFC 9111, private cache):** HTTP 200 for the URL itself, a JavaScript type; no `Set-Cookie`; `Vary` absent or only `Accept-Encoding`; no `Pragma`; a well-formed `Cache-Control` with a positive `max-age` and none of `no-store`, `no-cache`, `private`. A malformed or ambiguous field (a duplicated or quoted `max-age`, a value where none belongs, a name that is not a token) is refused. Exactly one valid `Date` and at most one valid `Age`. No heuristic freshness; `Expires` alone is not used.
- **Reused only while fresh:** the age is computed conservatively (RFC 9111 4.2.3: the larger of response time − `Date` and `Age` + response delay, plus the time since). Freshness is checked when the entry is found and again after the checks below, right before the answer: an entry that expired meanwhile is fetched live through every network safeguard. A stale entry is dropped and fetched again in full: no revalidation, no stale serving.
- **Checks before every cached answer:** origin and resource scope, contact, robots.txt and the site-wide stop, as for a live request (`fetch.AuthorizeCached`); a refusal fails the page the same way, and an unreadable gate or stop fails closed.
- **Accounting:** a cache hit sends nothing and claims no budget. Every page, **rendered or failed**, logs `releases` (network releases while it was fetched and rendered: the page, live scripts and data files, a robots.txt refresh, redirects, including releases whose connection failed), `live_resources`, `cache_hits`, `resource_limit` (hits count toward the 40-request page limit), `scripts_stored`, `scripts_not_storable` and the first script's `script_cache_control`; a failed page carries them on its error. These are diagnostic: the shared limiter's counter and the pilot stage stay the authoritative request count.
- **Bounds:** 64 entries and 8 MiB in memory, least recently used out; emptied when the crawl changes; gone when the worker exits.
- **Unchanged:** D-77's atomic budget, the shared 2 s limiter, zero retries, no redirects, the resource scope, D-51/D-81 stops, D-82 timeouts; a required resource that fails still fails the page.
- **Offline tests:** `browser.TestScriptCacheReusesScriptsWithinACrawl` (a second page sends its HTML and data but not the scripts; releases = requests received; a data file marked immutable is fetched every time; the page rendered from cached scripts is byte-identical), `TestScriptCacheHonorsResponseDirectives`, `TestScriptCacheIsPerCrawlAndExpires`, `TestCachedScriptPassesTheStopAndRobotsChecks` (also: the failed page's statistics), `TestScriptExpiringDuringTheChecksIsFetchedLive`, `TestStorableResponses`, `TestConservativeAge`, `TestFreshness`, `TestCacheExpiryBoundsAndCrawlIsolation`, `TestRequestDirectivesBypassTheCache`; `fetch.TestAuthorizeCachedChecksWithoutSending`, `TestReleasesAreCounted`, `TestResultKeepsHeadersAndTiming`; `forkcast.TestCacheableScripts`.

What Forkcast sends was recorded live in steps A and B: `Cache-Control: max-age=600` on every content-hashed script, all storable. Individual `Age` and `Date` values are not logged; their effect shows in staggered expiry (see "Continuation results").

### Continuation (needs authorization for each step)

Approved in principle by the senior review (2026-12-02). Only the 62 calls crawl 40 never requested, as seeds without the listing; the 56 collected and the 2 failed calls are excluded. Target: at least 44 more valid documents, preferably 54 or more.

- **Seed guard (`scripts/siteb/crawl.sh setup continue`, checked again at submit):** each seed a Forkcast call URL, no duplicates, a crawl 40 URL closed as "not requested", without a document, and in no other crawl (so step B can never repeat step A). The validated file is copied read-only into the evidence directory; its SHA-256 is recorded in the setup record and must appear in the watchdog's log (the watchdog stops Site B on any crawl URL outside that file), and submit refuses a file whose hash changed.
- **Order: nothing is dispatched before the seed check.** Setup starts the watchdog and the browser worker but **not the dispatcher**. Submit requires the dispatcher to be stopped, submits the seeds with `-max-depth 0 -max-pages <seeds>` (`crawlctl submit` only records crawl URLs; the dispatcher is what queues them), checks that the new crawl holds exactly its seeds, and only then starts the dispatcher. A failed check stops everything with no task queued.
- **Limits:** as crawl 40: one worker and tab, 2 s, no retries or redirects, `RENDER_TIMEOUT=180s`, dispatcher `FETCH_TIMEOUT=110s`; the watchdog stops Site B at the **second connection or render failure** (`CONN_FAILED_LIMIT=2`), at once on a serious response, challenge or policy violation, and on more ordinary failures than allowed.
- **Step A (cache check):** 3 seeds, budget 124, 0 failures allowed. **Gate:** 3 valid documents passing the crawl 40 checks; stage releases = limiter delta; the scripts' `Cache-Control` recorded and allowing reuse for longer than a page takes (`scripts_stored` > 0, freshness valid); the later pages show **meaningful savings** (most of the about 23 scripts answered from the cache, about 8–16 releases instead of 31; 23 hits is an expectation, not a requirement); extraction unchanged (transcript rows, chat exclusion, D-83, provenance). If the gate fails: stop and report; no step B.
- **Step B:** the other 59 seeds, budget 1,000 (59 × 8 plus room for 22 full script reloads), up to 5 ordinary failures. Expected about 500–560 requests and about 30 minutes.

### Continuation results (2026-12-02)

Both steps authorized by the user on 2026-12-02, each separately; robots.txt and the terms re-read by the user that day. main `3a1b271` (PR #32 merged; CI green), images rebuilt one at a time. Before each step: the previous stop reviewed and Site B resumed with a note, the entry gates, a verified backup, Sites A and C fingerprints; setup without the dispatcher; submit verified the crawl held exactly its seeds, then started the dispatcher.

| | Step A (crawl 41) | Step B (crawl 42) |
|---|---|---|
| Seeds | first 3 "not requested" URLs of crawl 40 (`acdc/177`, `acdt/077`, `acde/234`) | the other 59 |
| Run (UTC) | 11:31–11:34, 2 min | 11:41–12:05, 24 min |
| Result | 3 of 3 done, 0 failed | 59 of 59 done, 0 failed |
| Requests (stage = limiter delta) | 50 of 124 (1,935 → 1,985) | 646 of 1,000 (1,985 → 2,631) |
| Per page | first 32 (robots.txt, page, 30 live; 22 scripts stored); then 9 (22 cache hits, 8 live) | 9–32, median 10; hits + live ≤ 31 of 40 |
| Without the cache | about 94 | about 1,830 (59 × 31): 65% fewer |
| Page time | 76 s, then about 19 s | 18–66 s, median 21 s |

- **Cache headers and freshness:** every stored script had `Cache-Control: max-age=600`; none was refused. In step B, 51 pages reused 22 scripts each; 8 pages refetched expired scripts in three waves about 10 minutes apart (2, 6 or 14 scripts at a time), staggered by each response's age: the RFC 9111 freshness rule held live. Step B used more than the 500–560 estimate because of these refreshes and 8–9 live requests per page instead of 8.
- **Stops and failures:** none. No non-200 response, challenge, serious response, retry, redirect or connection failure; no crawl URL outside the seeds.
- **Documents (62/62), with the crawl 40 checks:** transcript lines = the page's transcript rows (1,395 and 24,312 lines), in time order; 0 of 397 and 0 of 6,486 chat messages in the documents; no page chrome (three "Previous" matches in step B are spoken words), no empty blocks; editorial sections `[Summary]` only, no D-83 duplicates; initial HTML without a transcript; title, series, number, date, agenda and both provenance fields on all. Summaries on all 62; decisions on 49 (3 + 46); the 13 step B calls without decisions have no decisions heading on the page. Step B calls: Testing 29, Execution 16, Consensus 14, dated 2025-08-11 to 2026-03-30. Pages rendered from cached scripts extracted as completely as live ones.
- **Isolation and preservation:** no overlap with crawl 40's collected or failed calls, nor between the steps; all Forkcast versions from before crawl 41 unchanged (58 versions, same checksum); crawl 40 and 41 rows unchanged; Sites A and C unchanged (`finish`). All 62 new documents are version 1.
- **After `finish` (each step):** services stopped, stage cleared, helper removed, queues empty; Site B stopped (stops 12 and 13).

Evidence (private, mode 700, outside the repository): `bgw-siteb-continue-20261202/` (seed files; per step the backup, operations, watchdog and worker logs, fingerprints, stored pages and documents, `acceptance.txt`).

### Monitoring, abort and success criteria

Live (read-only): `docker exec bgw-pilot-ctl /usr/local/bin/app pilot-status forkcast`, `tail -f <dir>/watchdog.log`, `tail -f <dir>/browser-worker.log`.

**The crawler itself stops Site B at once** on a 401, 403, 407, 451, 511, a challenge or **any 429 or 5xx** to any request, including robots.txt, scripts and data files, which are not stored (D-81); the render ends and the crawl URL is parked. **The watchdog also stops it at once** (it sees the site stop, and also acts) on a stored 401, 403, 407, 429, 451, 511 or 5xx response, a refused redirect, a challenge, a site stop, an invalid robots.txt, a resource outside the scope or a render bound that is too short (`EXTRA_SERIOUS`); on more failures than allowed; on more crawl URLs than the stage allows or a second crawl; and when the budget is used. **Abort by hand** (`docker exec bgw-pilot-ctl /usr/local/bin/app stop-site -reason "<why>" forkcast`, then `scripts/siteb/crawl.sh finish <dir>`; never `down -v`) on: a document containing chat messages; repeated render timeouts; request spacing well below 2 s; any complaint or message to the contact address.

**Success (full crawl):** no stop by the site's responses and no challenge; every crawl URL in scope; requests released ≤ 4,200 (stage counter and limiter counter agree); at least 110 valid call documents with a substantive transcript, summaries marked AI-generated where present; at most 5 explained failures; Sites A and C unchanged (`finish` compares their fingerprints).

### Evidence queries (read-only)

Documents of a crawl:
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT count(*) AS documents, count(*) FILTER (WHERE v.fields->>'summary' = 'true') AS with_summary, count(*) FILTER (WHERE v.fields->>'key_decisions' = 'true') AS with_decisions, min((v.fields->>'transcript_lines')::int) AS min_lines FROM document_versions v JOIN fetches f ON f.id = v.fetch_id JOIN crawl_urls c ON c.id = f.crawl_url_id WHERE c.crawl_id = <ID>;"`

The browser was needed:
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT count(*) FILTER (WHERE position('data-timestamp' in convert_from(f.initial_body,'UTF8')) = 0 AND position('data-timestamp' in convert_from(f.body,'UTF8')) > 0) AS rendered_only, count(*) AS call_fetches FROM fetches f JOIN crawl_urls c ON c.id = f.crawl_url_id WHERE c.crawl_id = <ID> AND c.url ~ '/calls/acd[ect]/[0-9]+/$';"`

Scope:
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT CASE WHEN url = 'https://forkcast.org/calls/' THEN 'listing' WHEN url ~ '^https://forkcast\.org/calls/acd[ect]/[0-9]+/$' THEN 'call' ELSE 'OUT OF SCOPE' END AS kind, state, count(*) FROM crawl_urls WHERE crawl_id = <ID> GROUP BY 1, 2;"`

---

## Sample data export (DEL-3, D-86)

**Generated 2026-12-02**, read-only, with `crawlctl export` (one REPEATABLE READ READ ONLY transaction; the development database fingerprint was compared before and after and is unchanged). **Location:** a private directory outside the repository (`../bgw-sample-export-20261202/`, mode 700, files 600). **Never committed**, and not to be published: it contains scraped content and personal data.

| Site | Exported | Eligible | Excluded (rule) | Multi-version | Crawls |
|---|---|---|---|---|---|
| bips.dev | 100 | 217 | none | 0 | 32 |
| forkcast.org | 100 | 118 | none | 2 (extractor corrections, D-83) | 39–42 |
| bitcointalk.org | 100 | 528 of 535 | 6 MOVED notices, 1 encoding anomaly (topic 34028) | 8 (3 source changes, 5 extractor corrections) | 35, 36 |

All 300 documents pass the schema, match their recomputed content hashes and are reproducible from their stored raw pages; `crawlctl export-verify` checks the files offline. Selection rules, exclusions, change kinds, provenance and SHA-256s are in `manifest.json`.

**Content reuse and personal data (unresolved; flagged before any distribution):**

- **bips.dev:** each BIP has its own licence (`license` field); some declare none, which grants no reuse.
- **forkcast.org:** no explicit reuse terms for transcripts and summaries; summaries and decisions are AI-generated, transcripts machine-generated (fields `editorial_provenance`, `transcript_provenance`). Strictest licence found: CC BY-SA 3.0 (`ethereum/pm`).
- **bitcointalk.org:** forum posts belong to their authors; no separate terms of service were found.
- **Personal data:** BIP author names (the extractor drops their e-mail addresses), some e-mail addresses in BIP `discussion` fields (10 exported BIPs), forum user names and contact details some users wrote into posts (3 exported topics), and Forkcast speaker names.

**Submission (2026-12-03):** the instructor requires only the GitHub repository link, with the report in the repository. The export is therefore not handed in: it stays private outside Git and is available on request. The report quotes no scraped content beyond summary numbers, and its screenshots show synthetic test data only. Anyone who later asks for the export must be given the reuse and personal-data notes above.

**M4 (2026-12-08, senior review):** the export is now **packaged explicitly** for the final submission instead of "on request": a private package `bgw-m4-submission/phase1-sample-export.zip` (outside the repository, mode 600) holds a byte-identical copy of the four files, a README with the notes above and SHA256SUMS; `crawlctl export-verify` passed on the copy (300 documents, 310 versions). It is handed in beside the database dump through a private link (hosting decided later), for the graders only, never published and never committed.

## Sites B and C — feasibility assessment (M5 Checkpoint A, 2026-11-29)

**Desk review only. No request was sent to gov.tools, bitcointalk.org or any other site for this assessment**, and nothing here authorizes a probe or a crawl. "Verified" below means recorded in this repository from the user's earlier manual checks (2026-11-25) or established by our own code and tests; everything else is an **unverified assumption** that the user must check by hand (in a browser, not with the crawler) before the site's adapter is built. Both candidates stay **provisional**.

### Site B — gov.tools (provisional; superseded by Forkcast on 2026-12-01, D-79)

*Kept as the record of why GovTool was not crawled. Its adapter stays disabled and unregistered.*

Role: JavaScript-rendered site (SITE-3), at least 100 cleaned documents (DEL-3).

| Topic | Verified | Unverified / open |
|---|---|---|
| Permission and terms | A preliminary terms and documentation review was done on 2026-11-25 (architecture.md §8); its outcome was not recorded. | **GovTool published updated terms in October 2026** (reported by the user). Whether the 2026-11-25 review covered that version, and whether the new terms restrict automated access, scraping, storage or reuse of the content, is **unknown**. Blocks everything else: if the terms forbid crawling, the site is replaced (COMP-2). |
| robots.txt | `/robots.txt` answers HTTP 200 with the application's HTML (2026-11-25). Our parser finds no rule in such a file, so **everything would be allowed** (RFC 9309 behavior; pinned by `robots.TestHTMLServedAsRobotsTxtHasNoRules`). | **Decided (senior review 2026-11-29, D-60): not accepted as permission.** This is a **blocker for live enablement of Site B**: it fails closed until the invalid robots.txt response and the terms are resolved. |
| Accessibility | — | Whether pages load without a wallet connection, login or bot challenge; whether a CDN challenge (e.g. Cloudflare) is in front of it. A challenge stops the site (D-51); it is never bypassed. |
| Rendering and data origin | The headless foundation renders only with requests to the **site's own origin** (D-59). | Whether the page content comes from an API on **another host** (assumption: likely, for a single-page application). If so, the render would be blocked by design until a second, explicitly registered origin with its own robots.txt, terms and rate limit is approved. |
| URLs | — | Whether detail URLs are distinct paths or use a `#fragment` (e.g. an action index). Our URL normalization drops fragments, so fragment-only differences would collapse into one page; it would need a site-specific canonical form. |
| Content volume | — | The **≥100 cleaned documents** minimum (R-2) is still unverified: the number of governance actions (and any other document types, such as proposal discussions) reachable without login is unknown. DRep profiles would add personal data and are not assumed. |
| Pagination / discovery | — | Whether the listing exposes links in the rendered DOM, or needs scrolling or a "load more" button (the foundation does not click or scroll). |
| Resources | Measured locally on fixtures only: one render, including Chrome start-up, about 1.3 s; the whole browser test package about 18 s (including two deliberate 3 s render timeouts). | Chrome memory per tab on a real single-page application (assumption: roughly 100–300 MB per browser process plus tabs); requests per page (scripts and data calls), which each take one rate-limit slot. |
| Theme (R-1) | Sites A and C are Bitcoin; gov.tools is Cardano. | Cross-site answers for Phase 2 may be weak. |

**Recommendation: keep gov.tools provisional, but do not build its adapter until the October 2026 terms are reviewed by the user, and prepare a Bitcoin-themed alternative in parallel.** gov.tools has the most unknowns of the three sites (terms, data host, URL form, volume) and the weakest theme fit. No verified alternative exists yet. A replacement must be a governance or improvement-proposal site whose document content is **missing from its initial HTML** (so the browser is genuinely needed), served from its own origin, with terms that allow crawling and at least 100 documents. Forums that render server-side (for example Discourse sites, which serve the posts in `<noscript>` HTML) would probably **not** satisfy SITE-3.

**Open questions (Site B):** (1) Do the October 2026 terms allow automated, rate-limited access and storage of the content for a course project? (2) Is the content served from gov.tools itself or from another host? (3) Distinct paths or fragments in detail URLs? (4) How many documents are reachable without login? (5) Resolved: an HTML robots.txt is not permission (D-60); how the site can be shown to permit crawling (a valid robots.txt, explicit terms or written permission) is open.

### Site B decision — GovTool's 2025 budget-proposal archive (Site B sprint, 2026-11-29; superseded by D-79)

**Status after the user's checks (2026-11-29): technically ready, BLOCKED by D-60.** Original recommendation: CONDITIONAL GO for one narrow scope, `https://gov.tools/budget_discussion` and its proposal pages; NO-GO for the rest of gov.tools.** This is a recommendation from desk evidence, **not a compliance approval**: D-60 still blocks enablement until the user completes the manual checks below and decides how robots.txt is treated. **No request was sent to gov.tools** (or `be.gov.tools`, `docs.gov.tools`) by the crawler, a browser or any tool; the evidence comes from GovTool's public source repository on GitHub (IntersectMBO/govtool, read through the GitHub API on 2026-11-29).

| Requirement | Evidence (GitHub source, release v3.0.0 = `main`, 2026-10-26) | Verdict |
|---|---|---|
| Terms compatible with an educational crawl | `docs/docs/legal/terms-of-use.md`, **"Last updated: 5 October 2026"** (the October 2026 terms). §6 forbids attacking, probing or disrupting the Services "with excessive automated requests"; no clause forbids crawling, scraping or storing public content. §5: proposal texts are the authors' content, public by design (§4); §7 asks API users not to overload and to follow the law when republishing. | Likely compatible at a slow rate, for study only. **User must read the published page** and confirm. |
| Clear robots/access permission | No `robots.txt` in `govtool/frontend/public`; `govtool/frontend/nginx.conf` answers every unknown path with `index.html` (`try_files $uri $uri /index.html`). So the HTML at `/robots.txt` is the app's fallback: **no robots.txt is published**, rather than a malformed one. | **Open (D-60).** Under RFC 9309 a missing file allows everything, but D-60 does not accept it as permission. The user decides: accept "no robots.txt plus the terms", or ask the operator (Sireto BV, the GitHub repository or GovTool support). |
| ≥ 100 public individual documents | `public/budget-proposals-2025/list.json`: `"count": 197`, generated 2026-10-07 from the former proposal forum; 197 per-proposal JSON files. | Met on paper (197). |
| Content rendered by JavaScript, absent from the initial HTML | Every path is answered with the same Vite shell (`<div id="root">`); `pdf-ui/lib/budgetArchive.js` fetches `/budget-proposals-2025/<id>.json` and React renders it (`SingleBudgetDiscussion`). | Met on paper; the user confirms with View Source. |
| No login, wallet, CAPTCHA or anti-bot bypass | Archive pages are read-only and render without a wallet (paths.ts: "serve the same page with or without a wallet"). Whether a CDN challenge is in front is **unknown**: a challenge stops the site (D-51, now also in the rendered DOM). | User checks in a normal browser. |
| Stable discoverable URLs | `/budget_discussion/<numeric id>` (v3.0.0). Each list card has `<a href="/budget_discussion/<id>">` (React Router `Link`); the carousel keeps every card in the DOM. **Risk:** the `develop` branch renames them to `/budget/<id>` with a client-side redirect from the old paths; after such a release, old URLs would fail the navigation check and the adapter's paths must change. | Met today; monitor. |
| Same-origin browser model (D-59) | The archive needs only same-origin files ("Nothing here calls a backend"). The rest of the app calls `be.gov.tools` (other origin, blocked without a request; the page must still render) and analytics (blocked). | Compatible for this scope only. Governance actions and DReps need `be.gov.tools`: out of scope. |
| Theme fit (R-1) | Cardano treasury budget proposals: on-chain governance funding proposals with problem statements, deliverables and costs. | Acceptable as "governance and improvement processes across ecosystems"; weaker than a Bitcoin site. |

**Blockers before any live request:** (1) **D-60 is unresolved** (decided by the user 2026-11-29): an HTTP 200 application page at `/robots.txt` is not explicit crawling permission, so Site B cannot be enabled until a valid robots.txt, written permission from the operator, or a reviewed decision provides it; (2) a reviewed code change that registers Site B, enables fetching and sets `browserRealSites = true`; (3) compliance approval; (4) separate authorizations for the pilot and then the crawl. **Alternative if D-60 cannot be resolved:** no other candidate is verified; a replacement must be chosen from new manual checks.

**User's manual checks, 2026-11-29 (reported by the user; final):** (1) the archive and proposal pages load without login, wallet connection or bot challenge; (2) proposal 552 shows its content and "Read more"; (3) its content is absent from View Page Source (the initial HTML); (4) `552.json` is requested from gov.tools itself and holds the proposal's content; (5) with Chrome's cache disabled, `https://gov.tools/robots.txt` answers **HTTP 200 with the application's "Page not found" page**, not robots.txt directives; (6) the Terms of Use dated 5 October 2026 were reviewed and contain no additional restrictions. Two rendered snapshots were provided; the adapter was validated against them (architecture.md §5). **Decision on check 5: D-60 remains unresolved.** HTTP 200 with application HTML is **not** interpreted as explicit crawling permission. Site B stays unregistered, with fetching disabled and real-site browser access off; no live request, pilot or crawl is authorized.

#### Manual checks for the user (in a normal browser; not the crawler)

1. Open `https://gov.tools/budget_discussion`: the archive loads with no login, wallet prompt, cookie wall or challenge, and shows the proposals by category (about 197).
2. Open one proposal, for example `https://gov.tools/budget_discussion/552`: it shows a title, an `@name` line, a "Read more" button that reveals the rest, and comments below.
3. View Source (Cmd-Option-U) of that proposal: the proposal text must **not** be in it (only the empty shell).
4. DevTools → Network, then reload: the proposal data comes from `https://gov.tools/budget-proposals-2025/552.json` (same origin). Note the number of script requests and any other hosts (`be.gov.tools`, analytics).
5. Open `https://gov.tools/robots.txt`: confirm that it shows the app, not a robots.txt. Record your decision on D-60.
6. Read the Terms of Use as published on `docs.gov.tools` (legal → Terms of Use): the date is 5 October 2026, and nothing forbids a slow, identified, educational crawl.
7. Save two rendered snapshots for selector validation: on the list page and on a proposal **after clicking "Read more"**, DevTools → Elements → right-click `<html>` → Copy → Copy outerHTML, paste into `~/Downloads/govtool-list-rendered.html` and `~/Downloads/govtool-proposal-rendered.html`. I will check the adapter against them before the pilot.

#### Deployment for the pilot (smallest option; needs approval)

There is no Chrome image (O-4). The smallest option runs **one browser worker on the host** with the installed Chrome. The Compose workers keep serving the HTTP queue only.

1. Publish PostgreSQL and Redis on loopback (recreates the two containers; **volumes are kept**):
   `docker compose -f docker-compose.yml -f docker-compose.host-browser.yml up -d postgres redis`
2. Start the browser worker (one tab; `<contact>` is your crawler contact):
   `DATABASE_URL="postgres://bgw:${POSTGRES_PASSWORD:-bgw_local_dev}@127.0.0.1:55433/bgw?sslmode=disable" REDIS_ADDR=127.0.0.1:56380 BROWSER_WORKER=true WORKER_CONCURRENCY=1 CRAWLER_CONTACT='<contact>' go run ./cmd/worker`
3. The dispatcher must run the new image so that it routes browser tasks: `docker compose up -d --build dispatcher` (no volume change).

#### Pilot (needs the blockers above cleared and an explicit pilot authorization)

- **Pilot A** (the list page only; robots.txt plus the page and its scripts and data): `docker compose run --rm crawlctl submit -max-depth 0 'https://gov.tools/budget_discussion'`
  Check: done, stored as a listing; about 197 followed links (query below); count the requests per page in the worker log.
- **Pilot B** (5 proposals taken from Pilot A's links): `docker compose run --rm crawlctl submit -max-depth 0 '<proposal URL 1>' … '<proposal URL 5>'`
- **Success:** every URL done; 5 valid documents with `complete = true`, a title, a proposer, a category and the answer sections; `initial_body` without the proposal text and `body` with it (query below); no stop; no request outside gov.tools; the stored rendered HTML matches the saved snapshots.

#### Full crawl (separate authorization after the pilot review)

`docker compose run --rm crawlctl submit 'https://gov.tools/budget_discussion'` — site defaults: 250 URLs, depth 1, 1 request / 2 s shared. Expected: 1 list page and 197 proposals. Each rendered page makes several requests (the page, its scripts, its JSON file), so the duration is about 198 × (requests per page) × 2 s: **about 40 minutes at 6 requests per page**, to be measured in the pilot. For a shorter run that still gives 100+ documents: `-max-pages 120`.

#### Evidence queries (read-only)

Back up and record Site A's counts first, exactly as in the Site C plan (§6 below); Site A's rows must not change.

Documents of the crawl:
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT count(*) AS documents, count(*) FILTER (WHERE v.fields->>'complete' = 'true') AS complete FROM document_versions v JOIN fetches f ON f.id = v.fetch_id JOIN crawl_urls c ON c.id = f.crawl_url_id WHERE c.crawl_id = <ID>;"`

The browser was needed (content only in the rendered DOM):
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT count(*) FILTER (WHERE position('title-content' in convert_from(f.initial_body,'UTF8')) = 0 AND position('title-content' in convert_from(f.body,'UTF8')) > 0) AS rendered_only, count(*) AS proposal_fetches FROM fetches f JOIN crawl_urls c ON c.id = f.crawl_url_id WHERE c.crawl_id = <ID> AND c.url ~ '/budget_discussion/[0-9]+$';"`

Scope:
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT CASE WHEN url = 'https://gov.tools/budget_discussion' THEN 'list' WHEN url ~ '^https://gov\.tools/budget_discussion/[0-9]+$' THEN 'proposal' ELSE 'OUT OF SCOPE' END AS kind, state, count(*) FROM crawl_urls WHERE crawl_id = <ID> GROUP BY 1, 2;"`

**Stop at once** (`crawlctl stop-site -reason "<why>" govtool`, then stop the host worker with Ctrl-C; never `down -v`) on: any site stop (403, challenge in a response or the rendered page, auth or legal block, long `Retry-After`, repeated 429/5xx); a request or crawl URL outside the scope; a redirect to `/budget/...` (the URLs changed); more than 5 `invalid document` failures or any document holding comments or contact details; a maintenance page (HTTP 503); a complaint.

### Site C — bitcointalk.org (provisional)

Role: paginated site with 500+ content pages found by following pagination (SITE-4), at least 100 cleaned documents (DEL-3). Plain HTTP: no browser is needed or planned.

| Topic | Verified | Unverified / open |
|---|---|---|
| Permission and terms | Historical forum-administrator guidance on polite scraping and rate limiting was found (2026-11-25, architecture.md §8). | Current terms of the forum and whether the old guidance still applies; the exact rate it asks for (assumption: no more than about one request per second, possibly slower); whether a contact is expected beforehand. |
| robots.txt | Contains a sitemap directive and no explicit `Disallow` rules (2026-11-25). | Re-check on the day of any crawl; it may have changed. |
| Rate limits and bot protection | — | **Historical rate-limit and bot-protection concerns** (reported by the user): the forum is known to throttle or block fast clients and may sit behind a challenge page. Our crawler stops the site on a 403, a challenge, 2 consecutive 429/5xx or a `Retry-After` over 6 h (D-51) and never bypasses it, so a strict limit can end the crawl early; it cannot be "solved" by the crawler. |
| Pagination | Our crawler already supports pagination links at the same depth (`sites.FollowSameDepth`, D-42) and page and depth limits. | The board and topic URL forms (assumption: `index.php?board=N.<offset>` and `index.php?topic=N.<offset>`, query-string pagination), and how many topics one board page lists. |
| Content volume | — | 500+ distinct topic pages are very likely available in one technical board (assumption), but the board scope must be chosen (R-3) and the count verified. |
| Personal data | — | Posts carry user names and profile links; store names only, no profile scraping, as for BIP authors (D-34). |
| Resources | Plain HTTP; the same path as bips.dev (217 documents in about 3 min 42 s at 1 request/s). | At 1 request/s, ~520 pages take about 9 minutes; at a slower limit the time grows proportionally. |
| Theme (R-1) | Bitcoin, like Site A. | — |

**Recommendation: keep bitcointalk.org provisional, conditional on the user reading the current terms and the administrator's guidance and on choosing a rate at or below what it asks for.** It fits the theme and the pagination requirement well; its risk is being stopped by throttling or a challenge, which our stop rules would turn into an early, documented end rather than a bypass. Alternatives to evaluate by hand, all **unverified**: Delving Bitcoin (Discourse; Bitcoin protocol development discussion, paginated topic lists) or a public archive of the bitcoin-dev mailing list (static, paginated).

**Open questions (Site C):** (1) What rate and identification does the current guidance ask for? (2) Which boards are in scope, and do they hold 500+ topics? (3) Is a challenge page in front of the forum today? (4) Are list pages and topic pages distinct URLs with stable pagination parameters?

### Site C senior compliance review (2026-11-30) — enablement authorized, no crawl authorized

Evidence gathered **manually by the user in a normal browser** and reviewed by the senior reviewer on 2026-11-30. The crawler and the project tools sent **no request** to bitcointalk.org.

| Topic | Evidence (2026-11-30) | Limitations |
|---|---|---|
| robots.txt | Retrieved manually by the user. Its entire content: `Sitemap: https://bitcointalk.org/sitemap.php`. No `User-agent` group and no `Disallow`, so under RFC 9309 no rule applies and every path is allowed (our parser agrees: `robots.TestBitcointalkRobotsTxt`). The crawler does not read sitemaps. | Retrieved by hand, once. The crawler fetches the live file and enforces it before every request; a later `Disallow` fails the URL, a 401/403 stops the site (D-45, D-53). |
| Administrator guidance on bots | Bots are permitted, subject to the forum's posting rules, with an average of **at most one HTTP request per second**: https://bitcointalk.org/index.php?topic=2100657.0. More recent forum discussions still refer to that limit. | Guidance in a forum post, not a formal terms document. Our crawler only reads; it never posts, logs in or registers. |
| Forum rules | Consolidated rules, last edited 7 May 2026, reviewed: no conflicting restriction on polite, read-only crawling found: https://bitcointalk.org/index.php?topic=703657.0 | The rules address members' conduct; they neither grant nor forbid crawling explicitly. |
| Terms of service | **No separate current terms of service governing guest crawling were located.** | Absence of terms is not permission; the decision rests on the administrator guidance, robots.txt and the forum rules above. Re-check if terms appear. |
| Privacy policy | https://bitcointalk.org/privacy.php | The crawler stores poster **display names** and post dates as they appear publicly (D-61), no profiles, signatures, avatars, e-mail addresses or private data; no profile pages are fetched. |
| Guest accessibility | Supported by indexed public pages and by the user's real saved snapshots of board 6 and a topic (29 November 2026, guest, no login). | **Current live accessibility for the crawler's User-Agent and rate is unverified** until the pilot: a login wall or bot challenge stops the site (D-51) and is never bypassed. |
| Rate | **One request every 2 s** shared by all workers (half the guidance), robots.txt included (D-61). | Enforced at send time by the shared limiter (D-47, D-62); residual: connection set-up after the claim (R-10). |
| Contact | `CRAWLER_CONTACT` is set in the user's `.env` and reaches the worker, dispatcher and crawlctl (verified 2026-11-30 without printing it: non-empty, e-mail-shaped, not a placeholder). | The address must be monitored during any crawl. |

**Senior recommendation (2026-11-30):** retain Site C with the conservative shared rate of one request every two seconds. **Authorized: the enablement code change only** (D-75, `production.SiteC()` with `FetchEnabled: true`). **Not authorized:** any live crawl, the pilot included; each needs its own explicit authorization with date and scope.

### Site C full crawl (2026-12-01) — completed and accepted; Site C complete

**Accepted by the senior review on 2026-12-01, with the source-quality and timing limitations below.** One full crawl authorized by the user on 2026-12-01 under D-78 (board 6 seed, 600 URLs, depth 1, hard budget 601, one worker, no retries, no redirects). Private evidence and backups outside the repository (`bgw-site-c-full-crawl/`: report, two verified backups, operations, watchdog and monitor logs, acceptance and investigation queries with their output, service logs, Site A fingerprints).

**Before the crawl.** `main` at `128f467` (PR #26) with green CI; images rebuilt sequentially (worker `822ebffb2566`, dispatcher `ffe5dd5d7184`, crawlctl `9331df5b9199`); `full-crawl.sh check` passed every automated gate; robots.txt and the administrator guidance re-read manually by the user on 2026-12-01.

**Setup failure and safe recovery.** The first `setup` (10:00Z) stopped when the watchdog could not start: a **stopped** crawlctl helper container left from pilot 2 (`bgw-pilot-ctl`, old image) still held the name, and the watchdog only checks for a running one. `setup` stopped Site C again by itself (stop 5); no stage was set, no service started, nothing was submitted, and the limiter counter stayed at 156 — no request was possible. With the user's decision, only that stopped container was removed and `setup` was re-run from the start (10:08Z), passing every step with a new verified backup.

**Request budget.** Crawl 36 was submitted once at 10:09:44Z through `full-crawl.sh submit`. **Exactly 601 requests** were released (limiter counter 156 → 757; stage 601 of 601): robots.txt once (HTTP 200, unchanged: only the Sitemap line) and 600 pages, each fetched once, all **HTTP 200**, requested URL = final URL for all 600 (no redirect), no retry, no error. The watchdog stopped the site at the planned end (10:29:56Z); the last response was stored and the crawl finished (10:30:11Z) before the services were stopped. Duration 20 min 11 s, 601 releases ≈ 2.02 s per request on average.

**Results.**

| Item | Result |
|---|---|
| Crawl URLs | 600, all done: **65 listing pages** (depth 0) and **535 distinct topic first pages** (depth 1); none out of scope |
| Topics with a stored document | **535** |
| Substantive documents | **529** (535 minus 6 MOVED notices: 146–190-character notices of topics moved to other boards; structurally valid, not discussion content) |
| Newly stored versions in this crawl | **532** (524 first versions + 8 version 2s of pilot topics); the other 3 pilot topics were unchanged and correctly **not** re-versioned |
| Posting dates | `posted` well-formed in 532 of 532 new versions; **0** "Last edit" notes in any date field |
| Extraction quality | title, author, `posted`, `posts` ≥ 1 and `topic_pages` present in all 532; no replacement characters; no poster details, signatures or moderator links; 412 single-page threads complete, 120 multi-page topics first page only (`thread_complete=false`, D-61); median text 9,445 characters |
| Failures | **0**; no 401/403/407/429/451/511/5xx, no challenge (the word "captcha" in 3 pages is post text about faucets and registration) |
| Site A | **unchanged** (220 pages, 217 versions, same version checksum before and after) |

**Versioning evidence (real data).** The 11 pilot-2 topics (stored 2026-11-30) were fetched again in this crawl: **8 received version 2** and 3 were unchanged, so no version was created. Classified by the sample export (D-86), which re-extracts both stored raw pages with the current adapter: **3 source changes** (topics 5601219 and 5601164: new replies, 3 → 5 and 1 → 2 posts; 5600972: an edited post) and **5 extractor corrections** (the posting-date fix that removed "Last edit" notes, from `posted` in 2 topics and from reply dates in 3). This corrects the first reading recorded here, which counted 3 of the date-only changes as edited post text. Both versions of each changed topic stay readable in the API and the web UI.

**Limitations (documented, accepted).**
- **Source encoding anomaly:** topic 34028 (a 2011 post) contains repeatedly double-encoded text ("Ã¢â‚¬…"): the page as served carries UTF-8 byte sequences inside a page declared ISO-8859-1. The crawler decodes the declared charset correctly and reproduces the source faithfully; the anomaly is in the source.
- **Relative dates:** 3 of 5,549 reply dates are "Today at …" (posts made on the crawl day, shown relatively to guests); converting them needs the forum's guest time zone. Every first-post `posted` value is an absolute date.
- **Response-completion timing:** `fetched_at` is when a response completed, not when the request was sent. 2 of 600 completion gaps were below 1 s (0.51 s, 0.62 s); those tasks' `fetch_ms` (8–13 s) includes waiting for the shared slot with 4 tasks queued in the one worker, so a slow response followed by a fast one bunches completions. Send spacing (2 s, shared) is enforced at release (D-62) and not recorded per request; the evidence is the limiter's design and tests, the release count and the 2.02 s average.

**Deferred operational improvements (non-blocking).**
1. `pilot-watchdog.sh` should handle a leftover **stopped** helper container (reuse, or refuse with a clear message) instead of failing on the name conflict; `full-crawl.sh setup` already failed safe.
2. The `setup` wait loop prints harmless "integer expression expected" warnings while the watchdog log does not exist yet.

**Site C is complete** (SITE-4, Site C part of DEL-3 data). Site C stays stopped; any further crawl needs a new authorization. Site B was later replaced by Forkcast (D-79) and completed (section above).

### Site C pilot 2 (2026-11-30) — both stages passed, 15 of 15 authorized requests

**Accepted by the senior review.** Private evidence outside the repository (`bgw-site-c-pilot-2/`: report, backup, gates, watchdog logs, stage checks, final counters, service logs, fingerprints). Code: `main` at `f8134b9` (D-77), images rebuilt sequentially and checked for the pilot safeguards.

- **Ordering per stage:** services stopped, no stage, no outstanding work → `resume-site` → watchdog started and verified → `pilot-set` → one worker and the dispatcher with `CRAWL_MAX_RETRY=0` (verified on both containers). The watchdog exits on an already-stopped site, hence the resume before it starts.
- **Stage A (crawl 34, budget 2):** robots.txt (HTTP 200, only the Sitemap line) and `board=6.0` (HTTP 200); exactly 2 releases; 1 crawl URL; **40 distinct topic links** (57 rows), 51 pagination pages; one MOVED notice; no challenge, no redirect.
- **Stage B (crawl 35, budget 13):** robots.txt again (the resume clears its cache), `board=6.40` and 11 distinct topics from Stage A in listing order (MOVED notice excluded, 3 multi-page topics); exactly 13 releases; 12 URLs, all HTTP 200, requested URL = final URL, no retry; **11 valid documents** (title, author, posted, posts ≥ 1, topic_pages, thread_complete and the other fields; correct non-ASCII decoding; no poster details, signatures or ads). A "captcha" word in one post and "signature" in seven are ordinary post text, not markup.
- **Totals:** limiter release counter 141 → 156 (+15); Stage A 2/2, Stage B 13/13; both stages ended with the watchdog stopping the site at its budget; stage cleared after the services stopped; **Site A unchanged**; Site C left stopped.
- **Shell argument error and fail-closed behavior:** the first Stage B `pilot-set` received the 11 topic URLs as one argument (the shell did not split the variable); the page-scope check refused it, so **no stage was set**, but the services were started anyway by the operator script. With no stage nothing could be sent: the limiter counter stayed at 143 and no crawl was submitted (D-77 fail closed). Services were stopped, the stage set with one argument per URL, then services started. `scripts/sitec/full-crawl.sh` now stops at the first failed step and passes arguments safely.
- **Watchdog measured polling interval:** about **2 s** per check in practice (two `docker exec` calls per cycle), not the designed 0.5 s; it reacted 1.5 s after the check began and its stop took 0.5 s. It is secondary monitoring; the hard budget is the guarantee.
- **Timing limitations (unchanged):** send spacing (2 s, shared) is enforced at release (D-62) and not recorded per request; `fetched_at` is response completion (Stage B completions 1.3–2.6 s apart, varying with response time); connection set-up happens after the release (R-10 residual).
- **Finding fixed for the full crawl:** `posted` (and `post_dates`) included the "Last edit: …" note of edited posts (the forum puts `span.editplain` in the date line); the adapter now removes it (`bitcointalk.TestEditedPostKeepsItsOriginalDate`), checked offline against all 11 stored pilot pages (original dates only; 0 edit notes in 115 post dates).

### Site C pilot incident (2026-11-30) — Pilot A aborted; authorization overrun

**Classification (senior incident review):** Pilot A **aborted**, not successful. Pilot B was not run. Private evidence outside the repository (`bgw-site-c-pilot/`: report, backups, gates, fingerprints, service log, database and Redis evidence, cleanup and investigation files).

- **Authorized:** robots.txt and the first board 6 listing page (2 requests), then, only if Stage A passed, Stage B (13).
- **What happened:** crawl 33, submitted 19:01:08Z with the documented command `crawlctl submit -max-depth 0 'https://bitcointalk.org/index.php?board=6.0'`, followed board 6 pagination. **141 requests** were released by the shared limiter before the abort: robots.txt (HTTP 200; only a Sitemap line) and **140 listing pages** (`board=6.0` … `board=6.14160`), **139 more than authorized**. All were inside board 6 listing pages (no topic page, nothing outside the scope); all answered **HTTP 200**; no redirect, 401/403/429/5xx or challenge markup; response-completion gaps 1.78–2.22 s (completion times, not send times; send spacing is enforced by the limiter, D-62, and not recorded per request).
- **Root cause:** listing pagination is followed at the same depth (D-61), so `-max-depth 0` did not restrict the crawl to its seed; the plan's command lacked `-max-pages 1`. The monitoring loop watched only for site stops, not for crawl URL counts or limiter releases, so the overrun was found after about 4.5 minutes.
- **Containment:** manual site stop at 19:05:52Z (`crawlctl stop-site`), worker and dispatcher stopped at 19:05:59Z; afterwards 54 tasks were parked by the stop without a request. Site A unchanged (fingerprints before and after).
- **Cleanup (authorized, same day):** fresh private backup; the exact 112 unfinished crawl URLs of crawl 33 (54 pending, 58 queued) marked `failed` with an explicit reason, crawl 33 finished, all 140 completed pages, raw fetches, 37,405 links and history kept; the 58 queued Asynq tasks of those IDs deleted through the Asynq inspector after checking each payload (54 had no task); the 10 unrelated archived tasks untouched. Verified: nothing pending or running, no task left for crawl 33, Site C still stopped, Site A unchanged.
- **Investigation of "57 topic links":** the first listing page lists **40 topics** (40 subject rows), as expected. The 57 rows are 40 subject links plus 13 page-index "1" links and 4 "Last post" links to the same topic first pages, stored once per distinct link text (D-43); discovery deduplicates them. No pinned topic on that page; one topic is a locked **MOVED** stub (a notice pointing to another board); the 7 child boards (Wallet software, Electrum, …) are recorded, not followed. No unrelated topic link; no adapter change was needed (its snapshot test already requires 40 distinct topics). The plan's check counted rows; it now counts distinct URLs.
- **Corrective actions:** a **hard pilot request budget** (D-77: pilot-only Site C, atomic budget and URL allow-list in the shared limiter's release, redirects refused, fail closed); the corrected seed-only commands (`-max-depth 0` **and** `-max-pages` = seeds) with a regression test; pilot runs with `CRAWL_MAX_RETRY=0`; the request-budget watchdog (stops the site when the budget is reached or anything unexpected appears); live monitoring of crawl URL counts and limiter releases; MOVED stubs excluded from Stage B. The forum was not contacted automatically; whether to notify it is the user's decision.

### Site C adapter status (M5 Checkpoint B, 2026-11-29)

Scope decided by the user: **board 6 (Development & Technical Discussion)** only, prioritized before Site B. The adapter (`internal/sites/bitcointalk`) is built and tested on **local fixtures only**: synthetic pages, a generated synthetic forum, and sanitized copies of three pages the user saved manually in a browser. **No live crawl has taken place**, and every result (including the 535 topics found through pagination) comes from local tests. Registered disabled in the readiness checkpoint (PR #18, merged 2026-11-29); **enabled in the production registry on 2026-11-30** (D-75, `production.TestSiteCReadiness`) after the review above. `bitcointalk.Site()` stays disabled, so tests built on it can never reach the forum. No request was sent to bitcointalk.org by the crawler or any project tool. The provisional 2 s rate is **not** an authorization to crawl.

**Compliance blockers before any live Site C crawl — status 2026-11-30:**

1. ~~Current terms and the administrator's crawling guidance read and recorded~~ **Done** (review above). No separate terms of service for guest crawling were located: recorded as a limitation.
2. ~~The live robots.txt reviewed~~ **Done** (manually, 2026-11-30: a Sitemap line only); the crawler enforces the live file at crawl time.
3. ~~A rate at or below the guidance and a crawler contact~~ **Done**: 1 request / 2 s shared; `CRAWLER_CONTACT` set.
4. **Accessibility:** supported by indexed pages and the 29 November snapshots; **live accessibility for the crawler is verified only by Pilot A** (a challenge stops the site, D-51; it is never bypassed).
5. ~~Selectors verified against manually saved browser snapshots~~ **Done 2026-11-29** on two listing pages and one topic page saved by the user as a guest (sanitized copies in `internal/sites/bitcointalk/testdata/`; architecture.md §5, M5-B). The snapshots were not fetched by the crawler, and say nothing about how the forum treats the crawler's User-Agent or request rate.
6. ~~A reviewed change that registers and enables the site~~ registration merged in PR #18; **enabling in the D-75 PR** (pending senior review). Then a **separate explicit live-crawl authorization** with date and scope, for the pilot first.

### Site C live-crawl readiness plan (prepared 2026-11-29, updated 2026-11-30; nothing run)

A plan only. **No step below is authorized by this document**: each numbered gate needs the user's explicit approval at that moment, recorded here with its date.

#### 1. Compliance checklist

| Item | Status | Evidence / who confirms |
|---|---|---|
| Scope: board 6 listing pages + first page of each topic only; everything else recorded, never crawled | **Verified locally** | D-61; `bitcointalk.TestClassify`, `TestSnapshotListingPages`, `e2e.TestSiteCPracticeRun` (no out-of-scope request) |
| Selectors, page index, 40 topics per listing page, windows-1252 decoding | **Verified on saved pages** (browser, guest, 2026-11-29) | sanitized `testdata/snapshot-*.html` |
| Saved pages are not mistaken for bot challenges by the stop rules | **Verified locally** (2026-11-29, `sitestop.Classify` on the three snapshots: success) | `bitcointalk.TestSnapshotsAreNotBotChallenges` |
| robots.txt fetched and enforced before every request; Disallow fails the URL; 401/403 stops the site | **Implemented** (D-45, D-46, D-53) | robots and e2e politeness tests |
| Shared rate limit, 1 request / 2 s (half the guidance), robots.txt included | **Implemented and verified.** R-10's root cause (a delay between the slot and the send) is fixed by the send-time claim (D-62, **merged in PR #19**, CI green since); on 2026-11-30 `TestRateLimitIsSharedByAllWorkers` and `TestRateLimitHoldsWhenARequestIsDelayedAfterItsSlot` passed **10/10 each under `-race` on the development Mac** (they failed there before PR #19), and in every M8 CI and local integration run. Residual: connection set-up happens after the claim (R-10) | D-47, D-61, D-62, R-10 |
| Site-wide stop on 403, 401/407/511, 451, challenge/CAPTCHA, `Retry-After` > 6 h, 2 consecutive 429/5xx; manual resume only | **Implemented** (D-51 to D-53) | sitestop and e2e tests |
| `CRAWLER_CONTACT` required for every real-site request and submission | **Implemented** (D-50, D-54) | `fetch.TestContactRequiredForRealSites` |
| Current **terms of service** | **Reviewed 2026-11-30:** no separate terms for guest crawling located; forum rules (edited 7 May 2026) show no conflict | user + senior review (above) |
| Current **administrator guidance** and its rate | **Reviewed 2026-11-30:** bots permitted under the posting rules, at most 1 request/s on average; we use 1 per 2 s | user + senior review |
| Live **robots.txt** allows board and topic URLs for our User-Agent | **Reviewed 2026-11-30:** only a Sitemap line, everything allowed (`robots.TestBitcointalkRobotsTxt`) | user; the crawler re-checks it |
| Board 6 reachable as a guest: no login wall, no challenge page | **Supported** (indexed pages, 29 Nov snapshots); live check = Pilot A | user; pilot |
| A monitored contact address set in `.env` | **Set** (verified 2026-11-30, value not recorded) | user monitors it |
| Behavior under the crawler's User-Agent and rate (the snapshots come from a browser) | **Unknown until the pilot** | pilot, step 5 |
| Relative dates ("Today at …"), guest time zone, moved topics | **Unverified**; documented limitation | pilot results |

#### 2. Register Site C with fetching disabled — **merged in PR #18 (2026-11-29)**; enabling: **D-75 PR (2026-11-30), pending senior review**

- Add `production.SiteC()` = `bitcointalk.Site()` unchanged (`FetchEnabled: false`) to `production.Registry()`. The worker then knows the site, but the fetcher refuses it before any network access and `crawlctl submit` refuses it (fetching disabled, D-41); `RequireContact` is unaffected (it only lists enabled real sites).
- Guard tests (implemented): `TestOnlyApprovedSitesCanBeFetched` requires bitcointalk.org to be disabled and on exactly `https://bitcointalk.org`; `TestSiteCRegisteredButDisabled` checks the scope (seed `index.php?board=6.0`, 600 pages, depth 1, 2 s, not local, plain HTTP) and that `submit.Validate` and the fetcher (pages and robots.txt, with a contact and a permissive stop, behind a closed proxy) refuse it before any network access; `bitcointalk.TestSnapshotsAreNotBotChallenges` checks the real pages against the stop rules. Admin retry refuses it as a real site (D-58).
- **Page scope enforced before any request (D-76, senior review of PR #24):** origin checks alone would let a manually submitted seed or a same-site redirect leave board 6. `bitcointalk.InScope` (built on the adapter's `Classify`) now accepts exactly the canonical board 6 listing pages and topic first pages; `Site.CheckPage` applies it to every seed (`submit.Validate`), every discovered page and every page request and redirect target in the fetcher, and robots.txt is fetched separately with `Site.CheckRobots`, which on a scoped site accepts only `/robots.txt` itself (its redirects cannot reach a page). Out-of-scope URLs fail with `ErrOutOfScope` before any network access. Tests on local servers only: `production.TestSiteCScopeAcceptsThePilotAndRefusesTheRest` (the pilot's seed shapes accepted; profiles, search, other boards, later topic pages, non-canonical forms, the sitemap and robots.txt as a page refused), `TestSiteCOutOfScopeRequestsNeverReachTheServer` (out-of-scope seeds and a page redirect to a profile never reach the server; in-scope pages, in-scope redirects and robots.txt still work), `TestSiteCRobotsRedirectCannotReachAPage`; the full board 6 discovery stays in scope (`e2e.TestSiteCPracticeRun`). Site A and the local fixture sites have no page scope (unchanged).
- **Enabling** (authorized 2026-11-30, D-75): only `production.SiteC()` sets `FetchEnabled: true`; `TestSiteCRegisteredButDisabled` became `TestSiteCReadiness` (scope, limits, 2 s rate, and refusal without contact, without the site-wide stop and while stopped, pages and robots.txt, behind a closed proxy); `TestOnlyApprovedSitesCanBeFetched` allows exactly bips.dev and bitcointalk.org among real sites and keeps Site B unregistered. The API and the web UI still refuse every real site (D-68), and admin retry refuses real sites (D-58), so Site C crawls can only be started with `crawlctl` and an explicit authorization. Enabling is not a crawl authorization.

#### 3. Pilot crawl (15 requests in two stages; corrected after the 2026-11-30 incident; needs a new explicit pilot authorization)

**Entry gates (all, on the day of the pilot):** a new explicit pilot authorization; the user re-reads robots.txt and the guidance post; a fresh database backup taken (§6); no running crawl and no pending or queued URL; Site C is still stopped from the 30 November incident (site stop 2), so the stage starts with `crawlctl resume-site -note "<authorization>" bitcointalk` **after** the watchdog is running; exactly **one** worker and the dispatcher started **with no retries** (`CRAWL_MAX_RETRY=0 docker compose up -d --scale worker=1 worker dispatcher`); the watchdog and the monitoring commands (§5) running; the contact mailbox watched.

**Corrected after the 2026-11-30 incident (see "Site C pilot incident" below).** Board pagination links are followed at the **same depth** (D-61), so `-max-depth 0` alone does **not** limit a crawl to its seeds. A seed-only stage needs **both** `-max-depth 0` **and** `-max-pages` equal to the number of seeds: the crawl then holds no room for any discovered URL. Proven on the paginated synthetic forum by `e2e.TestSiteCPilotSettingsFetchOnlyTheSeeds` (Stage A: exactly robots.txt and the seed; Stage B: exactly the 12 seeds; the incident's command reproduces the expansion).

**Hard request budget (D-77, primary safeguard).** The production Site C is **pilot-only**: every request to it — robots.txt, pages, retries — must be released by an explicitly configured **pilot stage** in Redis, in the same atomic step as the shared rate limit's send-time release (`ratelimit.ClaimPilot`). The stage lists the only URLs that may be requested (robots.txt and the stage's seeds) and a request budget; each release uses one unit, and once the budget is used up, or for any URL not in the stage, nothing is released, by any worker. **Redirects are refused** for a pilot-only site, and its requests use a dedicated transport with a fresh HTTP/1.1 connection each (keep-alives and HTTP/2 disabled), so Go's transport never re-sends a released request on its own (it only does so on reused connections; `fetch.TestPilotTransportNeverRetriesImplicitly`). Without a stage, with a malformed stage (budget or released count missing, non-integer or negative; never reset), or if Redis cannot be read, nothing is sent (fail closed; `ratelimit.TestMalformedPilotStageFailsClosed`). A stage is never reset or replaced automatically: `crawlctl pilot-set` refuses to overwrite one, `crawlctl pilot-clear -note …` removes it explicitly, `crawlctl pilot-status` shows budget, releases and URLs. Proven locally: `ratelimit` tests (budget exhaustion, a retry counting, 8 concurrent limiters releasing exactly the budget of 5 out of 32 attempts, refusals for a missing stage or an unlisted URL changing nothing, no implicit replacement, Redis unavailable), `e2e.TestSiteCPilotSettingsFetchOnlyTheSeeds` (no stage: nothing sent; Stage A: robots.txt and the seed, 2 released; Stage B: exactly the 12 seeds; **the incident's command under a Stage A stage reaches the server only for the seed**), `e2e.TestPilotCountsRetriesAndRefusesRedirects`, `production.TestSiteCIsPilotOnlyAndFailsClosed`. Lifting pilot-only mode for a full crawl is a separate, reviewed code change.

**Request budget, monitored while the stage runs (secondary):**
- Workers and dispatcher run with **no retries** for the pilot: `CRAWL_MAX_RETRY=0 docker compose up -d --scale worker=1 worker dispatcher` (the dispatcher sets the task's retry limit, so both need it). A timeout, 429, 5xx or unavailable robots.txt then fails the URL instead of sending it again.
- **Budget** = robots.txt + seeds: Stage A **2**, Stage B **13** (resuming the site clears the cached robots.txt, so Stage B fetches it again). Redirects get no allowance: same-site redirects are followed (at most 5), each released by the limiter, and out-of-scope targets are refused before any request (D-76); an in-scope redirect therefore uses up budget and ends the stage early.
- `scripts/sitec/pilot-watchdog.sh BUDGET SEEDS EVIDENCE_FILE` (secondary monitoring, kept alongside the hard budget), started **before** the submission, polls about every 0.5 s and **stops the site** as soon as the limiter's releases since its start reach the budget, or a crawl URL beyond the seeds, a second crawl, a non-200 response or a failed URL appears (reasons logged). It stops through a crawlctl container started in advance (one `docker exec`), well inside the 2 s the limiter keeps between releases, and the fetcher checks the stop immediately before every release and after every wait (D-51, D-62), so the request after the budget is not released. The stage ends with the site stopped by design; the in-flight last request completes normally. **Residual risk:** a request already released is not interrupted, and a stalled Docker or database call could delay the stop beyond 2 s (the watchdog logs its reaction time). Its decisions were checked offline on stored local data (`DRY_RUN=1`: clean case, budget, extra URLs, non-200, several crawls, failures, an already-stopped site); its live reaction time has not been measured against a 2 s rate.
- A person also watches the monitoring commands (§5) and stops the site by hand on any doubt.

- **Pilot A** (budget 2: robots.txt and the first listing page).
  `docker compose run --rm crawlctl pilot-set -budget 2 -stage "Pilot A, authorized <date>" bitcointalk 'https://bitcointalk.org/index.php?board=6.0'` and `crawlctl pilot-status bitcointalk`, then
  `scripts/sitec/pilot-watchdog.sh 2 1 <evidence>/stageA-watchdog.log` (separate terminal, before submitting), then
  `docker compose run --rm crawlctl submit -max-depth 0 -max-pages 1 'https://bitcointalk.org/index.php?board=6.0'`
  Check: 1 crawl URL, `done`, HTTP 200, stored as a listing (no version); limiter releases = 2; **40 distinct** followed topic URLs and **51 distinct** pagination URLs (`count(DISTINCT target_url)`: links are stored once per distinct link text, so a topic linked by its subject, its page index "1" and "Last post" has several rows; on 30 November: 57 rows for 40 topics, 52 rows for 51 pagination pages); no challenge markup.
- **Pilot B** (budget 13): the second listing page and 11 distinct topic first pages chosen from Pilot A's stored followed links, excluding MOVED stubs (a "MOVED:" subject is a locked notice pointing to another board), including at least one topic with a page index (several pages). Resume the site for the stage (`crawlctl resume-site -note "Pilot B, authorized …" bitcointalk`) only after the watchdog is running.
  `docker compose run --rm crawlctl pilot-clear -note "Pilot A done" bitcointalk`, then `crawlctl pilot-set -budget 13 -stage "Pilot B, authorized <date>" bitcointalk '<board=6.40>' '<topic URL 1>' … '<topic URL 11>'`, then
  `scripts/sitec/pilot-watchdog.sh 13 12 <evidence>/stageB-watchdog.log`, then
  `docker compose run --rm crawlctl submit -max-depth 0 -max-pages 12 'https://bitcointalk.org/index.php?board=6.40' '<topic URL 1>' … '<topic URL 11>'`
- **Stage gate:** Pilot B is submitted only after Pilot A succeeded within its budget and its stored listing HTML was compared with the 29 November snapshot (same structure, 40 distinct topic links, no challenge markup). Stop after Pilot B and report before any full crawl.
- **Success:** every URL `done`; 11 valid documents with title, author, `posted`, `posts` ≥ 1, `topic_pages`, readable non-ASCII text; robots.txt fetched once; no stop; no request outside these URLs. **Spacing evidence — what is and is not measured:**
  - **Request release (send) spacing** is enforced, not logged: every request is released by the shared limiter's send-time claim at least 2 s after the previous one to the host (D-47, D-62), proven on local servers by `TestRateLimitIsSharedByAllWorkers` and `TestRateLimitHoldsWhenARequestIsDelayedAfterItsSlot` (R-10; residual: connection set-up after the claim). The pilot does **not** record per-request release timestamps (Redis keeps only the latest release, `bgw:rate-sent:bitcointalk.org`, which expires), so no exact send timing is claimed for the live pilot.
  - **Release count:** the **increase** of the limiter's release counter over each stage (`docker compose exec redis redis-cli GET bgw:rate-seq:bitcointalk.org` before and after; it counts every released request, robots.txt included, and never resets) must equal the number of requests the stage sent: every request went through the limiter.
  - **Response-completion spacing:** `fetches.fetched_at` is when a **response completed**, not when the request was sent. Gaps between completions are only a plausibility check: a slow response followed by a fast one can make a completion gap shorter than the send gap. Completion gaps well below 2 s are a reason to stop and investigate, not proof of a violation; gaps ≥ 2 s are consistent with, but not proof of, correct spacing. Then review the stored HTML of one listing and one topic against the snapshots before asking for the full crawl.

#### 4. Full crawl (D-78; needs a separate explicit authorization)

**Hard shared budget in scope mode (D-78).** The full crawl uses the D-77 mechanism with a **scope-mode stage**: no list of URLs (topics are discovered during the crawl); instead the fetcher's Site C page-scope checks (D-76: board 6 listing pages and topic first pages, robots.txt only at `/robots.txt`) decide which URLs may be requested, and the stage's **hard budget of 601 requests** (600 crawl URLs + robots.txt), counted atomically at each release by all workers together, bounds the whole crawl. Unchanged: explicit authorization (no stage → nothing is sent), pilot-only mode, the dedicated no-reuse transport, redirect refusal, robots.txt enforcement, the shared 2 s rate, the site-wide stop. `crawlctl pilot-set -scope` refuses a budget above the site's page limit + 1 (601) and never replaces a stage. Verified on the synthetic forum: `e2e.TestSiteCFullCrawlUnderScopeStage` (budget 601: 600 crawl URLs, 535 distinct topics, 535 documents, exactly 601 requests, each once, all in scope; budget 51: exactly 51 requests, the rest refused).

**Settings:** seed `https://bitcointalk.org/index.php?board=6.0`, full mode, **600 URLs, depth 1, no retries (`CRAWL_MAX_RETRY=0`), one worker**. Expected: about 65 listing pages and 535 topics; 601 requests take about 20 minutes at 1 request / 2 s. One crawl only; no automatic resume.

**Operations (each command stops at the first failed step; `scripts/sitec/full-crawl.sh`):**
1. `scripts/sitec/full-crawl.sh check` — read-only gates: PostgreSQL and Redis up; no worker or dispatcher running; no running crawl, pending/queued URL or queued task; no pilot stage; Site C stopped; `CRAWLER_CONTACT` set (not shown); worker and crawlctl images contain D-77 and D-78.
2. `AUTHORIZATION="<who, date, scope>" ROBOTS_REVIEWED=<today> scripts/sitec/full-crawl.sh setup <evidence dir outside the repo>` — the gates again, a verified private backup, a Site A fingerprint, `resume-site`, the watchdog (budget 601, at most 600 crawl URLs, `ALLOW_FAILED=5`) verified running, the scope stage set and verified, one worker and the dispatcher started with `CRAWL_MAX_RETRY=0` and verified. **If any step after the resume fails, Site C is stopped again before the script exits.**
3. `scripts/sitec/full-crawl.sh submit <evidence dir>` — refuses a second submission for the same setup **even before the first request is released** (no recorded crawl ID, no Site C crawl since setup, and an atomic lock taken last), checks that the watchdog was started for budget 601 and is still polling, that the running worker, dispatcher and crawlctl helper use the current images and that the running binaries contain the D-77/D-78 safeguards, that both services run with `CRAWL_MAX_RETRY=0`, and that the stage is unused; then submits `-max-pages 600 -max-depth 1` and records the crawl ID.
4. `scripts/sitec/full-crawl.sh finish <evidence dir>` — stops the services, keeps Site C stopped, records the final stage counters and limiter counter, clears the stage after the services stopped, stops the helper, and fails if Site A changed.

#### 5. Monitoring, abort and success criteria

Full crawl, live (read-only): `docker exec bgw-pilot-ctl /usr/local/bin/app pilot-status bitcointalk` (requests released of 601), `tail -f <evidence dir>/watchdog.log` (releases, crawl URLs, failures, non-200 every ~2 s), and the URL count by kind (query in §6). The watchdog stops the site **at once** on any access restriction, throttling, server error, refused redirect or challenge — a stored 401, 403, 407, 429, 451, 511 or 5xx response, or a crawl URL error naming one of them, a refused redirect, a challenge or a site stop — whatever the failure allowance; it tolerates up to **5 ordinary, explained failures** (404/410 responses, invalid documents, a timeout) and stops on the sixth; it also stops on more than 600 crawl URLs, a second crawl, or when the 601 releases are used (the planned end). Checked on fabricated rows in throwaway containers: `scripts/sitec/pilot-watchdog_test.sh` (16 cases).

Watch (two terminals): `docker compose run --rm crawlctl status <crawl ID>` (repeat) and
`docker compose logs -f worker | grep -E '"status":(40[0-9]|429|5[0-9][0-9])|"level":"(WARN|ERROR)"|site stopped'`

Live counts during a pilot stage (read-only; the watchdog runs the same checks automatically):
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT c.id, c.max_pages, c.max_depth, count(cu.id) AS urls, count(*) FILTER (WHERE cu.state = 'done') AS done FROM crawls c JOIN crawl_urls cu ON cu.crawl_id = c.id WHERE c.site = 'bitcointalk' GROUP BY 1 ORDER BY 1 DESC LIMIT 1;"` and `docker compose exec redis redis-cli GET bgw:rate-seq:bitcointalk.org` (compare with the value before the stage).

Response-completion gaps during and after a crawl (read-only; `fetched_at` = response completed, **not** the request send time):
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT count(*) AS fetches, min(gap) AS min_gap, avg(gap) AS avg_gap FROM (SELECT f.fetched_at - lag(f.fetched_at) OVER (ORDER BY f.fetched_at) AS gap FROM fetches f JOIN crawl_urls c ON c.id = f.crawl_url_id WHERE c.crawl_id = <ID>) g;"`

**Abort at once** (`crawlctl stop-site -reason "<why>" bitcointalk`, then `docker compose stop worker dispatcher`; never `down -v`) on: any site stop (403, challenge, auth/legal block, long `Retry-After`, repeated 429/5xx); any request or crawl URL outside board 6 listing pages and topic first pages; more than 5 `invalid document` failures, or any document whose text is garbled or contains signatures or poster details; a robots.txt `Disallow` for board or topic URLs; response-completion gaps repeatedly well below 2 s (precautionary: investigate before continuing) or the limiter counter rising by more than the requests sent; any HTTP 401/403/429/5xx or redirect off board 6; any complaint or message to the contact address or from the site. After an abort: no automatic resume; report and wait for review.

**Success (full crawl):** no site stop by the site's responses and no challenge; every crawl URL in scope (board 6 listing pages and topic first pages only); at most 601 requests released (stage counter and limiter counter agree); **at least 500 distinct topic URLs discovered through pagination** (depth 1 crawl URLs); **at least 100 valid cleaned topic documents** (expected about 535), each with title, author, original `posted` date, `posts` ≥ 1 and `topic_pages`; at most 5 failures, each explained; Site A unchanged. A crawl that ends early (budget, watchdog, site stop) is reported with what it reached; it is not resumed or repeated without a new authorization.

#### 6. Safe inspection commands (read-only) and data preservation

Before any pilot, back up the development database to a file **outside the repository**, private to the user (read-only for the database). The pre-migration backup of 30 November is schema 4 and predates the migration, so take a new one:
`mkdir -p ~/bgw-backups && docker compose exec -T postgres pg_dump -U bgw -d bgw -Fc > ~/bgw-backups/bgw-$(date +%Y%m%d-%H%M).dump`

Record Site A's counts before and after (they must not change):
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT p.site, count(DISTINCT p.id) AS pages, count(v.id) AS versions FROM pages p LEFT JOIN document_versions v ON v.page_id = p.id GROUP BY p.site ORDER BY 1;"`

Crawl URLs by kind and state (`<ID>` = the crawl ID):
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT CASE WHEN url ~ '^https://bitcointalk\.org/index\.php\?board=6\.[0-9]+$' THEN 'listing' WHEN url ~ '^https://bitcointalk\.org/index\.php\?topic=[0-9]+\.0$' THEN 'topic' ELSE 'OUT OF SCOPE' END AS kind, depth, state, count(*) FROM crawl_urls WHERE crawl_id = <ID> GROUP BY 1, 2, 3 ORDER BY 1, 2, 3;"`

Failures:
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT url, last_error FROM crawl_urls WHERE crawl_id = <ID> AND state = 'failed';"`

Followed links stored for a listing page (Pilot A; `follow` 2 = pagination, 1 = topic):
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT l.follow, count(*) FROM page_links l JOIN pages p ON p.id = l.source_page_id WHERE p.url = 'https://bitcointalk.org/index.php?board=6.0' GROUP BY 1;"`

Documents of the crawl:
`docker compose exec -T postgres psql -U bgw -d bgw -c "SELECT count(*) AS documents, count(*) FILTER (WHERE (v.fields->>'thread_complete')::boolean) AS complete_threads FROM document_versions v JOIN fetches f ON f.id = v.fetch_id JOIN crawl_urls c ON c.id = f.crawl_url_id WHERE c.crawl_id = <ID>;"`

Volumes stay as they are: `docker volume ls --filter name=blockchain-governance-watch` before and after shows the same `pgdata` and `redisdata`. Never run `docker compose down -v`, delete volumes, or reset the database; a stopped site is resumed only with `crawlctl resume-site -note …` after review.

### Not done in this checkpoint

**Update 2026-12-01:** Site C (bitcointalk.org board 6) is **complete**: pilot 2 (15 requests) and the full crawl (601 requests, 535 topics) passed and were accepted; the site is stopped again. **Update 2026-11-30 (D-75):** bitcointalk.org was enabled in the production registry. Site B stays unregistered and blocked (D-60). The paragraph below is the 29 November state.

No site was enabled, probed or crawled. Site B has no adapter (gov.tools unresolved, D-60). Site C has an adapter (`internal/sites/bitcointalk`, M5 Checkpoint B, D-61), tested on local fixtures only and registered with fetching disabled; both sites stay provisional (senior review 2026-11-29). The browser fetcher refuses every non-local site (D-60). Each site's section must be completed, and live crawling explicitly authorized, before any request (see "Before any live crawling" above).

## Video demonstration crawls (authorized 2026-12-08, not yet run)

The owner authorized small live crawls of all three real sites for the combined video, in the Phase 1 environment only (`phase1-final` code, schema 7), never in `bgw_p2`, each run once by the owner while recording. Limits: **Site A** BIP 157 only (seed, incremental, depth 0: robots.txt and one page, no retries); **Site C** 3 requests (pilot stage and watchdog: robots.txt, board 6 page 1, one topic); **Site B** the existing pilot mode (cap 124, about 83 expected with scripts and data files; listing and 2 calls). Existing rate limits, request accounting and stop rules are unchanged. A stopped or refused site is not resumed or retried; the stored crawl is shown instead, labelled.

Policy check on 2026-12-08 20:17 UTC (one request each): the three robots.txt files allow the crawler (forkcast.org disallows three bulk files for Googlebot and Bingbot only); no terms link on the bips.dev or forkcast.org home page; the BitcoinTalk administrator guidance still limits bots to one request per second on average (ours: one per two seconds). The owner re-reads them on the recording day.
