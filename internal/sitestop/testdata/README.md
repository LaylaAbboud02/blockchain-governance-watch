# Site-stop fixtures

Synthetic pages written for this project's tests (Checkpoint E1, D-51). None
was fetched from a real site: they imitate the publicly documented shape of
bot-challenge and CAPTCHA pages (Cloudflare interstitials and block pages,
Turnstile, reCAPTCHA, hCaptcha) closely enough to exercise the CSS-selector
rules in `classify.go`. Real challenge pages may differ; the
`cf-mitigated` response header is the primary signal for Cloudflare.

`ordinary-with-cf-script.html` is an ordinary page with the script Cloudflare
injects into normal pages, which must **not** stop a site.
