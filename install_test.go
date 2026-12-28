package main

import (
	"bytes"
	"testing"
)

func TestMigrationMount(t *testing.T) {
	raw := []byte(sample)
	out, live, e := stageStation(raw, raw, "")
	if e != nil || live {
		t.Fatal(e)
	}
	legacy := bytes.ReplaceAll(out, []byte("alice2ma_silence"), []byte("old_plugin_silence"))
	for _, tc := range []struct {
		active []byte
		id     string
		ok     bool
	}{
		{out, "", true}, {legacy, "old.plugin", true}, {legacy, "", false}, {append(legacy, ' '), "old.plugin", false}, {raw[:4], "", false},
	} {
		got, live, err := stageStation(raw, tc.active, tc.id)
		if (err == nil) != tc.ok || tc.ok && (!live || !bytes.Equal(got, out)) {
			t.Fatal(tc.id, err)
		}
	}
}
