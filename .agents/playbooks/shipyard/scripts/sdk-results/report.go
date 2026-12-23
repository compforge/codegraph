package main

type sample struct {
	Diagnostics                     map[string]int `json:",omitempty"`
	Input                           string
	Missing, Unexpected, Confidence []string
	Added, Resolved                 []string
}

type total struct {
	Diagnostics                     int
	Cases, Passed                   int
	Missing, Unexpected, Confidence int
	Improved, Regressed             int
}

type report struct {
	Totals  map[string]*total
	Results map[string]sample
}

func (r report) record(group, key string, s sample) {
	r.Results[key] = s
	if r.Totals[group] == nil {
		r.Totals[group] = new(total)
	}
	r.Totals[group].record(s)
}

func (t *total) record(s sample) {
	t.Cases++
	for _, count := range s.Diagnostics {
		t.Diagnostics += count
	}
	if len(s.Missing)+len(s.Unexpected)+len(s.Confidence) == 0 {
		t.Passed++
	}
	t.Missing += len(s.Missing)
	t.Unexpected += len(s.Unexpected)
	t.Confidence += len(s.Confidence)
	if len(s.Resolved) > 0 {
		t.Improved++
	}
	if len(s.Added) > 0 {
		t.Regressed++
	}
}

// Compare findings as multisets. Fixing one target does not offset
// losing another, even when both revisions fail the same case.
func difference(a, b sample) []string {
	var out []string
	compare := func(kind string, now, old []string) {
		counts := map[string]int{}
		for _, v := range old {
			counts[v]++
		}
		for _, v := range now {
			if counts[v] == 0 {
				out = append(out, kind+" "+v)
			} else {
				counts[v]--
			}
		}
	}
	compare("missing", a.Missing, b.Missing)
	compare("unexpected", a.Unexpected, b.Unexpected)
	compare("confidence", a.Confidence, b.Confidence)
	return out
}
