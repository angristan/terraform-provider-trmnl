package provider

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.ResourceWithModifyPlan     = (*savedPlaylistResource)(nil)
	_ resource.ResourceWithConfigure      = (*savedPlaylistResource)(nil)
	_ resource.ResourceWithValidateConfig = (*savedPlaylistResource)(nil)
)

type savedPlaylistResource struct{ resourceBase }

type savedPlaylistModel struct {
	DeviceID  types.Int64  `tfsdk:"device_id"`
	Name      types.String `tfsdk:"name"`
	ID        types.Int64  `tfsdk:"id"`
	ItemCount types.Int64  `tfsdk:"item_count"`
}

func newSavedPlaylistResource() resource.Resource { return &savedPlaylistResource{} }

func (*savedPlaylistResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_saved_playlist"
}

func (*savedPlaylistResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Save a named copy of a device playlist once. Destroy keeps the saved copy in TRMNL.",
		Attributes: map[string]schema.Attribute{
			"device_id": schema.Int64Attribute{
				Required:      true,
				Description:   "Positive ID of the source device. Changing it requires replacement with a new name.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				Required:      true,
				Description:   "Unused account-wide name, 1 to 80 characters after trimming whitespace. Changing it takes a new snapshot.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"id":         schema.Int64Attribute{Computed: true, Description: "Saved playlist ID."},
			"item_count": schema.Int64Attribute{Computed: true, Description: "Number of items in the saved playlist."},
		},
	}
}

func (m savedPlaylistModel) validate(allowUnknown bool, diags *diag.Diagnostics) {
	if !(allowUnknown && m.DeviceID.IsUnknown()) && m.DeviceID.ValueInt64() <= 0 {
		diags.AddAttributeError(path.Root("device_id"), "Invalid device ID", "Use a positive device ID.")
	}
	name := strings.TrimSpace(m.Name.ValueString())
	if !(allowUnknown && m.Name.IsUnknown()) && (name == "" || utf8.RuneCountInString(name) > 80) {
		diags.AddAttributeError(path.Root("name"), "Invalid saved playlist name", "Use 1 to 80 characters after trimming surrounding whitespace.")
	}
}

func (*savedPlaylistResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config savedPlaylistModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if !resp.Diagnostics.HasError() {
		config.validate(true, &resp.Diagnostics)
	}
}

// Reject a doomed replacement before destroy can forget the old snapshot.
func (*savedPlaylistResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var old, next savedPlaylistModel
	resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &next)...)
	if resp.Diagnostics.HasError() || next.Name.IsUnknown() {
		return
	}
	if (!old.DeviceID.Equal(next.DeviceID) || !old.Name.Equal(next.Name)) &&
		strings.EqualFold(strings.TrimSpace(old.Name.ValueString()), strings.TrimSpace(next.Name.ValueString())) {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Replacement needs a new playlist name", "The old saved playlist will keep its name. Choose a new unused name before replacing it.")
	}
}

// TRMNL replaces an existing name on POST. Keep parallel creates in this
// process from checking the same name before either has saved it.
var savedPlaylistCreateMu sync.Mutex

func (r *savedPlaylistResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan savedPlaylistModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.validate(false, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	savedPlaylistCreateMu.Lock()
	defer savedPlaylistCreateMu.Unlock()

	rows, err := r.client.savedPlaylists(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot check saved playlist names", err.Error())
		return
	}
	name := strings.TrimSpace(plan.Name.ValueString())
	for _, row := range rows {
		if strings.EqualFold(strings.TrimSpace(row.Name), name) {
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Saved playlist name already in use", "Choose a new name. TRMNL would overwrite an existing saved playlist.")
			return
		}
	}

	var saved savedPlaylistRow
	endpoint := fmt.Sprintf("/devices/%d/saved_playlists", plan.DeviceID.ValueInt64())
	if err := r.client.do(ctx, "POST", endpoint, map[string]string{"name": name}, &saved); err != nil {
		resp.Diagnostics.AddError("Cannot save playlist", err.Error()+". Check saved playlists before retrying.")
		return
	}
	if !saved.valid() || saved.Name != name {
		resp.Diagnostics.AddError("Unexpected saved playlist response", "TRMNL did not return valid metadata with the requested name. Check saved playlists before retrying.")
		return
	}
	for _, row := range rows {
		if saved.ID == row.ID {
			resp.Diagnostics.AddError("Unexpected saved playlist ID", "TRMNL returned an existing ID. Check saved playlists before retrying.")
			return
		}
	}
	plan.ID = types.Int64Value(saved.ID)
	plan.ItemCount = types.Int64Value(*saved.ItemCount)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *savedPlaylistResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state savedPlaylistModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rows, err := r.client.savedPlaylists(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read saved playlists", err.Error())
		return
	}
	for _, row := range rows {
		if row.ID != state.ID.ValueInt64() {
			continue
		}
		if row.Name != strings.TrimSpace(state.Name.ValueString()) {
			resp.Diagnostics.AddError("Saved playlist name changed", "Check the saved playlist ID and name in TRMNL before removing this resource from state. A new snapshot would capture the current device playlist.")
			return
		}
		state.ItemCount = types.Int64Value(*row.ItemCount)
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
		return
	}
	// Removing state here would schedule a new copy of today's playlist.
	resp.Diagnostics.AddError("Saved playlist missing", "Check the account and saved playlist ID. If the snapshot is gone, remove the resource from configuration and state. Use a new name to explicitly take another snapshot.")
}

func (*savedPlaylistResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Unexpected saved playlist update", "Changing the device or name requires a new snapshot with an unused name.")
}

func (*savedPlaylistResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
	// Destroy only forgets the snapshot.
}
