package bitcointalk

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"
)

// SyntheticRobotsTxt is the robots.txt the synthetic forum serves. It is
// written for the tests, NOT the real site's file, which is fetched and
// enforced at crawl time (and must be reviewed before any live crawl).
const SyntheticRobotsTxt = "User-agent: *\nDisallow: /index.php?action=search\n"

// SyntheticForum serves a synthetic, paginated copy of board 6 for local
// tests and practice runs: Topics topics, PerPage per board listing page,
// each topic page with three posts. Its markup follows the same assumed SMF
// structure as testdata/ (poster details, signatures, quotes, code boxes,
// navigation, child boards, sorting links, profiles, advertisements), with
// links on the server's own origin. No content is copied from the real site.
type SyntheticForum struct {
	Topics  int
	PerPage int
}

// FirstTopicID is the ID of the synthetic forum's first topic.
const FirstTopicID = 5000

// TopicURL returns the canonical URL of synthetic topic i (0-based) on origin.
func TopicURL(origin string, i int) string {
	return fmt.Sprintf("%s/index.php?topic=%d.0", origin, FirstTopicID+i)
}

// Pages is the number of board listing pages.
func (f SyntheticForum) Pages() int { return (f.Topics + f.PerPage - 1) / f.PerPage }

// Handler serves the forum: /robots.txt, board 6 listing pages and the first
// page of each topic. Anything else is 404, so a crawl that leaves its scope
// is visible in the server's requests.
func (f SyntheticForum) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(SyntheticRobotsTxt))
			return
		}
		origin := "http://" + r.Host
		requested, err := url.Parse(origin + r.URL.RequestURI())
		if err != nil {
			http.NotFound(w, r)
			return
		}
		kind, canonical := Classify(origin, requested)
		if canonical != requested.String() {
			http.NotFound(w, r) // only canonical URLs exist here
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=ISO-8859-1")
		switch kind {
		case BoardPage:
			offset := 0
			_, _ = fmt.Sscanf(r.URL.RawQuery, "board=6.%d", &offset)
			if offset%f.PerPage != 0 || offset >= f.Topics {
				http.NotFound(w, r)
				return
			}
			err = boardTemplate.Execute(w, f.board(origin, offset/f.PerPage))
		case TopicPage:
			i := topicIDOf(requested) - FirstTopicID
			if i < 0 || i >= f.Topics {
				http.NotFound(w, r)
				return
			}
			err = topicTemplate.Execute(w, topicData(origin, i))
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
}

type pageLink struct {
	Number int
	URL    string
}

type topicRow struct {
	ID, Index        int
	URL, Page2, Last string
	Subject, Starter string
}

type boardData struct {
	Origin     string
	Current    int
	Prev, Next *pageLink
	Links      []pageLink
	Topics     []topicRow
}

// pageWindow is how many following pages a listing page links to, as on the
// real board (saved pages, 2026-11-29: page 1 links pages 2-51 and the last
// page; page 2 links pages 1, 3-52 and the last page).
const pageWindow = 50

// board builds listing page k (0-based). Its page index links the previous
// page, the first page, the next pageWindow pages and the last page, like the
// real forum's.
func (f SyntheticForum) board(origin string, k int) boardData {
	d := boardData{Origin: origin, Current: k + 1}
	last := f.Pages() - 1
	link := func(p int) pageLink {
		return pageLink{p + 1, fmt.Sprintf("%s/index.php?board=6.%d", origin, p*f.PerPage)}
	}
	if k > 0 {
		d.Prev = &pageLink{URL: link(k - 1).URL}
	}
	if k < last {
		d.Next = &pageLink{URL: link(k + 1).URL}
	}
	for p := range f.Pages() {
		if p != k && (p == 0 || p == last || (p >= k-1 && p <= k+pageWindow)) {
			d.Links = append(d.Links, link(p))
		}
	}
	for i := k * f.PerPage; i < (k+1)*f.PerPage && i < f.Topics; i++ {
		id := FirstTopicID + i
		d.Topics = append(d.Topics, topicRow{
			ID: id, Index: i, URL: TopicURL(origin, i),
			Page2:   fmt.Sprintf("%s/index.php?topic=%d.20", origin, id),
			Last:    fmt.Sprintf("%s/index.php?topic=%d.msg%d#new", origin, id, id*10+2),
			Subject: fmt.Sprintf("Synthetic topic %d about block propagation", i),
			Starter: fmt.Sprintf("dev%d", i%17),
		})
	}
	return d
}

type topicPost struct {
	Author, Date, Subject, MsgURL string
	Quote, Code                   bool
	Text                          string
}

type topicPageData struct {
	Origin, Subject string
	ID              int
	MorePages       bool // the topic has a second page (every third topic)
	Posts           []topicPost
}

func topicData(origin string, i int) topicPageData {
	id := FirstTopicID + i
	subject := fmt.Sprintf("Synthetic topic %d about block propagation", i)
	d := topicPageData{Origin: origin, Subject: subject, ID: id, MorePages: i%3 == 0}
	for k := range 3 {
		re := ""
		if k > 0 {
			re = "Re: "
		}
		d.Posts = append(d.Posts, topicPost{
			Author:  fmt.Sprintf("dev%d", (i+k)%17),
			Date:    fmt.Sprintf("March %02d, 2015, 0%d:15:00 PM", 1+i%28, k+1),
			Subject: re + subject,
			MsgURL:  fmt.Sprintf("%s/index.php?topic=%d.msg%d#msg%d", origin, id, id*10+k, id*10+k),
			Quote:   k == 1,
			Code:    k == 2,
			Text:    fmt.Sprintf("Synthetic post %d of topic %d: notes on relay latency and compact blocks.", k+1, i),
		})
	}
	return d
}

var boardTemplate = template.Must(template.New("board").Parse(`<!DOCTYPE html>
<html><head><meta http-equiv="Content-Type" content="text/html; charset=ISO-8859-1" />
<title>Development &amp; Technical Discussion</title></head>
<body>
<div id="header"><a href="{{.Origin}}/index.php">Bitcoin Forum</a>
<a href="{{.Origin}}/index.php?action=login">Login</a> <a href="{{.Origin}}/index.php?action=register">Register</a>
<a href="{{.Origin}}/index.php?action=search">Search</a></div>
<div class="nav"><b><a class="nav" href="{{.Origin}}/index.php">Bitcoin Forum</a></b> &gt;
<b><a class="nav" href="{{.Origin}}/index.php#c1">Bitcoin</a></b> &gt;
<b><a class="nav" href="{{.Origin}}/index.php?board=6.0">Development &amp; Technical Discussion</a></b></div>
<div class="ad"><a href="https://ads.example.test/banner">Advertise here</a></div>
<table class="bordercolor"><tr><td class="catbg">Child Boards</td></tr>
<tr><td class="windowbg2"><b><a href="{{.Origin}}/index.php?board=12.0">Project Development</a></b></td></tr></table>
<table><tr><td class="middletext" id="toppages">Pages: {{with .Prev}}<span class="prevnext"><a class="navPages" href="{{.URL}}">&#171;</a> </span>{{end}}{{range .Links}}<a class="navPages" href="{{.URL}}">{{.Number}}</a> {{end}}[<b>{{.Current}}</b>]{{with .Next}} <span class="prevnext"><a class="navPages" href="{{.URL}}">&#187;</a></span>{{end}}</td></tr></table>
<table class="bordercolor">
<tr><td class="catbg3"><a href="{{.Origin}}/index.php?board=6.0;sort=subject">Subject</a></td>
<td class="catbg3"><a href="{{.Origin}}/index.php?board=6.0;sort=starter">Started by</a></td></tr>
{{range .Topics}}<tr>
<td class="windowbg" width="42%"><span id="msg_{{.ID}}0"><a href="{{.URL}}">{{.Subject}}</a></span>
<small id="pages{{.ID}}">&#171; <a class="navPages" href="{{.URL}}">1</a> <a class="navPages" href="{{.Page2}}">2</a> &#187;</small></td>
<td class="windowbg2"><a href="{{$.Origin}}/index.php?action=profile;u={{.Index}}" title="View the profile of {{.Starter}}">{{.Starter}}</a></td>
<td class="windowbg">2</td><td class="windowbg">{{.Index}}</td>
<td class="windowbg2"><span class="smalltext"><a href="{{.Last}}">Last post</a></span></td>
</tr>
{{end}}</table>
</body></html>
`))

var topicTemplate = template.Must(template.New("topic").Parse(`<!DOCTYPE html>
<html><head><meta http-equiv="Content-Type" content="text/html; charset=ISO-8859-1" />
<title>{{.Subject}}</title></head>
<body>
<div id="header"><a href="{{.Origin}}/index.php?action=login">Login</a> <a href="{{.Origin}}/index.php?action=search">Search</a></div>
<div class="nav"><b><a class="nav" href="{{.Origin}}/index.php">Bitcoin Forum</a></b> &gt;
<b><a class="nav" href="{{.Origin}}/index.php#c1">Bitcoin</a></b> &gt;
<b><a class="nav" href="{{.Origin}}/index.php?board=6.0">Development &amp; Technical Discussion</a></b> &gt;
<b><a class="nav" href="{{.Origin}}/index.php?topic={{.ID}}.0">{{.Subject}}</a></b></div>
<div class="ad"><a href="https://ads.example.test/banner">Advertise here</a></div>
<table><tr><td class="middletext">Pages: [<b>1</b>]{{if .MorePages}} <a class="navPages" href="{{.Origin}}/index.php?topic={{.ID}}.20">2</a>{{end}}</td></tr></table>
<form action="{{.Origin}}/index.php?action=quickmod2;topic={{.ID}}.0" method="post" name="quickModForm" id="quickModForm">
<table class="bordercolor">
{{range .Posts}}<tr><td class="windowbg"><table width="100%"><tr>
<td class="poster_info" valign="top"><b><a href="{{$.Origin}}/index.php?action=profile;u=7" title="View the profile of {{.Author}}">{{.Author}}</a></b>
<div class="smalltext">Legendary<br>Activity: 1000<br>Merit: 42<br><img src="{{$.Origin}}/avatar.png" alt="avatar"><br>
<a href="{{$.Origin}}/index.php?action=profile;u=7">View Profile</a></div></td>
<td class="td_headerandpost" valign="top">
<table width="100%"><tr><td valign="middle">
<div class="subject"><a href="{{.MsgURL}}">{{.Subject}}</a></div>
<div class="smalltext">{{.Date}}</div></td>
<td class="td_buttons"><a href="{{$.Origin}}/index.php?action=post;quote=1">Quote</a></td></tr></table>
<hr>
<div class="post">{{.Text}}<br><br>Second line of the post.{{if .Quote}}
<div class="quoteheader"><a href="{{$.Origin}}/index.php?topic={{$.ID}}.msg1#msg1">Quote from: dev1 on March 01, 2015</a></div>
<div class="quote">Quoted text from an earlier post.</div>{{end}}{{if .Code}}
<div class="codeheader">Code:</div><div class="code">getblocktemplate<br>submitblock</div>{{end}}</div>
<hr><div class="signature">Signature of {{.Author}}: buy my synthetic coin</div>
</td></tr></table></td></tr>
{{end}}</table></form>
<div id="footerarea"><a href="{{.Origin}}/index.php?action=help">Help</a></div>
</body></html>
`))
