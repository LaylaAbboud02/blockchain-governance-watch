package graph

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
)

// PolicyVersion identifies the production filtering policy (D-102). The
// owner accepted extract_v3 with documented limitations (validation
// precision 0.70 < 0.85) and chose a conservative policy for the production
// graph instead of another tuning cycle. The policy applies only to model
// edges, after extract_v3's validation; structured and mention edges are
// never filtered. It is versioned apart from the prompt: the cached
// extract_v3 responses stay as they are, and a new policy version re-filters
// them without a model call.
//
// graph_policy_v1:
//  1. Model DEPENDS_ON edges are excluded (6 of the validation sample's 28
//     false positives were deployment citations typed as dependencies;
//     dependencies come from the BIP "Requires" field, deterministically).
//  2. A concept that is a proposal's nickname (annotation rules v2.1 §2.3–2.4)
//     or a stored BIP's own title is excluded: such names identify a
//     proposal, never an independent concept.
//  3. TARGETS edges are kept only from developer-call chunks and only when
//     the quote itself holds the proposal number, the upgrade name and the
//     stage (re-checked here whatever validator produced the edge).
const PolicyVersion = "graph_policy_v1"

// proposalNicknames are the concept keys of the nicknames that annotation
// rules v2.1 (§2.3–2.4) name as proposals, not concepts, plus the
// SIGHASH_ANYPREVOUT spelling of ANYPREVOUT (regression sample XA43).
var proposalNicknames = []string{"Taproot", "FOCIL", "ANYPREVOUT", "SIGHASH_ANYPREVOUT", "Pay to Anchor", "P2A", "Dandelion", "ePBS", "BAL", "Lucid"}

// Policy filters model edges for the production graph.
type Policy struct {
	Version   string
	nicknames map[string]bool
	titles    map[string]string // concept key -> BIP key whose title it is
}

// NewPolicy is graph_policy_v1 with the given BIP titles (key -> title).
func NewPolicy(bipTitles map[string]string) Policy {
	p := Policy{Version: PolicyVersion, nicknames: map[string]bool{}, titles: map[string]string{}}
	for _, n := range proposalNicknames {
		p.nicknames[extract.ConceptKey(n)] = true
	}
	for bip, t := range bipTitles {
		if k := extract.ConceptKey(t); k != "" {
			p.titles[k] = bip
		}
	}
	return p
}

// LoadPolicy builds the policy with the titles of the latest BIP versions.
func LoadPolicy(ctx context.Context, pool *pgxpool.Pool) (Policy, error) {
	rows, err := pool.Query(ctx, `SELECT DISTINCT ON (p.id) v.fields->>'bip', coalesce(v.fields->>'title', '')
		FROM pages p JOIN document_versions v ON v.page_id = p.id WHERE p.site = 'bips' AND p.removed_at IS NULL
		ORDER BY p.id, v.version DESC`)
	if err != nil {
		return Policy{}, fmt.Errorf("loading BIP titles: %w", err)
	}
	defer rows.Close()
	titles := map[string]string{}
	for rows.Next() {
		var n, t *string
		if err := rows.Scan(&n, &t); err != nil {
			return Policy{}, err
		}
		if n == nil || t == nil || *t == "" {
			continue
		}
		if k, ok := extract.ProposalKey("BIP " + *n); ok {
			titles[k] = *t
		}
	}
	return NewPolicy(titles), rows.Err()
}

// Drop reasons.
const (
	DropModelDependsOn  = "model DEPENDS_ON excluded"
	DropNickname        = "concept is a proposal nickname"
	DropProposalTitle   = "concept is a proposal's own title"
	DropTargetsSite     = "TARGETS outside a developer call"
	DropTargetsEvidence = "TARGETS evidence incomplete"
)

// Filter returns the edges the production graph keeps, and the dropped
// ones by reason. Only model edges are ever dropped.
func (p Policy) Filter(edges []extract.Edge, site string) ([]extract.Edge, map[string]int) {
	var kept []extract.Edge
	dropped := map[string]int{}
	for _, e := range edges {
		if reason := p.reason(e, site); reason != "" {
			dropped[reason]++
			continue
		}
		kept = append(kept, e)
	}
	return kept, dropped
}

func (p Policy) reason(e extract.Edge, site string) string {
	if e.Method != extract.MethodModel {
		return ""
	}
	switch {
	case e.Type == extract.DependsOn:
		return DropModelDependsOn
	case e.Target.Type == "Concept" && p.nicknames[e.Target.Key]:
		return DropNickname
	case e.Target.Type == "Concept" && p.titles[e.Target.Key] != "":
		return DropProposalTitle
	case e.Type == extract.Targets && site != "forkcast":
		return DropTargetsSite
	case e.Type == extract.Targets && extract.TargetsStated(e) != "":
		return DropTargetsEvidence
	}
	return ""
}

// FormatDropped is a stable one-line summary of drop counts.
func FormatDropped(d map[string]int) string {
	keys := make([]string, 0, len(d))
	for k := range d {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s: %d", k, d[k])
	}
	return strings.Join(parts, "; ")
}
