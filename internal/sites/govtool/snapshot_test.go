package govtool

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

// The snapshot tests use two pages of gov.tools saved by the user from a
// normal browser on 2026-11-29 (the list page, and proposal 552 after
// "Read more"), sanitized as testdata/README.md describes. The crawler has
// never fetched them.

func TestSnapshotRenderSelectors(t *testing.T) {
	list, err := parseHTML(fixture(t, "snapshot-list.html"))
	if err != nil {
		t.Fatal(err)
	}
	page, err := parseHTML(fixture(t, "snapshot-proposal.html"))
	if err != nil {
		t.Fatal(err)
	}
	if list.Find(RenderWait).Length() == 0 || page.Find(RenderWait).Length() == 0 {
		t.Error("the render wait selector does not match both rendered pages")
	}
	if page.Find(showLess).Length() != 1 || page.Find(readMore).Length() != 0 {
		t.Error("the expanded proposal should show the click-wait selector (Show less) and no Read more")
	}
	if list.Find(readMore).Length() != 0 {
		t.Error("the list page has a Read more button; it would be clicked")
	}
}

func TestSnapshotProposal(t *testing.T) {
	doc, err := Extract("https://gov.tools/budget_discussion/552", fixture(t, "snapshot-proposal.html"))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "The Cardano community's open-source tool for participation in its governance: Cardano Govtool" {
		t.Errorf("title = %q", doc.Title)
	}
	f := doc.Fields
	if f["proposal_id"] != 552 || f["proposer"] != "sanitized_proposer" || f["category"] != "Governance Support" ||
		f["ada_amount"] != "₳ 2,000,000" || f["complete"] != true {
		t.Errorf("fields = %v", f)
	}
	sections := f["sections"].([]string)
	if len(sections) != 21 || sections[0] != "problem-statement" || !slices.Contains(sections, "cost-breakdown") {
		t.Errorf("sections = %v, want the 21 answers on the page", sections)
	}
	var headings []string
	var text strings.Builder
	for _, b := range doc.Blocks {
		if b.Type == document.BlockHeading {
			headings = append(headings, b.Text)
		}
		if b.Type == document.BlockParagraph && strings.Trim(b.Text, "-–— ") == "" {
			t.Errorf("separator paragraph %q kept", b.Text)
		}
		text.WriteString(b.Text + " " + strings.Join(b.Items, " ") + "\n")
	}
	if len(headings) != 21 || headings[0] != "Problem Statement" || headings[8] != "Proposal Description" {
		t.Errorf("headings = %v (the rendered labels)", headings)
	}
	for _, s := range []string{"on-chain government", "Intersect Procurement Process", "United States Dollar", "1,200,000"} {
		if !strings.Contains(text.String(), s) {
			t.Errorf("document lacks %q", s)
		}
	}
	// Ownership details, comments and controls are left out.
	for _, s := range []string{"Sanitized Group", "contact@example.org", "sanitized comment", "Sanitized commenter",
		"drep1", "Show less", "Read more", "Proposal Ownership"} {
		if strings.Contains(text.String(), s) {
			t.Errorf("document holds %q", s)
		}
	}
}

func TestSnapshotListLinks(t *testing.T) {
	const listURL = "https://gov.tools/budget_discussion"
	links, err := Links(listURL, listURL, fixture(t, "snapshot-list.html"))
	if err != nil {
		t.Fatal(err)
	}
	followed := map[string]bool{}
	recorded := map[string]bool{}
	for _, l := range links {
		switch l.Follow {
		case sites.Follow:
			if kind, canonical := Classify("https://gov.tools", mustParse(t, l.URL)); kind != ProposalPage || canonical != l.URL {
				t.Errorf("followed %s, which is not a canonical proposal URL", l.URL)
			}
			followed[l.URL] = true
		case sites.RecordOnly:
			recorded[l.URL] = true
		default:
			t.Errorf("%s followed at the same depth", l.URL)
		}
	}
	// One per card (197 proposals in the archive).
	if len(followed) != 197 {
		t.Errorf("followed %d proposals, want 197", len(followed))
	}
	// A summary links to proposal 484, which the archive does not hold:
	// recorded, not followed.
	if followed["https://gov.tools/budget_discussion/484"] || !recorded["https://gov.tools/budget_discussion/484"] {
		t.Error("proposal 484 (linked from a summary, not in the archive) must be recorded only")
	}
	if !recorded["https://gov.tools/drep_directory"] {
		t.Errorf("navigation links not recorded: %v", recorded)
	}
}

func TestSnapshotProposalLinksAreRecordedOnly(t *testing.T) {
	const u = "https://gov.tools/budget_discussion/552"
	links, err := Links(u, u, fixture(t, "snapshot-proposal.html"))
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 11 {
		t.Errorf("%d links, want the 11 in the proposal's answers", len(links))
	}
	for _, l := range links {
		if l.Follow != sites.RecordOnly || l.Internal || strings.HasPrefix(l.URL, "mailto:") {
			t.Errorf("link %+v", l)
		}
	}
}

func mustParse(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
