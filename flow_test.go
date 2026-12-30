package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
)

func fakeAssistant(t *testing.T, reply func(string, Args) any) Config {
	t.Helper()
	return fakeAssistantWithHook(t, reply, nil)
}
func fakeAssistantWithHook(t *testing.T, reply func(string, Args) any, hook func(string)) Config {
	t.Helper()
	return fakeServer(t, reply, hook, nil)
}
func fakeServer(t *testing.T, reply func(string, Args) any, hook func(string), item func(string) any, extra ...Provider) Config {
	t.Helper()
	old, dir := state(), root
	root = t.TempDir()
	t.Cleanup(func() { root = dir; mu.Lock(); status = old; mu.Unlock() })
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		for {
			var req struct {
				ID      string `json:"message_id"`
				Command string
				Args    Args
			}
			if ws.ReadJSON(&req) != nil {
				return
			}
			if hook != nil {
				hook(req.Command)
			}
			resp := Args{"message_id": req.ID}
			switch req.Command {
			case "auth":
				if req.Args["token"] != "test-secret" {
					resp["error_code"] = 1
				} else {
					resp["result"] = true
				}
			case "providers":
				resp["result"] = append([]Provider{
					{ID: "ya", Domain: "yandex_music", Type: "music", Available: true},
					{ID: "no-search", Domain: "unsupported", Type: "music", Available: true},
					{ID: "off", Domain: "offline", Type: "music", Features: []string{"library_tracks", "search"}},
				}, extra...)
			case "music/item_by_uri":
				if item != nil {
					resp["result"] = item(req.Args["uri"].(string))
					break
				}
				resp["result"] = Args{"uri": req.Args["uri"], "name": "Example", "provider_mappings": []Args{{"provider_domain": "yandex_music", "available": true}}}
			default:
				resp["result"] = reply(req.Command, req.Args)
			}
			if ws.WriteJSON(resp) != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return Config{Server: srv.URL, token: "test-secret", Outputs: []string{"room"}, Order: []string{"yandex_music"}, Enabled: true, Limit: 50}
}

func TestOutputLifecycle(t *testing.T) {
	var lock sync.Mutex
	var commands []string
	uri := "ya://track/11"
	cfg := fakeAssistant(t, func(cmd string, a Args) any {
		lock.Lock()
		defer lock.Unlock()
		if cmd == "players/cmd/volume_set" {
			if a["player_id"] != "room" || a["volume_level"] != float64(28) {
				t.Errorf("volume %v", a)
			}
		} else if a["queue_id"] != "room" {
			t.Errorf("wrong queue %v", a)
		}
		if cmd == "player_queues/get" {
			return Args{"active": true, "state": "playing", "current_item": Args{"media_item": Args{"uri": uri}}}
		}
		if cmd == "player_queues/play_media" {
			if a["media"] != "ya://track/12" || a["option"] != "replace" {
				t.Errorf("unexpected replacement %v", a)
			}
			uri = "ya://track/12"
		}
		commands = append(commands, cmd)
		return true
	})
	cfg.Automatic = true
	cfg.Volume = true
	s := Status{Config: cfg, Quiet: true, Mode: "playing", Track: "11", Separate: true, Volume: 60}
	steps := []func(){
		func() {}, // already playing at startup
		func() { s.Volume = 55; s.adjustment++ },
		func() {}, // same adjustment must not be sent twice
		func() { s.Mode = "paused" },
		func() { s.Mode = "playing"; s.Volume = 60 }, // indicator ACK
		func() { s.Track = "12" },
		func() { lock.Lock(); uri = "other://track/12"; lock.Unlock(); s.Mode = "paused" },
		func() { s.Config.Enabled = false },
	}
	i := 0
	runOutput("room", func() bool {
		if i == len(steps) {
			t.Fatal("disabled output kept running")
		}
		steps[i]()
		i++
		mu.Lock()
		status = s
		mu.Unlock()
		return true
	})
	lock.Lock()
	defer lock.Unlock()
	want := []string{"players/cmd/volume_set", "player_queues/pause", "player_queues/play", "player_queues/play_media"}
	if i != len(steps) || !slices.Equal(commands, want) {
		t.Fatalf("step %d, commands %v, want %v", i, commands, want)
	}
}

func TestCancelledLookup(t *testing.T) {
	for name, change := range map[string]func(*Status){
		"stop":     func(s *Status) { s.Mode = "paused" },
		"next":     func(s *Status) { s.Track = "12" },
		"settings": func(s *Status) { s.Revision++ },
		"unmuted":  func(s *Status) { s.Quiet = false },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := fakeAssistant(t, func(cmd string, a Args) any {
				if cmd != "player_queues/get" {
					t.Errorf("unexpected %s", cmd)
				}
				mu.Lock()
				change(&status)
				mu.Unlock()
				return Args{"state": "idle"}
			})
			s := Status{Config: cfg, Quiet: true, Track: "11", Mode: "playing"}
			mu.Lock()
			status = s
			mu.Unlock()
			if _, err := cfg.play("room", s, true, "", &handoff{}); err == nil {
				t.Error("obsolete lookup accepted")
			}
		})
	}
}

func TestWizardTransaction(t *testing.T) {
	cfg := fakeAssistant(t, func(cmd string, a Args) any {
		if cmd != "players/all" {
			t.Errorf("unexpected %s", cmd)
		}
		return []Player{
			{ID: "room", Type: "group", Enabled: true, Available: true, Members: []string{"left"}},
			{ID: "left", Type: "player", Enabled: true, Available: true},
			{ID: "station", Provider: "yandex_station", Type: "player", Enabled: true, Available: true},
			{ID: "offline", Type: "player", Enabled: true},
			{ID: "disabled", Type: "player", Available: true},
		}
	})
	mu.Lock()
	status = Status{}
	mu.Unlock()
	h := serve(initialAccess("test"))
	post := func(path string, c Config, token string, want int) []byte {
		t.Helper()
		data, err := json.Marshal(settings{c, token})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", path, bytes.NewReader(data))
		r.SetBasicAuth("alice2ma", "test")
		r.Header.Set("X-Alice2MA", "1")
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != want || bytes.Contains(w.Body.Bytes(), []byte("test-secret")) {
			t.Fatalf("%s got %d want %d or leaked token", path, w.Code, want)
		}
		return w.Body.Bytes()
	}
	var v struct {
		Inventory
		DefaultOrder []string
	}
	if err := json.Unmarshal(post("/probe", cfg, cfg.token, 200), &v); err != nil || len(v.Players) != 2 || len(v.Services) != 1 || !v.valid(cfg) {
		t.Fatalf("inventory %v %v", v, err)
	}
	if v.Services["yandex_music"] != "Яндекс Музыка" || !slices.Equal(v.DefaultOrder, []string{"tidal", "yandex_music"}) {
		t.Fatalf("unexpected probe defaults: %+v", v)
	}
	path := root + "/config.json"
	if _, err := os.Stat(path); !os.IsNotExist(err) || state().Revision != 0 {
		t.Fatal("probe saved settings")
	}
	post("/config", cfg, cfg.token, 204)
	cfg.Limit = 40
	post("/config", cfg, "", 204)
	for _, ids := range [][]string{{"left", "room"}, {"station"}, {"offline"}, {"disabled"}} {
		bad := cfg
		bad.Outputs = ids
		post("/config", bad, "", 409)
	}
	bad := cfg
	bad.Volume = true
	bad.Automatic = true
	post("/config", bad, "", 409)
	post("/config", cfg, "invalid", 409)
	raw, err := os.ReadFile(path)
	if err != nil || !reflect.DeepEqual(loadConfig(raw), cfg) || !reflect.DeepEqual(state().Config, cfg) || state().Revision != 2 {
		t.Fatal("last valid settings lost")
	}
	if fi, e := os.Stat(path); e != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("config permissions")
	}
	if err := os.Mkdir(root+"/new.json", 0700); err != nil {
		t.Fatal(err)
	}
	cfg.Limit = 20
	post("/config", cfg, "", 500)
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, raw) || state().Config.Limit != 40 || state().Revision != 2 {
		t.Fatal("partial save")
	}
}
