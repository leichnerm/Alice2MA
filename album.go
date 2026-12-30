package main

import (
	"math"
	"slices"
	"strings"
	"time"
)

// A plan belongs to one output. IDs come from Quasar's source album, URIs
// from the selected service. Never infer the next song from a search rank.
type albumSong struct{ id, uri, title, artist string }
type albumQueue struct {
	songs          []albumSong
	index          int
	poll, stalled  time.Time
	position       float64
	firstKey       string
	domain, source string
}

func (m *MA) listing(ref albumRef) []Track {
	if ref.Provider == "" || ref.ID == "" {
		return nil
	}
	var items []Track
	if m.call("music/albums/album_tracks", Args{"item_id": ref.ID, "provider_instance_id_or_domain": ref.Provider, "limit": 101}, &items) != nil || len(items) > 100 {
		return nil
	}
	return items
}

func artistKey(t Track) string {
	var names []string
	for _, a := range t.Artists {
		if n := norm(a.Name); n != "" {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	return strings.Join(names, "|")
}
func sameRecording(a, b Track) bool {
	return a.Duration > 0 && b.Duration > 0 && math.Abs(a.Duration-b.Duration) <= 3 &&
		norm(a.Name) != "" && norm(a.Name+" "+a.Version) == norm(b.Name+" "+b.Version) &&
		artistKey(a) != "" && artistKey(a) == artistKey(b)
}

func (t Track) serviceID(domain, instance string) string {
	for _, v := range t.Mappings {
		if v.Available && v.Domain == domain && (instance == "" || v.Instance == instance) {
			return v.ID
		}
	}
	return ""
}

// MA can return a merged listing with entries from unrelated services.
// Only accept a replacement from the exact provider album we matched.
func (m *MA) albumURI(t Track, sel Selection, instance string) string {
	if id := t.serviceID(sel.Domain, instance); id != "" {
		return instance + "://track/" + id
	}
	var r struct{ Tracks []Track }
	if m.call("music/search", Args{"search_query": t.artist() + " " + t.Name, "media_types": []string{"track"}, "providers": []string{sel.Domain}, "limit": 15}, &r) != nil {
		return ""
	}
	for _, v := range r.Tracks {
		if v.Album.sameID(sel.target) && sameRecording(t, v) {
			if id := v.serviceID(sel.Domain, instance); id != "" {
				return instance + "://track/" + id
			}
		}
	}
	return ""
}

func (m *MA) planAlbum(s Status, sel Selection) *albumQueue {
	if !s.album || sel.target.Provider == "library" {
		return nil
	}
	src := m.listing(sel.original)
	start := slices.IndexFunc(src, func(t Track) bool { return t.serviceID("yandex_music", "") == s.Track })
	if start < 0 {
		return nil
	}
	if start == len(src)-1 {
		return &albumQueue{songs: []albumSong{{s.Track, sel.URI, sel.Title, sel.Artist}}}
	}
	if s.nextTrack == "" || src[start+1].serviceID("yandex_music", "") != s.nextTrack {
		return nil
	}
	dst := src
	if !sel.target.sameID(sel.original) {
		dst = m.listing(sel.target)
	}
	if len(src) != len(dst) {
		return nil
	}
	for i, t := range src {
		if !sameRecording(t, dst[i]) {
			return nil
		}
	}
	instance, _, ok := strings.Cut(sel.URI, "://track/")
	if !ok || instance == "" {
		return nil
	}
	a := new(albumQueue)
	seen := map[string]bool{}
	for i := start; i < len(src); i++ {
		id := src[i].serviceID("yandex_music", "")
		if !digits.MatchString(id) || seen[id] {
			return nil
		}
		seen[id] = true
		uri := m.albumURI(dst[i], sel, instance)
		if uri == "" || i == start && uri != sel.URI {
			return nil
		}
		a.songs = append(a.songs, albumSong{id, uri, src[i].Name, src[i].artist()})
	}
	return a
}

func (a *albumQueue) media() []string {
	uris := make([]string, len(a.songs))
	for i, t := range a.songs {
		uris[i] = t.uri
	}
	return uris
}

func (a *albumQueue) owns(q Queue) bool {
	return a != nil && q.Items == len(a.songs) && q.Index >= 0 && q.Index < len(a.songs) && q.matches(a.songs[q.Index].uri)
}

// Let MA finish even when Alice is more than one song ahead. Polling is
// interruptible: a manual request or pause wins on the very next output tick.
func (a *albumQueue) draining(q Queue, now time.Time) bool {
	if !a.owns(q) || !q.Active || q.State != "playing" || q.Repeat != "off" {
		return false
	}
	if a.stalled.IsZero() || q.Elapsed != a.position {
		a.stalled = now
		a.position = q.Elapsed
	}
	return now.Sub(a.stalled) < 18*time.Second
}

func (a *albumQueue) orderChanged(s Status) bool {
	return s.Track == a.songs[a.index].id && s.nextTrack != "" && a.index+1 < len(a.songs) && a.songs[a.index+1].id != s.nextTrack
}
func (a *albumQueue) follows(s Status) bool {
	i := a.index + 1
	return s.album && i < len(a.songs) && a.songs[i].id == s.Track &&
		(i+1 == len(a.songs) || s.nextTrack == "" || a.songs[i+1].id == s.nextTrack)
}

type albumAction int

const (
	albumReplace albumAction = iota
	albumAdvanced
	albumWait
	albumDetached
)

// The station reports the selection. Only MA knows which song is audible.
func (a *albumQueue) advance(c Config, group string, s Status, pending *handoff, now time.Time) albumAction {
	if now.Before(a.poll) {
		return albumWait
	}
	q, err := c.queue(group)
	if err != nil || !still(s) {
		a.poll = now.Add(500 * time.Millisecond)
		return albumWait
	}
	if q.State == "playing" && !a.owns(q) {
		return albumDetached
	}
	if a.follows(s) && a.owns(q) && q.Active && q.State == "playing" && q.Repeat == "off" && q.Index <= a.index+1 {
		a.index++
		*pending = handoff{}
		if q.Index < a.index {
			*pending = handoff{previous: a.songs[q.Index].uri, deadline: now.Add(18 * time.Second), album: true, position: q.Elapsed}
		}
		return albumAdvanced
	}
	if a.index == len(a.songs)-1 && a.draining(q, now) {
		a.poll = now.Add(350 * time.Millisecond)
		return albumWait
	}
	return albumReplace
}

// MA replaces a queue atomically on success. A failed manual request is the
// only case requiring a separate clear. Recheck every entry before that write.
func (a *albumQueue) clearAfterFailure(c Config, group string, s Status) bool {
	if a.firstKey == "" || len(a.songs) == 0 {
		return false
	}
	m, err := c.dial()
	if err != nil {
		return false
	}
	defer m.conn.Close()
	return a.verify(m, group) && still(s) && m.call("player_queues/clear", Args{"queue_id": group}, nil) == nil
}
func (a *albumQueue) verify(m *MA, group string) bool {
	if a.firstKey == "" {
		return false
	}
	var items []queueItem
	if m.call("player_queues/items", Args{"queue_id": group, "limit": len(a.songs) + 1}, &items) != nil ||
		len(items) != len(a.songs) || items[0].Key != a.firstKey {
		return false
	}
	for i, item := range items {
		if !(Queue{Current: item}).matches(a.songs[i].uri) {
			return false
		}
	}
	return true
}
