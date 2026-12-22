// Package diagnostics handles allowlisted telemetry only. No RPC bodies or tool outputs.
package diagnostics

import (
	"context"
	"time"
)

type Counts struct {
	Input     *int64 `json:"inputTokens"`
	Cached    *int64 `json:"cachedInputTokens"`
	Output    *int64 `json:"outputTokens"`
	Reasoning *int64 `json:"reasoningOutputTokens"`
	Total     *int64 `json:"totalTokens"`
}

func (c *Counts) fields() []**int64 {
	return []**int64{&c.Input, &c.Cached, &c.Output, &c.Reasoning, &c.Total}
}

type Settings struct {
	Model  *string `json:"model"`
	Effort *string `json:"reasoningEffort"`
	Tier   *string `json:"serviceTier"`
}

type Input struct {
	Bytes int64  `json:"promptBytes"`
	Count int    `json:"attachmentCount"`
	Size  *int64 `json:"attachmentBytes"`
}

type Context struct {
	Task       string `json:"taskId"`
	Phase      string `json:"phase"`
	Initiator  string `json:"initiator"`
	Source     string `json:"source"`
	Reason     string `json:"reasonCode"`
	Parent     string `json:"parentTurnId,omitempty"`
	Split      int    `json:"splitItem,omitempty"`
	Attempt    int    `json:"attempt,omitempty"`
	Progressed *bool  `json:"progressed,omitempty"`
}

type Route struct {
	From string `json:"fromModel"`
	To   string `json:"toModel"`
}

type Start struct {
	Context
	Mode      string    `json:"turnPhase"`
	Action    string    `json:"threadAction"`
	Requested Settings  `json:"requested"`
	Settings  Settings  `json:"threadSettings"`
	Initial   Input     `json:"initial"`
	Started   time.Time `json:"startedAt"`
}

type Turn struct {
	Start
	Counts
	Thread    string   `json:"threadId"`
	ID        string   `json:"turnId"`
	Confirmed Settings `json:"confirmed"`
	Routes    []Route  `json:"modelRoutes,omitempty"`
	Steer     *Input   `json:"steer,omitempty"`
	Tools     *int64   `json:"toolCallCount"`
	Duration  *int64   `json:"turnDurationMs"`
	Status    string   `json:"status"`
	Gap       string   `json:"qualityReason,omitempty"`
	Quality   string   `json:"quality"`
}

type Sample struct {
	Total Counts `json:"total"`
	Last  Counts `json:"last"`
}

type Event struct {
	Task, Thread, ID string
	Start            *Start
	Sample           *Sample
	Status, Gap      string
	Duration, Tools  *int64
	Steer            *Input
	Route            *Route
}

type Checkpoint struct {
	Current string
	High    Counts
	// 缺字段时仅在同一轮保留原基线，补报仍须满足累计差值等于 last。
	Missing uint8 `json:",omitempty"`
}

type Store interface {
	SaveUsage(context.Context, Event) error
	ReadUsage(context.Context, string) ([]Turn, error)
}

func (t *Turn) Mark(reason string) {
	if t.Gap == "" {
		t.Gap = reason
	}
}

// Apply runs with the thread checkpoint locked. Only accept a delta if the
// last sample corroborates it. A missed interval never belongs to a new turn by default.
func (t *Turn) Apply(cp *Checkpoint, e Event) {
	if e.Start != nil && t.ID == "" {
		*t = Turn{Start: *e.Start, Thread: e.Thread, ID: e.ID, Status: "running"}
		fresh := cp.Current == "" && cp.High.Total == nil
		for i, h := range cp.High.fields() {
			if cp.Missing&(1<<i) != 0 {
				*h = nil
			}
		}
		cp.Missing = 0
		cp.Current = e.ID
		if e.Start.Action == "start" && fresh {
			zero := int64(0)
			cp.High = Counts{&zero, &zero, &zero, &zero, &zero}
		}
	}
	if e.Gap != "" {
		t.Mark(e.Gap)
	}
	if e.Status != "" && t.Status == "running" {
		t.Status = e.Status
		t.Duration = e.Duration
	}
	if e.Tools != nil && (t.Tools == nil || *e.Tools > *t.Tools) {
		t.Tools = e.Tools
	}
	if e.Steer != nil {
		t.Steer = e.Steer
	}
	if e.Route != nil && len(t.Routes) < 32 && (len(t.Routes) == 0 || t.Routes[len(t.Routes)-1] != *e.Route) {
		t.Routes = append(t.Routes, *e.Route)
		t.Confirmed.Model = &e.Route.To
	}
	if e.Sample == nil {
		return
	}
	s := e.Sample
	if cp.Current != t.ID {
		if s.Total.Total == nil || cp.High.Total == nil || *s.Total.Total > *cp.High.Total {
			t.Mark("late_sample")
		}
		return
	}
	total, previous := s.Total.Total, cp.High.Total
	same := total != nil && previous != nil && *total == *previous
	if total != nil && previous != nil && *total < *previous {
		t.Mark("counter_regression")
		return
	}
	// 逐字段去重。总量相同的补报可能只更新缓存或推理等子项。
	highs, lasts, values := cp.High.fields(), s.Last.fields(), t.Counts.fields()
	for i, field := range s.Total.fields() {
		n, h, last := *field, *highs[i], *lasts[i]
		bit := uint8(1 << i)
		missing := cp.Missing&bit != 0
		if n == nil || *n < 0 || (h != nil && *n < *h) {
			t.Mark("invalid_counter")
			if n == nil {
				cp.Missing |= bit
			}
			continue
		}
		if h != nil && *n == *h && !missing && (*values[i] != nil || (same && *previous != 0)) {
			continue
		}
		if last == nil {
			cp.Missing |= bit
			t.Mark("unverified_baseline")
			continue
		}
		cp.Missing &^= bit
		*highs[i] = n
		if h == nil || *last < 0 || *n-*h != *last {
			t.Mark("unverified_baseline")
			continue
		}
		sum := *last
		if old := *values[i]; old != nil {
			sum += *old
		}
		*values[i] = &sum
	}
	if t.Cached != nil && t.Input != nil && *t.Cached > *t.Input {
		t.Mark("invalid_cache")
	}
}
