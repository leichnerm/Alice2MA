package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
)

var root = dir

type Config struct {
	Server          string
	Outputs, Order  []string
	Enabled, Volume bool
	Automatic       bool
	Limit           int
	token           string
}
type settings struct {
	Config
	Token string
}
type Output struct {
	ID, Name, Type string
	Members        []string
}
type Inventory struct {
	Players  []Output
	Services map[string]string
}
type Provider struct {
	Domain, Type, Name string
	ID                 string `json:"instance_id"`
	Available          bool
	Features           []string `json:"supported_features"`
}

const missingService = "Подключите Яндекс Музыку в Music Assistant. Она нужна для определения треков Алисы."

func (m *MA) providers() ([]Provider, error) {
	var all, ps []Provider
	if err := m.call("providers", Args{}, &all); err != nil {
		return nil, err
	}
	unnamed := 0
	for _, p := range all {
		if p.Available && p.Type == "music" && (p.Domain == "yandex_music" || slices.Contains(p.Features, "search") && slices.Contains(p.Features, "library_tracks")) {
			p.Name = strings.TrimSpace(p.Name)
			if p.Name == "" {
				if p.Domain == "yandex_music" {
					p.Name = "Яндекс Музыка"
				} else {
					unnamed++
					p.Name = "Сервис без названия " + strconv.Itoa(unnamed)
				}
			}
			ps = append(ps, p)
		}
	}
	return ps, nil
}
func inventory(c Config) (Inventory, error) {
	var v Inventory
	m, e := c.dial()
	if e != nil {
		return v, errors.New("Проверьте адрес сервера и токен Music Assistant.")
	}
	defer m.conn.Close()
	ps, e := m.providers()
	if e != nil {
		return v, errors.New("Не удалось получить сервисы.")
	}
	v.Services = map[string]string{}
	for _, p := range ps {
		v.Services[p.Domain] = p.Name
	}
	if v.Services["yandex_music"] == "" {
		return v, errors.New(missingService)
	}
	players, e := m.players()
	if e != nil {
		return v, errors.New("Не удалось получить список плееров.")
	}
	for _, p := range players {
		if p.Available && p.Enabled && p.Provider != "yandex_station" && (p.Type == "player" || p.Type == "group" || p.Type == "stereo_pair") {
			v.Players = append(v.Players, Output{p.ID, p.Name, p.Type, p.Members})
		}
	}
	return v, nil
}
func (v Inventory) valid(c Config) bool {
	if len(c.Outputs) == 0 || len(c.Order) == 0 || c.Limit < 1 || c.Limit > 100 {
		return false
	}
	taken := map[string]bool{}
	for _, id := range c.Outputs {
		i := slices.IndexFunc(v.Players, func(p Output) bool { return p.ID == id })
		if i < 0 {
			return false
		}
		for _, k := range v.Players[i].Members {
			if taken[k] {
				return false
			}
		}
		if taken[id] {
			return false
		}
		taken[id] = true
		for _, k := range v.Players[i].Members {
			taken[k] = true
		}
	}
	for i, k := range c.Order {
		if v.Services[k] == "" || slices.Contains(c.Order[:i], k) {
			return false
		}
	}
	return true
}
func address(raw string) (string, error) {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") || strings.Trim(u.Path, "/") != "" {
		return "", errors.New("Укажите адрес целиком, например http://musicassistant.local:8095")
	}
	return u.Scheme + "://" + u.Host, nil
}
func loadConfig(raw []byte) Config {
	var s struct {
		settings
		Group string
		Tidal bool
	}
	if json.Unmarshal(raw, &s) != nil || s.Limit < 1 || s.Limit > 100 {
		return Config{Volume: true, Automatic: true, Limit: 50}
	}
	if s.Group != "" && s.Server == "" {
		// Legacy settings lacked a server address. Require explicit setup.
		s.Enabled = false
		s.Outputs = []string{s.Group}
		s.Order = []string{"yandex_music"}
		if s.Tidal {
			s.Order = append([]string{"tidal"}, s.Order...)
		}
		s.Token = ""
	}
	s.token = strings.TrimSpace(s.Token)
	return s.Config
}
func initPanel() string {
	if err := os.MkdirAll(root, 0700); err != nil {
		panic(err)
	}
	path := root + "/password"
	_, accessErr := os.Stat(root + "/access.json")
	if _, e := os.Stat(path); os.IsNotExist(e) && os.IsNotExist(accessErr) {
		if err := os.WriteFile(path, []byte(rand.Text()), 0600); err != nil {
			panic(err)
		}
	}
	b, _ := os.ReadFile(path)
	raw, _ := os.ReadFile(root + "/config.json")
	status.Config = loadConfig(raw)
	if (status.Config.Automatic && !device.separate) || device.stereo == "" {
		status.Config.Volume = false
		status.Config.Automatic = false
	}
	return strings.TrimSpace(string(b))
}

var saving sync.Mutex

func configure(w http.ResponseWriter, r *http.Request) {
	var req settings
	if r.Header.Get("X-Alice2MA") != "1" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&req) != nil {
		http.Error(w, "Запрос отклонён", 400)
		return
	}
	saving.Lock()
	defer saving.Unlock()
	c := req.Config
	old := state()
	addr, e := address(c.Server)
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	c.Server = addr
	c.token = strings.TrimSpace(req.Token)
	if c.token == "" && c.Server == old.Config.Server {
		c.token = old.Config.token
	}
	if c.token == "" {
		http.Error(w, "Введите токен для этого сервера.", 400)
		return
	}
	v, e := inventory(c)
	if r.URL.Path == "/probe" {
		if e != nil {
			http.Error(w, e.Error(), 409)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(struct {
			Inventory
			DefaultOrder []string
		}{v, []string{"tidal", "yandex_music"}})
		return
	}
	disabling := !c.Enabled && c.Server == old.Config.Server && c.token == old.Config.token && slices.Equal(c.Outputs, old.Config.Outputs) && slices.Equal(c.Order, old.Config.Order) && c.Limit >= 1 && c.Limit <= 100
	if !disabling && c.Volume && (!old.CanSync || c.Automatic && !old.CanSeparate) {
		http.Error(w, "Этот режим громкости недоступен на Станции.", 409)
		return
	}
	if !disabling && (e != nil || !v.valid(c)) {
		http.Error(w, "Проверьте доступность сервисов и плееров. Не выбирайте группу вместе с её участниками.", 409)
		return
	}
	data, _ := json.Marshal(settings{c, c.token})
	if os.WriteFile(root+"/new.json", data, 0600) != nil || os.Rename(root+"/new.json", root+"/config.json") != nil {
		http.Error(w, "Не удалось сохранить настройки.", 500)
		return
	}
	mu.Lock()
	status.Config = c
	status.Revision++
	if e == nil {
		status.Inventory = v
	}
	status.Online = e == nil
	mu.Unlock()
	w.WriteHeader(204)
}
