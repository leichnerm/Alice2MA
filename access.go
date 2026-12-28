package main

import (
	"bufio"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"sync"

	"golang.org/x/crypto/bcrypt"
)

type accessSettings struct {
	User string
	Hash string
	Open bool
}
type panelAccess struct {
	sync.Mutex
	settings accessSettings
	cached   [32]byte
	ready    bool
}

var loginPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,48}$`)

func initialAccess(password string) *panelAccess {
	return &panelAccess{settings: accessSettings{User: "alice2ma"}, cached: sha256.Sum256([]byte(password)), ready: password != ""}
}

func loadAccess(password string) (*panelAccess, error) {
	b, e := os.ReadFile(root + "/access.json")
	if os.IsNotExist(e) && len(password) >= 16 {
		return initialAccess(password), nil
	}
	if e != nil {
		return nil, e
	}
	var a panelAccess
	if json.Unmarshal(b, &a.settings) != nil {
		return nil, errors.New("invalid access.json")
	}
	if !a.settings.Open {
		if _, e = bcrypt.Cost([]byte(a.settings.Hash)); e != nil || !loginPattern.MatchString(a.settings.User) {
			return nil, errors.New("invalid credentials")
		}
	}
	return &a, nil
}

func (a *panelAccess) allow(r *http.Request) (string, bool, bool) {
	a.Lock()
	defer a.Unlock()
	s := a.settings
	if s.Open {
		return "", true, true
	}
	user, p, ok := r.BasicAuth()
	if !ok || user != s.User || len(p) > 72 {
		return "", false, false
	}
	digest := sha256.Sum256([]byte(p))
	if !a.ready && s.Hash != "" && bcrypt.CompareHashAndPassword([]byte(s.Hash), []byte(p)) == nil {
		a.cached = digest
		a.ready = true
	}
	return s.User, false, a.ready && subtle.ConstantTimeCompare(digest[:], a.cached[:]) == 1
}

func (a *panelAccess) save(user, password string, open bool) error {
	a.Lock()
	defer a.Unlock()
	next := accessSettings{Open: open}
	if !open {
		if !loginPattern.MatchString(user) {
			return errors.New("Используйте латинские буквы, цифры, точку, дефис или подчёркивание.")
		}
		if len(password) < 10 || len(password) > 72 {
			return errors.New("Пароль должен занимать от 10 до 72 байт.")
		}
		hash, e := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if e != nil {
			return e
		}
		next.User, next.Hash = user, string(hash)
	}
	b, _ := json.Marshal(next)
	tmp, err := os.CreateTemp(root, "access-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), root+"/access.json"); err != nil {
		return err
	}
	a.settings = next
	a.cached = sha256.Sum256([]byte(password))
	a.ready = !open
	os.Remove(root + "/password")
	return nil
}

func (a *panelAccess) update(w http.ResponseWriter, r *http.Request) {
	var req struct {
		User, Password string
		Disable        bool
	}
	if r.Header.Get("X-Alice2MA") != "1" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&req) != nil {
		http.Error(w, "Запрос отклонён", 400)
		return
	}
	if e := a.save(req.User, req.Password, req.Disable); e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func setupAccess(mode string) error {
	a := new(panelAccess)
	if mode == "open" {
		return a.save("", "", true)
	}
	if mode != "custom" {
		return errors.New("unknown mode")
	}
	input := bufio.NewScanner(os.Stdin)
	if !input.Scan() {
		return errors.New("нет логина")
	}
	user := input.Text()
	if !input.Scan() {
		return errors.New("нет пароля")
	}
	return a.save(user, input.Text(), false)
}
