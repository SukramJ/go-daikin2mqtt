// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const twoPoints = `[{"id":"dev","managementPoints":[
  {"embeddedId":"climate","managementPointType":"climateControl"},
  {"embeddedId":"tank","managementPointType":"domesticHotWaterTank"}]}]`

// budgetCloud is a cloud that counts its requests and reports what is left of
// a day's budget; limit 0 sends no rate-limit headers.
type budgetCloud struct {
	mu               sync.Mutex
	limit, remaining int
	status           int // of a GET, 0 = 200
	body             string
	gets, patches    int
}

func (b *budgetCloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit > 0 {
		w.Header().Set("X-RateLimit-Limit-day", strconv.Itoa(b.limit))
		w.Header().Set("X-RateLimit-Remaining-day", strconv.Itoa(b.remaining))
	}
	if r.Method == http.MethodPatch {
		b.patches++
		w.WriteHeader(http.StatusNoContent)
		return
	}
	b.gets++
	if b.status != 0 {
		w.WriteHeader(b.status)
		return
	}
	_, _ = io.WriteString(w, b.body)
}

func (b *budgetCloud) set(f func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f()
}

func (b *budgetCloud) counts() (gets, patches int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gets, b.patches
}

func newBudgetClient(t *testing.T, b *budgetCloud) (*Client, *fakeClock) {
	t.Helper()
	if b.body == "" {
		b.body = twoPoints
	}
	srv := httptest.NewServer(b)
	t.Cleanup(srv.Close)
	clk := newFakeClock()
	return New(Options{BaseURL: srv.URL, Tokens: stubTokens{token: "tok"}, Clock: clk.now, ScanIgnore: 1, RetryBaseDelay: 1}), clk
}

// TestTheReserveIsLeftForCommands: at the reserve no further GET is sent,
// while a command still is.
func TestTheReserveIsLeftForCommands(t *testing.T) {
	b := &budgetCloud{limit: 200, remaining: 41}
	c, clk := newBudgetClient(t, b)
	get := func() { _, _ = c.GetDevices(context.Background()); clk.advance(1000) }
	get()
	b.set(func() { b.remaining = 40 })
	get()
	if gets, _ := b.counts(); gets != 2 {
		t.Fatalf("GETs above the reserve = %d, want 2", gets)
	}
	get()
	if gets, _ := b.counts(); gets != 2 {
		t.Errorf("GETs = %d, want none sent at the reserve", gets-2)
	}
	if err := c.Patch(context.Background(), "dev", "climate", "onOffMode", "on", ""); err != nil {
		t.Errorf("a command at the reserve = %v, want it sent", err)
	}
	if _, patches := b.counts(); patches != 1 {
		t.Errorf("PATCHes = %d, want 1", patches)
	}
}

// TestOnlyWhatThePollReturnedIsWritten: a device or management point the last
// successful poll did not return costs no request.
func TestOnlyWhatThePollReturnedIsWritten(t *testing.T) {
	b := &budgetCloud{}
	c, clk := newBudgetClient(t, b)
	patch := func(dev, emb string) error {
		defer clk.advance(1000)
		return c.Patch(context.Background(), dev, emb, "onOffMode", "on", "")
	}
	// Nothing is known before the first poll, so nothing is refused.
	if err := patch("other", "climate"); err != nil {
		t.Fatalf("before the first poll = %v", err)
	}
	if _, err := c.GetDevices(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, p := range [][2]string{{"other", "climate"}, {"dev", "other"}, {"dev", ".."}, {"..", ".."}, {"", ""}} {
		if err := patch(p[0], p[1]); err == nil {
			t.Errorf("%q/%q was sent", p[0], p[1])
		}
	}
	for _, emb := range []string{"climate", "tank"} {
		if err := patch("dev", emb); err != nil {
			t.Errorf("dev/%s = %v", emb, err)
		}
	}
	if _, patches := b.counts(); patches != 3 {
		t.Errorf("PATCHes = %d, want 3", patches)
	}

	// A poll that cannot be read changes nothing; one that returns another
	// device does.
	b.set(func() { b.body = `{}` })
	_, _ = c.GetDevices(context.Background())
	if err := patch("dev", "climate"); err != nil {
		t.Errorf("after an unreadable poll = %v", err)
	}
	b.set(func() { b.body = `[{"id":"new","managementPoints":[{"embeddedId":"climate"}]}]` })
	_, _ = c.GetDevices(context.Background())
	if patch("dev", "climate") == nil || patch("new", "climate") != nil {
		t.Error("the last poll's devices do not decide")
	}
}

// TestTheReserveFollowsTheHeaders: the budget is the cloud's, so without its
// headers there is no reserve, and an answer without them changes nothing.
func TestTheReserveFollowsTheHeaders(t *testing.T) {
	b := &budgetCloud{}
	c, clk := newBudgetClient(t, b)
	get := func() error { defer clk.advance(1000); _, err := c.GetDevices(context.Background()); return err }
	for range 3 {
		if err := get(); err != nil {
			t.Fatalf("without headers = %v", err)
		}
	}
	b.set(func() { b.limit, b.remaining = 1000, 200 })
	if err := get(); err != nil {
		t.Fatal(err)
	}
	b.set(func() { b.limit = 0 })
	if err := c.Patch(context.Background(), "dev", "climate", "onOffMode", "on", ""); err != nil {
		t.Fatal(err)
	}
	clk.advance(1000)
	if err := get(); !errors.Is(err, ErrBudgetReserve) {
		t.Errorf("a fifth of 1000 left = %v, want ErrBudgetReserve", err)
	}
}

// TestTheReserveIsLeftAgain: at the reserve one GET per probe interval is
// sent, and polling goes on once an answer names a new budget.
func TestTheReserveIsLeftAgain(t *testing.T) {
	b := &budgetCloud{limit: 200, remaining: 40}
	c, clk := newBudgetClient(t, b)
	for range 24 * 60 { // a day, asking every minute
		_, _ = c.GetDevices(context.Background())
		clk.advance(time.Minute)
	}
	if gets, _ := b.counts(); gets != 20 {
		t.Errorf("GETs in a day at the reserve = %d, want half of its 40", gets)
	}
	b.set(func() { b.remaining = 199 })
	clk.advance(72 * time.Minute)
	for range 2 {
		if _, err := c.GetDevices(context.Background()); err != nil {
			t.Errorf("after the count started again = %v", err)
		}
	}
}

// TestAutomaticWritesStopAtTheReserve: the bridge's own writes, unlike a
// command's.
func TestAutomaticWritesStopAtTheReserve(t *testing.T) {
	b := &budgetCloud{limit: 200, remaining: 41}
	c, _ := newBudgetClient(t, b)
	write := func() error {
		return c.Patch(Automatic(context.Background()), "dev", "climate", "econoMode", "on", "")
	}
	if err := write(); err != nil {
		t.Fatal(err)
	}
	b.set(func() { b.remaining = 40 })
	if err := write(); err != nil {
		t.Fatalf("above the reserve = %v", err)
	}
	if err := write(); !errors.Is(err, ErrBudgetReserve) {
		t.Errorf("at the reserve = %v, want ErrBudgetReserve", err)
	}
}

// TestRetryAfterIsHonoured: after a 429 no GET is sent for as long as the
// cloud asked for.
func TestRetryAfterIsHonoured(t *testing.T) {
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if gets.Add(1) == 1 {
			w.Header().Set("retry-after", "42")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, `[]`)
	}))
	defer srv.Close()
	clk := newFakeClock()
	c := New(Options{BaseURL: srv.URL, Tokens: stubTokens{token: "tok"}, Clock: clk.now})
	for _, wait := range []time.Duration{0, 41 * time.Second} {
		clk.advance(wait)
		if _, err := c.GetDevices(context.Background()); !errors.Is(err, ErrRateLimited) {
			t.Errorf("err = %v, want ErrRateLimited", err)
		}
	}
	if n := gets.Load(); n != 1 {
		t.Errorf("GETs = %d, want 1", n)
	}
	clk.advance(time.Second)
	if _, err := c.GetDevices(context.Background()); err != nil {
		t.Errorf("after the wait = %v", err)
	}
}
