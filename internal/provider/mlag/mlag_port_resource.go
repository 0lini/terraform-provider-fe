// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package mlag

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"terraform-provider-fe/internal/provider/client"
	"terraform-provider-fe/internal/provider/configure"
)

const portsPath = peerPath + "/ports"

var (
	_ resource.ResourceWithConfigure   = (*mlagPortResource)(nil)
	_ resource.ResourceWithImportState = (*mlagPortResource)(nil)
)

type mlagPortResource struct{ client *client.Client }

// NewMlagPortResource constructs the fe_mlag_port resource.
func NewMlagPortResource() resource.Resource { return &mlagPortResource{} }

type mlagPortModel struct {
	LagID types.String `tfsdk:"lag_id"`
}

// port is an entry of the list of SMLTs. The API calls the LAG ID portId.
type port struct {
	ID string `json:"portId"`
}

// portLocks has a lock for each switch: the API only replaces the whole list,
// so reading and writing it must not overlap with another fe_mlag_port.
var portLocks sync.Map // *client.Client => *sync.Mutex

func readPorts(ctx context.Context, apiClient *client.Client) ([]port, error) {
	var ports []port
	err := apiClient.Do(ctx, http.MethodGet, portsPath, nil, &ports)
	return ports, err
}

// setPort adds one LAG to the list of SMLTs or removes it.
func setPort(ctx context.Context, apiClient *client.Client, id string, present bool) error {
	lock, _ := portLocks.LoadOrStore(apiClient, &sync.Mutex{})
	mutex, _ := lock.(*sync.Mutex)
	mutex.Lock()
	defer mutex.Unlock()
	for attempt := 1; ; attempt++ {
		ports, err := readPorts(ctx, apiClient)
		if err != nil {
			return err
		}
		if slices.Contains(ports, port{id}) == present {
			return nil
		}
		ports = slices.DeleteFunc(ports, func(entry port) bool { return entry.ID == id })
		if present {
			ports = append(ports, port{id})
		}
		if ports == nil {
			ports = []port{}
		}
		err = apiClient.Do(ctx, http.MethodPut, portsPath, ports, nil)
		// Another LAG of the list may have been deleted since it was read.
		if !client.NotFound(err) || attempt == 3 {
			return err
		}
	}
}

func (r *mlagPortResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_mlag_port"
}

func (r *mlagPortResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Makes one LAG (MLT) an SMLT: together with the LAG of the same ID on the other switch of the cluster, it is one link " +
			"for the connected device. Configure it on both switches. The cluster needs a virtual IST (the vIST settings of `fe_isis_global_settings`).\n\n" +
			"Every VLAN of the LAG needs an I-SID: the switch refuses the SMLT otherwise, and removes an SMLT from a VLAN whose I-SID is removed.\n\n" +
			"Changing `mode` or `member_ports` of `fe_lag` replaces the LAG, which ends the SMLT. Add `replace_triggered_by` as in the example, so " +
			"that it is configured again in the same apply.\n\n" +
			"**Destroy makes the LAG a normal one again.**",
		Attributes: map[string]schema.Attribute{
			"lag_id": schema.StringAttribute{
				Required: true, MarkdownDescription: "ID of the LAG, 1 to 512. Both switches need the same ID. Changing it replaces the resource.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{stringvalidator.RegexMatches(lagID, "must be a LAG ID from 1 to 512")},
			},
		},
	}
}

var lagID = regexp.MustCompile(`^([1-9]|[1-9]\d|[1-4]\d\d|50\d|51[0-2])$`)

func (r *mlagPortResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configure.Client(req.ProviderData, &resp.Diagnostics)
}

func (r *mlagPortResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var model mlagPortModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	// One that already exists has no other settings, so it is adopted.
	if err := setPort(ctx, r.client, model.LagID.ValueString(), true); err != nil {
		resp.Diagnostics.AddError("Error creating fe_mlag_port", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *mlagPortResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model mlagPortModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	ports, err := readPorts(ctx, r.client)
	if err != nil {
		resp.Diagnostics.AddError("Error reading fe_mlag_port", err.Error())
		return
	}
	if !slices.Contains(ports, port{model.LagID.ValueString()}) {
		resp.State.RemoveResource(ctx)
	}
}

// Update is never called: the only attribute requires a replacement.
func (r *mlagPortResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Unexpected update of fe_mlag_port", "Every change must replace it. This is a bug in the provider.")
}

func (r *mlagPortResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model mlagPortModel
	resp.Diagnostics.Append(req.State.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() || !configure.Ready(r.client, &resp.Diagnostics) {
		return
	}
	if err := setPort(ctx, r.client, model.LagID.ValueString(), false); err != nil {
		resp.Diagnostics.AddError("Error deleting fe_mlag_port", err.Error())
	}
}

func (r *mlagPortResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !lagID.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid MLAG port import ID", "The import ID must be a LAG ID from 1 to 512. Example: terraform import fe_mlag_port.server 17")
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("lag_id"), req, resp)
}
