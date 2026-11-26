// Package production lists the real sites the crawler knows (D-26). It is
// the only registry the services use; test servers are never added to it.
package production

import (
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
)

// Registry returns the production site registry. Sites B and C are added
// with their adapters.
func Registry() (*sites.Registry, error) {
	return sites.NewRegistry(bips.Site())
}
