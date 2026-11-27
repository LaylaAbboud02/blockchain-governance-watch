package bips

import (
	"embed"
	"io/fs"
)

//go:embed testdata/bip-*.html
var fixtureFiles embed.FS

// Fixtures returns the saved, licensed bips.dev pages (testdata/README.md)
// keyed by URL path, e.g. "/9/". The demo fixture server serves them (D-38);
// they are never fetched from bips.dev at run time.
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
