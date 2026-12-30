package main

import (
	"slices"
	"sync"
	"testing"
	"time"
)

// A successful play_media and a permanently frozen "playing" response
// should lead to one retry, then the original Yandex recording.
func TestFrozenStream(t *testing.T) {
	var lock sync.Mutex
	var writes []string
	var uri string
	cfg := fakeAssistant(t, func(cmd string, a Args) any {
		lock.Lock()
		defer lock.Unlock()
		switch cmd {
		case "player_queues/get":
			return Args{"active": true, "state": "playing", "items": 1, "repeat_mode": "off", "current_item": Args{"queue_item_id": uri, "media_item": Args{"uri": uri}}}
		case "player_queues/play_media":
			uri = a["media"].(string)
			writes = append(writes, uri)
		default:
			t.Errorf("unexpected %s", cmd)
		}
		return true
	})
	cfg.Order = []string{"tidal", "yandex_music"}
	s := Status{Config: cfg, Quiet: true, Mode: "playing", Track: "11", prepared: Selection{URI: "td://track/42", Domain: "tidal", Source: "TIDAL"}}
	mu.Lock()
	status = s
	mu.Unlock()
	now := time.Now()
	end := now.Add(11 * time.Second)
	runOutputClock("room", func() bool {
		now = now.Add(500 * time.Millisecond)
		lock.Lock()
		defer lock.Unlock()
		return len(writes) < 3 && now.Before(end)
	}, func() time.Time { return now })
	lock.Lock()
	defer lock.Unlock()
	if !slices.Equal(writes, []string{"td://track/42", "td://track/42", "ya://track/11"}) {
		t.Fatalf("writes %v", writes)
	}
}

func TestRecoveryRace(t *testing.T) {
	for _, scenario := range []string{"stop", "voice pending", "skip", "revision", "external pause", "HDMI", "same URI new key", "new queue", "progress", "lost response", "shuffle", "repeat"} {
		t.Run(scenario, func(t *testing.T) {
			reads := 0
			var lock sync.Mutex
			cfg := fakeAssistant(t, func(cmd string, a Args) any {
				lock.Lock()
				defer lock.Unlock()
				if cmd != "player_queues/get" {
					t.Errorf("unexpected write %s", cmd)
					return true
				}
				reads++
				q := Queue{Active: true, State: "playing", Items: 1, Repeat: "off"}
				q.Current.Key = "first"
				q.Current.Item.URI = "ya://track/11"
				if reads >= 3 {
					mu.Lock()
					defer mu.Unlock()
					switch scenario {
					case "stop":
						status.Mode = "paused"
					case "voice pending":
						status.observationPending = true
					case "skip":
						status.Track = "12"
					case "revision":
						status.Revision++
					case "external pause":
						q.State = "paused"
					case "HDMI":
						q.Active = false
					case "same URI new key":
						q.Current.Key = "new"
					case "new queue":
						q.Items++
					case "progress":
						q.Elapsed = 1
					case "lost response":
						return "malformed"
					case "shuffle":
						q.Shuffle = true
					case "repeat":
						q.Repeat = "one"
					}
				}
				return q
			})
			s := Status{Config: cfg, Mode: "playing", Quiet: true, Track: "11"}
			mu.Lock()
			status = s
			mu.Unlock()
			var w playbackWatch
			w.start(s, Selection{URI: "ya://track/11", Domain: "yandex_music"})
			now := time.Now()
			w.check("room", s, now)
			w.check("room", s, now.Add(6*time.Second))
			lock.Lock()
			defer lock.Unlock()
			if reads != 3 {
				t.Fatalf("missing final guard %d", reads)
			}
			if scenario == "lost response" && (!w.offline || w.confirmed) {
				t.Error("read error treated as success")
			}
		})
	}
}

func TestAlbumStreamFallback(t *testing.T) {
	var lock sync.Mutex
	var got []string
	a := &albumQueue{index: 1, firstKey: "one", domain: "tidal", songs: []albumSong{
		{id: "10", uri: "td://track/40"}, {id: "11", uri: "td://track/41"}, {id: "12", uri: "td://track/42"}}}
	cfg := fakeAssistant(t, func(cmd string, args Args) any {
		lock.Lock()
		defer lock.Unlock()
		switch cmd {
		case "player_queues/items":
			var items []Args
			for i, uri := range a.media() {
				items = append(items, Args{"queue_item_id": []string{"one", "two", "three"}[i], "media_item": Args{"uri": uri}})
			}
			return items
		case "player_queues/get":
			return Args{"active": true, "state": "playing", "repeat_mode": "off", "items": 3, "current_index": 1, "current_item": Args{"queue_item_id": "two", "media_item": Args{"uri": "td://track/41"}}}
		case "player_queues/play_media":
			if args["option"] != "replace" {
				t.Errorf("unexpected option %v", args)
			}
			for _, uri := range args["media"].([]any) {
				got = append(got, uri.(string))
			}
		default:
			t.Errorf("unexpected %s", cmd)
		}
		return true
	})
	cfg.Order = []string{"tidal", "yandex_music"}
	s := Status{Config: cfg, Quiet: true, Mode: "playing", Track: "11", album: true, nextTrack: "12"}
	mu.Lock()
	status = s
	mu.Unlock()
	var w playbackWatch
	w.start(s, Selection{URI: "td://track/41", Domain: "tidal", album: a})
	w.retried = true
	now := time.Now()
	w.check("room", s, now)
	w.check("room", s, now.Add(4*time.Second))
	lock.Lock()
	defer lock.Unlock()
	if !slices.Equal(got, []string{"ya://track/11", "td://track/42"}) || w.sel.album.index != 0 || w.sel.album.domain != "tidal" {
		t.Fatalf("bad recovery %v", got)
	}
}

func TestMidStreamRecovery(t *testing.T) {
	var lock sync.Mutex
	var commands []string
	positions := []int{39, 40, 40, 40, 40, 40, 0, 1}
	cfg := fakeAssistant(t, func(cmd string, args Args) any {
		lock.Lock()
		defer lock.Unlock()
		if cmd == "player_queues/get" {
			elapsed := positions[0]
			positions = positions[1:]
			return Args{"active": true, "state": "playing", "repeat_mode": "off", "items": 2, "current_index": 1, "elapsed_time": elapsed, "current_item": Args{"duration": 200, "queue_item_id": "second", "media_item": Args{"uri": "ya://track/11"}}}
		}
		commands = append(commands, cmd)
		if cmd == "player_queues/seek" && args["position"] != float64(40) {
			t.Errorf("wrong position %v", args)
		}
		return true
	})
	s := Status{Config: cfg, Quiet: true, Mode: "playing", Track: "11"}
	mu.Lock()
	status = s
	mu.Unlock()
	var w playbackWatch
	w.start(s, Selection{URI: "ya://track/11", Domain: "yandex_music"})
	now := time.Now()
	for _, sec := range []int{0, 1, 6, 11, 16, 17, 18} {
		w.check("room", s, now.Add(time.Duration(sec)*time.Second))
	}
	lock.Lock()
	defer lock.Unlock()
	if !slices.Equal(commands, []string{"player_queues/play_media", "player_queues/seek"}) {
		t.Fatal(commands)
	}
}

func TestRecoveryStopsAtEnd(t *testing.T) {
	w := playbackWatch{sel: Selection{URI: "ya://track/11"}}
	q := Queue{State: "playing", Active: true, Elapsed: 168}
	q.Current.Duration = 180
	q.Current.Item.URI = w.sel.URI
	now := time.Now()
	w.stalled(q, now)
	q.Elapsed++
	w.stalled(q, now.Add(time.Second))
	if !w.confirmed || w.stalled(q, now.Add(time.Minute)) {
		t.Fatal("replayed track during natural transition")
	}
}

func TestOfflineDoesNotConsumeRetry(t *testing.T) {
	var lock sync.Mutex
	reads, writes := 0, 0
	cfg := fakeAssistant(t, func(cmd string, args Args) any {
		lock.Lock()
		defer lock.Unlock()
		if cmd == "player_queues/get" {
			reads++
			if reads == 2 {
				return "broken response"
			}
			return Args{"active": true, "state": "idle", "repeat_mode": "off", "items": 1, "current_item": Args{"queue_item_id": "owned", "media_item": Args{"uri": "ya://track/11"}}}
		}
		if cmd != "player_queues/play_media" {
			t.Errorf("unexpected %s", cmd)
		}
		writes++
		return true
	})
	s := Status{Config: cfg, Quiet: true, Mode: "playing", Track: "11"}
	mu.Lock()
	status = s
	mu.Unlock()
	var w playbackWatch
	w.start(s, Selection{URI: "ya://track/11", Domain: "yandex_music"})
	now := time.Now()
	for _, sec := range []int{0, 6, 9, 13, 14, 15, 19, 25, 40} {
		w.check("room", s, now.Add(time.Duration(sec)*time.Second))
		lock.Lock()
		if sec < 14 && writes > 0 || sec >= 14 && writes != 1 {
			t.Errorf("second %d writes %d", sec, writes)
		}
		lock.Unlock()
	}
	if w.sel.URI != "" {
		t.Fatal("exhausted service restarted")
	}
}

func TestPlaybackJournalSnapshots(t *testing.T) {
	old := state()
	defer func() { mu.Lock(); status = old; mu.Unlock() }()
	mu.Lock()
	status = Status{Inventory: Inventory{Players: []Output{{ID: "id", Name: "Room"}}}}
	mu.Unlock()
	reportPlayback("id", "source", "first")
	snapshot := state()
	for i := 0; i < 30; i++ {
		reportPlayback("id", "source", "later")
	}
	if len(snapshot.Events) != 1 || len(state().Events) != 20 || snapshot.Events[0][8:] != " · Room · source · first" {
		t.Fatal("incorrect journal snapshot")
	}
}
