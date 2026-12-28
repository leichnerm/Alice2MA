package main

import (
	"encoding/json"
	"google.golang.org/protobuf/encoding/protowire"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNative(t *testing.T) {
	for _, tc := range []struct{ in, mode, id string }{
		{`{"screen_type":"Music","stream":{"id":"123:4"},"set_pause":false}`, "playing", "123"},
		{`{"screen_type":"Music","metadata":{"glagol_metadata":{"music_metadata":{"id":55}}},"set_pause":true}`, "paused", "55"},
		{`{"screen_type":"Radio","stream":{"id":"123"}}`, "other", ""},
		{`{"screen_type":"Music","metadata":{"glagol_metadata":{"music_metadata":{"id":"991"}}},"stream":{"id":"992"}}`, "playing", "992"},
		{"{", "unknown", ""},
	} {
		b := []byte(tc.in)
		for _, n := range []protowire.Number{6, 2, 1} {
			b = protowire.AppendBytes(protowire.AppendTag(nil, n, 2), b)
		}
		if got := parse(b); got.Mode != tc.mode || got.ID != tc.id {
			t.Error(got)
		}
	}
	if parse(nil).Mode != "empty" {
		t.Fatal("empty")
	}
	if transition.MatchString("[voice mark=abc] switchUserState from PLAYING to STOPPED") {
		t.Error("voice")
	}
	if !transition.MatchString("[audio stream=123 mark=abc] switchUserState from PLAYING to PAUSED") {
		t.Error("pause")
	}
}
func TestMatch(t *testing.T) {
	var target Track
	if err := json.Unmarshal([]byte(`{"name":"Трек","artists":[{"name":"А"}],"duration":201,"uri":"tidal://track/55","provider_mappings":[{"provider_domain":"tidal","available":true}]}`), &target); err != nil {
		t.Fatal(err)
	}
	remix := target
	remix.Version = "remix"
	long := target
	long.Duration += 5
	if best(target, []Track{remix, long}, "tidal") != "" || best(target, []Track{long, target}, "tidal") != target.URI {
		t.Fatal("lookup")
	}
}
func TestWeb(t *testing.T) {
	for _, tc := range []struct {
		auth bool
		want int
	}{{false, 401}, {true, 400}} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/config", strings.NewReader("{}"))
		if tc.auth {
			r.SetBasicAuth("midi", "test")
		}
		serve("test")(w, r)
		if w.Code != tc.want {
			t.Fatal(w.Code)
		}
	}
}
func TestVolume(t *testing.T) {
	for raw, level := range map[int]int{0: 0, 58: 50, 66: 60, 75: 70, 100: 100} {
		if logical(raw) != level || scaled(logical(raw), 50) != level/2 {
			t.Error(raw, logical(raw))
		}
	}
}
