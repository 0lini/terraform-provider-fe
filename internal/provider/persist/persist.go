// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// Package persist saves the device configuration after resource changes
// (provider setting save_config) and protects them with a rollback reboot
// (rollback_reboot).
//
// Terraform has no hook for the end of an apply, so the provider saves after
// each create, update and delete that wrote to the device, as the Junos and
// IOS XE providers commit after each resource. Wrap does this for every
// resource in one place: it marks the context of the operation for the client
// (client.BeginChange) and confirms it afterwards (client.FinishChange).
// Reads, imports, data sources and actions are never marked.
package persist

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

// The optional interfaces the wrapper passes on. A resource that implements
// any other optional interface must not be wrapped (TestWrapKeepsInterfaces).
var (
	_ resource.Resource                   = (*wrapped)(nil)
	_ resource.ResourceWithConfigure      = (*wrapped)(nil)
	_ resource.ResourceWithImportState    = (*wrapped)(nil)
	_ resource.ResourceWithModifyPlan     = (*wrapped)(nil)
	_ resource.ResourceWithValidateConfig = (*wrapped)(nil)
)

type wrapped struct {
	inner  resource.Resource
	client *client.Client
}

// Wrap returns a factory for newResource's resource whose creates, updates
// and deletes are saved when the provider has save_config set.
func Wrap(newResource func() resource.Resource) func() resource.Resource {
	return func() resource.Resource { return &wrapped{inner: newResource()} }
}

// Unwrap returns the resource inside r, or r itself if it is not wrapped.
func Unwrap(r resource.Resource) resource.Resource {
	if w, ok := r.(*wrapped); ok {
		return w.inner
	}
	return r
}

func (w *wrapped) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	w.inner.Metadata(ctx, req, resp)
}

func (w *wrapped) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	w.inner.Schema(ctx, req, resp)
}

func (w *wrapped) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if r, ok := w.inner.(resource.ResourceWithConfigure); ok {
		r.Configure(ctx, req, resp)
	}
	// The resource reports wrong provider data itself; it is not reported twice.
	var ignored diag.Diagnostics
	w.client = configure.Client(req.ProviderData, &ignored)
}

func (w *wrapped) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	ctx = w.begin(ctx)
	w.inner.Create(ctx, req, resp)
	w.finish(ctx, opCreate, &resp.Diagnostics)
}

func (w *wrapped) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	w.inner.Read(ctx, req, resp)
}

func (w *wrapped) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	ctx = w.begin(ctx)
	w.inner.Update(ctx, req, resp)
	w.finish(ctx, opUpdate, &resp.Diagnostics)
}

func (w *wrapped) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	ctx = w.begin(ctx)
	w.inner.Delete(ctx, req, resp)
	w.finish(ctx, opDelete, &resp.Diagnostics)
}

func (w *wrapped) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	r, ok := w.inner.(resource.ResourceWithImportState)
	if !ok {
		// The framework's answer for a resource without import.
		resp.Diagnostics.AddError("Resource Import Not Implemented",
			"This resource does not support import. Please contact the provider developer for additional guidance.")
		return
	}
	r.ImportState(ctx, req, resp)
}

func (w *wrapped) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r, ok := w.inner.(resource.ResourceWithModifyPlan); ok {
		r.ModifyPlan(ctx, req, resp)
	}
}

func (w *wrapped) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	if r, ok := w.inner.(resource.ResourceWithValidateConfig); ok {
		r.ValidateConfig(ctx, req, resp)
	}
}

type operation int

const (
	opCreate operation = iota
	opUpdate
	opDelete
)

func (w *wrapped) begin(ctx context.Context) context.Context {
	if w.client == nil {
		return ctx
	}
	return w.client.BeginChange(ctx)
}

// finish saves the operation's change and reports a failure.
//
// A failed save is an error, except after a create when no reboot is pending:
// there an error would make Terraform taint the new object and replace it in
// the next apply, although it exists and works. The warning says that the
// change is unsaved, and the next saved change saves it too. When a rollback
// reboot is still scheduled, it is always an error, since the device is about
// to reboot.
func (w *wrapped) finish(ctx context.Context, op operation, diags *diag.Diagnostics) {
	if w.client == nil {
		return
	}
	err := w.client.FinishChange(ctx)
	if err == nil {
		return
	}
	var pe *client.PersistError
	if !errors.As(err, &pe) {
		diags.AddError("Configuration not saved", err.Error())
		return
	}
	switch {
	case pe.RebootPending && pe.Saved:
		diags.AddError("Rollback reboot still scheduled",
			fmt.Sprintf("The configuration was saved, but the scheduled rollback reboot could not be cancelled: %s\n\n"+
				"The device reboots at about %s into the saved configuration, which includes this change. "+
				"To avoid the reboot, cancel it on the device (CLI: reset -cancel).", pe, rebootTime(pe.RebootAt)))
	case pe.RebootPending:
		diags.AddError("Configuration not saved, rollback reboot scheduled",
			fmt.Sprintf("The change reached the running configuration, but saving it failed: %s\n\n"+
				"The rollback reboot stays scheduled: at about %s the device reboots into its saved configuration, "+
				"which undoes the unsaved changes. If the device is reachable and the change is wanted, "+
				"save it (CLI: save config) and cancel the reboot (CLI: reset -cancel).", pe, rebootTime(pe.RebootAt)))
	case op == opCreate:
		diags.AddWarning("Configuration not saved",
			fmt.Sprintf("The object was created in the running configuration, but saving the configuration failed: %s\n\n"+
				"The change is lost at the next reboot unless the configuration is saved. "+
				"The next change this provider saves includes it.", pe))
	default:
		diags.AddError("Configuration not saved",
			fmt.Sprintf("The change reached the running configuration, but saving the configuration failed: %s\n\n"+
				"The change is lost at the next reboot unless the configuration is saved. "+
				"The next change this provider saves includes it.", pe))
	}
}

func rebootTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
