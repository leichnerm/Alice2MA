package main

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

func TestAlbumContext(t *testing.T) {
	for _, tc := range []struct {
		kind           string
		shuffle, album bool
	}{
		{"Album", false, true}, {"Album", true, false}, {"Radio", false, false}, {"Playlist", false, false},
	} {
		b, _ := json.Marshal(Args{"screen_type": "Music", "stream": Args{"id": "11:456"}, "metadata": Args{"glagol_metadata": Args{"music_metadata": Args{"type": tc.kind, "shuffled": tc.shuffle, "id": "99", "next_track_info": Args{"id": 12}}}}})
		for _, n := range []protowire.Number{6, 2, 1} {
			b = protowire.AppendBytes(protowire.AppendTag(nil, n, 2), b)
		}
		o := parse(b)
		if o.Album != tc.album || o.ID != "11" || (o.Next == "12") != tc.album {
			t.Fatal(tc, o)
		}
	}
}

func fixtureTrack(id string) Args {
	return Args{"name": "Song " + id, "artists": []Args{{"name": "Artist"}}, "duration": 185, "uri": "ya://track/" + id,
		"album":             Args{"provider": "ya", "item_id": "a"},
		"provider_mappings": []Args{{"item_id": id, "provider_domain": "yandex_music", "provider_instance": "ya", "available": true}}}
}

func TestAlbumOutput(t *testing.T) {
	for _, scenario := range []string{"radio", "manual", "skip", "back", "manualDuringTail", "stopDuringTail", "pause", "naturalEnd", "stop", "foreign", "differentNext", "sameID", "alreadyAdvanced", "interrupted", "failedLookup", "pauseDuringTail"} {
		t.Run(scenario, func(t *testing.T) {
			var lock sync.Mutex
			var items, commands []string
			index := 0
			mode := "idle"
			item := func(uri string) any {
				id := strings.TrimPrefix(uri, "ya://track/")
				if id == "77" {
					return Args{}
				}
				return fixtureTrack(id)
			}
			cfg := fakeServer(t, func(cmd string, a Args) any {
				lock.Lock()
				defer lock.Unlock()
				switch cmd {
				case "music/albums/album_tracks":
					return []Args{fixtureTrack("11"), fixtureTrack("12"), fixtureTrack("13")}
				case "player_queues/get":
					q := Args{"items": len(items), "current_index": index, "state": mode, "active": true, "elapsed_time": 140, "repeat_mode": "off"}
					if len(items) > index {
						q["current_item"] = Args{"queue_item_id": "owned", "duration": 185, "media_item": Args{"uri": "ya://track/" + items[index]}}
					}
					return q
				case "player_queues/play_media":
					if a["option"] != "replace" || a["shuffle"] != false {
						t.Errorf("unexpected queue write %v", a)
					}
					items = nil
					switch v := a["media"].(type) {
					case []any:
						for _, x := range v {
							items = append(items, strings.TrimPrefix(x.(string), "ya://track/"))
						}
					case string:
						items = []string{strings.TrimPrefix(v, "ya://track/")}
					}
					commands = append(commands, strings.Join(items, "+"))
					index = 0
					mode = "playing"
				case "player_queues/pause":
					mode = "paused"
					commands = append(commands, "pause")
				case "player_queues/play":
					mode = "playing"
					commands = append(commands, "resume")
				case "player_queues/items":
					var list []Args
					for _, id := range items {
						list = append(list, Args{"queue_item_id": "owned", "media_item": fixtureTrack(id)})
					}
					return list
				case "player_queues/clear":
					items = nil
					commands = append(commands, "clear")
					mu.Lock()
					status.Mode = "paused"
					mu.Unlock()
				default:
					t.Errorf("unexpected %s", cmd)
				}
				return true
			}, nil, item)
			s := Status{Config: cfg, Quiet: true, Mode: "playing", Track: "11", album: true, nextTrack: "12"}
			step := 0
			runOutput("room", func() bool {
				lock.Lock()
				defer lock.Unlock()
				step++
				switch step {
				case 1:
				case 2:
					if !slices.Equal(items, []string{"11", "12", "13"}) {
						t.Fatalf("initial queue %v", items)
					}
					s.Track = "12"
					s.nextTrack = "13"
					s.automaticFrom = "11"
					switch scenario {
					case "skip":
						s.automaticFrom = ""
					case "alreadyAdvanced":
						index = 1
					case "sameID":
						s.Track = "11"
						s.album = false
						s.automaticFrom = ""
					case "differentNext":
						s.nextTrack = "90"
					case "manual":
						s.Track = "90"
						s.album = false
						s.automaticFrom = ""
					case "failedLookup":
						s.Track = "77"
						s.album = false
						s.automaticFrom = ""
					}
				case 3:
					switch scenario {
					case "manual", "sameID", "skip", "differentNext", "failedLookup":
						return false
					case "pause":
						s.Mode = "paused"
					case "foreign":
						items = []string{"99"}
						s.Mode = "paused"
					case "back":
						s.Track = "11"
						s.automaticFrom = ""
						s.nextTrack = "12"
					default:
						index = 1
						s.Track = "13"
						s.nextTrack = ""
						s.automaticFrom = "12"
					}
				case 4:
					switch scenario {
					case "pause":
						s.Mode = "playing"
					case "foreign", "back", "alreadyAdvanced":
						return false
					default:
						index = 2
						s.Track = "90"
						s.automaticFrom = "13"
						s.album = false
						if scenario == "stop" || scenario == "naturalEnd" {
							s.Mode = "paused"
							s.Track = "13"
							s.album = true
							s.ended = scenario == "naturalEnd"
						}
						if scenario == "interrupted" {
							s.automaticFrom = ""
						}
					}
				case 5:
					switch scenario {
					case "manualDuringTail":
						s.Track = "91"
						s.automaticFrom = ""
					case "radio":
						mode = "idle"
						time.Sleep(370 * time.Millisecond)
					case "stopDuringTail", "pauseDuringTail":
						s.Mode = "paused"
					default:
						return false
					}
				case 6:
					if scenario != "pauseDuringTail" {
						return false
					}
					s.Mode = "playing"
				default:
					return false
				}
				mu.Lock()
				status = s
				mu.Unlock()
				return true
			})
			want := []string{"11+12+13"}
			switch scenario {
			case "pause", "pauseDuringTail":
				want = append(want, "pause", "resume")
			case "stop", "stopDuringTail":
				want = append(want, "pause")
			case "radio", "manual", "interrupted":
				want = append(want, "90")
			case "manualDuringTail":
				want = append(want, "91")
			case "skip":
				want = append(want, "12+13")
			case "back":
				want = append(want, "11+12+13")
			case "sameID":
				want = append(want, "11")
			case "differentNext":
				want = append(want, "12")
			case "failedLookup":
				want = append(want, "clear")
			}
			lock.Lock()
			defer lock.Unlock()
			if !slices.Equal(commands, want) {
				t.Fatalf("writes %v, want %v", commands, want)
			}
		})
	}
}

func TestProviderAlbum(t *testing.T) {
	for _, tc := range []string{"mixed", "wrongEdition", "order", "short", "duration", "wrongNext", "last", "credentials"} {
		t.Run(tc, func(t *testing.T) {
			src := []Args{fixtureTrack("11"), fixtureTrack("12"), fixtureTrack("13")}
			dst := []Args{fixtureTrack("11"), fixtureTrack("12"), fixtureTrack("13")}
			for i, id := range []string{"21", "22", "23"} {
				dst[i]["provider_mappings"] = []Args{{"provider_instance": "t", "provider_domain": "tidal", "item_id": id, "available": true}}
			}
			dst[0]["artists"] = []Args{{"name": "Artist"}, {"name": "Guest"}}
			src[0]["artists"] = []Args{{"name": "Guest"}, {"name": "Artist"}}
			match := fixtureTrack("12")
			match["provider_mappings"] = dst[1]["provider_mappings"]
			match["album"] = Args{"provider": "t", "item_id": "b"}
			dst[1]["provider_mappings"] = []Args{{"provider_domain": "apple_music", "available": true, "provider_instance": "ap", "item_id": "99"}}
			s := Status{album: true, Track: "11", nextTrack: "12"}
			sel := Selection{URI: "t://track/21", Domain: "tidal", original: albumRef{ID: "a", Provider: "ya"}, target: albumRef{ID: "b", Provider: "t"}}
			switch tc {
			case "wrongEdition":
				match["album"] = Args{"provider": "t", "item_id": "deluxe"}
			case "order":
				dst[2], dst[1] = dst[1], dst[2]
			case "short":
				dst = dst[:2]
			case "duration":
				dst[2]["duration"] = 190
			case "wrongNext":
				s.nextTrack = "13"
			case "last":
				s.Track = "13"
				s.nextTrack = ""
				sel.URI = "t://track/23"
			case "credentials":
				match["provider_mappings"] = []Args{{"provider_domain": "tidal", "provider_instance": "other", "item_id": "22", "available": true}}
			}
			cfg := fakeAssistant(t, func(cmd string, a Args) any {
				switch cmd {
				case "music/albums/album_tracks":
					if a["item_id"] == "a" {
						return src
					}
					return dst
				case "music/search":
					return Args{"tracks": []Args{match}}
				default:
					t.Error(cmd)
					return nil
				}
			})
			m, err := cfg.dial()
			if err != nil {
				t.Fatal(err)
			}
			defer m.conn.Close()
			got := m.planAlbum(s, sel)
			switch tc {
			case "mixed":
				if got == nil || !slices.Equal(got.media(), []string{"t://track/21", "t://track/22", "t://track/23"}) {
					t.Fatal(got)
				}
			case "last":
				if got == nil || !slices.Equal(got.media(), []string{"t://track/23"}) {
					t.Fatal(got)
				}
			default:
				if got != nil {
					t.Fatal(got)
				}
			}
		})
	}
}

func TestAlbumDrain(t *testing.T) {
	now := time.Unix(100, 0)
	a := albumQueue{songs: []albumSong{{uri: "ya://track/13"}}}
	q := Queue{Active: true, State: "playing", Repeat: "off", Items: 1, Elapsed: 132}
	q.Current.Item.URI = "ya://track/13"
	for i := range 40 {
		if !a.draining(q, now.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("cut at %d", i)
		}
		q.Elapsed++
	}
	q.Elapsed--
	if a.draining(q, now.Add(time.Minute)) {
		t.Fatal("stalled clock")
	}
	for _, state := range []string{"idle", "paused"} {
		q.State = state
		if a.draining(q, now) {
			t.Fatal(state)
		}
	}
	q.State = "playing"
	q.Repeat = "all"
	if a.draining(q, now) {
		t.Fatal("repeat")
	}
	q.Repeat = "off"
	q.Current.Item.URI = "ya://track/10"
	if a.draining(q, now) {
		t.Fatal("foreign")
	}
}

func TestAlbumClearOwnership(t *testing.T) {
	for _, tc := range []string{"foreign", "edited", "extra", "unknown", "cancelled"} {
		t.Run(tc, func(t *testing.T) {
			a := albumQueue{songs: []albumSong{{uri: "ya://track/11"}, {uri: "ya://track/12"}}, firstKey: "key"}
			items := []Args{{"queue_item_id": "key", "media_item": fixtureTrack("11")}, {"media_item": fixtureTrack("12")}}
			switch tc {
			case "foreign":
				items[0]["queue_item_id"] = "other"
			case "edited":
				items[1]["media_item"] = fixtureTrack("15")
			case "extra":
				items = append(items, Args{"media_item": fixtureTrack("13")})
			case "unknown":
				a.firstKey = ""
			}
			cfg := fakeAssistant(t, func(cmd string, _ Args) any {
				if cmd != "player_queues/items" {
					t.Errorf("unsafe write %s", cmd)
				}
				return items
			})
			s := Status{Config: cfg, Mode: "playing", Track: "14", Quiet: true}
			mu.Lock()
			status = s
			if tc == "cancelled" {
				status.Track = "15"
			}
			mu.Unlock()
			if a.clearAfterFailure(cfg, "room", s) {
				t.Fatal("cleared unrelated queue")
			}
		})
	}
}

func TestAlbumEndSignals(t *testing.T) {
	for _, tc := range []struct {
		reason string
		ended  bool
	}{
		{"", true}, {"end", true}, {"cancel", false}, {"error", false}, {"stop", false},
	} {
		s := Status{Track: "13", Mode: "playing", album: true}
		line := `[media_stats.cpp:2] event=track_finished, payload={"id":"13","reason":"` + tc.reason + `"}`
		var m musicMonitor
		m.observe(&s, observation{Mode: "empty"}, parseMusicEvents(line), time.Now())
		if s.ended != tc.ended {
			t.Fatal(tc)
		}
		m.observe(&s, observation{ID: "14", Mode: "playing"}, []musicEvent{{kind: "start", automatic: true, id: "14"}}, time.Now())
		if s.ended || (tc.reason == "cancel" && s.automaticFrom != "") {
			t.Fatal("stale end", tc)
		}
	}
}

func TestCancelAlbumListing(t *testing.T) {
	release := make(chan struct{})
	cfg := fakeServer(t, func(cmd string, _ Args) any {
		if cmd != "music/albums/album_tracks" {
			t.Errorf("unexpected write %s", cmd)
			return nil
		}
		mu.Lock()
		status.Track = "90"
		mu.Unlock()
		<-release
		return []Args{fixtureTrack("11"), fixtureTrack("12")}
	}, nil, func(string) any { return fixtureTrack("11") })
	defer close(release)
	s := Status{Config: cfg, Mode: "playing", Quiet: true, Track: "11", album: true, nextTrack: "12"}
	mu.Lock()
	status = s
	mu.Unlock()
	start := time.Now()
	_, err := cfg.play("room", s, false, "", &handoff{})
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatal("obsolete album request", err)
	}
}

// A compilation can have the closest duration while the requested album
// differs by a second due to rounding in the two catalogs.
func TestAlbumBeforeCompilation(t *testing.T) {
	src := []Args{fixtureTrack("11"), fixtureTrack("12")}
	src[0]["album"] = Args{"provider": "ya", "item_id": "a", "name": "Dance Floor"}
	track := func(id, name, album, title string, duration int) Args {
		v := fixtureTrack(name)
		v["duration"] = duration
		v["uri"] = "td://track/" + id
		v["album"] = Args{"provider": "td", "item_id": album, "name": title}
		v["provider_mappings"] = []Args{{"provider_domain": "tidal", "provider_instance": "td", "item_id": id, "available": true}}
		return v
	}
	dst := []Args{track("21", "11", "b", "Dance floor", 186), track("22", "12", "b", "Dance floor", 186)}
	compilation := track("31", "11", "c", "Hits", 185)
	deluxe := track("41", "11", "d", "Dance Floor", 185)
	deluxe["album"].(Args)["version"] = "Deluxe"
	cfg := fakeServer(t, func(cmd string, a Args) any {
		switch cmd {
		case "music/search":
			return Args{"tracks": []Args{compilation, deluxe, dst[0]}}
		case "music/albums/album_tracks":
			switch a["item_id"] {
			case "a":
				return src
			case "b":
				return dst
			}
			return []Args{compilation}
		default:
			t.Errorf("unexpected command %s", cmd)
			return nil
		}
	}, nil, func(string) any { return src[0] }, Provider{ID: "td", Domain: "tidal", Type: "music", Available: true, Features: []string{"library_tracks", "search"}})
	cfg.Order = []string{"tidal", "yandex_music"}
	for _, album := range []bool{false, true} {
		s := Status{Config: cfg, Track: "11", Quiet: true, Mode: "playing", album: album, nextTrack: "12"}
		mu.Lock()
		status = s
		mu.Unlock()
		m, err := cfg.dial()
		if err != nil {
			t.Fatal(err)
		}
		sel, err := m.lookup(s, cfg.Order)
		m.conn.Close()
		if err != nil {
			t.Fatal(err)
		}
		if album {
			if sel.URI != "td://track/21" || sel.album == nil || !slices.Equal(sel.album.media(), []string{"td://track/21", "td://track/22"}) {
				t.Fatalf("album search picked %s, plan %v", sel.URI, sel.album)
			}
		} else if sel.URI != "td://track/31" || sel.album != nil {
			t.Fatalf("single track changed: %s", sel.URI)
		}
	}
}
