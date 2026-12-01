# Site B test data (Forkcast AllCoreDevs calls)

| File | What it is |
|---|---|
| `shell.html`, `app.js` | The **synthetic** site's page shell and renderer (`SyntheticArchive`): invented calls, speakers and summaries, rendered with the structure of the real pages. |
| `robots.txt` | `https://forkcast.org/robots.txt` as recorded on 2026-12-01 by the feasibility probe (HTTP 200, `text/plain`), unchanged. |
| `snapshot-calls.html` | The real calls listing `https://forkcast.org/calls/`, rendered on 2026-12-01 by the feasibility probe, sanitized. 346 call links, 149 of them ACD calls (147 past, 2 upcoming). |
| `snapshot-call.html` | The real call page `https://forkcast.org/calls/aa/003/` (a breakout call, the only call page the probe rendered; same page component as the ACD calls), rendered the same way with its summary collapsed, sanitized. |
| `initial-call.html` | The same call page **as served** (initial HTML, before JavaScript), sanitized. It holds none of the call's content. |

## How the pages were obtained

The feasibility probe (a program outside the repository, local Chrome through chromedp) rendered the pages with the crawler's browser policy: same-origin GET documents, scripts, XHR and fetch only; other origins, images, fonts and stylesheets were failed without a request. Its deviations from the crawler's rules (no per-request rate limit inside a render; no contact address in the User-Agent) are recorded in [docs/compliance.md](../../../../docs/compliance.md), Site B — Forkcast. No other request was made for these files.

## Sanitization (2026-12-01)

Done with a one-off script outside the repository (BeautifulSoup):

- removed `<script>`, `<style>`, `<svg>`, `<link>`, `<iframe>`, `<img>`, `<video>` and HTML comments, every `class` and `style` attribute, the Astro island attributes `props`, `opts`, `uid`, `prefix` and `renderer-url`, and `<meta>` tags other than charset, viewport, description, `og:title` and `og:url`; `<noscript>` removed except in `initial-call.html`, where it holds the site's client-side rendering notice;
- **call page:** the transcript cut to its first 24 lines and the chat log to its first 3 messages; every speaker's name replaced by `Speaker <n>` (consistently) and every line's text by a placeholder sentence; `title` attributes holding the names of people who reacted to chat messages removed.

Kept: the page structure and the attributes the adapter reads (`id`, `data-timestamp`, `data-chat-timestamp`, `aria-controls`, `aria-expanded`, `aria-labelledby`, `title="Agenda"`, `href`), call titles, dates, series names and the agenda link. No transcript, chat or summary text of a real call is stored here.
