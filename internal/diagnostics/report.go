package diagnostics

import "time"

type Filter struct {
	Phase, Source, Initiator, TurnID string
	Cursor, Limit                    int
}

type Continuations struct {
	Plan        int `json:"plan"`
	Development int `json:"development"`
	Total       int `json:"total"`
}

type Detail struct {
	Turn
	Continuations Continuations `json:"continuationCounts"`
}

type Summary struct {
	Counts
	N                              int      `json:"turnCount"`
	Coverage                       int      `json:"cacheCoverage"`
	Hit                            *float64 `json:"cacheHitRate"`
	Automatic                      *float64 `json:"automaticTokenShare"`
	Continued                      *float64 `json:"continuationTokenShare"`
	input, cached, auto, continued int64
}

type Report struct {
	Task      string              `json:"taskId"`
	Since     *time.Time          `json:"since"`
	Summary   Summary             `json:"summary"`
	Phase     map[string]*Summary `json:"byPhase"`
	Source    map[string]*Summary `json:"bySource"`
	Initiator map[string]*Summary `json:"byInitiator"`
	Quality   map[string]int      `json:"coverage"`
	Turns     []Detail            `json:"turns"`
	Counts    Continuations       `json:"continuationCounts"`
	Next      int                 `json:"nextCursor,omitempty"`
	Lost      uint64              `json:"processDroppedEvents"`
}

func ratio(a, b int64) *float64 {
	if b <= 0 {
		return nil
	}
	v := float64(a) / float64(b)
	return &v
}

func (s *Summary) add(t Turn) {
	s.N++
	dest := s.Counts.fields()
	for i, f := range t.Counts.fields() {
		if *f != nil {
			if *dest[i] == nil {
				*dest[i] = new(int64)
			}
			**dest[i] += **f
		}
	}
	if t.Input != nil && t.Cached != nil && *t.Cached <= *t.Input && t.Gap == "" {
		s.Coverage++
		s.input += *t.Input
		s.cached += *t.Cached
		s.Hit = ratio(s.cached, s.input)
	}
	if t.Total != nil {
		if t.Initiator == "automatic" {
			s.auto += *t.Total
		}
		if t.Source == "plan_continuation" || t.Source == "development_continuation" {
			s.continued += *t.Total
		}
		s.Automatic = ratio(s.auto, *s.Total)
		s.Continued = ratio(s.continued, *s.Total)
	}
}

func group(m map[string]*Summary, k string, t Turn) {
	if k == "" {
		k = "unknown"
	}
	if m[k] == nil {
		m[k] = &Summary{}
	}
	m[k].add(t)
}

func Build(task string, rows []Turn, f Filter, lost uint64) Report {
	r := Report{Task: task, Lost: lost, Phase: map[string]*Summary{}, Source: map[string]*Summary{}, Initiator: map[string]*Summary{}, Quality: map[string]int{}, Turns: []Detail{}}
	if len(rows) > 0 {
		r.Since = &rows[0].Started
	}
	if f.Limit <= 0 || f.Limit > 100 {
		f.Limit = 50
	}
	var positions []int
	for i, t := range rows {
		switch {
		case t.Status == "running" && t.Gap == "":
			t.Quality = "collecting"
		case t.Total == nil && t.Input == nil && t.Cached == nil && t.Output == nil && t.Reasoning == nil:
			t.Quality = "unknown"
		case t.Gap != "" || t.Total == nil || t.Input == nil || t.Cached == nil || t.Output == nil || t.Reasoning == nil:
			t.Quality = "partial"
		default:
			t.Quality = "complete"
		}
		r.Quality[t.Quality]++
		r.Summary.add(t)
		group(r.Phase, t.Phase, t)
		group(r.Source, t.Source, t)
		group(r.Initiator, t.Initiator, t)
		switch t.Source {
		case "plan_continuation":
			r.Counts.Plan++
		case "development_continuation":
			r.Counts.Development++
		}
		r.Counts.Total = r.Counts.Development + r.Counts.Plan
		if (f.Cursor > 0 && i >= f.Cursor) || (f.Phase != "" && t.Phase != f.Phase) || (f.Source != "" && t.Source != f.Source) || (f.Initiator != "" && t.Initiator != f.Initiator) || (f.TurnID != "" && t.ID != f.TurnID) {
			continue
		}
		positions = append(positions, i)
		r.Turns = append(r.Turns, Detail{t, r.Counts})
		if len(r.Turns) > f.Limit {
			// Number of earlier rows, independent of appends to the same task.
			r.Next = positions[1]
			positions = positions[1:]
			r.Turns = r.Turns[1:]
		}
	}
	for i, j := 0, len(r.Turns)-1; i < j; i, j = i+1, j-1 {
		r.Turns[i], r.Turns[j] = r.Turns[j], r.Turns[i]
	}
	return r
}
