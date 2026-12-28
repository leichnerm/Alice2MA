package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/websocket"
)

func TestWebSocketRPC(t *testing.T) {
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := up.Upgrade(w, r, nil)
		if e != nil {
			return
		}
		defer c.Close()
		var m struct {
			ID      string `json:"message_id"`
			Command string
			Args    map[string]any
		}
		for c.ReadJSON(&m) == nil {
			if m.Command != "music/search" || m.Args["search_query"] != "пример" {
				c.WriteJSON(Args{"message_id": m.ID, "error_code": 22})
				continue
			}
			c.WriteJSON(Args{"event": "player_updated"})
			c.WriteJSON(Args{"message_id": "old", "result": false})
			c.WriteJSON(Args{"message_id": m.ID, "result": true})
		}
	}))
	defer srv.Close()
	conn, _, e := websocket.DefaultDialer.Dial("ws"+srv.URL[4:], nil)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	m := MA{conn: conn}
	var answer bool
	if err := m.call("music/search", Args{"search_query": "пример"}, &answer); err != nil || !answer {
		t.Fatal(err)
	}
	if m.call("other", Args{}, nil) == nil {
		t.Error("expected error")
	}
}
func TestQueueOwnership(t *testing.T) {
	var q Queue
	err := json.Unmarshal([]byte(`{"active":true,"state":"playing","current_item":{"media_item":{"uri":"tidal://track/12"}}}`), &q)
	if err != nil || !q.playing("tidal://track/12") || q.playing("tidal://track/13") {
		t.Fatal(err)
	}
	q.State = "paused"
	if q.playing("tidal://track/12") {
		t.Error("paused")
	}
}
func TestPanel(t *testing.T) {
	h := serve(initialAccess("test"))
	for _, path := range []string{"/", "/status"} {
		req := httptest.NewRequest("GET", path, nil)
		req.SetBasicAuth("alice2ma", "test")
		w := httptest.NewRecorder()
		h(w, req)
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(path)
		}
	}
}

func TestLibraryTrack(t *testing.T) {
	const uri = "tidal--test://track/101"
	var q Queue
	err := json.Unmarshal([]byte(`{"active":true,"state":"playing","current_item":{"media_item":{"uri":"library://track/77","provider_mappings":[{"provider_domain":"tidal","provider_instance":"tidal--test","item_id":"101"}]},"streamdetails":{"provider":"tidal--test","item_id":"101"}}}`), &q)
	if err != nil || !q.playing(uri) {
		t.Fatal("missed library track", err)
	}
	for _, other := range []string{"", "tidal--other://track/101", "tidal--test://track/77", "yandex_music://track/101"} {
		if q.matches(other) {
			t.Fatal("unrelated", other)
		}
	}
	q.Current.Stream.ID = ""
	if !q.matches(uri) {
		t.Error("missing provider mapping")
	}
	q.Current.Item.Mappings = nil
	if q.matches(uri) {
		t.Error("no evidence")
	}
	q.Current.Stream.ID = "101"
	if !q.matches(uri) {
		t.Error("missing stream match")
	}
}

func TestGroupChangesInput(t *testing.T) {
	old := state()
	defer func() { mu.Lock(); status = old; mu.Unlock() }()
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := up.Upgrade(w, r, nil)
		if e != nil {
			return
		}
		defer c.Close()
		count := 0
		var req struct {
			ID      string `json:"message_id"`
			Command string
		}
		for c.ReadJSON(&req) == nil {
			var result any = true
			if req.Command == "players/all" {
				count++
				mode, level := "playing", 25
				if count == 1 {
					mode = "idle"
				}
				if count < 4 {
					level = 33
				}
				result = []Args{{"player_id": "wifi", "type": "group", "playback_state": mode, "group_volume": level}}
			}
			c.WriteJSON(Args{"message_id": req.ID, "result": result})
		}
	}))
	defer srv.Close()
	cfg := Config{Server: srv.URL, token: "test", Outputs: []string{"wifi"}, Enabled: true, Volume: true, Automatic: true, Limit: 50}
	mu.Lock()
	status = Status{Config: cfg, Quiet: true, Mode: "playing"}
	mu.Unlock()
	if value := cfg.initialLevel(); value != 50 {
		t.Fatalf("expected 50 after input change, got %d", value)
	}
}
