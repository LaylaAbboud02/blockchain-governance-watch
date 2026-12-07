// Package graph stores and builds the GraphRAG knowledge graph
// (graph/ontology.md, D-96, D-100) in plain PostgreSQL tables: nodes keyed by
// the ontology's identity rules, aliases, canonical edges and their evidence.
// A document version's graph is written in one transaction that first
// removes every piece of evidence of the page's earlier versions (and its
// own, so a re-run is idempotent), then deletes edges and mention-only nodes
// left without evidence.
package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
)

// Evidence is one extracted edge with its provenance.
type Evidence struct {
	extract.Edge
	ChunkID      int64      // 0 for structured fields
	Date         *time.Time // call, post or BIP date, when known
	ExtractionID int64      // the cached model response (model edges)
	Model        string
	Prompt       string
}

// VersionGraph is everything one document version states.
type VersionGraph struct {
	PageID, VersionID int64
	URL               string
	// Doc is the document's own node (a BIP, a call or a thread) with its
	// properties from the stored fields.
	Doc      extract.Node
	DocProps map[string]any
	Evidence []Evidence
	// DeterministicOnly marks a write without model edges: it is refused
	// (ErrEnriched) when the page already holds model evidence of this
	// version, so a deterministic pass never replaces an enriched graph.
	DeterministicOnly bool
}

// WriteStats counts what one write changed.
type WriteStats struct {
	Evidence        int `json:"evidence"`
	RemovedEvidence int `json:"removed_evidence"` // of earlier versions, or of this one on a re-run
	RemovedEdges    int `json:"removed_edges"`    // left without evidence
	RemovedNodes    int `json:"removed_nodes"`    // mention-only nodes left without edges
}

// ErrObsolete is returned when a newer version of the page exists: its
// graph is (or will be) written by its own job, never overwritten by an
// older one.
var ErrObsolete = fmt.Errorf("a newer version of the page exists")

// ErrEnriched is returned for a deterministic-only write over model
// evidence of the same version: the enriched graph already contains every
// deterministic edge, and it is kept.
var ErrEnriched = fmt.Errorf("the version's graph already holds model evidence")

// Write replaces the page's graph evidence with the version's, in one
// transaction serialized per page.
func Write(ctx context.Context, pool *pgxpool.Pool, g VersionGraph) (WriteStats, error) {
	var st WriteStats
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('graph-page'), $1::int)`, g.PageID); err != nil {
			return err
		}
		var latest bool
		if err := tx.QueryRow(ctx, `SELECT v.version = (SELECT max(version) FROM document_versions WHERE page_id = v.page_id)
			FROM document_versions v WHERE v.id = $1 AND v.page_id = $2`, g.VersionID, g.PageID).Scan(&latest); err != nil {
			return fmt.Errorf("checking version %d: %w", g.VersionID, err)
		}
		if !latest {
			return ErrObsolete
		}
		if g.DeterministicOnly {
			var enriched bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM graph_evidence WHERE page_id = $1 AND document_version_id = $2 AND method = 'model')`,
				g.PageID, g.VersionID).Scan(&enriched); err != nil {
				return err
			}
			if enriched {
				return ErrEnriched
			}
		}
		// Old-version (and this version's previous) evidence goes first.
		rows, err := tx.Query(ctx, `DELETE FROM graph_evidence WHERE page_id = $1 RETURNING edge_id`, g.PageID)
		if err != nil {
			return err
		}
		touched, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		st.RemovedEvidence = len(touched)

		w := writer{tx: tx, nodes: map[string]int64{}}
		if _, err := w.node(ctx, g.Doc, g.DocProps, g.PageID); err != nil {
			return err
		}
		for _, ev := range g.Evidence {
			if err := w.evidence(ctx, g, ev); err != nil {
				return err
			}
			st.Evidence++
		}
		// Edges left without evidence, then mention-only nodes without edges.
		rows, err = tx.Query(ctx, `DELETE FROM graph_edges e WHERE e.id = ANY($1)
			AND NOT EXISTS (SELECT 1 FROM graph_evidence x WHERE x.edge_id = e.id) RETURNING source_id, target_id`, touched)
		if err != nil {
			return err
		}
		var ends []int64
		for rows.Next() {
			var s, t int64
			if err := rows.Scan(&s, &t); err != nil {
				return err
			}
			ends = append(ends, s, t)
			st.RemovedEdges++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM graph_nodes n WHERE n.id = ANY($1) AND n.page_id IS NULL
			AND NOT EXISTS (SELECT 1 FROM graph_edges e WHERE e.source_id = n.id OR e.target_id = n.id)`, ends)
		if err != nil {
			return err
		}
		st.RemovedNodes = int(tag.RowsAffected())
		return nil
	})
	return st, err
}

type writer struct {
	tx    pgx.Tx
	nodes map[string]int64 // type|key -> id
}

// node upserts a node. A document's own node (pageID > 0) takes its name
// and properties from the latest version; another node keeps the name it
// was first seen with and only gains properties it lacked. Every spelling
// seen becomes an alias.
func (w *writer) node(ctx context.Context, n extract.Node, props map[string]any, pageID int64) (int64, error) {
	k := n.Type + "|" + n.Key
	if id, ok := w.nodes[k]; ok && pageID == 0 {
		return id, w.alias(ctx, id, n)
	}
	if props == nil {
		props = map[string]any{}
	}
	data, err := json.Marshal(props)
	if err != nil {
		return 0, err
	}
	var page *int64
	if pageID > 0 {
		page = &pageID
	}
	var id int64
	if pageID > 0 {
		err = w.tx.QueryRow(ctx, `INSERT INTO graph_nodes (type, key, name, props, page_id) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (type, key) DO UPDATE SET name = EXCLUDED.name, props = EXCLUDED.props, page_id = EXCLUDED.page_id, updated_at = now()
			RETURNING id`, n.Type, n.Key, n.Name, data, page).Scan(&id)
	} else {
		err = w.tx.QueryRow(ctx, `INSERT INTO graph_nodes (type, key, name, props) VALUES ($1, $2, $3, $4)
			ON CONFLICT (type, key) DO UPDATE SET props = EXCLUDED.props || graph_nodes.props
			RETURNING id`, n.Type, n.Key, n.Name, data).Scan(&id)
	}
	if err != nil {
		return 0, fmt.Errorf("storing node %s %s: %w", n.Type, n.Key, err)
	}
	w.nodes[k] = id
	return id, w.alias(ctx, id, n)
}

func (w *writer) alias(ctx context.Context, id int64, n extract.Node) error {
	name := strings.TrimSpace(n.Name)
	if name == "" {
		return nil
	}
	_, err := w.tx.Exec(ctx, `INSERT INTO graph_aliases (node_id, alias, norm) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
		id, name, AliasNorm(n.Type, name))
	return err
}

func (w *writer) evidence(ctx context.Context, g VersionGraph, ev Evidence) error {
	src, err := w.node(ctx, ev.Source, NodeProps(ev.Source), 0)
	if err != nil {
		return err
	}
	dst, err := w.node(ctx, ev.Target, NodeProps(ev.Target), 0)
	if err != nil {
		return err
	}
	var edgeID int64
	if err := w.tx.QueryRow(ctx, `INSERT INTO graph_edges (type, source_id, target_id) VALUES ($1, $2, $3)
		ON CONFLICT (type, source_id, target_id) DO UPDATE SET type = EXCLUDED.type RETURNING id`, ev.Type, src, dst).Scan(&edgeID); err != nil {
		return fmt.Errorf("storing edge %s: %w", ev.CanonicalKey(), err)
	}
	var chunkID, extraction, start, end *int64
	var field, model, prompt *string
	if ev.ChunkID > 0 {
		chunkID = &ev.ChunkID
	}
	if ev.EvStart >= 0 && ev.ChunkID > 0 {
		s, e := int64(ev.EvStart), int64(ev.EvEnd)
		start, end = &s, &e
	}
	if ev.Field != "" {
		field = &ev.Field
	}
	if ev.Method == extract.MethodModel {
		extraction, model, prompt = &ev.ExtractionID, &ev.Model, &ev.Prompt
	}
	mentions := max(ev.Mentions, 1)
	_, err = w.tx.Exec(ctx, `INSERT INTO graph_evidence (edge_id, page_id, document_version_id, chunk_id, url, source_kind, method,
		supporting_text, span_start, span_end, field_path, quoted, mentions, stage, state, role, evidence_date, extraction_id, model, prompt_version)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,nullif($14,''),nullif($15,''),nullif($16,''),$17,$18,$19,$20)`,
		edgeID, g.PageID, g.VersionID, chunkID, g.URL, ev.SourceKind, ev.Method, ev.Evidence, start, end, field,
		ev.QuotedOnly, mentions, ev.Stage, ev.State, ev.Role, ev.Date, extraction, model, prompt)
	if err != nil {
		return fmt.Errorf("storing evidence of %s: %w", ev.CanonicalKey(), err)
	}
	return nil
}

// NodeProps are the properties a node gets from its key alone (mention-only
// proposals, contributors, concepts and upgrades).
func NodeProps(n extract.Node) map[string]any {
	switch n.Type {
	case "Proposal":
		scheme, number, _ := strings.Cut(n.Key, "-")
		eco := "ethereum"
		if scheme == "BIP" {
			eco = "bitcoin"
		}
		return map[string]any{"ecosystem": eco, "number": number, "has_document": false}
	case "Contributor":
		ns, _, _ := strings.Cut(n.Key, ":")
		return map[string]any{"namespace": ns}
	case "Upgrade", "Concept":
		if eco, _, ok := strings.Cut(n.Key, ":"); ok && n.Type == "Upgrade" {
			return map[string]any{"ecosystem": eco}
		}
	}
	return map[string]any{}
}

// AliasNorm is an alias's normalized form, the part of the key the
// ontology's identity rules derive from a name.
func AliasNorm(typ, name string) string {
	switch typ {
	case "Proposal":
		if k, ok := extract.ProposalKey(name); ok {
			return k
		}
	case "Contributor":
		return extract.ContributorName(name)
	}
	return strings.Join(strings.Fields(strings.ToLower(extract.Fold(name))), " ")
}
