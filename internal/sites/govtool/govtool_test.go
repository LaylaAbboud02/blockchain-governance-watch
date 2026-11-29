package govtool

import (
	"context"
	"flag"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/browser"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	pagefetch "github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

// update rewrites testdata/rendered-*.html from a fresh render of the
// synthetic archive: go test ./internal/sites/govtool -run Rendered -update
var update = flag.Bool("update", false, "rewrite the saved rendered pages")

func TestSiteIsABrowserSiteWithFetchingDisabled(t *testing.T) {
	s := Site()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if s.Method != sites.FetchBrowser || s.FetchEnabled || s.Local || s.Scheme != "https" || s.Host != "gov.tools" {
		t.Errorf("site = %s://%s, method %s, fetch %v, local %v", s.Scheme, s.Host, s.Method, s.FetchEnabled, s.Local)
	}
	if s.Limits != (sites.Limits{MaxPages: 250, MaxDepth: 1}) || s.RateInterval != 2*time.Second {
		t.Errorf("limits %+v, rate %v", s.Limits, s.RateInterval)
	}
	if !s.IsListing(SeedURL) {
		t.Errorf("seed %s is not the list page", SeedURL)
	}
}

func TestClassify(t *testing.T) {
	const o = "https://gov.tools"
	for raw, want := range map[string]struct {
		kind      Kind
		canonical string
	}{
		o + "/budget_discussion":                              {ListPage, o + "/budget_discussion"},
		o + "/budget_discussion/":                             {ListPage, o + "/budget_discussion"},
		o + "/budget_discussion/552":                          {ProposalPage, o + "/budget_discussion/552"},
		o + "/budget_discussion/0552/":                        {ProposalPage, o + "/budget_discussion/552"},
		o + "/budget_discussion/552?sort=newest":              {Other, ""},
		o + "/budget_discussion/0":                            {Other, ""},
		o + "/budget_discussion/abc":                          {Other, ""},
		o + "/budget_discussion/propose":                      {Other, ""},
		o + "/budget_discussion/category/core":                {Other, ""},
		o + "/budget_discussion/category/core/552":            {Other, ""},
		o + "/governance_actions/gov_action1xyz":              {Other, ""},
		o + "/drep_directory":                                 {Other, ""},
		"https://pdf.mainnet.gov.tools/budget_discussion/552": {Other, ""},
		"http://gov.tools/budget_discussion/552":              {Other, ""},
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		kind, canonical := Classify(o, u)
		if kind != want.kind || canonical != want.canonical {
			t.Errorf("Classify(%s) = %v %q, want %v %q", raw, kind, canonical, want.kind, want.canonical)
		}
	}
}

// fixture reads a saved file in testdata.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The saved rendered pages come from the synthetic archive served at this
// origin (TestRenderedSyntheticArchive -update rewrites them).
const fixtureOrigin = "http://127.0.0.1:8080"

// TestInitialHTMLLacksTheContent: the HTML the server sends is the same
// empty shell for every URL; the rendered DOM holds the proposal (SITE-3).
func TestInitialHTMLLacksTheContent(t *testing.T) {
	shell := string(fixture(t, "shell.html"))
	rendered := string(fixture(t, "rendered-proposal.html"))
	for _, s := range []string{"Synthetic budget proposal", "exists only after JavaScript runs", "title-content", "markdown"} {
		if strings.Contains(shell, s) {
			t.Errorf("the initial HTML already holds %q", s)
		}
		if !strings.Contains(rendered, s) {
			t.Errorf("the rendered page lacks %q", s)
		}
	}
	if _, err := Extract(fixtureOrigin+"/budget_discussion/10", []byte(shell)); err == nil {
		t.Error("Extract accepted the unrendered shell")
	}
}

func TestExtractRenderedProposal(t *testing.T) {
	doc, err := Extract(fixtureOrigin+"/budget_discussion/10", fixture(t, "rendered-proposal.html"))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Synthetic budget proposal 1: shared tooling for governance participants" {
		t.Errorf("title = %q", doc.Title)
	}
	f := doc.Fields
	if f["proposal_id"] != 10 || f["proposer"] != "synthetic_proposer_1" || f["category"] != "Research" ||
		f["ada_amount"] != "101000" || f["complete"] != true {
		t.Errorf("fields = %v", f)
	}
	wantSections := []string{"problem-statement", "problem-benefit", "proposal-name", "proposal-description",
		"proposal-milestone", "costing-amount", "cost-breakdown"}
	if got := f["sections"].([]string); !slices.Equal(got, wantSections) {
		t.Errorf("sections = %v, want %v", got, wantSections)
	}
	var headings []string
	text := ""
	for _, b := range doc.Blocks {
		if b.Type == document.BlockHeading {
			headings = append(headings, b.Text)
		}
		text += b.Text + strings.Join(b.Items, " ") + "\n"
	}
	if headings[0] != "Problem Statement" || headings[3] != "Proposal Description" {
		t.Errorf("headings = %v (the rendered labels)", headings)
	}
	for _, s := range []string{"lack shared tooling (proposal 1)", "Better review of treasury withdrawals", "A first release", "Engineering 80%"} {
		if !strings.Contains(text, s) {
			t.Errorf("document lacks %q", s)
		}
	}
	// Contact details and comments are left out.
	for _, s := range []string{"Synthetic Builders", "synthetic_handle", "synthetic_commenter", "must not be extracted", "Read more", "Show less"} {
		if strings.Contains(text, s) {
			t.Errorf("document holds %q", s)
		}
	}
}

// TestExtractWithoutReadMore: a page whose "Read more" was not clicked
// still makes a valid document, marked incomplete.
func TestExtractWithoutReadMore(t *testing.T) {
	doc, err := Extract(fixtureOrigin+"/budget_discussion/10", fixture(t, "rendered-proposal-collapsed.html"))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Fields["complete"] != false || !slices.Equal(doc.Fields["sections"].([]string), []string{"problem-statement"}) {
		t.Errorf("fields = %v", doc.Fields)
	}
}

func TestLinksOfTheRenderedList(t *testing.T) {
	links, err := Links(fixtureOrigin+"/budget_discussion", fixtureOrigin+"/budget_discussion", fixture(t, "rendered-list.html"))
	if err != nil {
		t.Fatal(err)
	}
	var followed []string
	for _, l := range links {
		if l.Follow == sites.Follow {
			followed = append(followed, l.URL)
		}
		if l.Follow == sites.FollowSameDepth {
			t.Errorf("%s followed at the same depth", l.URL)
		}
	}
	// 12 proposals in the saved list; the carousel's clones are dropped.
	if len(followed) != 12 {
		t.Fatalf("followed %d links, want 12: %v", len(followed), followed)
	}
	for i, u := range followed {
		if want := fixtureOrigin + "/budget_discussion/"; !strings.HasPrefix(u, want) {
			t.Errorf("followed %d: %s", i, u)
		}
	}
}

func TestLinksOfAProposalAreRecordedOnly(t *testing.T) {
	links, err := Links(fixtureOrigin+"/budget_discussion/10", fixtureOrigin+"/budget_discussion/10", fixture(t, "rendered-proposal.html"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, l := range links {
		if l.Follow != sites.RecordOnly {
			t.Errorf("%s is followed", l.URL)
		}
		got[l.URL] = l.Internal
	}
	if len(got) != 2 || got[fixtureOrigin+"/roadmap"] != true || got["https://example.org/reference"] != false {
		t.Errorf("links = %v, want the two links of the proposal's own text", got)
	}
}

// chromePath finds a local Chrome; without one the browser test is
// skipped, except in CI.
func chromePath(t *testing.T) string {
	t.Helper()
	var candidates []string
	if runtime.GOOS == "darwin" {
		candidates = append(candidates, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "headless-shell"} {
		if p, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, p)
		}
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if os.Getenv("CI") != "" {
		t.Fatal("no Chrome or Chromium found; browser tests must run in CI")
	}
	t.Skip("no Chrome or Chromium found")
	return ""
}

// localSite is the production Site B definition on a local server.
func localSite(t *testing.T, serverURL string) sites.Site {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	s := Site()
	s.Name, s.Scheme, s.Host = "govtool-practice", u.Scheme, u.Host
	s.FetchEnabled, s.Local, s.RateInterval = true, true, time.Millisecond
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestRenderedSyntheticArchive renders the synthetic archive in a local
// headless Chrome with the production Site B definition (local origin): the
// list page leads to the proposals, "Read more" is clicked, and the rendered
// DOM, absent from the initial HTML, is extracted. With -update it rewrites
// the saved rendered pages, with the server's origin replaced by
// fixtureOrigin.
func TestRenderedSyntheticArchive(t *testing.T) {
	srv := httptest.NewServer(SyntheticArchive{Proposals: 12}.Handler())
	defer srv.Close()
	httpF, err := pagefetch.New(pagefetch.Options{Timeout: 5 * time.Second, MaxBytes: 1 << 20, Contact: "test@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	bf, err := browser.New(browser.Options{HTTP: httpF, ExecPath: chromePath(t), MaxBytes: 1 << 20, RenderTimeout: 15 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer bf.Close()
	site := localSite(t, srv.URL)
	render := func(path string, s sites.Site) *pagefetch.Result {
		t.Helper()
		res, err := bf.FetchWith(context.Background(), s, srv.URL+path, pagefetch.FetchOptions{})
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return res
	}

	list := render("/budget_discussion", site)
	links, err := Links(list.RequestedURL, list.FinalURL, list.Body)
	if err != nil {
		t.Fatal(err)
	}
	followed := 0
	for _, l := range links {
		if l.Follow == sites.Follow {
			followed++
		}
	}
	if followed != 12 {
		t.Fatalf("the rendered list leads to %d proposals, want 12", followed)
	}

	page := render("/budget_discussion/10", site)
	if string(page.InitialBody) != string(shellHTML) || strings.Contains(string(page.InitialBody), "Synthetic budget proposal") {
		t.Fatalf("initial body = %q, want the empty shell", page.InitialBody)
	}
	doc, err := Extract(page.RequestedURL, page.Body)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Fields["complete"] != true || doc.Fields["proposal_id"] != 10 {
		t.Errorf("fields = %v; want the expanded proposal 10", doc.Fields)
	}

	collapsedSite := site
	collapsedSite.RenderClick, collapsedSite.RenderClickWait = "", ""
	collapsed := render("/budget_discussion/10", collapsedSite)

	if *update {
		for name, body := range map[string][]byte{
			"rendered-list.html":               list.Body,
			"rendered-proposal.html":           page.Body,
			"rendered-proposal-collapsed.html": collapsed.Body,
		} {
			out := strings.ReplaceAll(string(body), srv.URL, fixtureOrigin)
			if err := os.WriteFile("testdata/"+name, []byte(out), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}
