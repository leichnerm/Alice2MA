package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

const sample = `{"audioclient":{"controller":{"playbackParams":{
 "TRACK":{"gstPipeline":"{MEDIA_PIPELINE}"},
 "TRACK:CACHE":{"gstPipeline":"{MEDIA_PIPELINE}"},
 "TRACK:TMS":{"gstPipeline":"{MEDIA_PIPELINE}"},
 "RADIO":{"gstPipeline":"{MEDIA_PIPELINE}"},
 "common":{"gstProperties":{"MEDIA_PIPELINE":"{MEDIA_SRC} ! {MEDIA_SINK}","MEDIA_SINK":"{VOLUME_ALL} ! {SINK}"}}
}}},"stereo_pair":{"port":1234},"iohub_clients":{"port":5678}}`

func TestPrepare(t *testing.T) {
	prev := root
	root = t.TempDir()
	defer func() { root = prev }()
	raw := []byte(sample)
	if name := os.Getenv("ALICE2MA_TEST_CFG"); name != "" {
		var err error
		raw, err = os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := prepare(raw, false); err != nil {
		t.Fatal(err)
	}
	quiet, err := os.ReadFile(root + "/quiet.cfg")
	if err != nil {
		t.Fatal(err)
	}
	f, muted, err := inspect(quiet)
	if err != nil || !muted {
		t.Fatal("failed to mute tracks")
	}
	pipeline, _, _ := f.music()
	restored := bytes.ReplaceAll(quiet, []byte(pipeline), []byte("{MEDIA_PIPELINE}"))
	if bytes.Count(quiet, []byte(quietMarker)) != 3 || !bytes.Equal(raw, restored) {
		t.Fatal("unexpected changes")
	}
	if _, err = candidate(quiet); err == nil {
		t.Fatal("double mute")
	}
	if prepare(raw, true) == nil {
		t.Fatal("missing settings")
	}
	if err = os.WriteFile(root+"/config.json", []byte(`{"Enabled":true,"Limit":50,"Token":"test","Server":"http://ma.test","Outputs":["player"],"Order":["service"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err = prepare(raw, true); err != nil {
		t.Fatal(err)
	}
	if prepare(append(raw, ' '), true) == nil {
		t.Fatal("firmware changed")
	}
	if err = os.WriteFile(root+"/quiet.cfg", []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if prepare(raw, true) == nil {
		t.Fatal("modified candidate")
	}
}

func TestIncompatible(t *testing.T) {
	for _, s := range []string{"{}", strings.Replace(sample, "TRACK:TMS", "TRACK:OTHER", 1), strings.Replace(sample, "RADIO", "TRACK:OTHER", 1), strings.Replace(sample, "{SINK}", "{OTHER}", 1), strings.Replace(sample, "{MEDIA_PIPELINE}", "other", 1)} {
		if _, err := candidate([]byte(s)); err == nil {
			t.Fatal("unrecognized pipeline accepted")
		}
	}
}

func TestHardware(t *testing.T) {
	f, _, err := inspect([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	const mixer = "Limits: Playback 0 - 120"
	h := f.hardware(mixer)
	if h.separate || h.stereo != "127.0.0.1:1234" || h.io != "127.0.0.1:5678" {
		t.Fatal(h)
	}
	f.Volume.Settings.Map = `{"0":0,"1":25,"20":120}`
	h = f.hardware(mixer)
	if !h.separate || h.curve[10] != 70 || f.hardware("Limits: Playback 0 - 255").separate || f.hardware("").separate {
		t.Fatal(h)
	}
	f.IO.Port = 0
	if f.hardware(mixer).separate {
		t.Fatal("missing control port")
	}
}
