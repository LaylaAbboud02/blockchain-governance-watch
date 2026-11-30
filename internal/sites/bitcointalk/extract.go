package bitcointalk

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html/atom"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/clean"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

// Selectors of a topic page (assumed SMF 1.1 markup, see the package doc).
const (
	// postCellSelector is the cell that holds one post's header and body;
	// the poster's name is in the td.poster_info cell of the same row.
	postCellSelector = "td.td_headerandpost"
	// postSelector is a post's body, without its header, poster details
	// or signature.
	postSelector = postCellSelector + " div.post"
	// breadcrumbSelector are the links of the navigation tree; the last
	// board link is the topic's board.
	breadcrumbSelector = "div.nav a"
)

// post is one post of a topic page.
type post struct {
	author string
	date   string
	body   *goquery.Selection
}

// Extract turns the first page of a board 6 topic into a validated document:
// the topic subject as title; a heading with the author and date of each
// post followed by the post's cleaned content; and the topic's fields. Poster
// details (rank, activity, merit, avatar), signatures, buttons, navigation
// and advertisements are left out. A topic of any other board is rejected.
func Extract(pageURL string, body []byte) (document.Document, error) {
	u, err := url.Parse(pageURL)
	if err != nil {
		return document.Document{}, fmt.Errorf("bitcointalk: parsing URL: %w", err)
	}
	kind, _ := Classify(origin(u), u)
	if kind != TopicPage {
		return document.Document{}, fmt.Errorf("bitcointalk: %q is not the first page of a topic", pageURL)
	}
	topicID := topicIDOf(u)

	page, err := parseHTML(body)
	if err != nil {
		return document.Document{}, err
	}

	boardID, boardName, ok := topicBoard(page, origin(u))
	switch {
	case !ok:
		return document.Document{}, errors.New("bitcointalk: the navigation tree names no board")
	case boardID != BoardID:
		return document.Document{}, fmt.Errorf("bitcointalk: topic %d belongs to board %d, not board %d", topicID, boardID, BoardID)
	}

	posts, subject := topicPosts(page)
	if len(posts) == 0 {
		return document.Document{}, errors.New("bitcointalk: no posts found")
	}
	if posts[0].author == "" {
		return document.Document{}, errors.New("bitcointalk: the first post has no author")
	}

	var blocks []document.Block
	authors := make([]string, 0, len(posts))
	dates := make([]string, 0, len(posts))
	for i, p := range posts {
		heading := fmt.Sprintf("Post %d by %s", i+1, nonEmpty(p.author, "unknown"))
		if p.date != "" {
			heading += ", " + p.date
		}
		blocks = append(blocks, document.Block{Type: document.BlockHeading, Level: 2, Text: heading})
		blocks = append(blocks, clean.Blocks(postContent(p.body))...)
		authors = append(authors, p.author)
		dates = append(dates, p.date)
	}

	// Only this first page is stored: say how many pages the topic has, so
	// a document is never mistaken for the complete thread.
	pages := topicPages(page)

	doc := document.Document{
		Title:  strings.TrimSpace(strings.TrimPrefix(subject, "Re:")),
		Blocks: blocks,
		Fields: map[string]any{
			"topic_id":     topicID,
			"board":        boardID,
			"board_name":   boardName,
			"author":       posts[0].author,
			"posted":       posts[0].date,
			"page_offset":  0,
			"posts":        len(posts),
			"post_authors": authors,
			"post_dates":   dates,
			// Number of pages in the topic's page index; only page 1 is read.
			"topic_pages":     pages,
			"thread_complete": pages == 1,
		},
	}
	if err := doc.Validate(); err != nil {
		return document.Document{}, fmt.Errorf("bitcointalk: invalid document: %w", err)
	}
	return doc, nil
}

// topicPages returns the number of pages in a topic's page index ("Pages:
// [1] 2 3"): the highest page number shown, at least 1.
func topicPages(page *goquery.Document) int {
	most := 1
	page.Find("td.middletext").Each(func(_ int, td *goquery.Selection) {
		if !strings.HasPrefix(strings.TrimSpace(td.Text()), "Pages:") {
			return
		}
		td.Find("a.navPages, b").Each(func(_ int, s *goquery.Selection) {
			if n, ok := number(strings.TrimSpace(s.Text())); ok && n > most {
				most = n
			}
		})
	})
	return most
}

// topicIDOf returns the topic ID of a URL Classify accepted as a TopicPage.
func topicIDOf(u *url.URL) int {
	for _, p := range queryParams(u.RawQuery) {
		if v, ok := strings.CutPrefix(p, "topic="); ok {
			id, _, _ := strings.Cut(v, ".")
			n, _ := number(id)
			return n
		}
	}
	return 0
}

// topicBoard returns the last board linked in the navigation tree.
func topicBoard(page *goquery.Document, pageOrigin string) (int, string, bool) {
	id, name, found := 0, "", false
	page.Find(breadcrumbSelector).Each(func(_ int, a *goquery.Selection) {
		u, err := url.Parse(strings.TrimSpace(a.AttrOr("href", "")))
		if err != nil {
			return
		}
		if !u.IsAbs() {
			base, _ := url.Parse(pageOrigin + "/")
			u = base.ResolveReference(u)
		}
		if origin(u) != pageOrigin || u.Path != "/index.php" {
			return
		}
		for _, p := range queryParams(u.RawQuery) {
			if v, ok := strings.CutPrefix(p, "board="); ok {
				b, _, _ := strings.Cut(v, ".")
				if n, ok := number(b); ok {
					id, name, found = n, strings.Join(strings.Fields(a.Text()), " "), true
				}
			}
		}
	})
	return id, name, found
}

// topicPosts returns the posts in page order and the first post's subject.
func topicPosts(page *goquery.Document) ([]post, string) {
	var posts []post
	subject := ""
	page.Find(postCellSelector).Each(func(_ int, cell *goquery.Selection) {
		body := cell.Find("div.post").First()
		if body.Length() == 0 {
			return
		}
		info := cell.Closest("tr").ChildrenFiltered("td.poster_info").First()
		p := post{
			author: collapse(info.Find("b").First().Text()),
			date:   postDate(cell.Find("div.subject + div.smalltext").First()),
			body:   body,
		}
		if len(posts) == 0 {
			subject = collapse(cell.Find("div.subject").First().Text())
		}
		posts = append(posts, p)
	})
	return posts, subject
}

// postDate returns a post's original posting date from its date line. For
// an edited post the forum adds the edit note in the same line
// (<span class="edited" title="Last edit: …">DATE</span><span
// class="editplain"><br />Last edit: … by …</span>); the note is removed so
// only the original date remains.
func postDate(line *goquery.Selection) string {
	c := line.Clone()
	c.Find(".editplain").Remove()
	return collapse(c.Text())
}

// postContent returns a cleaned copy of a post body for clean.Blocks: forum
// quotes become blockquotes and code boxes preformatted text; quote and code
// labels, smileys and any signature are removed.
func postContent(body *goquery.Selection) *goquery.Selection {
	c := body.Clone()
	c.Find("div.signature, div.codeheader, img").Remove()
	c.Find("div.quote").Each(func(_ int, s *goquery.Selection) { rename(s, atom.Blockquote) })
	c.Find("div.code").Each(func(_ int, s *goquery.Selection) { rename(s, atom.Pre) })
	return c
}

// rename changes the element's tag, keeping its children.
func rename(s *goquery.Selection, a atom.Atom) {
	for _, n := range s.Nodes {
		n.DataAtom, n.Data = a, a.String()
	}
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

func nonEmpty(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
