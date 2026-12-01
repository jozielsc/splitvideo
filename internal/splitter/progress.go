package splitter

// tracker converts per-stage fractions into a fraction of the whole file.
type tracker struct {
	src    string
	fn     func(Progress)
	starts map[Stage]float64
	widths map[Stage]float64
	last   float64
}

func newTracker(src string, convert bool, fn func(Progress)) *tracker {
	type sw struct {
		s Stage
		w float64
	}
	stages := []sw{{StageAnalyze, 0.15}}
	if convert {
		stages = append(stages, sw{StageConvert, 0.45})
	}
	// Split and Copy are alternatives and share the same slot.
	stages = append(stages, sw{StageSplit, 0.25}, sw{StageVerify, 0.1}, sw{StageHash, 0.15})
	var total float64
	for _, s := range stages {
		total += s.w
	}
	t := &tracker{src: src, fn: fn, starts: map[Stage]float64{}, widths: map[Stage]float64{}}
	var acc float64
	for _, s := range stages {
		t.starts[s.s] = acc / total
		t.widths[s.s] = s.w / total
		acc += s.w
	}
	t.starts[StageCopy], t.widths[StageCopy] = t.starts[StageSplit], t.widths[StageSplit]
	t.starts[StageDone], t.widths[StageDone] = 1, 0
	return t
}

// set reports progress f (0..1) within stage s. The overall fraction never
// goes backwards (a retried cut keeps the bar where it was).
func (t *tracker) set(s Stage, f float64) {
	if t.fn == nil {
		return
	}
	f = min(max(f, 0), 1)
	overall := t.starts[s] + t.widths[s]*f
	if s == StageDone {
		overall = 1
	}
	if overall < t.last {
		overall = t.last
	}
	t.last = overall
	t.fn(Progress{Source: t.src, Stage: s, Fraction: overall})
}
