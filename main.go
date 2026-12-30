package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed index.html
var page []byte

//go:embed assets/logo.png
var logo []byte

const dir = "/data/alice2ma"

type Status struct {
	Events               []string
	Config               Config
	CanSeparate, CanSync bool
	StationError         string
	Inventory
	Revision                                    int
	Track, Title, Artist, Source, Message, Mode string
	Volume                                      int
	VoiceLevel                                  int
	Separate                                    bool
	VolumeError                                 string
	automaticFrom                               string
	album                                       bool
	nextTrack                                   string
	ended                                       bool
	observationPending                          bool
	prepared                                    Selection
	preparedRevision                            int
	adjustment, baseline                        uint64
	Luna, Quiet, Online                         bool
}

var mu sync.Mutex
var status = Status{Mode: "idle", Volume: -1}
var lastVoice time.Time

func state() Status   { mu.Lock(); defer mu.Unlock(); return status }
func note(msg string) { mu.Lock(); status.Message = msg; mu.Unlock() }
func discover() {
	for {
		s := state()
		if s.Config.token != "" {
			v, e := inventory(s.Config)
			mu.Lock()
			if status.Revision == s.Revision {
				status.Online = e == nil
				if e == nil {
					status.Inventory = v
				}
			}
			mu.Unlock()
		}
		time.Sleep(30 * time.Second)
	}
}
func serve(access *panelAccess) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; frame-ancestors 'none'")
		if r.Method == "GET" && r.URL.Path == "/health" && strings.HasPrefix(r.RemoteAddr, "127.0.0.1:") {
			if state().Quiet {
				w.Header().Set("X-Alice2MA-Quiet", "1")
			}
			w.Header().Set("X-Alice2MA", "ready")
			w.WriteHeader(204)
			return
		}
		login, open, ok := access.allow(r)
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="Alice2MA"`)
			http.Error(w, "Войдите в панель", 401)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(page)
		case "GET /status":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(struct {
				Status
				Login string
				Open  bool
			}{state(), login, open})
		case "GET /logo.png":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "private, max-age=86400")
			w.Write(logo)
		case "POST /access":
			access.update(w, r)
		case "POST /config", "POST /probe":
			configure(w, r)
		default:
			http.NotFound(w, r)
		}
	}
}
func observe() {
	var t, stats tail
	var music musicMonitor
	var monitor playbackMonitor
	var last os.FileInfo
	var obs observation
	for range time.Tick(150 * time.Millisecond) {
		info, e := os.Stat(snapshot)
		if e == nil && info.Size() < 262144 && (last == nil || last.ModTime() != info.ModTime() || last.Size() != info.Size()) {
			if b, err := os.ReadFile(snapshot); err == nil {
				obs = parse(b)
				last = info
			}
		}
		events := t.read(journal)
		hints := parseMusicEvents(stats.lines(mainJournal))
		mu.Lock()
		now := time.Now()
		music.observe(&status, obs, hints, now)
		monitor.update(&status, obs, events, now, lastVoice)
		mu.Unlock()
	}
}

type playbackMonitor struct {
	since time.Time
	prev  observation
}

func (m *playbackMonitor) update(s *Status, obs observation, events [][]string, now, lastVoice time.Time) {
	s.observationPending = obs.Mode != "playing"
	if obs != m.prev {
		if obs.Mode == "playing" || obs.Mode == "paused" {
			s.album, s.nextTrack = obs.Album, obs.Next
			s.Track = obs.ID
			s.Mode = obs.Mode
			m.since = time.Time{}
		} else if s.Mode == "playing" {
			m.since = now
		}
		m.prev = obs
	}
	for _, v := range events {
		if v[1] != s.Track {
			continue
		}
		switch v[2] {
		case "PLAYING":
			if obs.Mode == "playing" {
				s.Mode = "playing"
				m.since = time.Time{}
			}
		case "PAUSED", "STOPPED":
			m.since = now
		}
	}
	if !m.since.IsZero() && now.Sub(m.since) > 1100*time.Millisecond && now.Sub(lastVoice) > 1200*time.Millisecond {
		if obs.Mode != "playing" {
			s.Mode = "paused"
		}
		m.since = time.Time{}
	}
}
func (c Config) send(cmd string, a Args) error {
	m, e := c.dial()
	if e != nil {
		return e
	}
	defer m.conn.Close()
	return m.call(cmd, a, nil)
}
func still(s Status) bool {
	v := state()
	return v.Revision == s.Revision && v.Mode == "playing" && v.Track == s.Track && v.album == s.album && v.nextTrack == s.nextTrack && v.Quiet
}

// Interrupt read-only lookups on a skip or stop. Once a playback command
// is sent, keep its response so the output loop knows which track to pause.
func (m *MA) lookup(s Status, order []string) (Selection, error) {
	return m.lookupWithAlbum(s, order, s.album)
}
func (m *MA) lookupWithAlbum(s Status, order []string, plan bool) (Selection, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	finished := make(chan struct{})
	defer func() { close(done); <-finished }()
	go func() {
		defer close(finished)
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if !still(s) {
					cancel()
					m.conn.Close()
					return
				}
			}
		}
	}()
	sel, err := m.resolve(s.Track, order, plan)
	if err == nil && plan {
		// Album lookups are optional. A timeout must not poison the socket
		// that can still start the single selected song.
		ctx, stop := context.WithTimeout(ctx, 4*time.Second)
		defer stop()
		if reader, e := s.Config.dialContext(ctx); e == nil {
			defer reader.conn.Close()
			closeReader := context.AfterFunc(ctx, func() { reader.conn.Close() })
			defer closeReader()
			sel.album = reader.planAlbum(s, sel)
		}
	}
	return sel, err
}
func (c Config) play(group string, s Status, first bool, previous string, h *handoff) (Selection, error) {
	m, err := c.dial()
	if err != nil {
		return Selection{}, err
	}
	defer func() { m.conn.Close() }()
	order := c.Order
	prepared := s.prepared
	for len(order) > 0 {
		var sel Selection
		var e error
		if !s.album && prepared.URI != "" && s.preparedRevision == s.Revision && slices.Contains(order, prepared.Domain) {
			sel = prepared
			prepared = Selection{}
		} else {
			sel, e = m.lookup(s, order)
		}
		if e != nil {
			// A read timeout poisons the WebSocket. Resume after the failed
			// provider on a fresh connection, without retrying a write.
			i := slices.Index(order, sel.Domain)
			if _, rpc := e.(rpcError); rpc || i < 0 || i+1 >= len(order) || !still(s) {
				return sel, e
			}
			next, err := c.dial()
			if err != nil {
				return sel, err
			}
			m.conn.Close()
			m = next
			order = order[i+1:]
			continue
		}
		order = order[slices.Index(order, sel.Domain)+1:]
		option := "replace"
		if first || previous != "" || sel.album != nil {
			q, err := m.queue(group)
			if err != nil {
				return sel, err
			}
			if q.Repeat != "off" {
				sel.album = nil
			}
			if first && sel.album == nil && q.playing(sel.URI) {
				return sel, nil
			}
			first = false
			if previous != "" && previous != sel.URI && q.finishing(previous, time.Now()) {
				option = "next"
			}
		}
		if !still(s) {
			return sel, errors.New("отменено")
		}
		args := Args{"queue_id": group, "media": sel.URI, "option": option, "radio_mode": false, "shuffle": false}
		if sel.album != nil && option == "replace" {
			args["media"] = sel.album.media()
		} else {
			sel.album = nil
		}
		e = m.call("player_queues/play_media", args, nil)
		if _, rejected := e.(rpcError); rejected && sel.album != nil && still(s) {
			sel.album = nil
			args["media"] = sel.URI
			e = m.call("player_queues/play_media", args, nil)
		}
		if e == nil && option == "next" {
			*h = handoff{previous: previous, deadline: time.Now().Add(18 * time.Second)}
			return sel, nil
		}
		if e != nil {
			if _, ok := e.(rpcError); !ok {
				return sel, e
			}
			continue
		}
		if sel.album != nil {
			if q, err := m.queue(group); err == nil && sel.album.owns(q) && q.Index == 0 {
				sel.album.firstKey = q.Current.Key
			}
		}
		return sel, nil
	}
	return Selection{}, errors.New("нет доступной записи")
}
func bridge() {
	done := make(chan string)
	running := map[string]bool{}
	tick := time.NewTicker(150 * time.Millisecond)
	for {
		select {
		case key := <-done:
			delete(running, key)
		case <-tick.C:
			s := state()
			if !s.Config.Enabled || !s.Quiet {
				continue
			}
			for _, key := range s.Config.Outputs {
				if !running[key] {
					running[key] = true
					go func() { outputLoop(key); done <- key }()
				}
			}
		}
	}
}
func outputLoop(group string) {
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	runOutput(group, func() bool { <-tick.C; return true })
}

func runOutput(group string, next func() bool) {
	runOutputClock(group, next, time.Now)
}
func runOutputClock(group string, next func() bool, clock func() time.Time) {
	var watch playbackWatch
	var selected Selection
	var pending handoff
	var album *albumQueue
	var owner Config
	var owned, id string
	var applied uint64
	var triedPrepared string
	first, paused, vol := true, false, -1
	for next() {
		s := state()
		c := s.Config
		if id != "" && owner.Server == c.Server {
			owner.token = c.token
		}
		removed := !c.Enabled || !s.Quiet || !slices.Contains(c.Outputs, group) || id != "" && owner.Server != c.Server

		if removed || s.Mode != "playing" {
			if id != "" && !paused {
				q, e := owner.queue(group)
				if e != nil {
					note("Не удалось проверить очередь перед паузой")
					time.Sleep(time.Second)
					continue
				}
				if !removed && s.ended && album != nil && album.index == len(album.songs)-1 && album.owns(q) && q.Repeat == "off" {
					// The station reached the end without starting radio. MA owns the tail.
					id = ""
					album = nil
					pending = handoff{}
					continue
				}
				if !removed && state().Mode == "playing" {
					continue
				}
				if !album.owns(q) && !q.matches(owned) && !q.matches(pending.previous) {
					note("В очереди другая запись. Пауза не отправлена")
					id = ""
				} else {
					if owner.send("player_queues/pause", Args{"queue_id": group}) != nil {
						note("Не удалось поставить плеер на паузу")
						time.Sleep(time.Second)
						continue
					}
					paused = true
					note("Пауза")
				}
			}
			if removed {
				return
			}
			continue
		}
		changed := id != s.Track || album != nil && (!s.album || album.orderChanged(s))
		natural := album != nil && changed && id != "" && s.automaticFrom == id
		// Resume the interrupted tail, even though Quasar is already on radio.
		if paused && natural && !album.stalled.IsZero() {
			changed = false
			album.stalled = time.Now()
			album.poll = album.stalled.Add(time.Second)
		}
		if natural && !paused {
			switch album.advance(c, group, s, &pending, time.Now()) {
			case albumWait:
				changed = false
			case albumAdvanced:
				song := album.songs[album.index]
				id, owned = song.id, song.uri
				selected.Title, selected.Artist, selected.URI = song.title, song.artist, song.uri
				selected.Domain, selected.Source = album.domain, album.source
				watch.start(s, selected)
				mu.Lock()
				status.Title, status.Artist, status.Source = song.title, song.artist, selected.Source
				mu.Unlock()
				continue
			case albumDetached:
				// The listener has taken over the output outside Alice2MA.
				id = s.Track
				owned = ""
				album = nil
				pending = handoff{}
				continue
			}
		}
		retry := !changed && id == s.Track && !paused && pending.retry(c, group, owned, time.Now())
		if changed || retry {
			note("Подбор записи…")
			previous := ""
			if album == nil && !paused && s.automaticFrom == id && pending.previous == "" && id != "" {
				previous = owned
			}
			// A rejected cached match must not pin this output to the same
			// provider on later attempts.
			if triedPrepared == s.Track || retry {
				s.prepared = Selection{}
			}
			triedPrepared = s.Track
			var transition handoff
			sel, e := c.play(group, s, first || retry, previous, &transition)
			if e != nil {
				if still(s) {
					if album != nil && changed && album.clearAfterFailure(c, group, s) {
						album = nil
						id = ""
						pending = handoff{}
					}
					note("Нет совпадения или плеер недоступен. Повтор через 8 с")
					for n := 0; n < 26 && still(s); n++ {
						time.Sleep(300 * time.Millisecond)
					}
				}
				continue
			}
			pending = transition
			album = sel.album
			if album != nil {
				album.domain, album.source = sel.Domain, sel.Source
			}
			selected = sel
			watch.start(s, sel)
			first = false
			owner = c
			owned = sel.URI
			id = s.Track
			vol = s.Volume
			paused = false
			mu.Lock()
			status.Title = sel.Title
			status.Artist = sel.Artist
			status.Source = sel.Source
			status.Message = ""
			mu.Unlock()
		} else if paused {
			q, e := c.queue(group)
			if e != nil {
				time.Sleep(time.Second)
				continue
			}
			if !album.owns(q) && !q.matches(owned) && !q.matches(pending.previous) {
				id = ""
				continue
			}
			if !still(s) {
				continue
			}
			if c.send("player_queues/play", Args{"queue_id": group}) != nil {
				note("Не удалось продолжить")
				time.Sleep(time.Second)
				continue
			}
			paused = false
			pending.deadline = time.Now().Add(18 * time.Second)
			pending.idleSince = time.Time{}
			watch.start(s, selected)
			note("Воспроизведение продолжено")
		}
		if !changed && !retry && pending.previous == "" && owned != "" && id == s.Track {
			watch.check(group, s, clock())
			if watch.sel.URI != "" && (watch.sel.URI != owned || watch.sel.album != album) {
				selected = watch.sel
				owned, album = selected.URI, selected.album
				mu.Lock()
				status.Source = selected.Source
				mu.Unlock()
			}
		}
		current := state()
		if current.Revision != s.Revision || current.Track != s.Track || !still(current) {
			continue
		}
		if current.Separate || c.Automatic {
			vol = -1
			if !current.musicChange(applied) {
				continue
			}
		} else if !c.Volume || vol < 0 || current.Volume < 0 || current.Volume == vol {
			vol = current.Volume
			continue
		}
		if c.send("players/cmd/volume_set", Args{"player_id": group, "volume_level": scaled(current.Volume, c.Limit)}) == nil {
			vol = current.Volume
			applied = current.adjustment
		} else {
			note("Ошибка громкости")
			time.Sleep(time.Second)
		}
	}
}
func main() {
	if len(os.Args) == 3 && os.Args[1] == "setup-access" {
		if err := setupAccess(os.Args[2]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "setup-stage" {
		if err := stageInstall(os.Args[2], os.Args[3]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) == 5 && os.Args[1] == "setup-check" {
		if err := checkPanel(os.Args[2], os.Args[3], os.Args[4]); err != nil {
			log.Fatal(err)
		}
		return
	}
	raw, readErr := os.ReadFile(quasarPath)
	f, quiet, compatErr := inspect(raw)
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "prepare", "verify":
			if readErr != nil {
				log.Fatal(readErr)
			}
			if e := prepare(raw, os.Args[1] == "verify"); e != nil {
				log.Fatal(e)
			}
			return
		case "doctor":
			detect(f).report(quiet, compatErr)
			if compatErr != nil {
				log.Fatal(compatErr)
			}
			return
		}
	}
	device = detect(f)
	status.CanSeparate = device.separate
	status.CanSync = device.stereo != ""
	status.Quiet = quiet
	if compatErr != nil {
		status.StationError = compatErr.Error()
	}
	password := initPanel()
	if len(os.Args) == 3 && os.Args[1] == "check" && digits.MatchString(os.Args[2]) {
		c := state().Config
		sel, e := c.resolve(os.Args[2], c.Order)
		fmt.Println("Источник", sel.Source, "ошибка", e)
		for _, key := range c.Outputs {
			q, err := c.queue(key)
			fmt.Println("Совпадение с очередью", err == nil && q.playing(sel.URI))
		}
		return
	}
	access, err := loadAccess(password)
	if err != nil {
		log.Fatal(err)
	}
	go discover()
	go observe()
	go speech()
	go bridge()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, os.Interrupt)
	go func() {
		<-stop
		mu.Lock()
		status.Config.Volume = false
		mu.Unlock()
		for i := 0; i < 40 && state().Separate; i++ {
			time.Sleep(50 * time.Millisecond)
		}
		os.Exit(0)
	}()
	go volumeLoop()
	srv := http.Server{Addr: ":8077", Handler: serve(access), ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 8 * time.Second, WriteTimeout: 65 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
