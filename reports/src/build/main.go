//go:build ignore

// Build prints reports/src/report.html (the combined cover and Part II of the
// final report) to a PDF with the locally installed Chrome through chromedp,
// and writes the bookmarks and contents links for merge.py. Every section.page
// is one A4 page; the build fails if a page's content overflows or Carlito is
// not installed. Run from the repository root:
//
//	go run ./reports/src/build/main.go -out DIR
package main

import (
	"context"
	"encoding/binary"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
)

// firstPart2Page is the printed number of the first Part II page: the Phase 1
// pages 2-16 follow the cover unchanged.
const firstPart2Page = 17

func main() {
	out := flag.String("out", "", "output directory (outside reports/src)")
	flag.Parse()
	if err := run(*out); err != nil {
		fmt.Fprintln(os.Stderr, "build:", err)
		os.Exit(1)
	}
}

func readCSV(path string) ([]map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var out []map[string]string
	for _, r := range rows[1:] {
		m := map[string]string{}
		for i, h := range rows[0] {
			m[h] = r[i]
		}
		out = append(out, m)
	}
	return out, nil
}

// questionTable builds Appendix G from the frozen questions and the sanitized
// grades in the repository.
func questionTable() (string, error) {
	b, err := os.ReadFile("eval/questions.json")
	if err != nil {
		return "", err
	}
	var set struct {
		Questions []struct{ ID, Category string }
	}
	if err := json.Unmarshal(b, &set); err != nil {
		return "", err
	}
	grades := map[string]string{}
	for _, src := range []struct{ file, prefix string }{{"eval/results/m3/grades.csv", ""}, {"eval/results/m1/grades-B.csv", "first-"}} {
		rows, err := readCSV(src.file)
		if err != nil {
			return "", err
		}
		for _, r := range rows {
			grades[src.prefix+r["mode"]+r["id"]] = r["grade"]
		}
	}
	if len(set.Questions) != 30 {
		return "", fmt.Errorf("expected 30 questions, got %d", len(set.Questions))
	}
	var s strings.Builder
	s.WriteString(`<table class="num compact"><tr><th>Question</th><th>Category</th><th>RAG</th><th>GraphRAG</th><th>First run</th></tr>`)
	for _, q := range set.Questions {
		r, g, m := grades["rag"+q.ID], grades["graph"+q.ID], grades["first-rag"+q.ID]
		if r == "" || g == "" || m == "" {
			return "", fmt.Errorf("missing grade for %s", q.ID)
		}
		fmt.Fprintf(&s, "<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>", q.ID, strings.ReplaceAll(q.Category, "_", " "), r, g, m)
	}
	s.WriteString("</table>")
	return s.String(), nil
}

// carlitoTTC is where the font is installed (override with CARLITO_TTC). No
// font binary is committed.
const carlitoTTC = "/System/Library/PrivateFrameworks/FontServices.framework/Versions/A/Resources/Fonts/ApplicationSupport/Carlito.ttc"

// fontFaces writes each face of the Carlito collection as its own TrueType
// file in dir (headless Chrome cannot load the system collection by name) and
// returns their @font-face rules.
func fontFaces(dir string) (string, error) {
	path := os.Getenv("CARLITO_TTC")
	if path == "" {
		path = carlitoTTC
	}
	ttc, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("Carlito is not installed: %w", err)
	}
	if len(ttc) < 12 || string(ttc[:4]) != "ttcf" {
		return "", fmt.Errorf("%s is not a font collection", path)
	}
	be := binary.BigEndian
	// Faces of this collection in order: regular, italic, bold italic, bold.
	styles := []string{"font-weight:400", "font-weight:400;font-style:italic", "font-weight:700;font-style:italic", "font-weight:700"}
	if n := int(be.Uint32(ttc[8:])); n != len(styles) {
		return "", fmt.Errorf("%s has %d faces, expected %d", path, n, len(styles))
	}
	var css strings.Builder
	for i, style := range styles {
		off := int(be.Uint32(ttc[12+4*i:]))
		tables := int(be.Uint16(ttc[off+4:]))
		header := append([]byte(nil), ttc[off:off+12+16*tables]...)
		var data []byte
		for t := 0; t < tables; t++ {
			rec := header[12+16*t:]
			start, length := int(be.Uint32(rec[8:])), int(be.Uint32(rec[12:]))
			be.PutUint32(rec[8:], uint32(len(header)+len(data)))
			data = append(data, ttc[start:start+length]...)
			for len(data)%4 != 0 {
				data = append(data, 0)
			}
		}
		file := filepath.Join(dir, fmt.Sprintf("carlito-%d.ttf", i))
		if err := os.WriteFile(file, append(header, data...), 0o644); err != nil {
			return "", err
		}
		fmt.Fprintf(&css, "@font-face{font-family:ReportCarlito;%s;src:url(%q)}", style, (&url.URL{Scheme: "file", Path: file}).String())
	}
	return css.String(), nil
}

// layout numbers the pages, adds running headers and the Part II contents,
// and reports problems, bookmarks and contents links.
const layout = `(first => {
  const pages = [...document.querySelectorAll('section.page')];
  const num = i => i === 0 ? 1 : first + i - 1;
  const bms = [];
  pages.forEach((p, i) => {
    p.querySelectorAll('[data-bm]').forEach(h => bms.push({title: h.dataset.bm, index: i, page: num(i), sub: h.tagName === 'H2'}));
    const head = document.createElement('div');
    head.className = 'run-head';
    head.textContent = 'Blockchain governance watch - ' + (i === 0 ? '' : 'phase 2 ') + 'technical report - Layla Abboud';
    const folio = document.createElement('div');
    folio.className = 'folio';
    folio.textContent = num(i);
    p.append(head, folio);
  });
  const toc = document.querySelector('[data-toc-part2]');
  bms.filter(b => !b.sub).forEach(b => {
    const d = document.createElement('div');
    d.className = 'e';
    d.dataset.page = b.page;
    const a = document.createElement('span');
    a.textContent = b.title.replace(/^Appendix /, '');
    const n = document.createElement('span');
    n.textContent = b.page;
    d.append(a, document.createElement('i'), n);
    toc.append(d);
  });
  const problems = [];
  pages.forEach((p, i) => {
    const body = p.querySelector('.body');
    const bottom = body.getBoundingClientRect().bottom;
    const low = Math.max(...[...body.children].map(c => c.getBoundingClientRect().bottom));
    if (low > bottom + 0.5) problems.push('page ' + num(i) + ' overflows by ' + Math.round(low - bottom) + 'px');
  });
  const fill = pages.map((p, i) => {
    const r = p.querySelector('.body').getBoundingClientRect();
    const low = Math.max(...[...p.querySelector('.body').children].map(c => c.getBoundingClientRect().bottom));
    return num(i) + ':' + Math.round(100 * (low - r.top) / r.height);
  });
  const faces = [...document.fonts].filter(f => f.family.includes('ReportCarlito'));
  if (faces.some(f => f.status === 'error') || faces.filter(f => f.status === 'loaded').length < 2) problems.push('the local Carlito did not load: ' + faces.map(f => f.weight + ' ' + f.status).join(', '));
  const origin = pages[0].getBoundingClientRect();
  const links = [...document.querySelectorAll('.toc .e')].map(e => {
    const r = e.getBoundingClientRect();
    return {page: Number(e.dataset.page), x0: (r.left - origin.left) / origin.width, x1: (r.right - origin.left) / origin.width,
      y0: (r.top - origin.top) / origin.height, y1: (r.bottom - origin.top) / origin.height};
  });
  return {pages: pages.length, bookmarks: bms, links, problems, fill};
})`

type layoutResult struct {
	Pages     int      `json:"pages"`
	Bookmarks []any    `json:"bookmarks"`
	Links     []any    `json:"links"`
	Problems  []string `json:"problems"`
	Fill      []string `json:"fill"`
}

func run(out string) error {
	if out == "" {
		return fmt.Errorf("-out is required")
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	src, err := filepath.Abs("reports/src")
	if err != nil {
		return err
	}
	html, err := os.ReadFile(filepath.Join(src, "report.html"))
	if err != nil {
		return err
	}
	table, err := questionTable()
	if err != nil {
		return err
	}
	page := strings.Replace(string(html), "<!-- QUESTION-TABLE -->", table, 1)
	absOut, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	faces, err := fontFaces(absOut)
	if err != nil {
		return err
	}
	base := (&url.URL{Scheme: "file", Path: src + "/"}).String()
	page = strings.Replace(page, "<head>", `<head><base href="`+base+`"><style>`+faces+`</style>`, 1)
	tmp, err := filepath.Abs(filepath.Join(out, "report.build.html"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmp, []byte(page), 0o644); err != nil {
		return err
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"),
		chromedp.ProxyServer("http://no-network.invalid:9"),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	defer cancelCtx()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	if err := chromedp.Do(ctx,
		chromedp.Navigate((&url.URL{Scheme: "file", Path: tmp}).String()),
		chromedp.WaitVisible(chromedp.CSS("section.page")),
	); err != nil {
		return err
	}
	time.Sleep(time.Second) // fonts and images
	res, err := chromedp.Run(ctx, chromedp.Evaluate[layoutResult](fmt.Sprintf("%s(%d)", layout, firstPart2Page)))
	if err != nil {
		return err
	}
	fmt.Println("pages:", res.Pages, "fill %:", strings.Join(res.Fill, " "))
	if len(res.Problems) > 0 {
		return fmt.Errorf("%s", strings.Join(res.Problems, "; "))
	}
	pdf, err := chromedp.Run(ctx, chromedp.PrintToPDF(
		chromedp.PDFPaper(chromedp.PaperA4), chromedp.PDFMargin(0), chromedp.PDFPrintBackground()))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "part2.pdf"), pdf, 0o644); err != nil {
		return err
	}
	meta, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "layout.json"), meta, 0o644)
}
