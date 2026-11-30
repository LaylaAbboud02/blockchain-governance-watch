package robots

// Unit tests for robots.txt checks (T1-8), based on RFC 9309 and its examples.

import (
	"strings"
	"testing"
)

const product = "BlockchainGovernanceWatch"

func check(t *testing.T, body string, want map[string]bool) {
	t.Helper()
	r := Parse([]byte(body))
	for target, allowed := range want {
		if got := r.Allowed(product, target); got != allowed {
			t.Errorf("Allowed(%q) = %v, want %v\nrobots.txt:\n%s", target, got, allowed, body)
		}
	}
}

func TestPrecedenceLongestMatchWins(t *testing.T) {
	check(t, "User-agent: *\nAllow: /p\nDisallow: /\n", map[string]bool{"/page": true, "/": false, "/other": false})
	// Equal length: Allow wins.
	check(t, "User-agent: *\nAllow: /folder\nDisallow: /folder\n", map[string]bool{"/folder/page": true})
	// "/*.htm" (6 octets) beats "/page" (5).
	check(t, "User-agent: *\nAllow: /page\nDisallow: /*.htm\n", map[string]bool{"/page.htm": false, "/page": true})
	check(t, "User-agent: *\nAllow: /$\nDisallow: /\n", map[string]bool{"/": true, "/page.htm": false})
	// Order in the file does not matter.
	check(t, "User-agent: *\nDisallow: /\nAllow: /p\n", map[string]bool{"/page": true})
}

func TestWildcardsAndAnchors(t *testing.T) {
	check(t, "User-agent: *\nDisallow: /fish\n", map[string]bool{
		"/fish": false, "/fish.html": false, "/fish/salmon.html": false, "/fishheads": false,
		"/fish.php?id=anything": false, "/Fish.asp": true, "/catfish": true, "/": true,
	})
	check(t, "User-agent: *\nDisallow: /fish*\n", map[string]bool{"/fish": false, "/fishheads/yummy.html": false, "/catfish": true})
	check(t, "User-agent: *\nDisallow: /*.php\n", map[string]bool{
		"/index.php": false, "/folder/filename.php": false, "/folder/filename.php?parameters": false,
		"/folder/any.php.file.html": false, "/filename.php/": false, "/": true, "/windows.PHP": true,
	})
	check(t, "User-agent: *\nDisallow: /*.php$\n", map[string]bool{
		"/filename.php": false, "/folder/filename.php": false,
		"/filename.php?parameters": true, "/filename.php/": true, "/filename.php5": true, "/windows.PHP": true,
	})
	check(t, "User-agent: *\nDisallow: /fish*.php\n", map[string]bool{"/fish.php": false, "/fishheads/catfish.php?parameters": false, "/Fish.PHP": true})
	check(t, "User-agent: *\nDisallow: /*?\n", map[string]bool{"/a?b=1": false, "/a": true})
	// $ is only special at the end.
	check(t, "User-agent: *\nDisallow: /a$b\n", map[string]bool{"/a$b": false, "/ab": true})
	// Repeated stars and a pattern that is only stars.
	check(t, "User-agent: *\nDisallow: /**/x**\n", map[string]bool{"/a/b/x": false, "/x": true})
	check(t, "User-agent: *\nDisallow: *\n", map[string]bool{"/anything": false})
}

func TestGroupSelection(t *testing.T) {
	body := `
User-agent: *
Disallow: /

User-agent: blockchaingovernancewatch
Disallow: /private/
`
	// The specific group (case-insensitive) is used instead of "*".
	check(t, body, map[string]bool{"/public": true, "/private/x": false})

	// Several groups for the same crawler are combined.
	check(t, "User-agent: BlockchainGovernanceWatch\nDisallow: /a/\n\nUser-agent: Other\nDisallow: /b/\n\nUser-agent: BLOCKCHAINGOVERNANCEWATCH\nDisallow: /c/\n",
		map[string]bool{"/a/1": false, "/b/1": true, "/c/1": false})

	// Several user-agent lines form one group, also mixed with "*".
	check(t, "User-agent: Other\nUser-agent: *\nDisallow: /x/\n", map[string]bool{"/x/1": false, "/y": true})
	check(t, "User-agent: *\nUser-agent: BlockchainGovernanceWatch\nDisallow: /x/\nUser-agent: Other\nDisallow: /\n",
		map[string]bool{"/x/1": false, "/y": true})

	// A matching group with no rules allows everything, even if "*" disallows.
	check(t, "User-agent: BlockchainGovernanceWatch\nAllow: /\n\nUser-agent: *\nDisallow: /\n", map[string]bool{"/x": true})

	// Only other crawlers are named: everything is allowed.
	check(t, "User-agent: Googlebot\nDisallow: /\n", map[string]bool{"/x": true})

	// A version after the product token is ignored.
	check(t, "User-agent: BlockchainGovernanceWatch/0.1\nDisallow: /v/\n", map[string]bool{"/v/1": false})

	// Rules before any user-agent line belong to no group.
	check(t, "Disallow: /\nUser-agent: *\nDisallow: /z/\n", map[string]bool{"/a": true, "/z/1": false})
}

func TestSyntaxTolerance(t *testing.T) {
	body := "\xef\xbb\xbfUSER-AGENT:  *   # all crawlers\r\n" +
		"disallow : /tmp/ # temporary\r\n" +
		"Crawl-delay: 10\r\n" +
		"Sitemap: https://example.org/sitemap.xml\r\n" +
		"this line has no colon\r\n" +
		"Disallow:\r\n" + // empty rule: matches nothing
		"Allow /no-colon\r\n"
	check(t, body, map[string]bool{"/tmp/a": false, "/tmp": true, "/x": true, "/no-colon": true})
}

func TestPercentEncodingMatchesNormalizedURLs(t *testing.T) {
	// Targets are given as urlnorm produces them: unreserved characters
	// decoded, other escapes in uppercase hex.
	check(t, "User-agent: *\nDisallow: /%7Efoo\nDisallow: /caf%c3%a9\nDisallow: /ä\nDisallow: /a b\n", map[string]bool{
		"/~foo/bar":  false,
		"/caf%C3%A9": false,
		"/%C3%A4/x":  false,
		"/a%20b":     false,
		"/~other":    true,
		"/caf%C3%A8": true,
	})
}

func TestRobotsTxtIsAlwaysAllowed(t *testing.T) {
	check(t, "User-agent: *\nDisallow: /\n", map[string]bool{"/robots.txt": true, "/": false, "": false})
}

func TestEmptyInvalidAndHTMLBodiesAllowEverything(t *testing.T) {
	for _, body := range []string{
		"",
		"\n\n# only comments\n",
		"<!DOCTYPE html><html><head><title>App</title></head><body><div id=\"root\"></div></body></html>",
	} {
		check(t, body, map[string]bool{"/": true, "/anything?x=1": true})
	}
}

func TestBipsDevRobotsTxt(t *testing.T) {
	// bips.dev's robots.txt as recorded in docs/compliance.md (2026-11-26).
	body := "User-agent: *\nDisallow:\nAllow: /\nSitemap: https://bips.dev/sitemap.xml\n"
	check(t, body, map[string]bool{"/": true, "/9/": true, "/authors": true})
}

func TestBitcointalkRobotsTxt(t *testing.T) {
	// bitcointalk.org's robots.txt as retrieved manually by the user on
	// 2026-11-30 (docs/compliance.md): a Sitemap line and no group, so no
	// rule applies and every path is allowed (RFC 9309). The crawler fetches
	// and enforces the live file before every request anyway.
	body := "Sitemap: https://bitcointalk.org/sitemap.php\n"
	check(t, body, map[string]bool{
		"/index.php?board=6.0": true, "/index.php?board=6.40": true, "/index.php?topic=5000.0": true,
	})
}

func TestOnlyTheFirst500KiBIsParsed(t *testing.T) {
	filler := "# " + strings.Repeat("x", 1000) + "\n"
	body := "User-agent: *\nDisallow: /early/\n" + strings.Repeat(filler, MaxSize/len(filler)+1) + "Disallow: /late/\n"
	if len(body) <= MaxSize {
		t.Fatal("test setup: body is not larger than MaxSize")
	}
	check(t, body, map[string]bool{"/early/1": false, "/late/1": true})
}

// Records today's behavior for a single-page application that answers
// /robots.txt with its HTML shell and HTTP 200 (observed for gov.tools,
// architecture.md §8): no line is a rule, so everything is allowed, as RFC
// 9309 prescribes for a file without rules. This is NOT accepted as
// permission for Site B (D-60): Site B fails closed elsewhere. This test only
// pins the parser's unchanged result.
func TestHTMLServedAsRobotsTxtHasNoRules(t *testing.T) {
	spaShell := `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8" />
<link rel="icon" href="https://cdn.example.test/favicon.ico" />
<meta name="viewport" content="width=device-width, initial-scale=1.0" />
<title>App</title>
<script type="module" crossorigin src="/assets/index.js"></script>
</head>
<body><div id="root"></div></body>
</html>
`
	check(t, spaShell, map[string]bool{"/": true, "/governance_actions": true, "/assets/index.js": true})
}
