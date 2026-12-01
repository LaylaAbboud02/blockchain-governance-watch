# Site B test data (Forkcast AllCoreDevs calls)

| File | What it is |
|---|---|
| `shell.html`, `app.js` | The **synthetic** site's page shell and renderer (`SyntheticArchive`): invented calls, speakers and summaries, rendered with the structure of the real pages. |
| `robots.txt` | `https://forkcast.org/robots.txt` as recorded on 2026-12-01 by the feasibility probe (HTTP 200, `text/plain`), unchanged. |
| `snapshot-calls.html` | The real calls listing `https://forkcast.org/calls/`, rendered on 2026-12-01 by the feasibility probe, sanitized. 346 call links, 149 of them ACD calls (147 past, 2 upcoming). |
| `snapshot-call.html` | The real call page `https://forkcast.org/calls/aa/003/` (a breakout call, the only call page the probe rendered; same page component as the ACD calls), rendered the same way with its summary collapsed, sanitized. |
| `initial-call.html` | The same call page **as served** (initial HTML, before JavaScript), sanitized. It holds none of the call's content. |
| `snapshot-acdt-105.html`, `snapshot-acdc-192.html` | The real ACD call pages `https://forkcast.org/calls/acdt/105/` and `/calls/acdc/192/` **as the crawler rendered and stored them** in the accepted pilot (crawl 39, 2026-12-01; summary expanded), sanitized. Their decisions are a subsection of the summary (D-83). |

## How the pages were obtained

The feasibility probe (a program outside the repository, local Chrome through chromedp) rendered the pages with the crawler's browser policy: same-origin GET documents, scripts, XHR and fetch only; other origins, images, fonts and stylesheets were failed without a request. Its deviations from the crawler's rules (no per-request rate limit inside a render; no contact address in the User-Agent) are recorded in [docs/compliance.md](../../../../docs/compliance.md), Site B — Forkcast. No other request was made for these files.

## Sanitization (2026-12-01)

Done with a one-off script outside the repository (BeautifulSoup):

- removed `<script>`, `<style>`, `<svg>`, `<link>`, `<iframe>`, `<img>`, `<video>` and HTML comments, every `class` and `style` attribute, the Astro island attributes `props`, `opts`, `uid`, `prefix` and `renderer-url`, and `<meta>` tags other than charset, viewport, description, `og:title` and `og:url`; `<noscript>` removed except in `initial-call.html`, where it holds the site's client-side rendering notice;
- **call page:** the transcript cut to its first 24 lines and the chat log to its first 3 messages; every speaker's name replaced by `Speaker <n>` (consistently) and every line's text by a placeholder sentence; `title` attributes holding the names of people who reacted to chat messages removed.

**ACD call pages (2026-12-01, after the pilot):** sanitized the same way, from the crawler's stored rendered bodies (`fetches.body`). In addition, every summary item was replaced by a numbered placeholder of its kind (`Sanitized highlight|decision|action item|target <n>.`, nested owner names dropped, timestamps kept) and every topic heading by `Sanitized topic <n>`; the "Decisions", "Action Items" and "Targets" headings and the summary's overview line ("15 highlights • 4 decisions • 3 action items") were kept. Only listed attributes were kept (`id`, `data-*timestamp`, `aria-*`, `href`, `type`, `title="Agenda"`, meta and `lang`). Every remaining text node was reviewed: page navigation, call titles, dates, counts, reaction emoji and placeholders only.

Kept: the page structure and the attributes the adapter reads (`id`, `data-timestamp`, `data-chat-timestamp`, `aria-controls`, `aria-expanded`, `aria-labelledby`, `title="Agenda"`, `href`), call titles, dates, series names and the agenda link. No transcript, chat or summary text of a real call, and no participant's name, is stored here.
