package main

import (
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestFinishBeforeSwitch(t *testing.T) {
	for _, scenario := range []string{"finish", "stop", "stalled", "skip", "foreign", "voice", "unknown", "stopAfter"} {
		t.Run(scenario, func(t *testing.T) {
			var lock sync.Mutex
			var commands []string
			uri := "ya://track/11"
			queueState := "playing"
			cfg := fakeAssistant(t, func(cmd string, a Args) any {
				lock.Lock()
				defer lock.Unlock()
				switch cmd {
				case "player_queues/get":
					return Args{"active": true, "state": queueState, "elapsed_time": 176, "items": 1, "repeat_mode": "off", "current_item": Args{"duration": 180, "media_item": Args{"uri": uri}}}
				case "player_queues/play_media":
					option := a["option"].(string)
					commands = append(commands, option+":"+a["media"].(string))
					if option == "replace" {
						uri = a["media"].(string)
						queueState = "playing"
					}
				case "player_queues/pause":
					commands = append(commands, "pause")
				default:
					t.Errorf("unexpected command %s", cmd)
				}
				return true
			})
			s := Status{Config: cfg, Quiet: true, Mode: "playing", Track: "11"}
			i := 0
			runOutput("room", func() bool {
				lock.Lock()
				defer lock.Unlock()
				i++
				switch i {
				case 2:
					now := time.Now()
					m := new(playbackMonitor)
					id := "12"
					lastVoice := now.Add(-time.Second) // unrelated speech must not force a skip
					if scenario == "voice" || scenario == "unknown" {
						id = "14"
						lastVoice = time.Time{}
					}
					obs := observation{ID: id, Mode: "playing"}
					var events []musicEvent
					if scenario != "unknown" {
						events = []musicEvent{{kind: "start", id: id, automatic: scenario != "voice"}}
					}
					new(musicMonitor).observe(&s, obs, events, now)
					m.update(&s, obs, nil, now, lastVoice)
				case 3:
					switch scenario {
					case "finish":
						uri = "ya://track/12"
					case "stopAfter":
						uri = "ya://track/12"
						s.Mode = "paused"
					case "stop":
						s.Mode = "paused"
					case "stalled":
						queueState = "idle"
					case "skip":
						s.Track = "13"
					case "foreign":
						uri = "other://track/3"
						s.Mode = "paused"
					}
				case 4:
					if scenario == "stalled" {
						time.Sleep(500 * time.Millisecond)
					}
				case 6:
					return false
				}
				mu.Lock()
				status = s
				mu.Unlock()
				return true
			})
			want := []string{"next:ya://track/12"}
			switch scenario {
			case "voice", "unknown":
				want = []string{"replace:ya://track/14"}
			case "stop", "stopAfter":
				want = append(want, "pause")
			case "skip":
				want = append(want, "replace:ya://track/13")
			case "stalled":
				want = append(want, "replace:ya://track/12")
			}
			lock.Lock()
			defer lock.Unlock()
			if !slices.Equal(commands, want) {
				t.Fatalf("got %v want %v", commands, want)
			}
		})
	}
}

func TestConsecutiveTransitions(t *testing.T) {
	const uri = "ya://track/11"
	var q Queue
	if err := json.Unmarshal([]byte(`{"active":true,"state":"playing","repeat_mode":"off","items":5,"current_index":4,"elapsed_time":160,"elapsed_time_last_updated":990,"current_item":{"media_item":{"uri":"ya://track/11","duration":180}}}`), &q); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	if !q.finishing(uri, now) {
		t.Fatal("play history must not prevent next transition")
	}
	for name, change := range map[string]func(*Queue){
		"early":            func(q *Queue) { q.Elapsed = 110 },
		"paused":           func(q *Queue) { q.State = "paused" },
		"repeat":           func(q *Queue) { q.Repeat = "one" },
		"other":            func(q *Queue) { q.Current.Item.URI = "ya://track/22" },
		"upcoming":         func(q *Queue) { q.Items++ },
		"unknown duration": func(q *Queue) { q.Current.Item.Duration = 0 },
		"inactive":         func(q *Queue) { q.Active = false },
	} {
		copy := q
		change(&copy)
		if copy.finishing(uri, now) {
			t.Error(name)
		}
	}
}

func TestSlowLookupInterrupted(t *testing.T) {

	release := make(chan struct{})
	cfg := fakeAssistantWithHook(t, func(string, Args) any { t.Error("obsolete command"); return nil }, func(cmd string) {
		if cmd == "music/item_by_uri" {
			mu.Lock()
			status.Mode = "paused"
			mu.Unlock()
			<-release
		}
	})
	defer close(release)
	s := Status{Config: cfg, Quiet: true, Mode: "playing", Track: "11"}
	mu.Lock()
	status = s
	mu.Unlock()
	start := time.Now()
	_, err := cfg.play("room", s, false, "", &handoff{})
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatal("stop blocked by stale lookup", err)
	}
}
