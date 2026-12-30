// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// Paths of the operations that save the configuration and schedule or cancel
// a reboot. Checked on Fabric Engine 9.4.0.0 (5520 VM, 2026-12-30):
//
//   - config/:save needs a JSON body; {} saves to the boot configuration
//     file, no body answers 400.
//   - reboot/:schedule takes {"delay": <minutes>}; the device accepts 10-360
//     and answers 422 otherwise, although the schema allows up to 1728000.
//     Without delay the device reboots at once, so delay is always sent.
//   - reboot/:cancel takes {}. A cancelled reboot did not happen; one that was
//     not cancelled rebooted on time into the saved configuration.
//   - Neither the API nor the CLI can read a scheduled reboot; only the event
//     log shows it (0x0003068e scheduled, 0x0003068f cancelled).
const (
	SaveConfigPath     = "/v0/operation/system/config/:save"
	RebootSchedulePath = "/v0/operation/system/reboot/:schedule"
	RebootCancelPath   = "/v0/operation/system/reboot/:cancel"

	// MinRollbackReboot and MaxRollbackReboot are the delays in minutes the
	// device accepts for a scheduled reboot.
	MinRollbackReboot = 10
	MaxRollbackReboot = 360
)

// changeKey marks the context of one resource operation (create, update or
// delete) whose writes are saved afterwards; see BeginChange.
type changeKey struct{}

// change records whether its operation wrote to the device.
type change struct {
	wrote bool // set under writeGate
}

// BeginChange marks ctx as the context of one resource operation when the
// client saves the configuration (Config.SaveConfig). Writes sent with the
// returned context are saved by FinishChange, and with Config.RollbackReboot
// the first of them schedules the rollback reboot. Writes with an unmarked
// context (actions) are neither saved nor protected. Without SaveConfig, ctx
// is returned as is.
func (c *Client) BeginChange(ctx context.Context) context.Context {
	if !c.saveConfig {
		return ctx
	}
	return context.WithValue(ctx, changeKey{}, &change{})
}

func changeFrom(ctx context.Context) *change {
	ch, _ := ctx.Value(changeKey{}).(*change)
	return ch
}

// PersistError is returned by FinishChange: the operation's change reached
// the running configuration, but saving it (or cancelling the rollback
// reboot) failed.
type PersistError struct {
	// RebootPending reports that a rollback reboot may still be scheduled:
	// the device will reboot into its saved configuration unless the reboot
	// is cancelled.
	RebootPending bool
	// RebootAt is when a pending reboot is due (zero when none is pending).
	RebootAt time.Time
	// Saved reports that the configuration was saved and only the cancel of
	// the rollback reboot failed: the reboot keeps the change.
	Saved bool
	err   error
}

func (e *PersistError) Error() string { return e.err.Error() }
func (e *PersistError) Unwrap() error { return e.err }

// beforeChangeWrite runs before a write with a marked context is sent. The
// caller holds writeGate. With a rollback delay it makes sure a reboot is
// scheduled: the first unconfirmed write schedules one, and a write after
// half the delay schedules it again (cancel, then schedule) so the reboot
// never falls in the middle of a slow operation.
func (c *Client) beforeChangeWrite(ctx context.Context, ch *change, gen uint64) error {
	if c.rollbackDelay > 0 {
		now := c.now()
		switch {
		case !c.rebootArmed:
			if err := c.scheduleReboot(ctx, gen); err != nil {
				return err
			}
		case now.Sub(c.rebootArmedAt) > c.rollbackDuration()/2:
			if err := c.operation(ctx, RebootCancelPath, struct{}{}, gen); err != nil {
				return fmt.Errorf("renew the rollback reboot: cancel: %w", err)
			}
			c.rebootArmed = false
			if err := c.scheduleReboot(ctx, gen); err != nil {
				return err
			}
		}
	}
	ch.wrote = true
	c.unsaved = true
	return nil
}

func (c *Client) rollbackDuration() time.Duration {
	return time.Duration(c.rollbackDelay) * time.Minute
}

// scheduleReboot schedules the rollback reboot. The caller holds writeGate.
// A failure stops the write that needed it: no change is sent unprotected.
func (c *Client) scheduleReboot(ctx context.Context, gen uint64) error {
	err := c.operation(ctx, RebootSchedulePath, map[string]int64{"delay": c.rollbackDelay}, gen)
	if err != nil {
		return fmt.Errorf("schedule the rollback reboot, so no change was sent: %w", err)
	}
	c.rebootArmed = true
	c.rebootArmedAt = c.now()
	tflog.Debug(ctx, "fe: rollback reboot scheduled", map[string]any{"delay_minutes": c.rollbackDelay})
	return nil
}

// operation POSTs body to an operation path. The caller holds writeGate.
func (c *Client) operation(ctx context.Context, path string, body any, gen uint64) error {
	return c.send(ctx, http.MethodPost, path, body, nil, reauth{enabled: true, gen: gen, holdsWrite: true})
}

// FinishChange ends the resource operation of ctx (see BeginChange). If the
// operation wrote to the device, it saves the configuration and then cancels
// a scheduled rollback reboot. It runs whether the operation succeeded or
// not: a device that answers the save is reachable, and the resources keep
// the steps that succeeded in Terraform state, so the saved configuration
// stays in step with it. If the save fails, the reboot stays scheduled, and
// the device returns to its saved configuration.
//
// Saves are coalesced: the save of one operation also covers every write
// sent before it, so a concurrent operation finishing later saves again only
// if it wrote afterwards. FinishChange ignores the cancellation of ctx, so an
// interrupted Terraform run still saves what was applied.
func (c *Client) FinishChange(ctx context.Context) error {
	ch := changeFrom(ctx)
	if ch == nil {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	if err := c.lockWrite(ctx); err != nil { // cannot fail: ctx is never cancelled
		return &PersistError{err: c.egress(err)}
	}
	defer c.unlockWrite()
	if !ch.wrote {
		return nil
	}
	// The login check runs under writeGate (holdsWrite), unlike in do, so
	// that the state checked below cannot change before the save is sent.
	if err := c.ensureLogin(ctx, true); err != nil {
		return c.persistError(fmt.Errorf("log in to save the configuration: %w", err))
	}
	gen := c.authGen()
	if !c.unsaved && !c.rebootArmed {
		return nil // saved by a concurrent operation that finished first
	}
	if c.unsaved {
		if err := c.operation(ctx, SaveConfigPath, struct{}{}, gen); err != nil {
			return c.persistError(fmt.Errorf("save the configuration: %w", err))
		}
		c.unsaved = false
		tflog.Debug(ctx, "fe: configuration saved")
	}
	if c.rebootArmed {
		if err := c.operation(ctx, RebootCancelPath, struct{}{}, gen); err != nil {
			pe := c.persistError(fmt.Errorf("cancel the rollback reboot after saving: %w", err))
			pe.Saved = true
			return pe
		}
		c.rebootArmed = false
		tflog.Debug(ctx, "fe: rollback reboot cancelled")
	}
	return nil
}

// persistError wraps err, sanitized, with the reboot state. The caller holds
// writeGate.
func (c *Client) persistError(err error) *PersistError {
	pe := &PersistError{err: c.egress(err)}
	if c.rebootArmed {
		pe.RebootPending = true
		pe.RebootAt = c.rebootArmedAt.Add(c.rollbackDuration())
	}
	return pe
}
