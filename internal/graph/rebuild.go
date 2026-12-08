package graph

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
)

// Identity corrections (M2 correction batch, 2026-12-08). When an identity
// rule changes (an initial is no longer a name word; reviewed upgrade
// aliases), the stored graph still holds nodes keyed by the old rule. A
// cache-only rebuild rewrites each affected version through the normal
// extraction path: the same chunks, the same cached model responses, the
// same validation and policy, only the node keys change. It never calls a
// model: a missing cached response stops the version (ErrCacheMiss) and
// nothing of it is written.

// ErrCacheMiss means a cache-only extraction found no cached response for
// an input; the version is left unchanged.
var ErrCacheMiss = errors.New("no cached response for this exact input: a cache-only rebuild never calls the model")

// Drift is a stored node, or one alias of it, whose key the current identity
// rules would change.
type Drift struct {
	NodeID int64  `json:"node_id"`
	Type   string `json:"type"`
	Key    string `json:"key"`
	Alias  string `json:"alias,omitempty"` // the contributor label that now normalizes elsewhere
	NewKey string `json:"new_key"`
}

// IdentityDrift lists the stored nodes not under the current identity rules:
// Upgrade nodes whose key is a reviewed alias of another upgrade, and
// Contributor nodes with a label (alias) that now normalizes to another key.
func IdentityDrift(ctx context.Context, pool *pgxpool.Pool) ([]Drift, error) {
	var out []Drift
	rows, err := pool.Query(ctx, `SELECT id, key FROM graph_nodes WHERE type = 'Upgrade' ORDER BY key`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var d Drift
		if err := rows.Scan(&d.NodeID, &d.Key); err != nil {
			rows.Close()
			return nil, err
		}
		if c := extract.CanonicalUpgradeKey(d.Key); c != d.Key {
			d.Type, d.NewKey = "Upgrade", c
			out = append(out, d)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = pool.Query(ctx, `SELECT n.id, n.key, a.alias FROM graph_aliases a JOIN graph_nodes n ON n.id = a.node_id
		WHERE n.type = 'Contributor' ORDER BY n.key, a.alias`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d Drift
		if err := rows.Scan(&d.NodeID, &d.Key, &d.Alias); err != nil {
			return nil, err
		}
		ns, _, _ := strings.Cut(d.Key, ":")
		if k := extract.ContributorKey(ns, d.Alias); k != d.Key {
			d.Type, d.NewKey = "Contributor", k
			out = append(out, d)
		}
	}
	return out, rows.Err()
}

// AffectedVersions returns the current versions whose graph holds evidence
// on an edge of a drifted node, in ascending order.
func AffectedVersions(ctx context.Context, pool *pgxpool.Pool, drift []Drift) ([]int64, error) {
	ids := make([]int64, 0, len(drift))
	for _, d := range drift {
		ids = append(ids, d.NodeID)
	}
	rows, err := pool.Query(ctx, `SELECT DISTINCT x.document_version_id FROM graph_evidence x JOIN graph_edges e ON e.id = x.edge_id
		WHERE e.source_id = ANY($1) OR e.target_id = ANY($1) ORDER BY 1`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// RebuildResult is the outcome of a cache-only rebuild of one version.
type RebuildResult struct {
	VersionID int64  `json:"version_id"`
	Result    Result `json:"result"`
	Error     string `json:"error,omitempty"`
}

// Rebuild rewrites each version from the extraction cache under the current
// identity rules and the production policy. x must be cache-only. A version
// that fails (a cache miss, an obsolete version) is reported and left as it
// was; the others are written.
func Rebuild(ctx context.Context, x *Extractor, versions []int64) ([]RebuildResult, error) {
	if !x.CacheOnly {
		return nil, errors.New("rebuild needs a cache-only extractor")
	}
	out := make([]RebuildResult, 0, len(versions))
	for _, id := range versions {
		res, err := x.ExtractVersion(ctx, 0, Payload{VersionID: id, Config: Config, Chunker: chunk.Version,
			Model: x.Cfg.Extract.Model, Prompt: extract.PromptVersion, Policy: PolicyVersion}, nil)
		r := RebuildResult{VersionID: id, Result: res}
		switch {
		case err != nil:
			r.Error = err.Error()
		case res.ModelCalls > 0: // cannot happen with CacheOnly; checked anyway
			return out, fmt.Errorf("version %d made %d model calls in a cache-only rebuild", id, res.ModelCalls)
		case res.Skipped != "":
			r.Error = "skipped: " + res.Skipped
		}
		out = append(out, r)
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
	}
	return out, nil
}

// MoveStaleContributorAliases removes a contributor label from a node whose
// key it no longer normalizes to, but only when the node it now belongs to
// already holds the same label (written there by the rebuild): the spelling
// is kept, on the right node. It returns the labels moved and the labels
// left in place because their new node does not hold them (none expected).
func MoveStaleContributorAliases(ctx context.Context, pool *pgxpool.Pool) (moved, kept []Drift, err error) {
	drift, err := IdentityDrift(ctx, pool)
	if err != nil {
		return nil, nil, err
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		for _, d := range drift {
			if d.Type != "Contributor" {
				continue
			}
			tag, err := tx.Exec(ctx, `DELETE FROM graph_aliases a WHERE a.node_id = $1 AND a.alias = $2
				AND EXISTS (SELECT 1 FROM graph_aliases b JOIN graph_nodes n ON n.id = b.node_id
				            WHERE n.type = 'Contributor' AND n.key = $3 AND b.alias = $2)`, d.NodeID, d.Alias, d.NewKey)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 1 {
				moved = append(moved, d)
			} else {
				kept = append(kept, d)
			}
		}
		return nil
	})
	sort.Slice(moved, func(i, j int) bool { return moved[i].Key+moved[i].Alias < moved[j].Key+moved[j].Alias })
	return moved, kept, err
}
