package govtool

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/clean"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

// section is one answer of a proposal: the data-testid of its rendered
// Markdown (a div.markdown) and the label GovTool shows above it, used when
// the rendered label is missing.
type section struct {
	testID string
	label  string
}

// sections are the proposal's answers that are extracted, in page order
// (GovTool v3.0.0, SingleBudgetDiscussion). The proposal-ownership answers
// (company or group details, social handles, the public champion) are left
// out on purpose: they are contact details, not proposal content. Comments
// (data-testid comment-<id>-content) are never read.
var sections = []section{
	{"problem-statement", "Problem Statement"},
	{"problem-benefit", "Proposal Benefit"},
	{"product-roadmap", "Product Roadmap alignment"},
	{"explain-roadmap-content", "How the proposal supports the Product Roadmap"},
	{"budget-discussion-type", "Budget category"},
	{"align-proposal-committees", "Intersect committee alignment"},
	{"evidence", "Evidence of community endorsement"},
	{"proposal-name", "Proposal name"},
	{"proposal-description", "Proposal Description"},
	{"proposal-key-dependencies", "Key dependencies"},
	{"proposal-maintain-and-support", "Maintenance and support"},
	{"proposal-milestone", "Key deliverables and definition of done"},
	{"proposal-resources-&-duration-estimates", "Resourcing and duration estimates"},
	{"project-experience", "Experience"},
	{"proposal-contracting", "Contracting"},
	{"other-contract-description", "Other contracting"},
	{"costing-amount", "ADA Amount"},
	{"costing-conversion-rate", "USD to ADA Conversion Rate"},
	{"costing-preferred-currency", "Preferred currency"},
	{"costing-preferred-currency-amount", "Amount in preferred currency"},
	{"cost-breakdown", "Cost breakdown"},
	{"include-as-auditor", "Intersect as administrator"},
	{"intersect-admin-further-text", "Administration and auditing"},
}

// expandedSection is shown only after "Read more": its presence says the
// whole proposal was rendered.
const expandedSection = "proposal-description"

func sectionSelector(testID string) string {
	return `.markdown[data-testid="` + testID + `"]`
}

// proposalSections returns the rendered Markdown of every extracted answer.
func proposalSections(doc *goquery.Document) *goquery.Selection {
	var nodes []*html.Node
	for _, s := range sections {
		nodes = append(nodes, doc.Find(sectionSelector(s.testID)).First().Nodes...)
	}
	return doc.FindNodes(nodes...)
}

// Extract turns a rendered proposal page into a validated document: the
// proposal's name as title; for each answer a level-2 heading with its label
// followed by its cleaned content; and the proposal's fields. A page that is
// not a proposal, or whose proposal was not rendered (no title or no problem
// statement), is rejected.
func Extract(pageURL string, body []byte) (document.Document, error) {
	u, err := url.Parse(pageURL)
	if err != nil {
		return document.Document{}, fmt.Errorf("govtool: parsing URL: %w", err)
	}
	kind, canonical := Classify(origin(u), u)
	if kind != ProposalPage {
		return document.Document{}, fmt.Errorf("govtool: %q is not a proposal page", pageURL)
	}
	id, _ := strconv.Atoi(canonical[strings.LastIndex(canonical, "/")+1:])

	page, err := parseHTML(body)
	if err != nil {
		return document.Document{}, err
	}
	title := collapse(page.Find(`[data-testid="title-content"]`).First().Text())
	if title == "" {
		return document.Document{}, errors.New("govtool: no proposal title (the page was not rendered)")
	}

	var blocks []document.Block
	var found []string
	for _, s := range sections {
		md := page.Find(sectionSelector(s.testID)).First()
		if md.Length() == 0 {
			continue
		}
		content := withoutSeparators(clean.Blocks(md))
		if len(content) == 0 {
			continue
		}
		label := collapse(md.Prev().Text())
		if label == "" {
			label = s.label
		}
		blocks = append(blocks, document.Block{Type: document.BlockHeading, Level: 2, Text: label})
		blocks = append(blocks, content...)
		found = append(found, s.testID)
	}
	if len(found) == 0 || found[0] != "problem-statement" {
		return document.Document{}, errors.New("govtool: no problem statement found")
	}

	doc := document.Document{
		Title:  title,
		Blocks: blocks,
		Fields: map[string]any{
			"proposal_id": id,
			"archive":     "2025 budget proposals",
			"proposer":    proposer(page),
			"category":    collapse(page.Find(`[data-testid="budget-discussion-type"]`).Not(".markdown").First().Text()),
			"ada_amount":  collapse(page.Find(sectionSelector("costing-amount")).First().Text()),
			"sections":    found,
			// Whether "Read more" revealed the whole proposal.
			"complete": contains(found, expandedSection),
		},
	}
	if err := doc.Validate(); err != nil {
		return document.Document{}, fmt.Errorf("govtool: invalid document: %w", err)
	}
	return doc, nil
}

// proposer returns the proposer's GovTool display name, shown as "@name"
// under the title; names only, no profile data (D-34).
func proposer(page *goquery.Document) string {
	name := ""
	page.Find("h5").EachWithBreak(func(_ int, h *goquery.Selection) bool {
		if n, ok := strings.CutPrefix(collapse(h.Text()), "@"); ok && n != "" {
			name = n
			return false
		}
		return true
	})
	return name
}

// withoutSeparators drops paragraphs that are only dashes, used as visual
// separators in proposal texts ("–" lines in the saved proposal page).
func withoutSeparators(blocks []document.Block) []document.Block {
	out := blocks[:0]
	for _, b := range blocks {
		if b.Type == document.BlockParagraph && strings.Trim(b.Text, "-–—_*· ") == "" {
			continue
		}
		out = append(out, b)
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }
