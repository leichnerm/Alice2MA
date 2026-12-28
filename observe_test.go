package main

import (
	"math"
	"os"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

func TestSpeechAndStop(t *testing.T) {
	var m playbackMonitor
	var s Status
	start := time.Unix(100, 0)
	voice := start.Add(900 * time.Millisecond)
	step := func(ms int, mode, id, log, want, wantID string) {
		t.Helper()
		now := start.Add(time.Duration(ms) * time.Millisecond)
		var last time.Time
		if !now.Before(voice) {
			last = voice
		}
		m.update(&s, observation{Mode: mode, ID: id}, transition.FindAllStringSubmatch(log, -1), now, last)
		if s.Mode != want || s.Track != wantID {
			t.Fatalf("%d ms: got %s/%s want %s/%s", ms, s.Mode, s.Track, want, wantID)
		}
	}
	const stop = "[audio stream=11 mark=x] switchUserState from PLAYING to STOPPED"
	step(0, "playing", "11", "", "playing", "11")
	step(100, "empty", "", stop, "playing", "11")
	step(1500, "empty", "", "", "playing", "11") // speech still within grace period
	step(1600, "playing", "11", "", "playing", "11")
	step(2500, "playing", "11", "", "playing", "11")
	step(2600, "playing", "12", stop, "playing", "12")
	step(4000, "playing", "12", "", "playing", "12")
	step(4100, "paused", "12", "", "paused", "12")
	step(4200, "playing", "12", "", "playing", "12")
	step(4300, "empty", "", "", "playing", "12")
	step(5500, "empty", "", "", "paused", "12")
}

func TestJournalBoundaries(t *testing.T) {
	path := t.TempDir() + "/mediad.log"
	var tail tail
	write := func(data string) {
		t.Helper()
		f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = f.WriteString(data); e != nil {
			t.Fatal(e)
		}
		if e = f.Close(); e != nil {
			t.Fatal(e)
		}
	}
	check := func(id string) {
		t.Helper()
		got := tail.read(path)
		if id == "" && len(got) == 0 {
			return
		}
		if len(got) != 1 || got[0][1] != id || got[0][2] != "PAUSED" {
			t.Fatalf("expected stream %q, got %v", id, got)
		}
	}
	const end = " mark=x] switchUserState from PLAYING to PAUSED\n"
	write("[audio stream=1" + end)
	check("")
	write("[audio stream=2")
	check("")
	write(end)
	check("2")
	check("")
	write("[audio stream=3 ")
	check("")
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	write(end + "[audio stream=4" + end)
	check("4")
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	write("[audio stream=5" + end)
	check("5")
	write("[audio stream=6 broken\n[voice" + end)
	check("")
}

func FuzzQuasar(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0x0a, 0xff})
	f.Add(message(1, message(2, message(6, []byte(`{"screen_type":"Music","stream":{"id":"17:1"}}`)))))
	f.Add(message(198, message(1, message(11, protowire.AppendFixed32([]byte{53}, math.Float32bits(45))))))
	f.Fuzz(func(t *testing.T, b []byte) {
		s := parse(b)
		if (s.Mode == "playing" || s.Mode == "paused") != digits.MatchString(s.ID) {
			t.Fatalf("invalid track observation %+v", s)
		}
		if v, ok := stationLevel(b); ok && (v < 0 || v > 100 || v%5 != 0) {
			t.Fatalf("invalid volume %d", v)
		}
	})
}
