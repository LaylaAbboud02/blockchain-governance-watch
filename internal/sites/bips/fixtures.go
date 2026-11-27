package bips

import (
	"embed"
	"io/fs"
)

//go:embed testdata/bip-*.html testdata/synthetic-home.html
var fixtureFiles embed.FS

// SeedURL is Site A's discovery seed: the home page, a listing page that
// links to every BIP (D-44). A crawl from it follows only canonical BIP
// URLs ("/<n>/") one level deep.
const SeedURL = "https://" + Host + "/"

// RecordedRobotsTxt is bips.dev's robots.txt as recorded during the
// authorized compliance check on 2026-11-26 (docs/compliance.md), without
// its Sitemap line (the crawler does not read sitemaps). The demo fixture
// server serves it, so the practice run applies the same rules as the live
// site; the live crawl always fetches the real file.
const RecordedRobotsTxt = "User-agent: *\nDisallow:\nAllow: /\n"

// Fixtures returns the saved, licensed bips.dev pages (testdata/README.md)
// keyed by URL path, e.g. "/9/". They are never fetched from bips.dev at
// run time.
func Fixtures() (map[string][]byte, error) {
	pages := map[string][]byte{}
	for _, f := range []struct{ path, file string }{
		{"/3/", "testdata/bip-0003.html"},
		{"/9/", "testdata/bip-0009.html"},
		{"/173/", "testdata/bip-0173.html"},
	} {
		body, err := fs.ReadFile(fixtureFiles, f.file)
		if err != nil {
			return nil, err
		}
		pages[f.path] = body
	}
	return pages, nil
}

// SyntheticHome returns the synthetic home page: written for this project,
// not copied from bips.dev, and linking only to the three saved BIPs
// (testdata/README.md).
func SyntheticHome() ([]byte, error) {
	return fs.ReadFile(fixtureFiles, "testdata/synthetic-home.html")
}

// DemoPages returns every page the demo fixture server serves (D-38): the
// synthetic home page at "/" and the three saved BIPs.
func DemoPages() (map[string][]byte, error) {
	pages, err := Fixtures()
	if err != nil {
		return nil, err
	}
	home, err := SyntheticHome()
	if err != nil {
		return nil, err
	}
	pages["/"] = home
	return pages, nil
}
