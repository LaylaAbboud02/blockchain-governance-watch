package graph

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
)

// Verification thresholds for systematic failures (D-102).
const (
	maxTruncatedShare     = 0.02 // truncated responses of all extraction responses
	maxSchemaInvalidShare = 0.02 // schema-invalid responses of all extraction responses
	maxFailedJobShare     = 0.02 // failed graph_extract jobs of finished ones
)

// Check is one verification result.
type Check struct {
	Name   string
	Value  string
	Failed bool
}

// Report is the outcome of Verify.
type Report struct {
	Checks   []Check
	Failures []string
}

func (r *Report) add(name, value string, failed bool) {
	r.Checks = append(r.Checks, Check{Name: name, Value: value, Failed: failed})
	if failed {
		r.Failures = append(r.Failures, name+": "+value)
	}
}

// Format is the report as text.
func (r Report) Format() string {
	var b strings.Builder
	for _, c := range r.Checks {
		mark := "ok  "
		if c.Failed {
			mark = "FAIL"
		}
		fmt.Fprintf(&b, "%s %-44s %s\n", mark, c.Name, c.Value)
	}
	if len(r.Failures) == 0 {
		b.WriteString("All checks passed.\n")
	}
	return b.String()
}

// Verify checks the production graph: integrity (no edge without evidence,
// no obsolete or removed evidence, every chunk span holding exactly its
// supporting text in the same version), policy conformance (no model
// DEPENDS_ON, no devnet upgrade, no nickname concept, model provenance),
// systematic extraction failures (truncation, schema-invalid responses,
// failed jobs), coverage, the provider audit of model calls settled since
// `since` (Azure only, generation IDs) and spending against budgetUSD.
func Verify(ctx context.Context, pool *pgxpool.Pool, since string, budgetUSD float64) (Report, error) {
	var r Report
	sinceT := time.Time{}
	if since != "" {
		t, err := time.Parse(time.RFC3339, since)
		if err != nil {
			return r, fmt.Errorf("since: %w", err)
		}
		sinceT = t
	}
	one := func(q string, args ...any) (int64, error) {
		var n int64
		err := pool.QueryRow(ctx, q, args...).Scan(&n)
		return n, err
	}
	zero := func(name, q string, args ...any) error {
		n, err := one(q, args...)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		r.add(name, fmt.Sprint(n), n != 0)
		return nil
	}
	checks := []struct{ name, q string }{
		{"edges without evidence", `SELECT count(*) FROM graph_edges e WHERE NOT EXISTS (SELECT 1 FROM graph_evidence x WHERE x.edge_id = e.id)`},
		{"evidence of obsolete versions or removed pages", `SELECT count(*) FROM graph_evidence x JOIN pages p ON p.id = x.page_id
			JOIN document_versions v ON v.id = x.document_version_id
			WHERE p.removed_at IS NOT NULL OR v.version <> (SELECT max(version) FROM document_versions WHERE page_id = x.page_id)`},
		{"chunk evidence of another version or config", `SELECT count(*) FROM graph_evidence x JOIN chunks c ON c.id = x.chunk_id
			WHERE c.document_version_id <> x.document_version_id OR c.chunk_config <> 'B'`},
		{"chunk spans not equal to supporting text", `SELECT count(*) FROM graph_evidence x JOIN chunks c ON c.id = x.chunk_id
			WHERE x.span_end > octet_length(c.evidence_text)
			   OR convert_from(substring(convert_to(c.evidence_text, 'UTF8') FROM x.span_start + 1 FOR x.span_end - x.span_start), 'UTF8') <> x.supporting_text`},
		{"model evidence of another prompt", `SELECT count(*) FROM graph_evidence WHERE method = 'model' AND prompt_version <> '` + extract.PromptVersion + `'`},
		{"model DEPENDS_ON evidence (policy)", `SELECT count(*) FROM graph_evidence x JOIN graph_edges e ON e.id = x.edge_id WHERE e.type = 'DEPENDS_ON' AND x.method = 'model'`},
		{"model TARGETS outside developer calls", `SELECT count(*) FROM graph_evidence x JOIN graph_edges e ON e.id = x.edge_id JOIN pages p ON p.id = x.page_id
			WHERE e.type = 'TARGETS' AND x.method = 'model' AND p.site <> 'forkcast'`},
		{"devnet or testnet upgrade nodes", `SELECT count(*) FROM graph_nodes WHERE type = 'Upgrade' AND name ~* '(dev|test)[ _-]?net'`},
		{"malformed proposal keys", `SELECT count(*) FROM graph_nodes WHERE type = 'Proposal' AND key !~ '^(BIP|EIP|ERC)-[1-9][0-9]{0,3}$|^(BIP|EIP|ERC)-0$'`},
		{"proposal keys of 5 digits (malformed)", `SELECT count(*) FROM graph_nodes WHERE type = 'Proposal' AND key ~ '-[0-9]{5}$'`},
	}
	for _, c := range checks {
		if err := zero(c.name, c.q); err != nil {
			return r, err
		}
	}
	// Nickname concepts.
	pol, err := LoadPolicy(ctx, pool)
	if err != nil {
		return r, err
	}
	var nick []string
	for k := range pol.nicknames {
		nick = append(nick, k)
	}
	for k := range pol.titles {
		nick = append(nick, k)
	}
	if err := zero("model concepts that are proposal nicknames or titles", `SELECT count(*) FROM graph_evidence x JOIN graph_edges e ON e.id = x.edge_id
		JOIN graph_nodes n ON n.id = e.target_id WHERE x.method = 'model' AND n.type = 'Concept' AND n.key = ANY($1)`, nick); err != nil {
		return r, err
	}
	// Systematic extraction failures, from the cache and the job results.
	var responses, truncated int64
	if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE finish_reason = 'length') FROM graph_extractions WHERE prompt_version = $1`,
		extract.PromptVersion).Scan(&responses, &truncated); err != nil {
		return r, err
	}
	share := func(a, b int64) float64 {
		if b == 0 {
			return 0
		}
		return float64(a) / float64(b)
	}
	r.add("truncated responses", fmt.Sprintf("%d of %d (%.1f%%)", truncated, responses, 100*share(truncated, responses)), share(truncated, responses) > maxTruncatedShare)
	var used, invalid, succeeded, failed, other int64
	if err := pool.QueryRow(ctx, `SELECT coalesce(sum((result->>'model_calls')::int + (result->>'cache_hits')::int), 0),
			coalesce(sum((result->>'schema_invalid')::int), 0),
			count(*) FILTER (WHERE state = 'succeeded'), count(*) FILTER (WHERE state = 'failed'),
			count(*) FILTER (WHERE state NOT IN ('succeeded', 'failed'))
		FROM ai_jobs WHERE kind = $1 AND payload->>'policy' = $2`, JobKind, PolicyVersion).Scan(&used, &invalid, &succeeded, &failed, &other); err != nil {
		return r, err
	}
	r.add("schema-invalid responses (jobs)", fmt.Sprintf("%d of %d (%.1f%%)", invalid, used, 100*share(invalid, used)), share(invalid, used) > maxSchemaInvalidShare)
	r.add("failed graph_extract jobs", fmt.Sprintf("%d failed, %d succeeded, %d unfinished", failed, succeeded, other),
		share(failed, failed+succeeded) > maxFailedJobShare)
	// Coverage.
	var eligible, withGraph, enriched int64
	if err := pool.QueryRow(ctx, `WITH cur AS (SELECT DISTINCT ON (p.id) p.id AS page_id, v.id AS vid FROM pages p JOIN document_versions v ON v.page_id = p.id
			WHERE p.removed_at IS NULL AND p.site IN ('bips', 'bitcointalk', 'forkcast') ORDER BY p.id, v.version DESC)
		SELECT count(*), count(*) FILTER (WHERE EXISTS (SELECT 1 FROM graph_evidence x WHERE x.document_version_id = cur.vid)),
			count(*) FILTER (WHERE EXISTS (SELECT 1 FROM ai_jobs j WHERE j.kind = $1 AND j.state = 'succeeded' AND j.payload->>'policy' = $2
				AND (j.payload->>'version_id')::bigint = cur.vid))
		FROM cur`, JobKind, PolicyVersion).Scan(&eligible, &withGraph, &enriched); err != nil {
		return r, err
	}
	drift, err := IdentityDrift(ctx, pool)
	if err != nil {
		return r, err
	}
	r.add("nodes not under the current identity rules", fmt.Sprintf("%d", len(drift)), len(drift) > 0)
	r.add("coverage: current versions with graph evidence", fmt.Sprintf("%d of %d", withGraph, eligible), false)
	r.add("coverage: versions enriched by the model", fmt.Sprintf("%d of %d", enriched, eligible), false)
	var nodes, edges, evidence, modelEv int64
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM graph_nodes), (SELECT count(*) FROM graph_edges), (SELECT count(*) FROM graph_evidence),
		(SELECT count(*) FROM graph_evidence WHERE method = 'model')`).Scan(&nodes, &edges, &evidence, &modelEv); err != nil {
		return r, err
	}
	r.add("graph size", fmt.Sprintf("%d nodes, %d edges, %d evidence rows (%d model)", nodes, edges, evidence, modelEv), false)
	// Provider audit of extraction calls settled since the run started.
	// A settled call either answered (tokens counted, served_by and a
	// generation ID recorded) or was sent without any response (an
	// uncertain failure: no tokens, no provider, its estimate kept by the
	// ledger, D-98). Any provider but Azure is a privacy failure; an answer
	// without its audit record is an audit failure; unanswered calls stop
	// the run only when systematic.
	var settled, answered, azure, otherProvider, answeredWithGen, unanswered, open int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state = 'settled'),
			count(*) FILTER (WHERE state = 'settled' AND (input_tokens > 0 OR served_by IS NOT NULL OR generation_id IS NOT NULL)),
			count(*) FILTER (WHERE state = 'settled' AND lower(served_by) = 'azure'),
			count(*) FILTER (WHERE state = 'settled' AND served_by IS NOT NULL AND lower(served_by) <> 'azure'),
			count(*) FILTER (WHERE state = 'settled' AND (input_tokens > 0 OR served_by IS NOT NULL) AND generation_id IS NOT NULL),
			count(*) FILTER (WHERE state = 'settled' AND input_tokens = 0 AND served_by IS NULL AND generation_id IS NULL),
			count(*) FILTER (WHERE state = 'reserved')
		FROM ai_usage WHERE operation = 'extract' AND created_at >= $1`, sinceT).Scan(&settled, &answered, &azure, &otherProvider,
		&answeredWithGen, &unanswered, &open); err != nil {
		return r, err
	}
	r.add("audit: calls served by a provider other than Azure", fmt.Sprint(otherProvider), otherProvider != 0)
	r.add("audit: answered calls served by Azure", fmt.Sprintf("%d of %d answered", azure, answered), azure != answered)
	r.add("audit: answered calls with a generation ID", fmt.Sprintf("%d of %d", answeredWithGen, answered), answeredWithGen != answered)
	r.add("audit: sent calls without a response (estimate kept)", fmt.Sprintf("%d of %d settled", unanswered, settled),
		unanswered > max(2, settled*2/100))
	r.add("audit: open reservations", fmt.Sprint(open), false)
	// Every answered call is cached before the next, so a resumed batch
	// never pays for the same input twice. Unanswered calls (counted above)
	// have no response to cache and are not compared here.
	var cachedSince int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM graph_extractions WHERE created_at >= $1`, sinceT).Scan(&cachedSince); err != nil {
		return r, err
	}
	uncached := answered - cachedSince
	r.add("audit: answered calls without a cached response", fmt.Sprintf("%d (%d answered, %d cached)", max(uncached, 0), answered, cachedSince),
		uncached > max(2, answered/100))
	var spent float64
	if err := pool.QueryRow(ctx, `SELECT coalesce(sum(CASE state WHEN 'settled' THEN cost_usd WHEN 'reserved' THEN reserved_usd ELSE 0 END), 0)::float8 FROM ai_usage`).Scan(&spent); err != nil {
		return r, err
	}
	r.add("spending: ledger total", fmt.Sprintf("$%.6f of $%.2f", spent, budgetUSD), budgetUSD > 0 && spent > budgetUSD+1e-9)
	return r, nil
}
