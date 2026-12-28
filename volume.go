package main

import (
	"math"
	"net"
	"time"
)

// An amplifier switching away from HDMI can report the old input's level
// until shortly after playback starts. Wait for the active input to settle.
func (c Config) initialLevel() int {
	if len(c.Outputs) == 0 {
		return -1
	}
	m, e := c.dial()
	if e != nil {
		return -1
	}
	defer m.conn.Close()
	var started time.Time
	for i := 0; i < 32 && automatic(state()); i++ {
		ps, e := m.players()
		if e != nil {
			return -1
		}
		for _, p := range ps {
			if p.ID != c.Outputs[0] {
				continue
			}
			if p.State != "playing" {
				started = time.Time{}
				break
			}
			if started.IsZero() {
				started = time.Now()
			}
			if time.Since(started) >= 1200*time.Millisecond {
				return p.indicator(c.Limit)
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return -1
}

func (p Player) indicator(limit int) int {
	v := p.Level
	if v == nil || p.Type == "group" && p.GroupLevel != nil {
		v = p.GroupLevel
	}
	if v == nil || *v < 0 || *v > 100 || limit < 1 {
		return -1
	}
	return min(100, int(math.Round(*v*20/float64(limit)))*5)
}

// Preserve relative steps received while waiting for the new input.
// Large jumps are treated as absolute voice requests.
func startupLevel(base, voice, level int) int {
	if level-voice > 15 || voice-level > 15 {
		return level
	}
	return max(0, min(100, base+level-voice))
}

func automatic(s Status) bool {
	return s.Config.Automatic && s.Config.Volume && s.Config.Enabled && s.Quiet && s.Mode == "playing"
}

func (s Status) musicChange(applied uint64) bool {
	return automatic(s) && s.Separate && s.Volume >= 0 && s.adjustment > s.baseline && s.adjustment != applied
}

type volumeSession struct {
	voice, level int
	active       bool
}

func (v *volumeSession) publish(changed bool, problem string) {
	mu.Lock()
	defer mu.Unlock()
	status.Volume = v.level
	status.VoiceLevel = v.voice
	status.Separate = v.active
	status.VolumeError = problem
	if !v.active {
		status.baseline = status.adjustment
	}
	if changed {
		status.adjustment++
	}
}

func (v *volumeSession) restore() bool {
	if !v.active {
		return true
	}
	stationErr := setStation(v.voice)
	if setSpeaker(v.voice) != nil || stationErr != nil {
		return false
	}
	v.level = v.voice
	v.active = false
	return true
}

func volumeLoop() {
	for {
		if !state().Config.Automatic || !state().Config.Volume {
			level := logical(volume())
			(&volumeSession{voice: level, level: level}).publish(false, "")
			time.Sleep(time.Second)
			continue
		}
		v := volumeSession{voice: -1, level: -1}
		v.follow()
		problem := ""
		if v.active {
			for !v.restore() {
				v.publish(false, "Не удалось вернуть громкость Алисы. Повтор через секунду.")
				time.Sleep(time.Second)
			}
		}
		if state().Config.Automatic && state().Config.Volume {
			problem = "Нет связи с регулятором Миди. Повтор через секунду."
		}
		v.publish(false, problem)
		time.Sleep(time.Second)
	}
}

func (v *volumeSession) follow() {
	c, e := net.DialTimeout("tcp", "127.0.0.1:9921", time.Second)
	if e != nil {
		return
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	v.level, e = readLevel(c)
	if e != nil {
		return
	}
	v.voice = v.level
	v.publish(false, "")
	c.SetReadDeadline(time.Time{})
	levels := make(chan int, 8)
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer close(levels)
		for {
			p, e := readLevel(c)
			if e != nil {
				return
			}
			select {
			case levels <- p:
			case <-done:
				return
			}
		}
	}()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var initial chan int
	var pending <-chan time.Time
	target := -1
	sendAfterAck := false
	for {
		select {
		case p, ok := <-levels:
			if !ok {
				return
			}
			if p == v.level && pending == nil {
				continue
			}
			v.level = p
			if !v.active {
				v.voice = p
				v.publish(false, "")
				continue
			}
			if setSpeaker(v.voice) != nil {
				return
			}
			// Suppress acknowledgements of our own indicator changes.
			if pending != nil && p == target {
				pending = nil
				if p == v.voice && !automatic(state()) {
					v.active = false
				}
				v.publish(sendAfterAck && automatic(state()), "")
				sendAfterAck = false
			} else {
				v.publish(initial == nil && automatic(state()), "")
			}
		case <-pending:
			// A lost ACK leaves the hardware state uncertain.
			v.level = -1
			return
		case p := <-initial:
			initial = nil
			if !automatic(state()) {
				continue
			}
			if p < 0 {
				v.publish(false, "Не удалось получить громкость плеера. Следующая команда задаст уровень по шкале Миди.")
				continue
			}
			target = startupLevel(p, v.voice, v.level)
			sendAfterAck = v.level != v.voice && target != p
			if target == v.level {
				v.publish(sendAfterAck, "")
				sendAfterAck = false
				continue
			}
			if setStation(target) != nil {
				return
			}
			pending = time.After(time.Second)
		case <-tick.C:
			s := state()
			if pending != nil {
				continue
			}
			if !automatic(s) {
				initial = nil
				if v.active {
					if v.level != v.voice {
						target = v.voice
						if setStation(target) != nil {
							return
						}
						pending = time.After(time.Second)
						continue
					}
					v.active = false
					v.publish(false, "")
				}
				if !s.Config.Automatic || !s.Config.Volume {
					return
				}
				continue
			}
			if !v.active {
				v.active = true
				v.publish(false, "")
				initial = make(chan int, 1)
				go func(ch chan int) { ch <- s.Config.initialLevel() }(initial)
			}
		}
	}
}
