package core

import (
	"bytes"
	"slices"
	"strings"
)

const (
	redacted  = "[secret]"
	minSecret = 4 // shorter secrets are only replaced in their own fields
)

// Redacted stands for a secret on the timeline.
const Redacted = redacted

// hideable leaves out the secrets that are too short to be recognised in a text.
func hideable(secrets []string) []string {
	return slices.DeleteFunc(slices.Clone(secrets), func(s string) bool { return len(s) < minSecret })
}

// forms are the ways in which the board may print the secrets: with either line end, and without the last one.
func forms(secrets []string) []string {
	var all []string
	for _, s := range secrets {
		if !strings.ContainsAny(s, "\r\n") {
			all = append(all, s)
			continue
		}
		lf := strings.ReplaceAll(s, "\r\n", "\n")
		all = append(all, s, lf, strings.ReplaceAll(lf, "\n", "\r\n"), strings.TrimRight(s, "\r\n"))
	}
	all = hideable(all)
	slices.Sort(all)
	return slices.Compact(all)
}

// span is a range of a text.
type span struct{ from, to int }

// find marks every place in text that belongs to a secret, also where secrets overlap. If more is set, the text goes on
// later, so its end is marked too when a secret may have begun there. Only secrets that begin before limit count.
func find(text []byte, secrets []string, more bool, limit int) []span {
	var found []span
	end := len(text) // where the longest beginning of a secret starts
	for _, s := range secrets {
		for at := 0; at < limit; at++ {
			i := bytes.Index(text[at:], []byte(s))
			if i < 0 || at+i >= limit {
				break
			}
			at += i
			found = append(found, span{at, at + len(s)})
		}
		if !more {
			continue
		}
		for at := max(0, len(text)-len(s)+1); at < min(end, limit); at++ {
			if text[at] == s[0] && string(text[at:]) == s[:len(text)-at] {
				end = at
			}
		}
	}
	if end < len(text) {
		found = append(found, span{end, len(text)})
	}
	// "secret" is a possible password: do not mark it inside a mark that is there already.
	found = slices.DeleteFunc(found, func(s span) bool {
		around := text[max(0, s.from-len(redacted)+1):min(len(text), s.to+len(redacted)-1)]
		i := bytes.Index(around, []byte(redacted))
		start := max(0, s.from-len(redacted)+1) + i
		return i >= 0 && start <= s.from && s.to <= start+len(redacted)
	})
	return merge(found)
}

// merge sorts spans, and joins those that touch or overlap.
func merge(spans []span) []span {
	slices.SortFunc(spans, func(a, b span) int { return a.from - b.from })
	joined := spans[:0]
	for _, s := range spans {
		if n := len(joined); n > 0 && s.from <= joined[n-1].to {
			joined[n-1].to = max(joined[n-1].to, s.to)
		} else {
			joined = append(joined, s)
		}
	}
	return joined
}

// show returns text[from:to] with one mark for each span in it.
func show(text []byte, spans []span, from, to int) []byte {
	out := make([]byte, 0, to-from)
	at := from
	for _, s := range spans {
		start, end := max(s.from, from), min(s.to, to)
		if start >= end {
			continue
		}
		out = append(append(out, text[at:start]...), redacted...)
		at = end
	}
	return append(out, text[at:to]...)
}

// Hide replaces the secrets in a text that is complete. Secrets of fewer than 4 bytes stay.
func Hide(text []byte, secrets []string) []byte {
	all := forms(secrets)
	if len(all) == 0 {
		return text
	}
	return show(text, find(text, all, false, len(text)), 0, len(text))
}

// reach is how many bytes around a part can belong to the same secret as the part.
func reach(secrets []string) (n int) {
	for _, s := range forms(secrets) {
		n = max(n, len(s)-1)
	}
	return n
}

// scrub removes secret values from a text, such as an error message of an outside program.
func scrub(text string, secrets []string) string { return string(Hide([]byte(text), secrets)) }

// shares says whether a text and a secret have a part of 4 bytes or more in common.
func shares(text string, secrets []string) bool {
	return slices.ContainsFunc(forms(secrets), func(s string) bool {
		for i := 0; i+minSecret <= len(s); i++ {
			if strings.Contains(text, s[i:i+minSecret]) {
				return true
			}
		}
		return false
	})
}

// Masker hides secrets in a stream of bytes that is shown in pieces, such as the lines of the serial log. It sees a
// secret also when a piece ends in the middle of it.
type Masker struct {
	total int64  // how many bytes it has taken
	seen  []byte // the last of them, unchanged
	old   []ended
	rests [][2]int64 // where it hid the rest of a secret of a run that had ended, as positions in the stream
}

// ended are the secrets of a run that is over. Only the rest of one that was being printed at its end is hidden.
type ended struct {
	secrets []string
	since   int // bytes that came after the run
}

const (
	maskerMemory = 4 << 10 // also covers most secrets that are given while the board prints them
	maskerRests  = 100
)

// Inside says whether the stream would stop in the middle of a secret after this text.
func (m *Masker) Inside(text []byte, secrets []string) bool {
	all := slices.Concat(m.seen, text)
	inside := func(secrets []string, limit int) bool {
		for _, s := range secrets {
			for at := max(0, len(all)-len(s)+1); at < limit; at++ {
				if all[at] == s[0] && string(all[at:]) == s[:len(all)-at] {
					return true
				}
			}
		}
		return false
	}
	return inside(forms(secrets), len(all)) ||
		slices.ContainsFunc(m.old, func(o ended) bool { return inside(o.secrets, len(m.seen)-o.since) })
}

// Next takes the next piece of the stream, and returns its first n bytes without secrets.
func (m *Masker) Next(text []byte, n int, secrets []string) []byte {
	all, from := slices.Concat(m.seen, text), len(m.seen)
	spans := find(all, forms(secrets), true, len(all))
	for _, o := range m.old {
		for _, s := range find(all, o.secrets, true, from-o.since) {
			spans = append(spans, s)
			start := m.total - int64(from)
			m.rests = append(m.rests, [2]int64{start + int64(s.from), start + int64(s.to)})
		}
	}
	m.rests = m.rests[max(0, len(m.rests)-maskerRests):]
	m.total += int64(len(text))
	out := show(all, merge(spans), from, from+n)
	keep := max(maskerMemory, m.Reach(secrets))
	m.seen = append(m.seen[:0], all[max(0, len(all)-keep):]...)
	for i := range m.old {
		m.old[i].since += len(text)
	}
	m.old = slices.DeleteFunc(m.old, func(o ended) bool { return o.since >= reach(o.secrets) })
	return out
}

// Reach is how many bytes on both sides of a part of the stream Part needs to see.
func (m *Masker) Reach(secrets []string) int {
	n := reach(secrets)
	for _, o := range m.old {
		n = max(n, reach(o.secrets))
	}
	return n
}

// Part returns text[from:to] without what belongs to a secret, also to one that is only partly in there. The text
// starts at position at of the stream.
func (m *Masker) Part(text []byte, at int64, from, to int, secrets []string) string {
	spans := find(text, forms(secrets), true, len(text))
	for _, o := range m.old {
		spans = append(spans, find(text, o.secrets, true, int(m.total-int64(o.since)-at))...)
	}
	for _, r := range m.rests {
		if s := (span{int(max(r[0]-at, 0)), int(min(r[1]-at, int64(len(text))))}); s.from < s.to {
			spans = append(spans, s)
		}
	}
	return string(show(text, merge(spans), from, to))
}

// EndRun says that the run with these secrets ended here in the stream.
func (m *Masker) EndRun(secrets []string) {
	if all := forms(secrets); len(all) > 0 {
		m.old = append(m.old, ended{secrets: all})
	}
}
