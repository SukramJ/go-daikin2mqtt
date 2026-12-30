// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/model"
)

// The cloud answers a limited number of requests a day and says in its headers
// how many there are and how many are left. The client keeps a part of them
// for commands: at the reserve it sends no GET and no automatic write.

var (
	// ErrBudgetReserve is returned instead of sending a GET or an automatic
	// write ([Automatic]) while what is left of the day's requests is kept for
	// commands.
	ErrBudgetReserve = errors.New("client: the day's remaining requests are kept for commands")
	// ErrUnknownPoint is returned by [Client.Patch] for a device or management
	// point the last successful GET did not return. No request is sent.
	ErrUnknownPoint = errors.New("client: no such device or management point in the last poll")
)

// reserveShare is the part of the day's requests kept for commands: a fifth,
// 40 of 200. The example in docs/schedule-design.md, three units switched four
// times a day, takes 36.
const reserveShare = 5

// dayBudget is the day's request budget as the last answer that named it did;
// the zero value is a budget nobody has named yet.
type dayBudget struct {
	limit, remaining int
	// asked is when the cloud last named it, or was last asked at the reserve.
	asked time.Time
}

// reserve is how many of the day's requests are kept for commands, 0 while the
// cloud has not named a limit.
func (b dayBudget) reserve() int { return (b.limit + reserveShare - 1) / reserveShare }

// held reports whether the reserve is reached.
func (b dayBudget) held() bool { return b.limit > 0 && b.remaining <= b.reserve() }

// probeEvery is how often one GET is sent at the reserve all the same. When
// the count starts again is only known from an answer, so without a command
// nothing would ever tell. The GETs of a whole day take half the reserve.
func (b dayBudget) probeEvery() time.Duration {
	return min(2*24*time.Hour/time.Duration(b.reserve()), 24*time.Hour)
}

type automaticKey struct{}

// Automatic marks the writes made with the returned context as the bridge's
// own rather than a command's: [Client.Patch] refuses them at the reserve.
func Automatic(ctx context.Context) context.Context {
	return context.WithValue(ctx, automaticKey{}, true)
}

// admitGet refuses a GET that the cloud asked to wait with or that would touch
// the reserve.
func (c *Client) admitGet() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	if now.Before(c.retryAt) {
		return fmt.Errorf("%w: the cloud asked to wait until %s", ErrRateLimited, c.retryAt.Format(time.RFC3339))
	}
	if !c.day.held() {
		return nil
	}
	if now.Sub(c.day.asked) < c.day.probeEvery() {
		return fmt.Errorf("%w (%d of %d left)", ErrBudgetReserve, c.day.remaining, c.day.limit)
	}
	c.day.asked = now
	return nil
}

// admitPatch refuses a write to a device or management point the last
// successful GET did not return, and an automatic one at the reserve.
func (c *Client) admitPatch(ctx context.Context, deviceID, embeddedID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.points != nil && !c.points[point{deviceID, embeddedID}] {
		return fmt.Errorf("%w: %q / %q", ErrUnknownPoint, deviceID, embeddedID)
	}
	if ctx.Value(automaticKey{}) != nil && c.day.held() {
		return fmt.Errorf("%w (%d of %d left)", ErrBudgetReserve, c.day.remaining, c.day.limit)
	}
	return nil
}

// point is a device's management point, as a PATCH addresses it.
type point struct{ deviceID, embeddedID string }

// noteDevices keeps the answer of a successful GET. One that cannot be read
// leaves the previous one.
func (c *Client) noteDevices(body json.RawMessage) {
	devices, err := model.ParseDevices(body)
	if err != nil {
		c.logger.Debug("unreadable device list", slog.String("err", err.Error()))
		return
	}
	points := map[point]bool{}
	for _, d := range devices {
		for _, mp := range d.ManagementPoints {
			points[point{d.ID, mp.EmbeddedID}] = true
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.points, c.devices, c.devicesAt = points, body, c.clock()
}

// LastDevices returns the answer of the last successful [Client.GetDevices]
// and when it came, without a request; nil before the first.
func (c *Client) LastDevices() (devices json.RawMessage, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.devices, c.devicesAt
}
