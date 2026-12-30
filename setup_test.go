package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
)

func TestMigration(t *testing.T) {
	c := loadConfig([]byte(`{"Group":"wifi","Enabled":true,"Tidal":true,"Volume":true,"Limit":50}`))
	if !slices.Equal(c.Order, []string{"tidal", "yandex_music"}) || c.Enabled || c.Outputs[0] != "wifi" || c.token != "" {
		t.Fatal("migration")
	}
	c.Server = "http://ma.example:8095"
	c.token = "hidden"
	b, _ := json.Marshal(Status{Config: c})
	if strings.Contains(string(b), "hidden") {
		t.Fatal("leak")
	}
	raw, _ := json.Marshal(settings{c, c.token})
	if loadConfig(raw).token != "hidden" {
		t.Fatal("token lost")
	}
}
func TestValidate(t *testing.T) {
	v := Inventory{[]Output{{"g", "G", "group", []string{"a"}}, {"a", "A", "player", nil}, {"b", "B", "player", nil}}, map[string]string{"plex": "Plex"}}
	c := Config{Limit: 50, Order: []string{"plex"}, Outputs: []string{"g", "b"}}
	if !v.valid(c) {
		t.Fatal("valid route")
	}
	for _, ids := range [][]string{{"g", "a"}, {"a", "g"}, {"g", "g"}, {}, {"other"}} {
		c.Outputs = ids
		if v.valid(c) {
			t.Fatal(ids)
		}
	}
	for _, u := range []string{"ftp://test", "http://test@other", "http://test/other", "http://test?a=b"} {
		if _, e := address(u); e == nil {
			t.Fatal(u)
		}
	}
}
func TestFirstRun(t *testing.T) {
	previous, oldRoot := state(), root
	defer func() { root = oldRoot; mu.Lock(); status = previous; mu.Unlock() }()
	root = t.TempDir()
	password := initPanel()
	if len(password) < 16 || initPanel() != password || state().Config.Server != "" || state().Config.Enabled {
		t.Fatal("initial state")
	}
	fi, err := os.Stat(root + "/password")
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("password permissions")
	}
	mu.Lock()
	status.Config.Server = "http://localhost:8095"
	status.Config.token = "old-secret"
	mu.Unlock()
	req := httptest.NewRequest("POST", "/probe", strings.NewReader(`{"Server":"http://other.local:8095"}`))
	req.SetBasicAuth("alice2ma", password)
	req.Header.Set("X-Alice2MA", "1")
	w := httptest.NewRecorder()
	serve(initialAccess(password))(w, req)
	if w.Code != 400 || strings.Contains(w.Body.String(), "old-secret") {
		t.Fatal("token reused")
	}
}

func TestOrderedPlayback(t *testing.T) {
	previous := state()
	defer func() { mu.Lock(); status = previous; mu.Unlock() }()
	up := websocket.Upgrader{}
	var callsMu sync.Mutex
	var attempts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, e := up.Upgrade(w, r, nil)
		if e != nil {
			return
		}
		defer ws.Close()
		var req struct {
			ID      string `json:"message_id"`
			Command string
			Args    Args
		}
		for ws.ReadJSON(&req) == nil {
			resp := Args{"message_id": req.ID, "result": true}
			track := func(d string) Args {
				return Args{"name": "Song", "duration": 180, "artists": []Args{{"name": "Artist"}}, "uri": d + "://track/1", "provider_mappings": []Args{{"provider_domain": d, "available": true}}}
			}
			switch req.Command {
			case "providers":
				var ps []Provider
				for _, d := range []string{"yandex_music", "plex", "apple_music"} {
					ps = append(ps, Provider{Domain: d, Name: "Каталог " + d, Type: "music", ID: d, Available: true, Features: []string{"search", "library_tracks"}})
				}
				resp["result"] = ps
			case "music/item_by_uri":
				resp["result"] = track("yandex_music")
			case "music/search":
				d := req.Args["providers"].([]any)[0].(string)
				resp["result"] = Args{"tracks": []Args{track(d)}}
			case "player_queues/play_media":
				uri := req.Args["media"].(string)
				callsMu.Lock()
				attempts = append(attempts, uri)
				callsMu.Unlock()
				if strings.HasPrefix(uri, "plex:") {
					resp["error_code"] = 1
				}
			case "player_queues/get":
				resp["result"] = Args{"state": "playing", "active": true, "current_item": Args{"media_item": track("apple_music")}}
			}
			if ws.WriteJSON(resp) != nil {
				return
			}
		}
	}))
	defer srv.Close()
	c := Config{Server: srv.URL, token: "fake", Enabled: true, Order: []string{"plex", "apple_music", "yandex_music"}}
	mu.Lock()
	status = Status{Config: c, Track: "1", Mode: "playing", Quiet: true}
	mu.Unlock()
	sel, e := c.play("speaker", state(), false, "", &handoff{})
	callsMu.Lock()
	defer callsMu.Unlock()
	if e != nil || sel.Domain != "apple_music" || sel.Source != "Каталог apple_music" || !slices.Equal(attempts, []string{"plex://track/1", "apple_music://track/1"}) {
		t.Fatal(e, attempts)
	}
}
