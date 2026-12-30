package main

import (
	"context"
	"slices"
	"time"
)

// Per output. A successful play_media only acknowledges the command.
// Never extrapolate elapsed time locally: a stalled player would pass.
type playbackWatch struct {
	sel                         Selection
	revision                    int
	key                         string
	poll, since                 time.Time
	position                    float64
	resume                      int
	confirmed, retried, offline bool
}

func (w *playbackWatch) start(s Status, sel Selection) {
	*w = playbackWatch{sel: sel, revision: s.Revision}
}

func reportPlayback(group, source, message string) {
	mu.Lock()
	defer mu.Unlock()
	for _, p := range status.Players {
		if p.ID == group && p.Name != "" {
			group = p.Name
			break
		}
	}
	line := time.Now().Format("15:04:05") + " · " + group + " · " + source + " · " + message
	// Status snapshots can be encoded concurrently by the web panel.
	status.Events = append([]string{line}, status.Events[:min(19, len(status.Events))]...)
	status.Message = message
}

func (w *playbackWatch) disconnected(group string, now time.Time) {
	if !w.offline {
		reportPlayback(group, w.sel.Source, "Не удалось проверить очередь. Жду ответа MA")
	}
	w.offline = true
	w.since = time.Time{}
	w.poll = now.Add(2 * time.Second)
}

// The player may have been paused or switched to another input. Only
// recover a single owned song or a verified, unchanged album suffix.
func (w *playbackWatch) owns(q Queue) bool {
	if !q.Active || !q.matches(w.sel.URI) || q.Current.Key == "" ||
		w.key != "" && w.key != q.Current.Key || q.Repeat != "off" || q.Shuffle {
		return false
	}
	if a := w.sel.album; a != nil {
		return a.owns(q) && q.Index == a.index
	}
	return q.Items > 0 && q.Index == q.Items-1
}

func (w *playbackWatch) stalled(q Queue, now time.Time) bool {
	if w.since.IsZero() || q.Elapsed != w.position {
		if !w.since.IsZero() && q.Elapsed > w.position && q.playing(w.sel.URI) {
			w.confirmed = true
		}
		w.since = now
		w.position = q.Elapsed
	}
	duration := q.Current.Duration
	if duration <= 0 {
		duration = q.Current.Item.Duration
	}
	if duration > 0 && w.position > 0 && duration <= w.position+15 {
		return false
	}
	if w.confirmed {
		return q.State == "playing" && duration > 0 && now.Sub(w.since) >= 15*time.Second
	}
	limit := 5 * time.Second
	if w.retried {
		limit = 3 * time.Second
	}
	return now.Sub(w.since) >= limit
}

// The station debounces a blank snapshot for ordinary speech. Do not
// restart or seek during that interval, even if Mode is still playing.
func canRecover(s Status) bool {
	mu.Lock()
	waiting := status.observationPending || time.Since(lastVoice) < 1200*time.Millisecond
	mu.Unlock()
	return !waiting && still(s)
}

func (w *playbackWatch) check(group string, s Status, now time.Time) {
	if w.sel.URI == "" || now.Before(w.poll) {
		return
	}
	if w.revision != s.Revision {
		*w = playbackWatch{}
		return
	}
	w.poll = now.Add(500 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	m, err := s.Config.dialContext(ctx)
	if err != nil {
		w.disconnected(group, now)
		return
	}
	defer m.conn.Close()
	stop := context.AfterFunc(ctx, func() { m.conn.Close() })
	q, err := m.queue(group)
	if !stop() || err != nil {
		w.disconnected(group, now)
		return
	}
	if !canRecover(s) {
		return
	}
	if w.offline {
		w.offline = false
		reportPlayback(group, w.sel.Source, "Связь с MA восстановлена")
	}
	if !w.owns(q) {
		// The new item can take a moment to appear after replace.
		if w.key != "" || (!w.since.IsZero() && now.Sub(w.since) > 5*time.Second) {
			if !w.confirmed {
				reportPlayback(group, w.sel.Source, "Не удалось подтвердить очередь. Восстановление отменено")
			}
			*w = playbackWatch{}
		} else if w.since.IsZero() {
			w.since = now
		}
		return
	}
	if w.key == "" {
		w.key = q.Current.Key
		w.since = time.Time{}
		if a := w.sel.album; a != nil && a.index == 0 && a.firstKey == "" {
			a.firstKey = w.key
		}
	}
	if q.State == "paused" || (w.confirmed || q.Elapsed > 0) && q.State == "idle" {
		*w = playbackWatch{}
		return
	}
	if q.State != "playing" && q.State != "idle" && q.State != "buffering" {
		w.since = time.Time{}
		return
	}
	wasConfirmed := w.confirmed
	stalled := w.stalled(q, now)
	if w.confirmed {
		w.poll = now.Add(5 * time.Second)
		if !wasConfirmed {
			reportPlayback(group, w.sel.Source, "Воспроизведение началось")
			if w.resume > 0 && q.Elapsed < float64(w.resume) && canRecover(s) {
				if m.call("player_queues/seek", Args{"queue_id": group, "position": w.resume}, nil) != nil {
					reportPlayback(group, w.sel.Source, "Плеер не подтвердил перемотку")
				}
			}
			w.resume = 0
		}
	}
	if stalled {
		w.recover(m, group, s, q, now)
	}
}

func (w *playbackWatch) recover(m *MA, group string, s Status, q Queue, now time.Time) {
	sel := w.sel
	retry := !w.retried
	if !retry {
		i := slices.Index(s.Config.Order, sel.Domain)
		if i < 0 || i+1 == len(s.Config.Order) {
			reportPlayback(group, sel.Source, "Поток не запустился. Сервисы исчерпаны")
			*w = playbackWatch{}
			return
		}
		var err error
		sel, err = m.lookupWithAlbum(s, s.Config.Order[i+1:], false)
		if !canRecover(s) {
			return
		}
		if err != nil || sel.URI == w.sel.URI {
			reportPlayback(group, w.sel.Source, "Не удалось подобрать другой источник")
			*w = playbackWatch{}
			return
		}
	}
	var media any = sel.URI
	sel.album = nil
	if a := w.sel.album; a != nil {
		if !a.verify(m, group) {
			reportPlayback(group, w.sel.Source, "Не удалось подтвердить очередь альбома")
			*w = playbackWatch{}
			return
		}
		songs := slices.Clone(a.songs[a.index:])
		songs[0].uri = sel.URI
		sel.album = &albumQueue{songs: songs, domain: a.domain, source: a.source}
		media = sel.album.media()
	}
	// The lookup may take seconds. Never overwrite a new queue or an
	// already recovered stream based on the snapshot before that lookup.
	latest, err := m.queue(group)
	if err != nil {
		w.disconnected(group, now)
		return
	}
	if !canRecover(s) || !w.owns(latest) || latest.Elapsed != q.Elapsed || latest.State != q.State || latest.Items != q.Items || latest.Index != q.Index {
		return
	}
	args := Args{"queue_id": group, "media": media, "option": "replace", "radio_mode": false, "shuffle": false}
	if err = m.call("player_queues/play_media", args, nil); err != nil {
		if _, rejected := err.(rpcError); rejected {
			w.retried = true
			w.since = now
			w.confirmed = false
			w.resume = max(w.resume, int(w.position))
			reportPlayback(group, sel.Source, "MA отклонил повторный запуск")
			if !retry {
				*w = playbackWatch{}
			}
		} else {
			reportPlayback(group, sel.Source, "MA не подтвердил команду. Повтор отменён")
			*w = playbackWatch{}
		}
		return
	}
	resume := w.resume
	if w.confirmed {
		resume = int(w.position)
	}
	w.start(s, sel)
	w.retried = retry
	w.resume = resume
	if retry {
		reportPlayback(group, sel.Source, "Позиция не меняется. Повторный запуск")
	} else {
		reportPlayback(group, sel.Source, "Переключение на другой сервис")
	}
}
