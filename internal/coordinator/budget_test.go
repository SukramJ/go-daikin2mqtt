// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/client"
)

type fixedToken struct{}

func (fixedToken) Token(context.Context) (string, error) { return "tok", nil }

// TestTheDaysRequestsLeaveRoomForCommands runs the coordinator on the real
// client against a cloud whose budget is down to a fifth: the refresh button
// and the bridge's own econo write send nothing, a command does, and one for a
// device the poll did not return does not.
func TestTheDaysRequestsLeaveRoomForCommands(t *testing.T) {
	var gets, patches, remaining atomic.Int32
	remaining.Store(40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Limit-day", "200")
		w.Header().Set("X-RateLimit-Remaining-day", strconv.Itoa(int(remaining.Load())))
		if r.Method == http.MethodPatch {
			patches.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		gets.Add(1)
		_, _ = w.Write(devicesJSON("dev-1", "climateControl"))
	}))
	defer srv.Close()

	clk := newMovableClock()
	m := newStubMQTT()
	cloud := client.New(client.Options{BaseURL: srv.URL, Tokens: fixedToken{}, Clock: clk.now, Logger: slog.New(slog.DiscardHandler)})
	c := New(Deps{Cfg: testConfig(), Client: cloud, MQTT: m, Catalog: loadTestCatalog(t), Logger: slog.New(slog.DiscardHandler), Clock: clk.now})
	ctx := context.Background()

	c.pollOnce(ctx) // the first answer names the budget
	clk.advance(time.Minute)
	c.pollOnce(ctx)
	if n := gets.Load(); n != 1 {
		t.Errorf("GETs = %d, want no further one at the reserve", n)
	}
	if ok, _, _ := c.Upstream(); !ok {
		t.Error("a poll that was not sent took the cloud for unusable")
	}

	c.setGroupEcono(ctx, "dev-1", "on")
	if n := patches.Load(); n != 0 {
		t.Errorf("the bridge's own write sent %d PATCHes at the reserve", n)
	}
	c.handleWrite(ctx, writeReq{deviceID: "dev-1", embeddedID: "climateControl", topic: "power", payload: "off"})
	if n := patches.Load(); n != 1 {
		t.Errorf("a command at the reserve sent %d PATCHes, want 1", n)
	}
	for _, w := range []writeReq{
		{deviceID: "unknown", embeddedID: "..", topic: "power", payload: "on"},
		{deviceID: "dev-1", embeddedID: "7", topic: "hvac_mode", payload: "cool"},
	} {
		c.handleWrite(ctx, w)
	}
	if n := patches.Load(); n != 1 {
		t.Errorf("sets for points no poll returned sent %d PATCHes", n-1)
	}
}

// TestEconoRestoreWaitsForTheBudget: an econo write held back at the reserve
// is made up for by the next poll that sees the same boost state.
func TestEconoRestoreWaitsForTheBudget(t *testing.T) {
	cloud := &stubCloud{patchErr: client.ErrBudgetReserve}
	c := newCoordinator(t, cloud, newStubMQTT())
	c.climateEmbedded = map[string]string{"a": "cc"}
	ctx := context.Background()

	c.reconcileEconoSuspend(ctx, "a", true, true) // boost starts, held back
	cloud.patchErr = nil
	c.reconcileEconoSuspend(ctx, "a", true, true) // next poll
	cloud.patchErr = client.ErrBudgetReserve
	c.reconcileEconoSuspend(ctx, "a", false, false) // boost ends, held back
	cloud.patchErr = nil
	c.reconcileEconoSuspend(ctx, "a", false, false)
	c.reconcileEconoSuspend(ctx, "a", false, true) // done: nothing more

	patches := cloud.allPatches()
	got := make([]any, 0, len(patches))
	for _, p := range patches {
		got = append(got, p.value)
	}
	if want := []any{"off", "off", "on", "on"}; !slices.Equal(got, want) {
		t.Errorf("econo writes = %v, want %v", got, want)
	}
}
