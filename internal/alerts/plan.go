package alerts

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/install"
)

// Message pacing. The hard limits: an intermittent problem never
// reopens a burst, and MaxPerDay caps everything.
const (
	// RemindEvery: a problem that lasts is reminded once a day.
	RemindEvery = 24 * time.Hour
	// ResolveAfter: a problem absent from ResolveAfter consecutive checks
	// is resolved. A single absence is not enough: a service that
	// restarts every other check sends neither a burst nor a "resolved".
	ResolveAfter = 2
	// FlapWindow: a "resolved" problem that comes back less than FlapWindow
	// after the last time it was seen is reopened without a message, and
	// becomes intermittent.
	FlapWindow = time.Hour
	// FlapFor: a problem stays intermittent for FlapFor after its last
	// reopening. In the meantime, it needs FlapClean clean checks
	// (1 h at 5-minute intervals) before "resolved", and it sends
	// no more than one "resolved" per FlapFor.
	FlapFor   = 24 * time.Hour
	FlapClean = 12
	// MaxPerDay: at most MaxPerDay messages per key and per channel over 24 h
	// sliding; the surplus is held (and logged by Check).
	MaxPerDay = 4
	capWindow = 24 * time.Hour
)

// Certificate stages: each sends its message, the next is more serious.
const (
	Stage14Days     = "14d"
	Stage3Days      = "3d"
	StageExpired    = "expired"
	StageUnreadable = "unreadable"
)

// Disk stages: 80 % used is said once, 90 % again (and reminded).
const (
	StageDiskFilling = "disk-80"
	StageDiskFull    = "disk-90"
)

// stageRank ranks the stages: moving to a more serious stage sends a
// "problem" again. An unknown stage (or none) is 0.
func stageRank(s string) int {
	switch s {
	case Stage14Days, StageDiskFilling:
		return 1
	case Stage3Days, StageDiskFull:
		return 2
	case StageExpired:
		return 3
	}
	return 0
}

// Problem is a problem found by Detect. Key identifies it from one
// check to the next; Repeat 0: never reminded; Event: an event
// (an update that rolled back), which is not "resolved".
type Problem struct {
	Key, Title, Detail, Fix, Stage string
	Repeat                         time.Duration
	Event                          bool
	// Keep: not a problem. What Detect could not read: Plan keeps
	// as they are, without a message or a "resolved", the entries whose key
	// starts with Key.
	Keep bool
}

// Entry is what the state keeps of a problem (an episode):
//   - Since: its start; LastSeen: the last check that saw it;
//   - Sent: per channel, the last "problem" or "reminder" (or the one
//     held by the cap); Muted: the channels whose "problem" was
//     held, which therefore do not receive a "resolved";
//   - ResolvedSent: the channels that received "resolved"; ResolvedAt: the
//     last "resolved" sent; HeldResolved: "resolved" held by the
//     cap, already logged;
//   - Absent: the consecutive checks without it;
//   - FlapUntil: intermittent until then;
//   - Rank: the highest stage announced in the episode; a lower stage
//     (unreadable) never lowers it.
type Entry struct {
	Problem
	Since        time.Time
	Sent         map[string]time.Time
	Absent       int
	ResolvedSent map[string]bool
	ResolvedAt   time.Time       `json:",omitempty"`
	LastSeen     time.Time       `json:",omitempty"`
	FlapUntil    time.Time       `json:",omitempty"`
	Rank         int             `json:",omitempty"`
	Muted        map[string]bool `json:",omitempty"`
	HeldResolved map[string]bool `json:",omitempty"`
}

func (e *Entry) flapping(now time.Time) bool { return now.Before(e.FlapUntil) }

// resolveAfter: the consecutive absences needed before "resolved".
func (e *Entry) resolveAfter(now time.Time) int {
	if e.flapping(now) {
		return FlapClean
	}
	return ResolveAfter
}

func (e *Entry) clone() *Entry {
	if e == nil {
		return nil
	}
	c := *e
	c.Sent = maps.Clone(e.Sent)
	c.ResolvedSent = maps.Clone(e.ResolvedSent)
	c.Muted = maps.Clone(e.Muted)
	c.HeldResolved = maps.Clone(e.HeldResolved)
	if c.Sent == nil {
		c.Sent = map[string]time.Time{}
	}
	return &c
}

// stateVersion 3: LastSeen, FlapUntil, Rank, Muted, HeldResolved and
// History. Versions 1 and 2 are readable (LoadState fills in LastSeen and Rank).
const stateVersion = 3

// State is the state kept on disk (StatePath) between two checks.
//   - Recent keeps, for FlapWindow after their last pass, the
//     problems whose "resolved" went out: if they come back, they are
//     reopened without a message;
//   - History: the sends of each key, per channel, over the last 24 h
//     (the cap);
//   - Held: the messages held by the cap during this Plan, for the
//     log; never written to disk.
type State struct {
	Version int
	Entries map[string]*Entry
	Recent  map[string]*Entry                 `json:",omitempty"`
	History map[string]map[string][]time.Time `json:",omitempty"`
	Held    []Message                         `json:"-"`
}

// Message is a send to make. Kind is "problem", "reminder" or "resolved".
type Message struct {
	Channel, Key, Kind, Text string
}

// sentWithin counts the sends of key on ch in the last 24 h.
func (st State) sentWithin(key, ch string, now time.Time) int {
	n := 0
	for _, at := range st.History[key][ch] {
		if now.Sub(at) < capWindow {
			n++
		}
	}
	return n
}

// pruneHistory only keeps the sends of the last 24 h.
func pruneHistory(h map[string]map[string][]time.Time, now time.Time) map[string]map[string][]time.Time {
	out := map[string]map[string][]time.Time{}
	for key, byCh := range h {
		for ch, ats := range byCh {
			var keep []time.Time
			for _, at := range ats {
				if now.Sub(at) < capWindow {
					keep = append(keep, at)
				}
			}
			if len(keep) > 0 {
				if out[key] == nil {
					out[key] = map[string][]time.Time{}
				}
				out[key][ch] = keep
			}
		}
	}
	return out
}

// Plan compares the problems found to the state and returns the new state and the
// messages to send:
//   - a "problem" to each channel that has not yet received it in the
//     episode, and again when the stage goes beyond the highest already
//     announced;
//   - a "reminder" every Repeat of the current stage;
//   - a "resolved" to the channels that were told when the problem is missing
//     ResolveAfter times in a row (FlapClean times and at most one per FlapFor
//     if it is intermittent).
//
// A "resolved" problem that comes back less than FlapWindow after its last
// pass is reopened without a message. Beyond MaxPerDay sends over 24 h
// for a key and a channel, the message is held (State.Held): a held
// "problem" or "reminder" counts as said, a held "resolved"
// waits for room. The new state notes no send: Record does it
// for those that went out. The texts kept are masked like the
// messages (no connection URL).
func Plan(st State, found []Problem, channels []string, host string, now time.Time) (State, []Message) {
	next := State{Version: stateVersion, Entries: map[string]*Entry{}, Recent: map[string]*Entry{},
		History: pruneHistory(st.History, now)}
	var out []Message
	// emit applies the cap; it says whether the message goes out.
	emit := func(e *Entry, m Message) bool {
		if next.sentWithin(m.Key, m.Channel, now) < MaxPerDay {
			out = append(out, m)
			return true
		}
		switch m.Kind {
		case "resolved":
			if e.HeldResolved[m.Channel] {
				return false // already logged
			}
			if e.HeldResolved == nil {
				e.HeldResolved = map[string]bool{}
			}
			e.HeldResolved[m.Channel] = true
		default:
			e.Sent[m.Channel] = now
			e.Rank = max(e.Rank, stageRank(e.Stage))
			if m.Kind == "problem" {
				if e.Muted == nil {
					e.Muted = map[string]bool{}
				}
				e.Muted[m.Channel] = true
			}
		}
		next.Held = append(next.Held, Message{Channel: m.Channel, Key: m.Key, Kind: m.Kind})
		return false
	}
	seen := map[string]bool{}
	var keep []string
	for _, p := range found {
		if p.Keep {
			keep = append(keep, p.Key)
			continue
		}
		p.Title, p.Detail, p.Fix = mask(p.Title), mask(p.Detail), mask(p.Fix)
		seen[p.Key] = true
		e := st.Entries[p.Key].clone()
		if e == nil {
			e = st.Recent[p.Key].clone()
		}
		if e != nil && len(e.ResolvedSent) > 0 {
			if now.Sub(e.LastSeen) < FlapWindow {
				// Came back shortly after its last pass: reopened without a message.
				e.ResolvedSent, e.HeldResolved, e.FlapUntil = nil, nil, now.Add(FlapFor)
			} else {
				e = nil // a new episode
			}
		}
		switch {
		case e == nil:
			e = &Entry{Problem: p, Since: now, Sent: map[string]time.Time{}}
		case stageRank(p.Stage) > e.Rank && len(e.Sent) > 0:
			// Worsening beyond what was announced: same start,
			// "problem" again on each channel.
			e.Title, e.Sent, e.Muted = p.Title, map[string]time.Time{}, nil
		}
		// The current stage sets the pace of the reminders (unreadable: every
		// day), without lowering Rank.
		e.Detail, e.Fix, e.Stage, e.Repeat, e.Absent, e.LastSeen = p.Detail, p.Fix, p.Stage, p.Repeat, 0, now
		for _, ch := range channels {
			last, told := e.Sent[ch]
			switch {
			case !told: // never received in the episode, or the previous send failed
				emit(e, Message{ch, p.Key, "problem", Text("problem", host, *e, now)})
			case p.Repeat > 0 && now.Sub(last) >= p.Repeat:
				emit(e, Message{ch, p.Key, "reminder", Text("reminder", host, *e, now)})
			}
		}
		next.Entries[p.Key] = e
	}
	// Keys and channels in a fixed order: the messages too.
	for _, key := range slices.Sorted(maps.Keys(st.Entries)) {
		if seen[key] {
			continue
		}
		e := st.Entries[key].clone()
		if slices.ContainsFunc(keep, func(k string) bool { return strings.HasPrefix(key, k) }) {
			next.Entries[key] = e
			continue
		}
		e.Absent++
		if e.Absent < e.resolveAfter(now) { // still waiting
			next.Entries[key] = e
			continue
		}
		if e.Event { // a vanished event is not "resolved"
			continue
		}
		var due []string // only the channels that were told receive "resolved"
		for _, ch := range channels {
			if _, told := e.Sent[ch]; told && !e.Muted[ch] && !e.ResolvedSent[ch] {
				due = append(due, ch)
			}
		}
		switch {
		case len(due) == 0:
			if now.Sub(e.LastSeen) < FlapWindow {
				next.Recent[key] = e
			}
		case e.flapping(now) && !e.ResolvedAt.IsZero() && now.Sub(e.ResolvedAt) < FlapFor:
			next.Entries[key] = e // intermittent: one "resolved" per FlapFor
		default:
			for _, ch := range due {
				emit(e, Message{ch, key, "resolved", Text("resolved", host, *e, now)})
			}
			next.Entries[key] = e
		}
	}
	for key, r := range st.Recent {
		if !seen[key] && now.Sub(r.LastSeen) < FlapWindow {
			next.Recent[key] = r.clone()
		}
	}
	return next, out
}

// Record notes the successful sends: Sent[channel] = now for "problem" and
// "reminder" (and the stage announced in Rank), ResolvedSent[channel] and
// ResolvedAt for "resolved", and each send in History. It removes
// no entry: the next Plan does that.
func Record(st State, delivered []Message, now time.Time) State {
	for _, m := range delivered {
		e := st.Entries[m.Key]
		if e == nil {
			continue
		}
		if e.Sent == nil {
			e.Sent = map[string]time.Time{}
		}
		if e.ResolvedSent == nil {
			e.ResolvedSent = map[string]bool{}
		}
		switch m.Kind {
		case "problem", "reminder":
			e.Sent[m.Channel] = now
			delete(e.Muted, m.Channel)
			e.Rank = max(e.Rank, stageRank(e.Stage))
		case "resolved":
			e.ResolvedSent[m.Channel] = true
			e.ResolvedAt = now
			delete(e.HeldResolved, m.Channel)
		}
		if st.History == nil {
			st.History = map[string]map[string][]time.Time{}
		}
		if st.History[m.Key] == nil {
			st.History[m.Key] = map[string][]time.Time{}
		}
		st.History[m.Key][m.Channel] = append(st.History[m.Key][m.Channel], now)
	}
	return st
}

// connURL: a Postgres connection URL, which can carry a password.
var connURL = regexp.MustCompile(`postgres(?:ql)?://\S*`)

// Text writes a message. A connection URL that slipped into a
// doctor text is removed: a message never carries a connection URL.
func Text(kind, host string, e Entry, now time.Time) string {
	var s string
	head := "Basalith · " + host + "\n"
	switch kind {
	case "reminder":
		s = head + "Reminder (for " + install.FormatAge(now.Sub(e.Since)) + "): " + e.Title + " - " + e.Detail + "\nWhat to do: " + e.Fix
	case "resolved":
		s = head + "Resolved: " + e.Title
	default:
		s = head + "Problem: " + e.Title + " - " + e.Detail + "\nWhat to do: " + e.Fix
	}
	return mask(s)
}

// mask removes the connection URLs from a text.
func mask(s string) string {
	return connURL.ReplaceAllString(s, "(connection URL hidden)")
}
