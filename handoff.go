package main

import "time"

// Only enqueue behind our own playing item at the end of the queue. MA positions can be
// snapshots from several seconds ago. Ignore implausible clock differences.
func (q Queue) finishing(uri string, now time.Time) bool {
	if !q.playing(uri) || q.Items < 1 || q.Index != q.Items-1 || q.Repeat != "off" || q.Elapsed <= 0 {
		return false
	}
	duration := q.Current.Duration
	if duration <= 0 {
		duration = q.Current.Item.Duration
	}
	if duration <= 0 {
		return false
	}
	age := float64(now.UnixMilli())/1000 - q.Updated
	if age < 0 || age > 30 {
		age = 0
	}
	left := duration - q.Elapsed - age
	return left >= -2 && left <= 15
}

// While MA switches tracks, pause must still work on either side of the boundary.
type handoff struct {
	previous                  string
	album                     bool
	position                  float64
	deadline, idleSince, poll time.Time
}

func (h *handoff) retry(c Config, group, target string, now time.Time) bool {
	if h.previous == "" || now.Before(h.poll) {
		return false
	}
	h.poll = now.Add(350 * time.Millisecond)
	q, err := c.queue(group)
	if err != nil {
		return false
	}
	switch {
	case q.playing(target):
		*h = handoff{}
	case q.State == "idle" && q.Current.Item.URI != "" && !q.matches(target) && !q.matches(h.previous):
		*h = handoff{}
	case q.State == "idle":
		// Some players briefly go idle between streams.
		if h.idleSince.IsZero() {
			h.idleSince = now
		}
		return now.Sub(h.idleSince) >= 450*time.Millisecond
	case !q.playing(h.previous):
		// Do not reclaim an output manually switched to a different source.
		*h = handoff{}
	default:
		h.idleSince = time.Time{}
		if h.album && q.Elapsed != h.position {
			h.position = q.Elapsed
			h.deadline = now.Add(18 * time.Second)
		}
		return now.After(h.deadline)
	}
	return false
}
