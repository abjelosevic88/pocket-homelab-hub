package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
)

// coreFollower keeps one Server-Sent Events connection to Pocket Core's event
// stream (GET /api/v1/events/stream) with Hub's app token. It reconnects with
// backoff and resumes with Last-Event-ID, so a dropped connection or a Core
// restart loses nothing Core still keeps. A connection that goes quiet for
// longer than stall (Core pings every 25 s) counts as dropped. While Core
// can't be followed, pages simply keep polling as they always did.
type coreFollower struct {
	base    func() string
	token   func() string
	client  *http.Client
	log     *slog.Logger
	deliver func(core.Event)
	state   func(connected bool)

	stall     time.Duration // no byte for this long: the connection is dead
	minWait   time.Duration
	maxWait   time.Duration
	refused   time.Duration // wait after Core refused the token (401/403)
	tokenWait time.Duration // poll for the app token before registration finished
	steady    time.Duration // a connection that lasted this long resets the backoff

	last int64 // the newest event id seen: where a reconnect resumes
}

func (s *Server) newCoreFollower() *coreFollower {
	return &coreFollower{
		base: s.core.BaseURL, token: s.core.Token,
		client:  &http.Client{}, // no timeout: long-lived; stall detection instead
		log:     s.log,
		deliver: s.live.publish, state: s.live.setConnected,
		stall: 70 * time.Second, minWait: time.Second, maxWait: time.Minute,
		refused: 30 * time.Second, tokenWait: 5 * time.Second, steady: 30 * time.Second,
	}
}

// errRefused is Core saying no to the token: wait longer before asking again.
var errRefused = errors.New("core refused the hub's token")

// run follows Core until ctx ends.
func (f *coreFollower) run(ctx context.Context) {
	wait := f.minWait
	failures := 0
	for {
		if f.token() == "" { // not registered yet
			if !sleepCtx(ctx, f.tokenWait) {
				return
			}
			continue
		}
		started := time.Now()
		connected, err := f.once(ctx)
		if ctx.Err() != nil {
			f.state(false)
			return
		}
		f.state(false)
		if connected && time.Since(started) >= f.steady {
			wait, failures = f.minWait, 0
		}
		failures++
		switch {
		case connected:
			f.log.Warn("pocket core: event stream dropped, reconnecting", "err", errText(err), "resume_after", f.last)
		case failures == 3:
			f.log.Warn("pocket core: event stream unavailable; pages keep polling until it is back", "err", errText(err))
		default:
			f.log.Debug("pocket core: event stream not connected", "err", errText(err), "in", wait.String())
		}
		next := wait
		if errors.Is(err, errRefused) && next < f.refused {
			next = f.refused
		}
		if !sleepCtx(ctx, jitter(next)) {
			return
		}
		if wait *= 2; wait > f.maxWait {
			wait = f.maxWait
		}
	}
}

// once holds one connection; connected reports whether Core accepted it.
func (f *coreFollower) once(ctx context.Context) (connected bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(f.base(), "/")+"/api/v1/events/stream?topics=*", nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+f.token())
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", "pocket-hub/"+Version)
	if f.last > 0 {
		req.Header.Set("Last-Event-ID", strconv.FormatInt(f.last, 10))
	}
	// The stall timer covers the wait for headers too.
	var quiet atomic.Bool
	stalled := time.AfterFunc(f.stall, func() { quiet.Store(true); cancel() })
	defer stalled.Stop()
	res, err := f.client.Do(req)
	if err != nil {
		if quiet.Load() {
			err = fmt.Errorf("no answer for %s", f.stall)
		}
		return false, err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return false, fmt.Errorf("%w: HTTP %d", errRefused, res.StatusCode)
	case res.StatusCode != http.StatusOK:
		return false, fmt.Errorf("HTTP %d", res.StatusCode)
	case !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream"):
		return false, fmt.Errorf("not an event stream (%s)", res.Header.Get("Content-Type"))
	}
	f.log.Info("pocket core: event stream connected", "resume_after", f.last)
	f.state(true)
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20) // payloads go up to 256 KiB
	var data strings.Builder
	id := int64(0)
	for sc.Scan() {
		stalled.Reset(f.stall)
		line := sc.Text()
		switch {
		case line == "":
			if data.Len() > 0 {
				var e core.Event
				if json.Unmarshal([]byte(data.String()), &e) == nil {
					if e.ID == 0 {
						e.ID = id
					}
					if e.ID > f.last {
						f.last = e.ID
					}
					f.deliver(e)
				}
			}
			data.Reset()
			id = 0
		case strings.HasPrefix(line, ":"): // ping or "connected"
		case strings.HasPrefix(line, "id:"):
			id, _ = strconv.ParseInt(strings.TrimSpace(line[3:]), 10, 64)
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if quiet.Load() {
		return true, fmt.Errorf("nothing from core for %s", f.stall)
	}
	if err := sc.Err(); err != nil {
		return true, err
	}
	return true, errors.New("core closed the stream")
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// jitter spreads reconnects by up to a fifth either way.
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	return d + time.Duration((rand.Float64()*0.4-0.2)*float64(d))
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
