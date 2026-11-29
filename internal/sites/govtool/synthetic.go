package govtool

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// SyntheticArchive serves a local stand-in for the archive, for tests and
// practice runs: invented proposals (no real proposal text or user names)
// behind the same structure as GovTool's single-page application. Every
// page is the application shell (testdata/shell.html: an empty root and a
// script, also served for robots.txt, as GovTool's nginx answers unknown
// paths); testdata/app.js fetches the proposal's JSON file from the same
// origin and renders it with GovTool's data-testid attributes, the "Read
// more" button, a comment thread and a request to another origin, which the
// crawler's browser blocks.
type SyntheticArchive struct {
	// Proposals is the number of proposals in the archive.
	Proposals int
}

//go:embed testdata/shell.html
var shellHTML []byte

//go:embed testdata/app.js
var appJS []byte

// ArchivePath is where the archive's JSON files are served (as in GovTool).
const ArchivePath = "/budget-proposals-2025/"

// SyntheticID returns the master ID of the i-th synthetic proposal (0-based).
// IDs are sparse, like the real archive's.
func SyntheticID(i int) int { return 3 + 7*i }

var syntheticCategories = []string{"Core", "Research", "Governance Support", "Marketing & Innovation", "None of these"}

// Handler serves the archive.
func (a SyntheticArchive) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /assets/app.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write(appJS)
	})
	mux.HandleFunc("GET "+ArchivePath+"{file}", func(w http.ResponseWriter, r *http.Request) {
		file := r.PathValue("file")
		var v any
		if file == "list.json" {
			v = a.list()
		} else if p, ok := a.proposal(strings.TrimSuffix(file, ".json")); ok && strings.HasSuffix(file, ".json") {
			v = p
		} else {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	})
	// The application shell for every other path, robots.txt included.
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(shellHTML)
	})
	return mux
}

type listItem struct {
	ID       int    `json:"id"`
	Name     string `json:"proposal_name"`
	Category string `json:"category"`
}

func (a SyntheticArchive) list() map[string]any {
	items := make([]listItem, 0, a.Proposals)
	for i := range a.Proposals {
		items = append(items, listItem{ID: SyntheticID(i), Name: syntheticName(i), Category: syntheticCategories[i%len(syntheticCategories)]})
	}
	return map[string]any{"count": a.Proposals, "categories": syntheticCategories, "items": items}
}

func syntheticName(i int) string {
	return fmt.Sprintf("Synthetic budget proposal %d: shared tooling for governance participants", i)
}

// proposal returns the JSON file of a proposal, by master ID.
func (a SyntheticArchive) proposal(raw string) (map[string]any, bool) {
	id, err := strconv.Atoi(raw)
	if err != nil || id < 3 || (id-3)%7 != 0 || (id-3)/7 >= a.Proposals {
		return nil, false
	}
	i := (id - 3) / 7
	return map[string]any{
		"id":       id,
		"username": fmt.Sprintf("synthetic_proposer_%d", i),
		"category": syntheticCategories[i%len(syntheticCategories)],
		"name":     syntheticName(i),
		// Contact details the adapter must leave out.
		"ownership": map[string]string{
			"company_name":   fmt.Sprintf("Synthetic Builders %d Ltd", i),
			"social_handles": fmt.Sprintf("@synthetic_handle_%d", i),
		},
		// [data-testid, label, Markdown]; the first one is shown before
		// "Read more", the others after it.
		"answers": [][3]string{
			{"problem-statement", "Problem Statement", fmt.Sprintf(
				"Governance participants lack shared tooling (proposal %d).\n\nThis synthetic text exists only after JavaScript runs.", i)},
			{"problem-benefit", "Proposal Benefit", "- Better review of treasury withdrawals\n- Less duplicated work"},
			{"proposal-name", "What is your proposed name to be used to reference this proposal publicly?", syntheticName(i)},
			{"proposal-description", "Proposal Description", fmt.Sprintf(
				"Build and maintain open tooling for proposal %d. See [the public roadmap](/roadmap) and [an outside reference](https://example.org/reference).", i)},
			{"proposal-milestone", "Key Proposal Deliverable(s) and Definition of Done", "1. A first release\n2. A maintenance report"},
			{"costing-amount", "ADA Amount", strconv.Itoa(100000 + 1000*i)},
			{"cost-breakdown", "Cost breakdown", "Engineering 80%, audits 20%."},
		},
		"comments": []map[string]string{
			{"id": strconv.Itoa(id*10 + 1), "user": "synthetic_commenter", "text": "A synthetic comment that must not be extracted."},
		},
	}, true
}
