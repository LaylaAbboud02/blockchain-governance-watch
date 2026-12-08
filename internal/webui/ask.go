package webui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// maxQuestionLength matches the API's limit (bytes).
const maxQuestionLength = 1000

type askCitation struct {
	N           int      `json:"n"`
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Site        string   `json:"site"`
	HeadingPath []string `json:"heading_path"`
	Provenance  string   `json:"provenance"`
	Snippet     string   `json:"snippet"`
	DocumentID  int64    `json:"document_id"`
	Version     int      `json:"version"`
	Fact        string   `json:"fact"` // a cited graph fact (mode graph)
}

type askClaim struct {
	Text      string `json:"text"`
	Citations []int  `json:"citations"`
}

type askResult struct {
	Question string `json:"question"`
	Config   string `json:"config"`
	Answer   struct {
		Answerable bool          `json:"answerable"`
		Text       string        `json:"answer"`
		Claims     []askClaim    `json:"claims"`
		Citations  []askCitation `json:"citations"`
		Reason     string        `json:"reason"`
		Missing    []string      `json:"missing"` // parts of the question a partial answer lacks
	} `json:"answer"`
	Retrieval struct {
		Hits []struct {
			InContext bool `json:"in_context"`
		} `json:"hits"`
	} `json:"retrieval"`
	Graph *struct {
		Entities []struct {
			Node graphNode `json:"node"`
			Text string    `json:"text"`
		} `json:"entities"`
		Depth          int      `json:"depth"`
		Reachable      int      `json:"reachable_edges"`
		FactsInContext int      `json:"facts_in_context"`
		CitedEdges     []int64  `json:"cited_edges"`
		Subgraph       subgraph `json:"subgraph"`
	} `json:"graph"`
}

// GraphView draws a GraphRAG answer's supporting subgraph, cited edges
// highlighted.
func (r *askResult) GraphView() *graphView {
	if r.Graph == nil {
		return nil
	}
	v := layout(r.Graph.Subgraph, r.Graph.CitedEdges)
	return &v
}

type askJob struct {
	JobID      int64      `json:"job_id"`
	Status     string     `json:"status"`
	Error      string     `json:"error"`
	ErrorClass string     `json:"error_class"`
	Result     *askResult `json:"result"`
}

type askData struct {
	Question, Site, Config string
	Mode                   string
	Depth                  int
	Sites                  []string
	CSRF                   string
	Error                  string
	Job                    *askJob
	Finished               bool
}

var indexedSites = []string{"bips", "bitcointalk", "forkcast"}

// provenanceLabels explain each source kind to readers.
var provenanceLabels = map[string]string{
	"spec_text":           "specification text",
	"structured_metadata": "document metadata",
	"forum_post":          "forum post (opinion)",
	"forum_quote":         "quoted in a forum post",
	"transcript_machine":  "machine transcript",
	"editorial_ai":        "AI-generated summary",
}

func (j *askJob) finished() bool {
	return j.Status == "succeeded" || j.Status == "failed" || j.Status == "canceled"
}

// askPage is GET /ask: the question form.
func (s *Server) askPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "ask", "Ask", "ask", askData{Sites: indexedSites, CSRF: sessionFrom(r).CSRF, Mode: "rag", Depth: 2})
}

// askSubmit is POST /ask: submits the question as an API job and redirects
// to its page, which follows the job's progress.
func (s *Server) askSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	d := askData{Question: strings.TrimSpace(r.PostFormValue("question")), Site: r.PostFormValue("site"),
		Config: r.PostFormValue("config"), Sites: indexedSites, CSRF: sessionFrom(r).CSRF, Mode: r.PostFormValue("mode"), Depth: 2}
	if d.Mode == "" {
		d.Mode = "rag"
	}
	if v := r.PostFormValue("depth"); v != "" {
		d.Depth, _ = strconv.Atoi(v)
	}
	switch {
	case d.Mode != "rag" && d.Mode != "graph":
		d.Error = "Choose RAG or GraphRAG."
	case d.Mode == "graph" && (d.Depth < 1 || d.Depth > 3):
		d.Error = "The graph depth must be 1, 2 or 3."
	case d.Question == "":
		d.Error = "Enter a question."
	case len(d.Question) > maxQuestionLength:
		d.Error = fmt.Sprintf("The question is too long (at most %d characters).", maxQuestionLength)
	}
	if d.Error != "" {
		s.render(w, r, http.StatusBadRequest, "ask", "Ask", "ask", d)
		return
	}
	body := map[string]any{"question": d.Question, "mode": d.Mode}
	if d.Mode == "graph" {
		body["depth"] = d.Depth
	}
	if d.Site != "" {
		body["site"] = d.Site
	}
	if d.Config != "" {
		body["config"] = d.Config
	}
	var job askJob
	err := s.api.post(r.Context(), cred(r), "/ask", body, &job)
	var e *apiError
	switch {
	case err == nil:
		http.Redirect(w, r, "/ask/"+strconv.FormatInt(job.JobID, 10), http.StatusSeeOther)
	case errors.As(err, &e) && (e.Status == http.StatusBadRequest || e.Status == http.StatusNotImplemented):
		d.Error = e.Message
		s.render(w, r, http.StatusBadRequest, "ask", "Ask", "ask", d)
	case isAPIError(err, http.StatusServiceUnavailable, "ai_unavailable"):
		d.Error = "Question answering is not available: the API has no AI job queue configured."
		s.render(w, r, http.StatusServiceUnavailable, "ask", "Ask", "ask", d)
	default:
		s.apiFailed(w, r, err)
	}
}

// askResultPage is GET /ask/{id}: the question's status, then its answer
// with numbered citations. While unfinished, the page follows progress
// over server-sent events (app.js) and reloads when the job ends; without
// JavaScript, reloading shows the current state.
func (s *Server) askResultPage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		s.renderError(w, r, http.StatusBadRequest, "Invalid question", "The question ID is not valid.")
		return
	}
	var job askJob
	if err := s.api.get(r.Context(), cred(r), "/ask/"+strconv.FormatInt(id, 10), nil, &job); err != nil {
		s.apiFailed(w, r, err)
		return
	}
	d := askData{Sites: indexedSites, CSRF: sessionFrom(r).CSRF, Job: &job, Finished: job.finished(), Mode: "rag", Depth: 2}
	if job.Result != nil && job.Result.Graph != nil {
		d.Mode, d.Depth = "graph", job.Result.Graph.Depth
	}
	s.render(w, r, http.StatusOK, "ask", "Question "+strconv.FormatInt(id, 10), "ask", d)
}

// askEvents is GET /ask/{id}/events: the browser's EventSource (session
// cookie, same origin) proxied to the API's event stream with the session's
// credentials, line by line, including Last-Event-ID for reconnection.
func (s *Server) askEvents(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		http.Error(w, "invalid question ID", http.StatusBadRequest)
		return
	}
	resp, err := s.api.stream(r.Context(), cred(r), "/ask/"+strconv.FormatInt(id, 10)+"/events", r.Header.Get("Last-Event-ID"))
	if err != nil {
		var e *apiError
		if errors.As(err, &e) {
			http.Error(w, e.Message, e.Status)
		} else {
			http.Error(w, "the REST API is unavailable", http.StatusBadGateway)
		}
		return
	}
	defer func() { _ = resp.Body.Close() }()
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20) // a final event carries the whole answer
	for sc.Scan() {
		_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if _, err := w.Write(append(sc.Bytes(), '\n')); err != nil {
			return
		}
		if len(sc.Bytes()) == 0 {
			if err := rc.Flush(); err != nil {
				return
			}
		}
	}
	_ = rc.Flush()
}

// stream opens a long-lived GET of an event stream (no response timeout).
func (c *apiClient) stream(ctx context.Context, cr *credentials, path, lastEventID string) (*http.Response, error) {
	u := *c.base
	u.Path = c.base.Path + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	if cr != nil {
		req.SetBasicAuth(cr.User, cr.Password)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errAPIUnavailable, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, &apiError{Status: resp.StatusCode, Code: "stream_refused", Message: http.StatusText(resp.StatusCode)}
	}
	return resp, nil
}
