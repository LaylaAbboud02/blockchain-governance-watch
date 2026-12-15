package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/graph"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/rag"
)

// AIJobs submits and reads AI jobs (D-91). The API never calls a model: a
// search or question becomes a job on the ai-query queue, run by the
// ai-worker; the API waits for it (bounded) or streams its progress.
type AIJobs interface {
	Submit(ctx context.Context, j aijobs.NewJob) (id int64, created bool, err error)
	Get(ctx context.Context, id int64) (aijobs.Job, error)
	Events(ctx context.Context, id int64, after int) ([]aijobs.Event, error)
}

// AISettings configures the AI endpoints.
type AISettings struct {
	// ChunkConfig is the active chunk configuration ("A" or "B") when a
	// request names none.
	ChunkConfig string
	// MaxAttempts bounds a query job's runs (transient errors only).
	MaxAttempts int
	// PollInterval is how often waits and event streams check PostgreSQL.
	PollInterval time.Duration
	// Heartbeat is the SSE keep-alive interval; StreamLimit ends a stream
	// (the client reconnects with Last-Event-ID).
	Heartbeat, StreamLimit time.Duration
}

func (a AISettings) withDefaults() AISettings {
	if a.ChunkConfig == "" {
		a.ChunkConfig = "A"
	}
	if a.MaxAttempts <= 0 {
		a.MaxAttempts = 3
	}
	if a.PollInterval <= 0 {
		a.PollInterval = 250 * time.Millisecond
	}
	if a.Heartbeat <= 0 {
		a.Heartbeat = 15 * time.Second
	}
	if a.StreamLimit <= 0 {
		a.StreamLimit = 10 * time.Minute
	}
	return a
}

// Bounded waiting for clients that want a completed result.
const (
	defaultSearchWait = 10 * time.Second
	maxWait           = 30 * time.Second
)

// jobView is the status and result of a search or ask job.
type jobView struct {
	JobID      int64           `json:"job_id"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	Attempts   int             `json:"attempts"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      string          `json:"error,omitempty"`
	ErrorClass string          `json:"error_class,omitempty"`
	StatusURL  string          `json:"status_url"`
	EventsURL  string          `json:"events_url,omitempty"`
}

func viewOf(j aijobs.Job) jobView {
	v := jobView{JobID: j.ID, Kind: j.Kind, Status: j.State, Attempts: j.Attempts, CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt,
		Error: j.Error, ErrorClass: j.ErrorClass}
	if j.State == aijobs.StateSucceeded {
		v.Result = j.Result
	}
	id := strconv.FormatInt(j.ID, 10)
	if j.Kind == rag.KindAsk {
		v.StatusURL, v.EventsURL = "/ask/"+id, "/ask/"+id+"/events"
	} else {
		v.StatusURL = "/search/hybrid/" + id
	}
	return v
}

func finished(state string) bool {
	return state == aijobs.StateSucceeded || state == aijobs.StateFailed || state == aijobs.StateCanceled
}

// queryText validates a search query or question.
func queryText(v string, name string) (string, error) {
	v = strings.TrimSpace(v)
	switch {
	case v == "":
		return "", fmt.Errorf("%s is required", name)
	case !utf8.ValidString(v) || strings.ContainsRune(v, 0):
		return "", fmt.Errorf("%s must be valid UTF-8 text", name)
	case len(v) > rag.MaxQuestionLen:
		return "", fmt.Errorf("%s must be at most %d bytes", name, rag.MaxQuestionLen)
	}
	return v, nil
}

// indexedSite accepts only the indexed production sites.
func indexedSite(site string) error {
	if site != "" && !slices.Contains([]string{"bips", "bitcointalk", "forkcast"}, site) {
		return fmt.Errorf("site must be one of bips, bitcointalk, forkcast")
	}
	return nil
}

func (s *server) chunkConfig(v string) (string, error) {
	if v == "" {
		return s.AISettings.ChunkConfig, nil
	}
	if v != "A" && v != "B" {
		return "", errors.New("config must be A or B")
	}
	return v, nil
}

func parseWait(r *http.Request, def time.Duration) (time.Duration, error) {
	v := r.URL.Query().Get("wait")
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || time.Duration(n)*time.Second > maxWait {
		return 0, fmt.Errorf("wait must be a whole number of seconds from 0 to %d", int(maxWait.Seconds()))
	}
	return time.Duration(n) * time.Second, nil
}

func (s *server) aiAvailable(w http.ResponseWriter, r *http.Request) bool {
	if s.AI == nil {
		writeError(w, r, http.StatusServiceUnavailable, "ai_unavailable", "AI jobs are not configured on this API")
		return false
	}
	return true
}

// submit creates a query job owned by the caller.
func (s *server) submit(w http.ResponseWriter, r *http.Request, kind string, req rag.Request) (aijobs.Job, bool) {
	p, _ := PrincipalFrom(r.Context())
	id, _, err := s.AI.Submit(r.Context(), aijobs.NewJob{Kind: kind, Queue: aijobs.QueueQuery, Payload: req,
		MaxAttempts: s.AISettings.MaxAttempts, CreatedBy: p.User})
	if err != nil {
		s.internalError(w, r, err)
		return aijobs.Job{}, false
	}
	j, err := s.AI.Get(r.Context(), id)
	if err != nil {
		s.internalError(w, r, err)
		return aijobs.Job{}, false
	}
	return j, true
}

// wait polls the job until it finishes or d elapses (or the client leaves).
func (s *server) wait(ctx context.Context, j aijobs.Job, d time.Duration) (aijobs.Job, error) {
	deadline := time.Now().Add(d)
	for !finished(j.State) && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return j, nil
		case <-time.After(s.AISettings.PollInterval):
		}
		var err error
		if j, err = s.AI.Get(ctx, j.ID); err != nil {
			return j, err
		}
	}
	return j, nil
}

// respondJob answers 200 with a finished job and 202 with an unfinished one.
func respondJob(w http.ResponseWriter, r *http.Request, j aijobs.Job) {
	status := http.StatusAccepted
	if finished(j.State) {
		status = http.StatusOK
	}
	writeJSON(w, r, status, viewOf(j))
}

// searchHybrid runs a hybrid search as an ai-query job and waits for it
// (?wait=, default 10 s, at most 30 s); an unfinished job answers 202 with
// its status URL.
func (s *server) searchHybrid(w http.ResponseWriter, r *http.Request) {
	if !s.aiAvailable(w, r) {
		return
	}
	q := r.URL.Query()
	text, err := queryText(q.Get("q"), "q")
	if err == nil {
		err = indexedSite(q.Get("site"))
	}
	cfg, cfgErr := s.chunkConfig(q.Get("config"))
	wait, waitErr := parseWait(r, defaultSearchWait)
	if err = errors.Join(err, cfgErr, waitErr); err != nil {
		badRequest(w, r, err.Error())
		return
	}
	req := rag.Request{Query: text, Config: cfg}
	if site := q.Get("site"); site != "" {
		req.Sites = []string{site}
	}
	j, ok := s.submit(w, r, rag.KindSearch, req)
	if !ok {
		return
	}
	if j, err = s.wait(r.Context(), j, wait); err != nil {
		s.internalError(w, r, err)
		return
	}
	respondJob(w, r, j)
}

type askBody struct {
	Question string `json:"question"`
	Mode     string `json:"mode"`
	Site     string `json:"site"`
	Config   string `json:"config"`
	Depth    int    `json:"depth"`
}

// ask submits a question as an ai-query job. It answers 202 at once with the
// job's status and events URLs, or waits up to ?wait= seconds.
func (s *server) ask(w http.ResponseWriter, r *http.Request) {
	if !s.aiAvailable(w, r) {
		return
	}
	var body askBody
	dec := json.NewDecoder(io.LimitReader(r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		badRequest(w, r, "the body must be JSON: {\"question\": \"…\", \"mode\": \"rag\" or \"graph\", \"site\": \"…\", \"config\": \"A\", \"depth\": 2}")
		return
	}
	text, err := queryText(body.Question, "question")
	if err == nil {
		err = indexedSite(body.Site)
	}
	cfg, cfgErr := s.chunkConfig(body.Config)
	wait, waitErr := parseWait(r, 0)
	if err = errors.Join(err, cfgErr, waitErr); err != nil {
		badRequest(w, r, err.Error())
		return
	}
	mode := body.Mode
	switch mode {
	case "", "rag":
		mode = "rag"
		if body.Depth != 0 {
			badRequest(w, r, "depth applies only to mode graph")
			return
		}
	case "graph":
		if _, err := graph.ClampDepth(body.Depth); err != nil {
			badRequest(w, r, err.Error())
			return
		}
	default:
		badRequest(w, r, "mode must be rag or graph")
		return
	}
	req := rag.Request{Query: text, Mode: mode, Config: cfg, Depth: body.Depth}
	if body.Site != "" {
		req.Sites = []string{body.Site}
	}
	j, ok := s.submit(w, r, rag.KindAsk, req)
	if !ok {
		return
	}
	if j, err = s.wait(r.Context(), j, wait); err != nil {
		s.internalError(w, r, err)
		return
	}
	respondJob(w, r, j)
}

// ownedJob loads a job of the given kind that the caller may see: their own,
// or any for an admin. Other jobs answer 404, never 403, so job IDs cannot
// be probed.
func (s *server) ownedJob(w http.ResponseWriter, r *http.Request, kind string) (aijobs.Job, bool) {
	if !s.aiAvailable(w, r) {
		return aijobs.Job{}, false
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		badRequest(w, r, "the job ID must be a positive whole number")
		return aijobs.Job{}, false
	}
	j, err := s.AI.Get(r.Context(), id)
	p, _ := PrincipalFrom(r.Context())
	if errors.Is(err, aijobs.ErrNotFound) || err == nil && (j.Kind != kind || p.Role != RoleAdmin && j.CreatedBy != p.User) {
		writeError(w, r, http.StatusNotFound, "not_found", "job not found")
		return aijobs.Job{}, false
	}
	if err != nil {
		s.internalError(w, r, err)
		return aijobs.Job{}, false
	}
	return j, true
}

func (s *server) getSearchJob(w http.ResponseWriter, r *http.Request) {
	if j, ok := s.ownedJob(w, r, rag.KindSearch); ok {
		respondJob(w, r, j)
	}
}

// getAsk returns a question's status and, once finished, its validated
// answer. It is the durable way to recover a result after a disconnect.
func (s *server) getAsk(w http.ResponseWriter, r *http.Request) {
	j, ok := s.ownedJob(w, r, rag.KindAsk)
	if !ok {
		return
	}
	wait, err := parseWait(r, 0)
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	if j, err = s.wait(r.Context(), j, wait); err != nil {
		s.internalError(w, r, err)
		return
	}
	respondJob(w, r, j)
}

// terminalEvents end a stream.
var terminalEvents = []string{"succeeded", "failed", "canceled"}

// askEvents streams a question's progress as server-sent events: every
// stored event in order (id = sequence number), heartbeats, and a final
// "succeeded" (with the validated answer), "failed" or "canceled" event,
// after which the stream ends. Events come from PostgreSQL, so a
// reconnecting client (Last-Event-ID) gets exactly what it missed and
// nothing is ever recomputed; the job runs on whether or not anyone listens.
func (s *server) askEvents(w http.ResponseWriter, r *http.Request) {
	j, ok := s.ownedJob(w, r, rag.KindAsk)
	if !ok {
		return
	}
	after := 0
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			badRequest(w, r, "Last-Event-ID must be an event sequence number")
			return
		}
		after = n
	}
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	ctx := r.Context()
	end := time.Now().Add(s.AISettings.StreamLimit)
	lastWrite := time.Now()
	write := func(chunk string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if _, err := io.WriteString(w, chunk); err != nil {
			return false
		}
		lastWrite = time.Now()
		return rc.Flush() == nil
	}
	if !write("retry: 2000\n\n") {
		return
	}
	for time.Now().Before(end) {
		evs, err := s.AI.Events(ctx, j.ID, after)
		if err != nil {
			if ctx.Err() == nil {
				s.Logger.Error("reading AI job events failed", "job_id", j.ID, "error", err)
			}
			return
		}
		for _, e := range evs {
			var data bytes.Buffer
			if err := json.Compact(&data, e.Data); err != nil {
				data.Reset()
				data.WriteString("{}")
			}
			if !write(fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", e.Seq, e.Kind, data.String())) {
				return
			}
			after = e.Seq
			if slices.Contains(terminalEvents, e.Kind) {
				return
			}
		}
		if time.Since(lastWrite) >= s.AISettings.Heartbeat && !write(": heartbeat\n\n") {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.AISettings.PollInterval):
		}
	}
}
