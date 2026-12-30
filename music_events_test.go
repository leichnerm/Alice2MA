package main

import (
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const hint12 = "[audio_player_capability.cpp:1014] prefetchDirective [download track] (x) AUDIO_PLAY streamId=12, playerId=x [Prefetched, NeedBuffering]\n"
const auto12 = `[media_stats.cpp:199] event=track_start, payload={"id":"12","startByUserAction":false}`
const cancel11 = `[media_stats.cpp:266] event=track_finished, payload={"id":"11","reason":"cancel","startByUserAction":false}`

func TestQuasarIntent(t *testing.T) {
	for _, tc := range []struct {
		name, lines string
		want        bool
	}{
		{"automatic", auto12, true},
		{"normal finish", strings.Replace(cancel11, "cancel", "end", 1) + "\n" + auto12, true},
		{"foreign cancellation", strings.Replace(cancel11, "11", "17", 1) + "\n" + auto12, true},
		{"cancel overrides", cancel11 + "\n" + auto12, false},
		{"manual", strings.Replace(auto12, "false", "true", 1), false},
		{"unknown", strings.Replace(auto12, "false", "null", 1), false},
		{"missing", strings.Split(auto12, ",\"startBy")[0] + "}", false},
		{"broken", auto12[:len(auto12)-1], false},
		{"different stream", strings.Replace(auto12, "12", "23", 1), false},
		{"latest wins", auto12 + "\n" + strings.Replace(auto12, "false", "true", 1), false},
		{"finish flag belongs to old track", cancel11, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var m musicMonitor
			s := Status{Track: "11", Mode: "playing"}
			now := time.Now()
			m.observe(&s, observation{ID: "11", Mode: "playing"}, parseMusicEvents(tc.lines), now)
			obs := observation{ID: "12", Mode: "playing"}
			m.observe(&s, obs, nil, now.Add(150*time.Millisecond))
			if (s.automaticFrom == "11") != tc.want {
				t.Fatalf("automatic from %q", s.automaticFrom)
			}
			m.observe(&s, obs, nil, now.Add(300*time.Millisecond))
			if s.automaticFrom != "" {
				t.Fatal("replayed stale start")
			}
		})
	}
}

func TestMusicLogBoundaries(t *testing.T) {
	var reader tail
	path := t.TempDir() + "/maind.log"
	write := func(line string) {
		f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		if _, e = f.WriteString(line); e != nil {
			t.Fatal(e)
		}
	}
	write(hint12)
	if reader.lines(path) != "" {
		t.Fatal("read stale hint on boot")
	}
	write(hint12 + auto12[:37])
	got := parseMusicEvents(reader.lines(path))
	if len(got) != 1 || got[0].kind != "prefetch" || got[0].id != "12" {
		t.Fatal(got)
	}
	write(auto12[37:] + "\n")
	got = parseMusicEvents(reader.lines(path))
	if len(got) != 1 || !got[0].automatic {
		t.Fatal(got)
	}
	write(hint12) // Quasar rotated the file between two polls
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	write(cancel11 + "\n")
	got = parseMusicEvents(reader.lines(path))
	if len(got) != 2 || got[0].id != "12" || !got[1].cancelled {
		t.Fatal(got)
	}
}

func TestPrefetchPlayback(t *testing.T) {
	for _, scenario := range []string{"match", "other", "revision", "paused", "disabled", "afterChange"} {
		t.Run(scenario, func(t *testing.T) {
			var reads, writes atomic.Int32
			target := "12"
			if scenario == "other" {
				target = "13"
			}
			uri := "ya://track/" + target
			cfg := fakeAssistantWithHook(t, func(cmd string, a Args) any {
				switch cmd {
				case "player_queues/play_media":
					if a["media"] != uri {
						t.Error("wrong media", a)
					}
					writes.Add(1)
					return true
				case "player_queues/get":
					return Args{"active": true, "state": "playing", "current_item": Args{"media_item": Args{"uri": uri}}}
				default:
					t.Error(cmd)
					return nil
				}
			}, func(cmd string) {
				if cmd == "music/item_by_uri" {
					reads.Add(1)
				}
			})
			s := Status{Track: "11", Config: cfg, Quiet: true, Mode: "playing"}
			var m musicMonitor
			now := time.Now()
			obs := observation{ID: "11", Mode: "playing"}
			m.observe(&s, obs, parseMusicEvents(hint12+hint12), now)
			p := m.next
			if p == nil {
				t.Fatal("missed hint")
			}
			select {
			case <-p.done:
			case <-time.After(2 * time.Second):
				t.Fatal("lookup timeout")
			}
			m.observe(&s, obs, parseMusicEvents(hint12), now)
			if p != m.next || p.result.URI != "ya://track/12" || reads.Load() != 1 || writes.Load() != 0 {
				t.Fatal("prefetch duplicated, missing, or started playback")
			}
			switch scenario {
			case "revision":
				s.Revision++
			case "paused":
				m.observe(&s, observation{ID: "11", Mode: "paused"}, nil, now)
			case "disabled":
				s.Config.Enabled = false
				m.observe(&s, obs, nil, now)
				s.Config.Enabled = true
			}
			obs.ID = target
			m.observe(&s, obs, nil, now)
			if scenario == "afterChange" {
				s.Revision++
			}
			s.Track = target
			mu.Lock()
			status = s
			mu.Unlock()
			if _, e := cfg.play("room", s, false, "", &handoff{}); e != nil {
				t.Fatal(e)
			}
			want := int32(2)
			if scenario == "match" {
				want = 1
			}
			if reads.Load() != want || writes.Load() != 1 {
				t.Fatalf("reads=%d writes=%d", reads.Load(), writes.Load())
			}
		})
	}
}

func TestCancelStuckPrediction(t *testing.T) {
	blocked, release := make(chan struct{}), make(chan struct{})
	cfg := fakeAssistantWithHook(t, func(cmd string, a Args) any { t.Error(cmd); return nil }, func(cmd string) {
		if cmd == "music/item_by_uri" {
			close(blocked)
			<-release
		}
	})
	defer close(release)
	s := Status{Track: "11", Config: cfg, Quiet: true, Mode: "playing"}
	var m musicMonitor
	m.observe(&s, observation{ID: "11", Mode: "playing"}, parseMusicEvents(hint12), time.Now())
	select {
	case <-blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("no lookup")
	}
	p := m.next
	m.observe(&s, observation{ID: "13", Mode: "playing"}, nil, time.Now())
	select {
	case <-p.done:
		if p.result.URI != "" || s.prepared.URI != "" {
			t.Fatal("obsolete result")
		}
	case <-time.After(time.Second):
		t.Fatal("lookup still blocked")
	}
}

func TestChangedPredictionSharedByOutputs(t *testing.T) {
	var lookups, plays atomic.Int32
	cfg := fakeAssistantWithHook(t, func(cmd string, a Args) any {
		switch cmd {
		case "player_queues/play_media":
			if a["media"] != "ya://track/13" {
				t.Error("wrong candidate", a)
			}
			plays.Add(1)
			return true
		case "player_queues/get":
			return Args{"active": true, "state": "playing", "current_item": Args{"media_item": Args{"uri": "ya://track/13"}}}
		default:
			t.Error(cmd)
			return nil
		}
	}, func(cmd string) {
		if cmd == "music/item_by_uri" {
			lookups.Add(1)
		}
	})
	cfg.Outputs = []string{"left", "right"}
	s := Status{Config: cfg, Track: "11", Quiet: true, Mode: "playing"}
	var m musicMonitor
	now := time.Now()
	for _, id := range []string{"12", "13"} {
		m.observe(&s, observation{ID: "11", Mode: "playing"}, []musicEvent{{kind: "prefetch", id: id}}, now)
		select {
		case <-m.next.done:
		case <-time.After(2 * time.Second):
			t.Fatal("lookup timeout")
		}
	}
	if plays.Load() != 0 {
		t.Fatal("changed queue before selection")
	}
	m.observe(&s, observation{ID: "13", Mode: "playing"}, nil, now)
	s.Track = "13"
	mu.Lock()
	status = s
	mu.Unlock()
	for _, out := range cfg.Outputs {
		if _, err := cfg.play(out, s, false, "", &handoff{}); err != nil {
			t.Fatal(err)
		}
	}
	if lookups.Load() != 2 || plays.Load() != 2 {
		t.Fatalf("lookups %d, plays %d", lookups.Load(), plays.Load())
	}
}
