package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/gorilla/websocket"
)

type Args = map[string]any
type MA struct {
	conn   *websocket.Conn
	serial int
}

func (cfg Config) dial() (*MA, error) {
	return cfg.dialContext(context.Background())
}
func (cfg Config) dialContext(ctx context.Context) (*MA, error) {
	if cfg.token == "" {
		return nil, errors.New("нет токена")
	}
	d := websocket.Dialer{HandshakeTimeout: 4 * time.Second}
	c, _, e := d.DialContext(ctx, "ws"+strings.TrimPrefix(cfg.Server, "http")+"/ws", http.Header{})
	if e != nil {
		return nil, e
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	m := &MA{conn: c}
	c.SetReadLimit(8 << 20)
	e = m.call("auth", Args{"token": cfg.token}, nil)
	if e != nil {
		c.Close()
		return nil, e
	}
	return m, nil
}

type rpcError struct {
	command string
	code    int
}

func (e rpcError) Error() string { return fmt.Sprintf("%s (%d)", e.command, e.code) }

func (m *MA) call(command string, args Args, out any) error {
	m.serial++
	id := fmt.Sprint(m.serial)
	m.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if e := m.conn.WriteJSON(Args{"message_id": id, "command": command, "args": args}); e != nil {
		return e
	}
	m.conn.SetReadDeadline(time.Now().Add(12 * time.Second))
	for {
		var r struct {
			ID     string `json:"message_id"`
			Result json.RawMessage
			Error  *int `json:"error_code"`
		}
		if e := m.conn.ReadJSON(&r); e != nil {
			return e
		}
		if r.ID != id {
			continue
		}
		if r.Error != nil {
			return rpcError{command, *r.Error}
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(r.Result, out)
	}
}

type Player struct {
	ID         string   `json:"player_id"`
	Level      *float64 `json:"volume_level"`
	GroupLevel *float64 `json:"group_volume"`
	Name, Type string
	Enabled    bool
	Members    []string `json:"group_members"`
	Available  bool
	Provider   string
	Source     string               `json:"active_source"`
	State      string               `json:"playback_state"`
	Media      struct{ URI string } `json:"current_media"`
}

func (m *MA) players() ([]Player, error) {
	var p []Player
	e := m.call("players/all", Args{}, &p)
	return p, e
}

type albumRef struct {
	Name, Version string
	ID            string `json:"item_id"`
	Provider      string
}

func (a albumRef) sameID(b albumRef) bool {
	return a.Provider == b.Provider && a.ID == b.ID
}

func (a albumRef) edition() string {
	if a.ID == "" || a.Provider == "" || a.Provider == "library" || norm(a.Name) == "" {
		return ""
	}
	return norm(a.Name + " " + a.Version)
}

type Track struct {
	Album              albumRef
	Name, Version, URI string
	Duration           float64
	Artists            []struct{ Name string }
	Mappings           []struct {
		Domain    string `json:"provider_domain"`
		Instance  string `json:"provider_instance"`
		ID        string `json:"item_id"`
		Available bool
	} `json:"provider_mappings"`
}

func (t Track) artist() string {
	a := []string{}
	for _, v := range t.Artists {
		a = append(a, v.Name)
	}
	return strings.Join(a, ", ")
}
func (t Track) available(domain string) bool {
	for _, v := range t.Mappings {
		if v.Domain == domain && v.Available {
			return true
		}
	}
	return false
}
func norm(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ReplaceAll(strings.ToLower(s), "ё", "е"), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }), " ")
}
func best(t Track, items []Track, domain string) string {
	uri, _ := matchTrack(t, items, domain)
	return uri
}
func matchTrack(t Track, items []Track, domain string) (string, albumRef) {
	var album albumRef
	name := norm(t.Name + " " + t.Version)
	artist := norm(t.artist())
	if name == "" || artist == "" || t.Duration <= 0 {
		return "", album
	}
	var uri string
	gap := 4.0
	for _, v := range items {
		diff := v.Duration - t.Duration
		if diff < 0 {
			diff = -diff
		}
		if diff <= 3 && diff < gap && v.available(domain) && norm(v.Name+" "+v.Version) == name && norm(v.artist()) == artist && v.URI != "" {
			album = v.Album
			uri = v.URI
			for _, mp := range v.Mappings {
				if mp.Domain == domain && mp.Available && mp.Instance != "" && mp.ID != "" {
					uri = mp.Instance + "://track/" + mp.ID
					break
				}
			}
			gap = diff
		}
	}
	return uri, album
}

type Selection struct {
	Title, Artist, Source, URI, Domain string
	original, target                   albumRef
	album                              *albumQueue
}

func (c Config) resolve(id string, order []string) (Selection, error) {
	var s Selection
	m, e := c.dial()
	if e != nil {
		return s, e
	}
	defer m.conn.Close()
	return m.resolve(id, order, false)
}
func (m *MA) resolve(id string, order []string, album bool) (Selection, error) {
	var s Selection
	ps, e := m.providers()
	if e != nil {
		return s, e
	}
	byDomain := map[string]Provider{}
	for _, p := range ps {
		byDomain[p.Domain] = p
	}
	y := byDomain["yandex_music"].ID
	if y == "" {
		return s, errors.New(missingService)
	}
	original := y + "://track/" + id
	var t Track
	if e = m.call("music/item_by_uri", Args{"uri": original}, &t); e != nil {
		return s, e
	}
	s.original = t.Album
	s.Artist = t.artist()
	s.Title = t.Name
	for i, d := range order {
		p, ok := byDomain[d]
		if !ok {
			continue
		}
		s.Source = p.Name
		s.Domain = d
		if d == "yandex_music" {
			if t.available(d) {
				s.target = t.Album
				s.URI = original
				return s, nil
			}
			continue
		}
		var r struct{ Tracks []Track }
		e = m.call("music/search", Args{"search_query": t.artist() + " " + t.Name, "media_types": []string{"track"}, "providers": []string{d}, "limit": 15}, &r)
		if e != nil {
			if _, ok := e.(rpcError); ok && i+1 < len(order) {
				continue
			}
			return s, e
		}
		// For an album, try matching editions before ranking by duration.
		// planAlbum still validates the full sequence against the source.
		if edition := t.Album.edition(); album && edition != "" {
			var candidates []Track
			for _, v := range r.Tracks {
				if v.Album.edition() == edition {
					candidates = append(candidates, v)
				}
			}
			if s.URI, s.target = matchTrack(t, candidates, d); s.URI != "" {
				return s, nil
			}
		}
		if s.URI, s.target = matchTrack(t, r.Tracks, d); s.URI != "" {
			return s, nil
		}
	}
	return s, errors.New("нет совпадения")
}

type Queue struct {
	Shuffle bool `json:"shuffle_enabled"`
	State   string
	Active  bool
	Elapsed float64 `json:"elapsed_time"`
	Updated float64 `json:"elapsed_time_last_updated"`
	Items   int
	Index   int       `json:"current_index"`
	Repeat  string    `json:"repeat_mode"`
	Current queueItem `json:"current_item"`
}
type queueItem struct {
	Key      string `json:"queue_item_id"`
	Duration float64
	Item     Track `json:"media_item"`
	Stream   struct {
		Provider string
		ID       string `json:"item_id"`
	} `json:"streamdetails"`
}

func (c Config) queue(group string) (Queue, error) {
	var q Queue
	m, e := c.dial()
	if e != nil {
		return q, e
	}
	defer m.conn.Close()
	return m.queue(group)
}
func (m *MA) queue(group string) (Queue, error) {
	var q Queue
	e := m.call("player_queues/get", Args{"queue_id": group}, &q)
	return q, e
}

// Music Assistant can replace a provider URI with a library URI during enqueue.
func (q Queue) matches(uri string) bool {
	provider, id, ok := strings.Cut(uri, "://track/")
	if !ok || provider == "" || id == "" {
		return false
	}
	item := q.Current.Item
	if item.URI == uri {
		return true
	}
	if !strings.HasPrefix(item.URI, "library://track/") && item.URI != "" {
		return false
	}
	stream := q.Current.Stream
	if stream.Provider == provider && stream.ID == id {
		return true
	}
	for _, m := range item.Mappings {
		if m.ID == id && (provider == m.Instance || provider == m.Domain) {
			return true
		}
	}
	return false
}
func (q Queue) playing(uri string) bool {
	return q.Active && q.State == "playing" && q.matches(uri)
}
