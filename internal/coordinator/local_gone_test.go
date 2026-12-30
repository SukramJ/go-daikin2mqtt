// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"context"
	"testing"
	"time"

	"github.com/SukramJ/go-daikin2mqtt/internal/faikin"
)

func faikinDoc(t *testing.T, payload string) *faikin.State {
	t.Helper()
	st, err := faikin.ParseState("Klima SZ", []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// TestAModuleThatIsGoneStaysOffline: a cloud poll after the module's will does
// not bring the device back; the module's next document does.
func TestAModuleThatIsGoneStaysOffline(t *testing.T) {
	main := newStubMQTT()
	c := localReadCoordinator(t, newStubMQTT(), main)
	c.climateEmbedded["dev1"] = "climateControl"
	ctx := context.Background()
	online := func() any { v, _ := main.val(t, "daikin/status/dev1/online"); return v }

	c.publishLocalState(ctx, "dev1", faikinDoc(t, realFaikinState))
	c.publishLocalState(ctx, "dev1", faikinDoc(t, `{"up":false}`))
	c.flushLocalStates(ctx)
	if got := online(); got != false {
		t.Errorf("online after the will and a poll = %v, want false", got)
	}
	c.publishLocalState(ctx, "dev1", faikinDoc(t, realFaikinState))
	if got := online(); got != true {
		t.Errorf("online after the module's next document = %v, want true", got)
	}
}

// TestAModuleGoneBeforeTheFirstPollStaysOffline: its last values are routed by
// the first poll, but it does not count as online.
func TestAModuleGoneBeforeTheFirstPollStaysOffline(t *testing.T) {
	main := newStubMQTT()
	c := localReadCoordinator(t, newStubMQTT(), main)
	ctx := context.Background()
	c.publishLocalState(ctx, "dev1", faikinDoc(t, realFaikinState))
	c.publishLocalState(ctx, "dev1", faikinDoc(t, `{"up":false}`))
	c.climateEmbedded["dev1"] = "climateControl"
	c.flushLocalStates(ctx)
	if got, _ := main.val(t, "daikin/status/dev1/online"); got != false {
		t.Errorf("online = %v, want false", got)
	}
	if _, ok := main.val(t, "daikin/status/dev1/climateControl/room_temperature"); !ok {
		t.Error("the values were not routed")
	}
}

// TestAPollKeepsWhatWasWritten: a poll between a write and the module's next
// document does not turn the bridge's view back, before the first poll or later.
func TestAPollKeepsWhatWasWritten(t *testing.T) {
	for _, routed := range []bool{true, false} {
		c := localReadCoordinator(t, newStubMQTT(), newStubMQTT())
		ctx := context.Background()
		if routed {
			c.climateEmbedded["dev1"] = "climateControl"
		}
		c.publishLocalState(ctx, "dev1", faikinDoc(t, realFaikinState))
		if err := c.setCharacteristic(ctx, "dev1", "climateControl", "onOffMode", "off", ""); err != nil {
			t.Fatal(err)
		}
		c.climateEmbedded["dev1"] = "climateControl"
		c.flushLocalStates(ctx)
		if on, known := c.powerState("dev1"); on || !known {
			t.Errorf("routed before %v: power = %v (known %v), want off", routed, on, known)
		}
	}
}

// TestAnUnconfirmedOutdoorWriteEndsWithAPoll: when the hold on a written value
// is over, the next poll shows what the modules report.
func TestAnUnconfirmedOutdoorWriteEndsWithAPoll(t *testing.T) {
	main := newStubMQTT()
	c := localReadCoordinator(t, newStubMQTT(), main)
	clk := newMovableClock()
	c.deps.Clock = clk.now
	c.climateEmbedded["dev1"] = "climateControl"
	ctx := context.Background()
	c.publishLocalState(ctx, "dev1", faikinDoc(t, realFaikinState)) // quiet:false
	c.holdOutdoor("dev1", "outdoor_silent", "on")
	c.publishOptimistic(ctx, "dev1", "outdoor_silent", "on")
	silent := func() any { v, _ := main.val(t, "daikin/status/dev1/climateControl/outdoor_silent"); return v }

	c.flushLocalStates(ctx)
	if got := silent(); got != true {
		t.Errorf("during the hold = %v, want the written true", got)
	}
	clk.advance(outdoorHoldDuration + time.Second)
	c.flushLocalStates(ctx)
	if got := silent(); got != false {
		t.Errorf("after the hold = %v, want the reported false", got)
	}
}
