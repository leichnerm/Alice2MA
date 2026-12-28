package main

import (
	"bytes"
	"encoding/binary"
	"google.golang.org/protobuf/encoding/protowire"
	"math"
	"testing"
)

func TestQuasarLevel(t *testing.T) {
	for _, tt := range []struct {
		p    float32
		mute byte
		want int
		ok   bool
	}{
		{45, 0, 45, true}, {60, 1, 0, true}, {59.99, 0, 60, true}, {101, 0, 0, false}, {float32(math.NaN()), 0, 0, false},
	} {
		body := message(1, message(11, protowire.AppendFixed32([]byte{24, tt.mute, 53}, math.Float32bits(tt.p))))
		for _, frame := range [][]byte{message(198, body), protowire.AppendVarint(protowire.AppendTag(message(252, body), 253, 0), 198)} {
			if p, ok := stationLevel(frame); ok != tt.ok || p != tt.want {
				t.Fatal(p, ok)
			}
		}
	}
	for _, b := range [][]byte{nil, {0}, {0xff, 0xff, 0xff, 0xff}, volumeDirective(60)} {
		if _, e := readLevel(bytes.NewReader(b)); e == nil {
			t.Fatal("unexpected state")
		}
	}
	d := volumeDirective(65)
	if int(binary.LittleEndian.Uint32(d)) != len(d)-4 {
		t.Fatal("length")
	}
	var f firmware
	f.Stereo.Port = 9921
	f.IO.Port = 9910
	f.Volume.Settings.Map = `{"0":0,"1":49,"20":255}`
	h := f.hardware("Limits: Playback 0 - 255")
	if !h.separate {
		t.Fatal(h)
	}
	for p, want := range map[int]int{0: 0, 5: 49, 45: 136, 50: 147, 60: 168, 100: 255} {
		if h.curve[p/5] != want {
			t.Fatal(p)
		}
	}
}

func TestAutomaticVolume(t *testing.T) {
	before := state()
	defer func() { mu.Lock(); status = before; mu.Unlock() }()
	mu.Lock()
	status = Status{Config: Config{Enabled: true, Automatic: true, Volume: true}, Mode: "playing", Quiet: true}
	mu.Unlock()
	v := volumeSession{voice: 60, level: 65, active: true}
	v.publish(false, "")
	if state().musicChange(0) {
		t.Fatal("initial sync changed player")
	}
	v.level = 55
	v.publish(true, "")
	s := state()
	if !s.musicChange(0) || s.musicChange(1) || s.VoiceLevel != 60 || scaled(s.Volume, 50) != 28 {
		t.Fatal("user event")
	}
	for _, mode := range []string{"paused", "idle"} {
		s.Mode = mode
		if s.musicChange(0) {
			t.Fatal(mode)
		}
	}
	v.active = false
	v.publish(false, "")
	v.active = true
	v.publish(false, "")
	if state().musicChange(0) {
		t.Fatal("stale command after resume")
	}
	if loadConfig([]byte(`{"Volume":true,"Limit":50}`)).Automatic || !loadConfig(nil).Automatic {
		t.Fatal("defaults")
	}
}

func TestActiveInputVolume(t *testing.T) {
	old, current := 33.0, 25.0
	p := Player{Type: "group", Level: &old, GroupLevel: &current}
	base := p.indicator(50)
	if base != 50 || startupLevel(base, 60, 60) != 50 || scaled(startupLevel(base, 60, 55), 50) != 23 {
		t.Fatal("first volume down must lower the active input")
	}
	if startupLevel(5, 60, 45) != 0 || startupLevel(95, 60, 70) != 100 || startupLevel(45, 60, 100) != 100 {
		t.Fatal("startup bounds")
	}
}
