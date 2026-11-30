//go:build ignore

// Summarize reads the run-*.json files written by scripts/bench/run.sh and
// writes, into the same directory:
//
//   - runs.csv: one row per run;
//
//   - summary.csv: per worker count, the median completion time, pages per
//     minute and speedup relative to one worker container (BEN-2);
//
//   - chart.svg: completion time and pages per minute per worker count.
//
//     go run ./scripts/bench/summarize.go OUT_DIR
package main

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type run struct {
	Workers           int     `json:"workers"`
	Repeat            int     `json:"repeat"`
	ExpectedDocuments int     `json:"expected_documents"`
	HostWallSeconds   float64 `json:"host_wall_seconds"`
	DB                struct {
		CrawlURLs          int            `json:"crawl_urls"`
		Done               int            `json:"done"`
		Failed             int            `json:"failed"`
		Unfinished         int            `json:"unfinished"`
		Documents          int            `json:"documents"`
		VersionsTotal      int            `json:"versions_total"`
		SeveralVersions    int            `json:"pages_with_several_versions"`
		Fetches            int            `json:"fetches"`
		FetchedTwice       int            `json:"crawl_urls_fetched_twice"`
		DuplicateCrawlURLs int            `json:"duplicate_crawl_urls"`
		CompletionSeconds  float64        `json:"completion_seconds"`
		FetchSpanSeconds   float64        `json:"fetch_span_seconds"`
		FetchStatuses      map[string]int `json:"fetch_statuses"`
	} `json:"db"`
	ServerRequests      int            `json:"server_requests"`
	ServerDistinctPaths int            `json:"server_distinct_paths"`
	PerContainer        map[string]int `json:"tasks_done_per_container"`
	DLQ                 int            `json:"dlq_archived_tasks"`
	Containers          []struct {
		Container string  `json:"container"`
		CPUMean   float64 `json:"cpu_mean"`
		CPUPeak   float64 `json:"cpu_peak"`
		MemPeak   float64 `json:"mem_peak_mib"`
	} `json:"containers"`
}

func (r run) pagesPerMinute() float64 { return float64(r.DB.Documents) / r.DB.CompletionSeconds * 60 }

// cpu returns the summed mean CPU % of the containers whose name contains part.
func (r run) cpu(part string) float64 {
	var sum float64
	for _, c := range r.Containers {
		if strings.Contains(c.Container, part) {
			sum += c.CPUMean
		}
	}
	return sum
}

func median(xs []float64) float64 {
	s := slices.Clone(xs)
	slices.Sort(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

func f1(x float64) string { return strconv.FormatFloat(x, 'f', 1, 64) }
func f2(x float64) string { return strconv.FormatFloat(x, 'f', 2, 64) }

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./scripts/bench/summarize.go OUT_DIR")
		os.Exit(2)
	}
	if err := summarize(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "summarize:", err)
		os.Exit(1)
	}
}

func summarize(dir string) error {
	files, err := filepath.Glob(filepath.Join(dir, "run-*.json"))
	if err != nil || len(files) == 0 {
		return fmt.Errorf("no run-*.json in %s", dir)
	}
	var runs []run
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		var r run
		if err := json.Unmarshal(b, &r); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		runs = append(runs, r)
	}
	slices.SortFunc(runs, func(a, b run) int {
		if a.Workers != b.Workers {
			return a.Workers - b.Workers
		}
		return a.Repeat - b.Repeat
	})

	if err := writeCSV(filepath.Join(dir, "runs.csv"), runRows(runs)); err != nil {
		return err
	}
	rows, medians := summaryRows(runs)
	if err := writeCSV(filepath.Join(dir, "summary.csv"), rows); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "chart.svg"), chart(medians), 0o644); err != nil {
		return err
	}
	for _, row := range rows {
		fmt.Println(strings.Join(row, "\t"))
	}
	return nil
}

func runRows(runs []run) [][]string {
	rows := [][]string{{"workers", "repeat", "completion_s", "fetch_span_s", "host_wall_s", "crawl_urls", "done", "failed", "unfinished",
		"documents", "expected_documents", "missing_documents", "pages_per_min", "versions_total", "pages_with_several_versions",
		"crawl_urls_fetched_twice", "server_requests", "server_distinct_paths", "dlq", "tasks_per_container",
		"cpu_workers_mean", "cpu_postgres_mean", "cpu_dispatcher_mean", "cpu_bench_server_mean", "cpu_redis_mean"}}
	for _, r := range runs {
		var per []string
		for c, n := range r.PerContainer {
			per = append(per, fmt.Sprintf("%s=%d", c, n))
		}
		slices.Sort(per)
		rows = append(rows, []string{strconv.Itoa(r.Workers), strconv.Itoa(r.Repeat), f2(r.DB.CompletionSeconds), f2(r.DB.FetchSpanSeconds),
			f2(r.HostWallSeconds), strconv.Itoa(r.DB.CrawlURLs), strconv.Itoa(r.DB.Done), strconv.Itoa(r.DB.Failed), strconv.Itoa(r.DB.Unfinished),
			strconv.Itoa(r.DB.Documents), strconv.Itoa(r.ExpectedDocuments), strconv.Itoa(r.ExpectedDocuments - r.DB.Documents),
			f1(r.pagesPerMinute()), strconv.Itoa(r.DB.VersionsTotal), strconv.Itoa(r.DB.SeveralVersions), strconv.Itoa(r.DB.FetchedTwice),
			strconv.Itoa(r.ServerRequests), strconv.Itoa(r.ServerDistinctPaths), strconv.Itoa(r.DLQ), strings.Join(per, " "),
			f1(r.cpu("worker")), f1(r.cpu("postgres")), f1(r.cpu("dispatcher")), f1(r.cpu("bench-server")), f1(r.cpu("redis"))})
	}
	return rows
}

type point struct {
	workers           int
	completion, ppm   float64
	speedup, efficacy float64
}

func summaryRows(runs []run) ([][]string, []point) {
	byWorkers := map[int][]run{}
	var counts []int
	for _, r := range runs {
		if _, ok := byWorkers[r.Workers]; !ok {
			counts = append(counts, r.Workers)
		}
		byWorkers[r.Workers] = append(byWorkers[r.Workers], r)
	}
	slices.Sort(counts)
	rows := [][]string{{"workers", "runs", "median_completion_s", "min_completion_s", "max_completion_s", "median_pages_per_min",
		"speedup_vs_1", "parallel_efficiency", "documents_each_run", "failed_total", "duplicates_total", "dlq_total"}}
	var pts []point
	var base float64
	for _, n := range counts {
		rs := byWorkers[n]
		var comp, ppm []float64
		docs := map[int]bool{}
		failed, dups, dlq := 0, 0, 0
		for _, r := range rs {
			comp = append(comp, r.DB.CompletionSeconds)
			ppm = append(ppm, r.pagesPerMinute())
			docs[r.DB.Documents] = true
			failed += r.DB.Failed + r.DB.Unfinished
			dups += r.DB.FetchedTwice + r.DB.SeveralVersions + r.DB.DuplicateCrawlURLs + (r.ServerRequests - r.ServerDistinctPaths)
			dlq += r.DLQ
		}
		m := median(comp)
		if n == 1 {
			base = m
		}
		p := point{workers: n, completion: m, ppm: median(ppm)}
		if base > 0 { // speedup only relative to a measured 1-worker run
			p.speedup = base / m
			p.efficacy = p.speedup / float64(n)
		}
		pts = append(pts, p)
		var docList []string
		for d := range docs {
			docList = append(docList, strconv.Itoa(d))
		}
		slices.Sort(docList)
		rows = append(rows, []string{strconv.Itoa(n), strconv.Itoa(len(rs)), f2(m), f2(slices.Min(comp)), f2(slices.Max(comp)),
			f1(p.ppm), f2(p.speedup), f2(p.efficacy), strings.Join(docList, "/"), strconv.Itoa(failed), strconv.Itoa(dups), strconv.Itoa(dlq)})
	}
	return rows, pts
}

func writeCSV(path string, rows [][]string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	if err := w.WriteAll(rows); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// chart draws two bar panels: median completion time and median pages per
// minute per worker count, with the speedup over each bar.
func chart(pts []point) []byte {
	const w, h, panelW, top, bottom = 760, 380, 340, 60, 320
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" font-family="system-ui, sans-serif" font-size="13">`, w, h)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#fff"/>`, w, h)
	fmt.Fprintf(&b, `<text x="20" y="28" font-size="16" font-weight="600">Scaling benchmark: 600 local pages, 1/2/4 worker containers (median of runs)</text>`)
	panel := func(x0 int, title string, val func(point) float64, label func(point) string, color string) {
		maxV := 0.0
		for _, p := range pts {
			maxV = max(maxV, val(p))
		}
		fmt.Fprintf(&b, `<text x="%d" y="%d" font-weight="600">%s</text>`, x0, top-12, title)
		fmt.Fprintf(&b, `<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="#888"/>`, x0, bottom, x0+panelW-20, bottom)
		bw := (panelW - 40) / max(len(pts), 1)
		for i, p := range pts {
			bh := int(val(p) / maxV * float64(bottom-top-30))
			x := x0 + 10 + i*bw
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" fill="%s"/>`, x, bottom-bh, bw-16, bh, color)
			fmt.Fprintf(&b, `<text x="%d" y="%d" text-anchor="middle">%s</text>`, x+(bw-16)/2, bottom-bh-6, label(p))
			fmt.Fprintf(&b, `<text x="%d" y="%d" text-anchor="middle">%d worker%s</text>`, x+(bw-16)/2, bottom+18, p.workers, map[bool]string{true: "", false: "s"}[p.workers == 1])
		}
	}
	panel(20, "Completion time (s), lower is better", func(p point) float64 { return p.completion },
		func(p point) string { return f1(p.completion) + " s" }, "#4c78a8")
	panel(400, "Pages per minute, higher is better", func(p point) float64 { return p.ppm },
		func(p point) string { return fmt.Sprintf("%.0f (×%s)", p.ppm, f2(p.speedup)) }, "#59a14f")
	fmt.Fprintf(&b, `<text x="20" y="%d" fill="#555">×n = speedup relative to 1 worker container. WORKER_CONCURRENCY=4 per container; shared rate limit 200 req/s.</text>`, h-12)
	b.WriteString(`</svg>`)
	return []byte(b.String())
}
