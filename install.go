package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
)

// The installer reads the original through a non-recursive bind of the
// containing directory. Never use a previously muted file as the template.
func stageStation(stock, active []byte, previous string) ([]byte, bool, error) {
	out, err := candidate(stock)
	if err != nil {
		return nil, false, err
	}
	if bytes.Equal(stock, active) {
		return out, false, nil
	}
	if previous != "" {
		old := strings.ReplaceAll(previous, ".", "_") + "_silence mute=true"
		active = bytes.ReplaceAll(active, []byte(old), []byte("alice2ma_silence mute=true"))
	}
	if !bytes.Equal(active, out) {
		return nil, false, errors.New("неизвестная подмена quasar.cfg")
	}
	return out, true, nil
}

func stageInstall(path, previous string) error {
	stock, err := os.ReadFile(path + "/stock/quasar.cfg")
	if err != nil {
		return err
	}
	active, err := os.ReadFile(quasarPath)
	if err != nil {
		return err
	}
	out, live, err := stageStation(stock, active, previous)
	if err != nil {
		return err
	}
	if err = os.WriteFile(path+"/quiet.cfg", out, 0600); err != nil {
		return err
	}
	if live {
		return os.WriteFile(path+"/live", nil, 0600)
	}
	return nil
}

// Keep credentials out of process arguments and installer output.
func checkPanel(path, user, phase string) error {
	if phase != "before" {
		resp, e := httpLocal.Get("http://127.0.0.1:8077/health")
		if e != nil {
			return e
		}
		defer resp.Body.Close()
		if resp.StatusCode != 204 || resp.Header.Get("X-Alice2MA") != "ready" {
			return errors.New("панель не ответила")
		}
		if phase == "live" && resp.Header.Get("X-Alice2MA-Quiet") != "1" {
			return errors.New("режим тишины не подтверждён")
		}
		return nil
	}
	pw, e := os.ReadFile(path + "/password")
	if e != nil {
		return e
	}
	req, _ := http.NewRequest("GET", "http://127.0.0.1:8077/status", nil)
	req.SetBasicAuth(user, strings.TrimSpace(string(pw)))
	resp, e := httpLocal.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	var s Status
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&s) != nil {
		return errors.New("панель не ответила")
	}
	if s.Mode == "playing" || s.Separate {
		return errors.New("остановите музыку перед установкой")
	}
	raw, e := os.ReadFile(path + "/config.json")
	if os.IsNotExist(e) && s.Config.Server == "" && !s.Config.Enabled {
		return nil
	}
	if e != nil {
		return e
	}
	c := loadConfig(raw)
	if !json.Valid(raw) || c.Server != "" && c.token == "" {
		return errors.New("повреждены настройки")
	}
	c.token = ""
	if !reflect.DeepEqual(c, s.Config) {
		return fmt.Errorf("настройки панели отличаются от %s/config.json", path)
	}
	return nil
}
