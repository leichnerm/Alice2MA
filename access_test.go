package main

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestPanelAccess(t *testing.T) {
	old := root
	root = t.TempDir()
	defer func() { root = old }()
	access := initialAccess("original")
	call := func(user, password, body string, header bool, want int) {
		method, path := "GET", "/status"
		if body != "" {
			method, path = "POST", "/access"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if user != "" {
			r.SetBasicAuth(user, password)
		}
		if header {
			r.Header.Set("X-Alice2MA", "1")
		}
		w := httptest.NewRecorder()
		serve(access)(w, r)
		if w.Code != want || strings.Contains(w.Body.String(), "replacement") {
			t.Fatalf("%s status %d, want %d", path, w.Code, want)
		}
	}
	const custom = `{"User":"owner","Password":"replacement"}`
	call("", "", custom, true, 401)
	call("alice2ma", "original", custom, false, 400)
	call("alice2ma", "original", `{}`, true, 400)
	call("alice2ma", "original", custom, true, 204)
	call("alice2ma", "original", "", false, 401)
	call("owner", "replacement", "", false, 200)
	data, err := os.ReadFile(root + "/access.json")
	if err != nil || strings.Contains(string(data), "replacement") {
		t.Fatal("password storage")
	}
	access, err = loadAccess("")
	if err != nil {
		t.Fatal(err)
	}
	call("owner", "wrong", "", false, 401)
	call("owner", "replacement", `{"Disable":true}`, true, 204)
	access, err = loadAccess("")
	if err != nil {
		t.Fatal(err)
	}
	call("", "", "", false, 200)
	call("", "", custom, true, 204)
	call("", "", "", false, 401)
}
