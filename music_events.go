package main

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

const mainJournal = "/data/quasar/daemons_logs/maind.log"

var prefetchLine = regexp.MustCompile(`\[audio_player_capability\.cpp:[0-9]+\] prefetchDirective .*AUDIO_PLAY streamId=([0-9]{1,18}),`)

type musicEvent struct {
	kind, id                        string
	automatic, cancelled, completed bool
}

// Ignore everything except music identifiers and transition flags. Quasar
// payloads can also contain private URLs and request identifiers.
func parseMusicEvents(lines string) []musicEvent {
	var events []musicEvent
	for line := range strings.SplitSeq(lines, "\n") {
		if strings.Contains(line, "[media_stats.cpp:") {
			_, body, ok := strings.Cut(line, "] event=track_")
			if !ok {
				continue
			}
			kind, raw, ok := strings.Cut(body, ", payload=")
			if !ok || (kind != "start" && kind != "finished") {
				continue
			}
			var v struct {
				ID                string
				StartByUserAction *bool
				Reason            string
			}
			if json.Unmarshal([]byte(raw), &v) != nil || !digits.MatchString(v.ID) {
				continue
			}
			events = append(events, musicEvent{
				kind: kind, id: v.ID,
				automatic: kind == "start" && v.StartByUserAction != nil && !*v.StartByUserAction,
				cancelled: kind == "finished" && v.Reason == "cancel",
				completed: kind == "finished" && (v.Reason == "" || v.Reason == "end" || v.Reason == "finished"),
			})
		} else if strings.Contains(line, "prefetchDirective") {
			if m := prefetchLine.FindStringSubmatch(line); m != nil {
				events = append(events, musicEvent{kind: "prefetch", id: m[1]})
			}
		}
	}
	return events
}

type prediction struct {
	id       string
	revision int
	cancel   context.CancelFunc
	done     chan struct{}
	result   Selection
}

// One read-only lookup shared by all outputs. A superseded worker can only
// publish into its own result slot, never into current playback state.
func predict(c Config, revision int, id string) *prediction {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	p := &prediction{id: id, revision: revision, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		defer cancel()
		m, err := c.dialContext(ctx)
		if err != nil {
			return
		}
		defer m.conn.Close()
		stop := context.AfterFunc(ctx, func() { m.conn.Close() })
		defer stop()
		sel, err := m.resolve(id, c.Order, false)
		if err == nil && ctx.Err() == nil {
			p.result = sel
		}
	}()
	return p
}

type musicMonitor struct {
	start, finished     musicEvent
	startAt, finishedAt time.Time
	next                *prediction
}

func (m *musicMonitor) observe(s *Status, obs observation, events []musicEvent, now time.Time) {
	var hint string
	for _, e := range events {
		switch e.kind {
		case "start":
			m.start, m.startAt = e, now
			if e.id == s.Track {
				s.ended = false
			}
		case "finished":
			m.finished, m.finishedAt = e, now
			if e.id == s.Track && s.album {
				s.ended = e.completed
			}
		case "prefetch":
			hint = e.id
		}
	}
	changed := obs.ID != "" && obs.ID != s.Track && (obs.Mode == "playing" || obs.Mode == "paused")
	if changed {
		s.ended = false
		s.automaticFrom = ""
		s.prepared = Selection{}
		// Correlate adjacent log and snapshot writes. Never infer intent from
		// elapsed time, prefetch, or the absence of a cancellation.
		cancelled := m.finished.id == s.Track && m.finished.cancelled && now.Sub(m.finishedAt) < 2*time.Second
		if m.start.id == obs.ID && m.start.automatic && now.Sub(m.startAt) < 2*time.Second && !cancelled && s.Mode == "playing" {
			s.automaticFrom = s.Track
		}
		m.start, m.finished = musicEvent{}, musicEvent{}
	}
	enabled := s.Config.Enabled && s.Quiet && obs.Mode == "playing"
	if p := m.next; p != nil {
		valid := enabled && p.revision == s.Revision
		if changed && valid && p.id == obs.ID {
			select {
			case <-p.done:
				s.prepared = p.result
				s.preparedRevision = p.revision
			default: // never hold up the normal lookup
			}
		}
		if !valid || changed || (hint != "" && hint != p.id) {
			p.cancel()
			m.next = nil
		}
	}
	if enabled && m.next == nil && hint != "" && hint != obs.ID {
		m.next = predict(s.Config, s.Revision, hint)
	}
}
