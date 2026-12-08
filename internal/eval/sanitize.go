package eval

// Sanitize returns a copy of r without free text that is not needed to
// recompute any metric (D-106): the answer, its missing-fact notes and
// refusal reason, citation snippets and fact statements, the verified
// claims (excerpts and forum speakers), the question and gold texts (they
// stay in eval/questions.json, keyed by ID), matched entities' display
// names and question text spans, and the raw graph context. It keeps every
// field that summarize and compare read: IDs, category, mode, configuration,
// job, status, ranked hits, answerability, partial flag, citation numbers,
// URLs and edge IDs, counts, usage and cost, timings, prompt and
// validation versions, the graph record (entity keys, types and match
// kind; fact edge IDs, types, endpoints and evidence URLs) and every
// computed fraction.
func Sanitize(r Result) Result {
	s := r
	s.Question, s.ExpectedAnswer, s.ExpectedFacts, s.OptionalFacts = "", "", nil, nil
	s.Answer, s.Missing, s.Reason, s.Claims, s.GraphRaw = "", nil, "", nil, nil
	if r.Citations != nil {
		s.Citations = make([]Citation, len(r.Citations))
		for i, c := range r.Citations {
			s.Citations[i] = Citation{N: c.N, URL: c.URL, EdgeID: c.EdgeID}
		}
	}
	if r.Graph != nil {
		g := *r.Graph
		g.Entities = make([]Entity, len(r.Graph.Entities))
		for i, e := range r.Graph.Entities {
			g.Entities[i] = Entity{ID: e.ID, Type: e.Type, Key: e.Key, Via: e.Via}
		}
		g.Facts = append([]GraphFact(nil), r.Graph.Facts...)
		g.CitedEdges = append([]int64(nil), r.Graph.CitedEdges...)
		s.Graph = &g
	}
	return s
}
