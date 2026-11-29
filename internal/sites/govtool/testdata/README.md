# Site B test data (GovTool budget-proposal archive)

None of these files was fetched by the crawler or any project tool.

| File | What it is |
|---|---|
| `shell.html`, `app.js` | The **synthetic** archive's application shell and renderer (`SyntheticArchive`): invented proposals, GovTool's `data-testid` attributes. |
| `rendered-list.html`, `rendered-proposal.html`, `rendered-proposal-collapsed.html` | The synthetic pages as the crawler's headless Chrome rendered them (`go test ./internal/sites/govtool -run TestRenderedSyntheticArchive -update`). |
| `snapshot-list.html` | The real list page `https://gov.tools/budget_discussion`, **saved by the user** from a normal browser on 2026-11-29 (DevTools, outerHTML of the rendered page), sanitized. 197 proposal cards. |
| `snapshot-proposal.html` | The real proposal `https://gov.tools/budget_discussion/552` after "Read more", saved the same way, sanitized. |

## Sanitization of the snapshots (2026-11-29)

Done with a one-off script outside the repository (BeautifulSoup):

- removed `<script>`, `<style>`, `<svg>`, `<link>`, `<iframe>`, `<noscript>` and HTML comments (including an error-reporting key), `style` attributes, and every `class` except `markdown`, `active` and `slick*`; image sources replaced by a placeholder;
- **list:** each card's creator replaced by `@sanitized_user_<n>`; each card's summary replaced by a placeholder sentence, keeping the links it held (one links to proposal 484, which is not in the archive);
- **proposal:** the proposer's display name replaced by `@sanitized_proposer`; the ownership answers (group name, type, identity information, social handles with an e-mail address) replaced by placeholders; every e-mail address replaced by `contact@example.org` and every DRep ID by `drep1sanitized`; the comment's author, DRep name, DRep ID and text replaced by placeholders.

Kept: proposal titles, the proposal's own answers (public governance content written by an Intersect working group), categories, amounts, dates and the outside links in the proposal's answers. A privacy scan afterwards found no e-mail address other than `contact@example.org`, no DRep, stake or payment address, and no original user handle.
