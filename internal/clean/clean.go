// Package clean turns HTML into structured document blocks with goquery
// (T4-2, T4-3). It is site-agnostic: site adapters choose the content root
// and the title, then call Blocks.
package clean

import (
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

// noiseSelector matches elements that are never content: scripts and styles,
// embedded objects, forms, and page chrome (navigation, footers, sidebars).
const noiseSelector = "script, style, noscript, template, iframe, object, embed, svg, canvas, " +
	"form, button, input, select, textarea, nav, footer, aside, " +
	`[role="navigation"], [role="banner"], [role="contentinfo"], [role="complementary"], ` +
	`[aria-hidden="true"], [hidden]`

// adPattern matches class or id tokens commonly used for advertisements.
var adPattern = regexp.MustCompile(`(?i)^(ad|ads|advert|advertisement|adsbygoogle|sponsor|sponsored|promo|banner-ad)$|^ad[-_]|[-_]ad$`)

// blockElements end the current paragraph of loose inline text.
var blockElements = map[string]bool{
	"address": true, "article": true, "blockquote": true, "details": true, "div": true,
	"dl": true, "dd": true, "dt": true, "fieldset": true, "figcaption": true, "figure": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "header": true,
	"hr": true, "li": true, "main": true, "ol": true, "p": true, "pre": true, "section": true,
	"summary": true, "table": true, "ul": true,
}

// Blocks returns the content blocks under root, in document order. root is
// not modified. Noise elements and advertisements are skipped; headings,
// paragraphs, lists, tables, code and quotes become separate blocks.
func Blocks(root *goquery.Selection) []document.Block {
	content := root.Clone()
	content.Find(noiseSelector).Remove()
	content.Find("[class], [id]").FilterFunction(isAd).Remove()

	var c collector
	for _, n := range content.Nodes {
		c.walk(n)
	}
	c.flush()
	return c.blocks
}

func isAd(_ int, s *goquery.Selection) bool {
	tokens := strings.Fields(s.AttrOr("class", "") + " " + s.AttrOr("id", ""))
	for _, t := range tokens {
		if adPattern.MatchString(t) {
			return true
		}
	}
	return false
}

// collector walks the DOM, emitting blocks and gathering loose inline text
// (text directly inside containers such as div) into paragraphs.
type collector struct {
	blocks []document.Block
	inline strings.Builder
}

func (c *collector) walk(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		c.inline.WriteString(n.Data)
		return
	case html.ElementNode:
	default:
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			c.walk(child)
		}
		return
	}

	switch n.Data {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		c.flush()
		c.add(document.Block{Type: document.BlockHeading, Level: int(n.Data[1] - '0'), Text: text(n)})
	case "p":
		c.flush()
		c.add(document.Block{Type: document.BlockParagraph, Text: text(n)})
	case "pre":
		c.flush()
		c.add(document.Block{Type: document.BlockCode, Text: strings.Trim(rawText(n), "\n")})
	case "blockquote":
		c.flush()
		c.add(document.Block{Type: document.BlockQuote, Text: text(n)})
	case "ul", "ol":
		c.flush()
		c.add(list(n))
	case "table":
		c.flush()
		c.add(table(n))
	case "br":
		c.inline.WriteString(" ")
	case "hr", "img":
		c.flush()
	default:
		if blockElements[n.Data] {
			c.flush()
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			c.walk(child)
		}
		if blockElements[n.Data] {
			c.flush()
		}
	}
}

// flush turns pending loose inline text into a paragraph.
func (c *collector) flush() {
	t := collapse(c.inline.String())
	c.inline.Reset()
	if t != "" {
		c.blocks = append(c.blocks, document.Block{Type: document.BlockParagraph, Text: t})
	}
}

// add appends b unless it has no content (empty elements are skipped).
func (c *collector) add(b document.Block) {
	switch b.Type {
	case document.BlockList:
		if len(b.Items) == 0 {
			return
		}
	case document.BlockTable:
		if len(b.Rows) == 0 && len(b.Header) == 0 {
			return
		}
	case document.BlockCode:
		if strings.TrimSpace(b.Text) == "" {
			return
		}
	default:
		if b.Text == "" {
			return
		}
	}
	c.blocks = append(c.blocks, b)
}

// list builds a list block from the direct <li> children of a <ul>/<ol>.
// Nested lists are flattened into their parent item's text.
func list(n *html.Node) document.Block {
	b := document.Block{Type: document.BlockList, Ordered: n.Data == "ol"}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && child.Data == "li" {
			if t := text(child); t != "" {
				b.Items = append(b.Items, t)
			}
		}
	}
	return b
}

// table builds a table block (T4-8): rows and columns of cell text. A first
// row made only of <th> cells becomes the header. Nested tables are flattened
// into their cell's text.
func table(n *html.Node) document.Block {
	b := document.Block{Type: document.BlockTable}
	var rows [][]string
	var headerRow []bool
	for _, tr := range directRows(n) {
		var cells []string
		allHeader := true
		for cell := tr.FirstChild; cell != nil; cell = cell.NextSibling {
			if cell.Type != html.ElementNode || (cell.Data != "td" && cell.Data != "th") {
				continue
			}
			cells = append(cells, text(cell))
			if cell.Data != "th" {
				allHeader = false
			}
		}
		if collapse(strings.Join(cells, " ")) != "" { // skip rows whose cells are all empty
			rows = append(rows, cells)
			headerRow = append(headerRow, allHeader)
		}
	}
	if len(rows) > 0 && headerRow[0] {
		b.Header, rows = rows[0], rows[1:]
	}
	if len(rows) > 0 {
		b.Rows = rows
	}
	return b
}

// directRows returns the <tr> elements of a table, including those inside
// thead/tbody/tfoot, but not rows of nested tables.
func directRows(table *html.Node) []*html.Node {
	var rows []*html.Node
	for child := table.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		switch child.Data {
		case "tr":
			rows = append(rows, child)
		case "thead", "tbody", "tfoot":
			for tr := child.FirstChild; tr != nil; tr = tr.NextSibling {
				if tr.Type == html.ElementNode && tr.Data == "tr" {
					rows = append(rows, tr)
				}
			}
		}
	}
	return rows
}

// text returns the whitespace-collapsed text of n.
func text(n *html.Node) string {
	return collapse(rawText(n))
}

// rawText returns the text of n with whitespace preserved. <br> and the
// boundaries of nested block elements (for example a nested list item)
// become newlines, so their words are never glued together.
func rawText(n *html.Node) string {
	var b strings.Builder
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode:
			b.WriteString(n.Data)
		case n.Type == html.ElementNode && n.Data == "br":
			b.WriteString("\n")
		default:
			separate := n.Type == html.ElementNode && (blockElements[n.Data] || textBoundaries[n.Data])
			if separate {
				b.WriteString("\n")
			}
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				visit(child)
			}
			if separate {
				b.WriteString("\n")
			}
		}
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		visit(child)
	}
	return b.String()
}

// textBoundaries are elements, besides blockElements, whose text must stay
// separate from neighbouring text.
var textBoundaries = map[string]bool{"tr": true, "td": true, "th": true, "caption": true}

// collapse trims s and replaces each run of whitespace with a single space.
func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
