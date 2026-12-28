package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const quasarPath = "/system/vendor/quasar/quasar.cfg"
const quietMarker = "volume name=alice2ma_silence mute=true ! "

var unsupported = errors.New("неизвестная конфигурация музыкальных потоков Quasar")
var trackTemplate = regexp.MustCompile(`("TRACK(?::CACHE|:TMS)?"\s*:\s*\{\s*"gstPipeline"\s*:\s*")\{MEDIA_PIPELINE\}"`)

type pipeline struct {
	GstPipeline   string
	GstProperties map[string]json.RawMessage
}
type firmware struct {
	AudioClient struct {
		Controller struct{ PlaybackParams map[string]pipeline }
	}
	Stereo struct{ Port uint16 } `json:"stereo_pair"`
	IO     struct{ Port uint16 } `json:"iohub_clients"`
	Volume struct {
		Settings struct {
			Map string `json:"platformToOutputMap"`
		} `json:"volume_manager_settings"`
	} `json:"volume_capability"`
}

func (f firmware) music() (string, bool, error) {
	params := f.AudioClient.Controller.PlaybackParams
	var media, sink string
	props := params["common"].GstProperties
	json.Unmarshal(props["MEDIA_PIPELINE"], &media)
	json.Unmarshal(props["MEDIA_SINK"], &sink)
	if !strings.HasSuffix(media, " ! {MEDIA_SINK}") || strings.Count(media, "{MEDIA_SINK}") != 1 ||
		!strings.HasSuffix(sink, " ! {SINK}") || strings.Count(sink, "{SINK}") != 1 ||
		strings.ContainsAny(media+sink, ";\"\\\r\n") || strings.Contains(media+sink, "alice2ma_silence") {
		return "", false, unsupported
	}
	muted := strings.TrimSuffix(media, "{MEDIA_SINK}") + strings.TrimSuffix(sink, "{SINK}") + quietMarker + "{SINK}"
	count := 0
	tracks := 0
	for key, p := range params {
		if !strings.HasPrefix(key, "TRACK") {
			continue
		}
		switch key {
		case "TRACK", "TRACK:CACHE", "TRACK:TMS":
			tracks++
		default:
			return "", false, unsupported
		}
		switch p.GstPipeline {
		case muted:
			count++
		case "{MEDIA_PIPELINE}":
		default:
			return "", false, unsupported
		}
	}
	if tracks != 3 {
		return "", false, unsupported
	}
	if count != 0 && count != 3 {
		return "", false, unsupported
	}
	return muted, count == 3, nil
}

func inspect(raw []byte) (firmware, bool, error) {
	var f firmware
	if json.Unmarshal(raw, &f) != nil {
		return f, false, unsupported
	}
	_, quiet, err := f.music()
	return f, quiet, err
}

// Keep unrelated firmware settings byte-for-byte, including template placeholders.
func candidate(raw []byte) ([]byte, error) {
	f, quiet, err := inspect(raw)
	if err != nil || quiet || len(trackTemplate.FindAllIndex(raw, 4)) != 3 {
		return nil, unsupported
	}
	pipeline, _, _ := f.music()
	out := trackTemplate.ReplaceAllFunc(raw, func(match []byte) []byte {
		return []byte(strings.TrimSuffix(string(match), `{MEDIA_PIPELINE}"`) + pipeline + `"`)
	})
	if _, ok, err := inspect(out); err != nil || !ok {
		return nil, unsupported
	}
	return out, nil
}

func prepare(raw []byte, verify bool) error {
	path := root + "/quiet.cfg"
	if verify {
		cfg, e := os.ReadFile(root + "/config.json")
		c := loadConfig(cfg)
		if e != nil || !c.Enabled || c.token == "" || c.Server == "" || len(c.Outputs) == 0 || len(c.Order) == 0 {
			return errors.New("передача выключена или не настроена")
		}
	}
	out, err := candidate(raw)
	if err != nil {
		return err
	}
	if verify {
		saved, e := os.ReadFile(path)
		if e != nil || !bytes.Equal(saved, out) {
			return errors.New("изменена конфигурация Quasar, повторите prepare")
		}
		return nil
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(root, "quiet-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(out)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

type hardware struct {
	stereo, io string
	curve      [21]int
	separate   bool
}

var device hardware

func endpoint(port uint16) string {
	if port == 0 {
		return ""
	}
	return "127.0.0.1:" + strconv.Itoa(int(port))
}

var limits = regexp.MustCompile(`(?m)^\s*Limits: Playback 0 - ([0-9]+)\s*$`)

func (f firmware) hardware(mixer string) hardware {
	h := hardware{stereo: endpoint(f.Stereo.Port), io: endpoint(f.IO.Port)}
	m := limits.FindStringSubmatch(mixer)
	if len(m) != 2 || h.stereo == "" || h.io == "" {
		return h
	}
	maxLevel, e := strconv.Atoi(m[1])
	var points map[int]int
	if e != nil || maxLevel > 65535 || json.Unmarshal([]byte(f.Volume.Settings.Map), &points) != nil || len(points) != 3 || points[0] != 0 || points[1] < 1 || points[20] != maxLevel || maxLevel-points[1] < 19 {
		return h
	}
	if _, ok := points[0]; !ok {
		return h
	}
	for i := 1; i <= 20; i++ {
		h.curve[i] = points[1] + ((i-1)*(maxLevel-points[1])+9)/19
	}
	h.separate = true
	return h
}

func detect(f firmware) hardware {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "/usr/bin/amixer", "sget", "Master").Output()
	if err != nil {
		b = nil
	}
	return f.hardware(string(b))
}

func (h hardware) report(quiet bool, err error) {
	fmt.Printf("Quasar tracks=%t quiet=%t stereo=%s io=%s separate=%t\n", err == nil, quiet, h.stereo, h.io, h.separate)
}
