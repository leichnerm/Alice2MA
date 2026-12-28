package main

import (
	"bytes"
	"encoding/json"
	"google.golang.org/protobuf/encoding/protowire"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const snapshot = "/tmp/directiveSequencerState.proto"
const journal = "/data/quasar/daemons_logs/mediad.log"

func field(b []byte, want protowire.Number) []byte {
	for len(b) > 0 {
		n, t, k := protowire.ConsumeTag(b)
		if k <= 0 {
			return nil
		}
		b = b[k:]
		if n == want && t == protowire.BytesType {
			v, k := protowire.ConsumeBytes(b)
			if k >= 0 {
				return v
			}
			return nil
		}
		k = protowire.ConsumeFieldValue(n, t, b)
		if k <= 0 {
			return nil
		}
		b = b[k:]
	}
	return nil
}

var digits = regexp.MustCompile("^[0-9]{1,18}$")

type observation struct {
	ID, Mode string
	Offset   int
}

func parse(b []byte) observation {
	if len(b) == 0 {
		return observation{Mode: "empty"}
	}
	var d struct {
		Screen string `json:"screen_type"`
		Pause  bool   `json:"set_pause"`
		Stream struct {
			ID     json.RawMessage
			Offset int `json:"offset_ms"`
		}
		Metadata struct {
			Glagol struct {
				Music struct{ ID json.RawMessage } `json:"music_metadata"`
			} `json:"glagol_metadata"`
		}
	}
	if json.Unmarshal(field(field(field(b, 1), 2), 6), &d) != nil {
		return observation{Mode: "unknown"}
	}
	if d.Screen != "Music" {
		return observation{Mode: "other"}
	}
	for _, r := range []json.RawMessage{d.Stream.ID, d.Metadata.Glagol.Music.ID} {
		id, _, _ := strings.Cut(strings.Trim(string(r), "\""), ":")
		if digits.MatchString(id) {
			mode := "playing"
			if d.Pause {
				mode = "paused"
			}
			return observation{id, mode, d.Stream.Offset / 1000}
		}
	}
	return observation{Mode: "unknown"}
}

var transition = regexp.MustCompile(`audio stream=([0-9]+) [^\]]*\].*switchUserState from [A-Z_]+ to (PAUSED|PLAYING|STOPPED)`)

type tail struct {
	file    os.FileInfo
	pos     int64
	partial string
}

func (t *tail) read() [][]string {
	f, e := os.Open(journal)
	if e != nil {
		return nil
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return nil
	}
	if t.file == nil {
		t.file = info
		t.pos = info.Size()
		return nil
	}
	if !os.SameFile(t.file, info) || info.Size() < t.pos {
		t.pos = 0
		t.partial = ""
		t.file = info
	}
	if t.pos == info.Size() {
		return nil
	}
	f.Seek(t.pos, 0)
	b, _ := io.ReadAll(io.LimitReader(f, 65536))
	t.pos += int64(len(b))
	lines := t.partial + string(b)
	i := strings.LastIndexByte(lines, '\n') + 1
	t.partial = lines[i:]
	if len(t.partial) > 4096 {
		t.partial = ""
	}
	return transition.FindAllStringSubmatch(lines[:i], -1)
}

var httpLocal = &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func volume() int {
	r, e := httpLocal.Get("http://127.0.0.1:8099/api/volume/get")
	if e != nil {
		return -1
	}
	defer r.Body.Close()
	var v struct{ Percent *int }
	if json.NewDecoder(r.Body).Decode(&v) != nil || v.Percent == nil {
		return -1
	}
	return *v.Percent
}
func speech() {
	for {
		req, e := http.NewRequest("POST", os.Getenv("LUNA_API_URL")+"/speech/next", bytes.NewBufferString("{}"))
		if e != nil {
			return
		}
		req.Header.Set("X-Luna-Token", os.Getenv("LUNA_API_TOKEN"))
		req.Header.Set("Content-Type", "application/json")
		r, e := httpLocal.Do(req)
		if e != nil {
			time.Sleep(time.Second)
			continue
		}
		var s struct {
			Phase   string
			Initial bool `json:"initial_snapshot"`
		}
		json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&s)
		r.Body.Close()
		mu.Lock()
		status.Luna = r.StatusCode == 200
		if !s.Initial && s.Phase != "" && s.Phase != "idle" {
			lastVoice = time.Now()
		}
		mu.Unlock()
		if r.StatusCode != 200 {
			time.Sleep(time.Second)
		} else {
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// Cucumber maps logical levels 1..20 to ALSA 49..255, and 0 to mute.
func logical(percent int) int {
	if percent <= 0 {
		return percent
	}
	level := 1 + ((percent*255-4900)*19+10300)/20600
	return max(1, min(20, level)) * 5
}
func scaled(percent, limit int) int { return (percent*limit + 50) / 100 }
