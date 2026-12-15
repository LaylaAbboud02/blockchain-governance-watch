package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/graph"
)

// GraphReader reads the knowledge graph (graph.Reader). Graph reads are
// plain PostgreSQL queries, never a model call, so they run in the request.
type GraphReader interface {
	FindNodes(ctx context.Context, q string, limit int) ([]graph.NodeView, error)
	Neighbors(ctx context.Context, id int64, depth int) (graph.Subgraph, error)
}

func (s *server) graphAvailable(w http.ResponseWriter, r *http.Request) bool {
	if s.Graph == nil {
		writeError(w, r, http.StatusServiceUnavailable, "graph_unavailable", "the knowledge graph is not configured on this API")
		return false
	}
	return true
}

// findGraphNodes searches nodes by name, key, alias or title: GET
// /graph/nodes?q=&limit= (at most 50, default 20).
func (s *server) findGraphNodes(w http.ResponseWriter, r *http.Request) {
	if !s.graphAvailable(w, r) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > 200 || !utf8.ValidString(q) {
		badRequest(w, r, "q is required: 1 to 200 bytes of UTF-8 text")
		return
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 50 {
			badRequest(w, r, "limit must be a whole number from 1 to 50")
			return
		}
		limit = n
	}
	nodes, err := s.Graph.FindNodes(r.Context(), q, limit)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"query": q, "nodes": nodes})
}

// graphNeighbors returns a node's neighbourhood with the evidence of every
// edge: GET /graph/nodes/{id}/neighbors?depth= (1 to 3, default 1).
func (s *server) graphNeighbors(w http.ResponseWriter, r *http.Request) {
	if !s.graphAvailable(w, r) {
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		badRequest(w, r, "the node ID must be a positive whole number")
		return
	}
	depth := 1
	if v := r.URL.Query().Get("depth"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > graph.MaxDepth {
			badRequest(w, r, "depth must be a whole number from 1 to 3")
			return
		}
		depth = n
	}
	sg, err := s.Graph.Neighbors(r.Context(), id, depth)
	if errors.Is(err, graph.ErrNodeNotFound) {
		writeError(w, r, http.StatusNotFound, "not_found", "graph node not found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, sg)
}
