package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os/exec"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

// Quasar volume protocol. See Luna's quasar_volume.rs for the wire format.
// Only consume volume state, never retain unrelated stereo_pair messages.
func number(b []byte, want protowire.Number, wire protowire.Type) (uint64, bool) {
	for len(b) > 0 {
		n, t, k := protowire.ConsumeTag(b)
		if k < 0 {
			return 0, false
		}
		b = b[k:]
		if n == want && t == wire {
			if wire == protowire.Fixed32Type {
				v, k := protowire.ConsumeFixed32(b)
				return uint64(v), k > 0
			}
			v, k := protowire.ConsumeVarint(b)
			return v, k > 0
		}
		k = protowire.ConsumeFieldValue(n, t, b)
		if k < 0 {
			return 0, false
		}
		b = b[k:]
	}
	return 0, false
}

func stationLevel(frame []byte) (int, bool) {
	body := field(frame, 198)
	if body == nil {
		if kind, _ := number(frame, 253, 0); kind != 198 {
			return 0, false
		}
		body = field(frame, 252)
	}
	st := field(field(body, 1), 11)
	raw, ok := number(st, 6, 5)
	p := float64(math.Float32frombits(uint32(raw)))
	if !ok || math.IsNaN(p) || p < 0 || p > 100 {
		return 0, false
	}
	if mute, _ := number(st, 3, 0); mute != 0 {
		return 0, true
	}
	return int(math.Round(p/5)) * 5, true
}

func readLevel(r io.Reader) (int, error) {
	for {
		var n uint32
		if e := binary.Read(r, binary.LittleEndian, &n); e != nil {
			return 0, e
		}
		if n == 0 || n > 4<<20 {
			return 0, errors.New("invalid Quasar frame")
		}
		b := make([]byte, n)
		if _, e := io.ReadFull(r, b); e != nil {
			return 0, e
		}
		if v, ok := stationLevel(b); ok {
			return v, nil
		}
	}
}

func message(n protowire.Number, b []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, n, 2), b)
}

func volumeDirective(level int) []byte {
	typed := protowire.AppendFixed32([]byte{13}, math.Float32bits(float32(level)))
	typed = append(typed, 24, 1)
	d := append(message(1, []byte("directive")), message(2, []byte("volume_set"))...)
	d = append(d, 32, 1)
	d = append(d, message(15, typed)...)
	d = protowire.AppendVarint(protowire.AppendTag(d, 20, 0), 254)
	body := message(252, message(95, message(1, message(1, d))))
	body = protowire.AppendVarint(protowire.AppendTag(body, 253, 0), 88)
	return append(binary.LittleEndian.AppendUint32(nil, uint32(len(body))), body...)
}

func setStation(level int) error {
	c, e := net.DialTimeout("tcp", device.io, 300*time.Millisecond)
	if e != nil {
		return e
	}
	defer c.Close()
	c.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
	_, e = c.Write(volumeDirective(level))
	return e
}

func setSpeaker(level int) error {
	if !device.separate || level < 0 || level > 100 {
		return errors.New("unsupported volume")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	return exec.CommandContext(ctx, "/usr/bin/amixer", "-q", "sset", "Master", fmt.Sprint(device.curve[level/5])).Run()
}
