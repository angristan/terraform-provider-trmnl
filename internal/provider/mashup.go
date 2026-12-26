package provider

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.ResourceWithConfigure      = (*mashupResource)(nil)
	_ resource.ResourceWithImportState    = (*mashupResource)(nil)
	_ resource.ResourceWithValidateConfig = (*mashupResource)(nil)
)

type mashupResource struct{ resourceBase }

func newMashupResource() resource.Resource { return &mashupResource{} }

type mashupModel struct {
	ID             types.Int64  `tfsdk:"id"`
	DeviceID       types.Int64  `tfsdk:"device_id"`
	PlaylistItemID types.Int64  `tfsdk:"playlist_item_id"`
	Layout         types.String `tfsdk:"layout"`
	Contents       types.Map    `tfsdk:"contents"`
	Version        types.String `tfsdk:"version"`
}

type mashupPlaylistItem struct {
	ID       int64 `json:"id"`
	DeviceID int64 `json:"device_id"`
	MashupID int64 `json:"mashup_id"`
	Mirror   bool  `json:"mirror"`
}

type mashupDetails struct {
	ID       int64            `json:"id"`
	Layout   string           `json:"layout"`
	Contents map[string]int64 `json:"contents"`
	Version  string           `json:"version"`
}

func (r *mashupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_mashup"
}

func (r *mashupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	const removal = "Removing a position replaces the mashup because the API keeps omitted positions on update."
	resp.Schema = schema.Schema{
		Description: "A fixed-layout mashup in a device playlist. Destroy removes only the verified playlist item.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Computed:    true,
				Description: "Mashup ID.",
			},
			"playlist_item_id": schema.Int64Attribute{
				Computed:    true,
				Description: "ID of the device playlist item containing this mashup.",
			},
			"device_id": schema.Int64Attribute{
				Required:      true,
				Description:   "Device ID. Changing the device replaces the mashup.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"layout": schema.StringAttribute{
				Required:      true,
				Description:   "Fixed layout: 1Tx1B, 1Lx1R, 1Tx2B, 2Tx1B, 1Lx2R, 2Lx1R or 2x2. Changing it replaces the mashup.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"contents": schema.MapAttribute{
				Required:    true,
				ElementType: types.Int64Type,
				Description: "At least one plugin setting ID by position (a, b, c, d in layout order). " + removal,
				PlanModifiers: []planmodifier.Map{mapplanmodifier.RequiresReplaceIf(
					func(_ context.Context, req planmodifier.MapRequest, resp *mapplanmodifier.RequiresReplaceIfFuncResponse) {
						resp.RequiresReplace = removesMashupPosition(req.StateValue, req.PlanValue)
					}, removal, removal,
				)},
			},
			"version": schema.StringAttribute{
				Computed:    true,
				Description: "TRMNL version used to detect concurrent updates.",
			},
		},
	}
}

func removesMashupPosition(before, after types.Map) bool {
	// When all keys are unknown, an in-place update cannot guarantee that
	// omitted positions will be cleared. Unknown values alone are harmless.
	next := after.Elements()
	for key := range before.Elements() {
		if _, ok := next[key]; !ok {
			return true
		}
	}
	return false
}

var mashupPositions = map[string]string{
	"1Tx1B": "ab", "1Lx1R": "ab",
	"1Tx2B": "abc", "2Tx1B": "abc", "1Lx2R": "abc", "2Lx1R": "abc",
	"2x2": "abcd",
}

func (r *mashupResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config mashupModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if !resp.Diagnostics.HasError() {
		config.validate(true, &resp.Diagnostics)
	}
}

// validate also runs at apply, when IDs from other resources become known.
func (m mashupModel) validate(allowUnknown bool, diags *diag.Diagnostics) map[string]int64 {
	if !(allowUnknown && m.DeviceID.IsUnknown()) && m.DeviceID.ValueInt64() <= 0 {
		diags.AddAttributeError(path.Root("device_id"), "Invalid device ID", "Use a positive device ID.")
	}
	positions, ok := mashupPositions[m.Layout.ValueString()]
	if !ok && !(allowUnknown && m.Layout.IsUnknown()) {
		diags.AddAttributeError(path.Root("layout"), "Unsupported mashup layout", "Use 1Tx1B, 1Lx1R, 1Tx2B, 2Tx1B, 1Lx2R, 2Lx1R or 2x2.")
	}
	if !ok {
		positions = "abcd"
	}
	if allowUnknown && m.Contents.IsUnknown() {
		return nil
	}
	elements := m.Contents.Elements()
	if len(elements) == 0 {
		diags.AddAttributeError(path.Root("contents"), "Empty mashup", "Supply at least one plugin setting ID.")
	}
	contents := make(map[string]int64, len(elements))
	for key, value := range elements {
		p := path.Root("contents").AtMapKey(key)
		if len(key) != 1 || !strings.Contains(positions, key) {
			diags.AddAttributeError(p, "Invalid mashup position", fmt.Sprintf("Position %q does not exist in this layout.", key))
		}
		if allowUnknown && value.IsUnknown() {
			continue
		}
		id := value.(types.Int64).ValueInt64()
		if id <= 0 {
			diags.AddAttributeError(p, "Invalid plugin setting ID", "Use a positive plugin setting ID. Omit a position to leave it empty.")
		}
		contents[key] = id
	}
	return contents
}

func (r *mashupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan mashupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	contents := plan.validate(false, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	var item mashupPlaylistItem
	body := map[string]any{"layout": plan.Layout.ValueString(), "contents": contents}
	endpoint := fmt.Sprintf("/devices/%d/mashups", plan.DeviceID.ValueInt64())
	if err := r.client.do(ctx, "POST", endpoint, body, &item); err != nil {
		resp.Diagnostics.AddError("Unable to create mashup", err.Error())
		return
	}
	if item.ID <= 0 || item.MashupID <= 0 || item.Mirror || (item.DeviceID != 0 && item.DeviceID != plan.DeviceID.ValueInt64()) {
		resp.Diagnostics.AddError("Invalid mashup playlist item", "TRMNL did not return the expected playlist item and mashup IDs. Check the device playlist before retrying.")
		return
	}
	plan.ID = types.Int64Value(item.MashupID)
	plan.PlaylistItemID = types.Int64Value(item.ID)
	plan.Version = types.StringNull()
	// POST returns a playlist item. Preserve its identity even if the
	// subsequent request for the mashup's initial version fails.
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if !resp.Diagnostics.HasError() {
		r.readDetails(ctx, plan, &resp.State, &resp.Diagnostics, false)
	}
}

func (r *mashupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state mashupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found, err := r.playlistItem(ctx, state)
	if err != nil {
		resp.Diagnostics.AddError("Unable to verify mashup playlist item", err.Error())
		return
	}
	if found == 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	r.readDetails(ctx, state, &resp.State, &resp.Diagnostics, true)
}

func (r *mashupResource) readDetails(ctx context.Context, model mashupModel, state *tfsdk.State, diags *diag.Diagnostics, refresh bool) {
	var details mashupDetails
	err := r.client.do(ctx, "GET", fmt.Sprintf("/mashups/%d", model.ID.ValueInt64()), nil, &details)
	if err != nil {
		diags.AddError("Unable to read mashup", err.Error())
		return
	}
	model.save(ctx, details, state, diags, !refresh)
}

func (m mashupModel) save(ctx context.Context, details mashupDetails, state *tfsdk.State, diags *diag.Diagnostics, verify bool) {
	if details.ID != m.ID.ValueInt64() || strings.TrimSpace(details.Version) == "" || details.Contents == nil {
		diags.AddError("Invalid mashup response", "Expected the requested mashup ID, its contents and a non-empty version.")
		return
	}
	requested := m
	m.Layout = types.StringValue(details.Layout)
	m.Version = types.StringValue(details.Version)
	contents, d := types.MapValueFrom(ctx, types.Int64Type, details.Contents)
	diags.Append(d...)
	m.Contents = contents
	m.validate(false, diags)
	if !diags.HasError() {
		diags.Append(state.Set(ctx, &m)...)
		if verify && (!requested.Layout.Equal(m.Layout) || !requested.Contents.Equal(m.Contents)) {
			diags.AddError("Mashup differs after saving", "Check the layout and plugin setting IDs in TRMNL before retrying.")
		}
	}
}

func (r *mashupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state mashupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	contents := plan.validate(false, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.DeviceID.Equal(state.DeviceID) || !plan.Layout.Equal(state.Layout) || removesMashupPosition(state.Contents, plan.Contents) {
		resp.Diagnostics.AddError("Mashup replacement required", "Re-plan to change the device, change the layout or remove a position.")
		return
	}
	if strings.TrimSpace(state.Version.ValueString()) == "" {
		resp.Diagnostics.AddError("Missing mashup version", "Refresh the mashup before updating it.")
		return
	}
	found, err := r.playlistItem(ctx, state)
	if err != nil {
		resp.Diagnostics.AddError("Unable to verify mashup playlist item", err.Error())
		return
	}
	if found == 0 {
		resp.Diagnostics.AddError("Missing mashup playlist item", "Refresh the device playlist and re-plan.")
		return
	}

	// Use the version Terraform planned against, even if a newer one exists.
	body := map[string]any{"contents": contents, "version": state.Version.ValueString()}
	var details mashupDetails
	if err := r.client.do(ctx, "PATCH", fmt.Sprintf("/mashups/%d", state.ID.ValueInt64()), body, &details); err != nil {
		resp.Diagnostics.AddError("Unable to update mashup", err.Error())
		return
	}
	state.Contents = plan.Contents
	state.save(ctx, details, &resp.State, &resp.Diagnostics, true)
}

func (r *mashupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	device, mashup, ok := strings.Cut(req.ID, "/")
	deviceID, deviceErr := strconv.ParseInt(device, 10, 64)
	mashupID, mashupErr := strconv.ParseInt(mashup, 10, 64)
	if !ok || deviceErr != nil || mashupErr != nil || deviceID <= 0 || mashupID <= 0 {
		resp.Diagnostics.AddError("Invalid mashup import ID", "Use device_id/mashup_id with two positive integers.")
		return
	}
	model := mashupModel{
		DeviceID: types.Int64Value(deviceID), ID: types.Int64Value(mashupID),
		Contents: types.MapNull(types.Int64Type),
	}
	id, err := r.findPlaylistItem(ctx, deviceID, mashupID, 0)
	if err != nil {
		resp.Diagnostics.AddError("Unable to import mashup", err.Error())
		return
	}
	if id == 0 {
		resp.Diagnostics.AddError("Mashup missing from device playlist", "Check the device and mashup IDs and account access.")
		return
	}
	model.PlaylistItemID = types.Int64Value(id)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

// Only import may discover a new playlist item ID. Never adopt another entry
// during refresh or destroy, even if it references the same mashup.
func (r *mashupResource) playlistItem(ctx context.Context, m mashupModel) (int64, error) {
	device, mashup, expected := m.DeviceID.ValueInt64(), m.ID.ValueInt64(), m.PlaylistItemID.ValueInt64()
	if device <= 0 || mashup <= 0 || expected <= 0 {
		return 0, errors.New("invalid device, mashup or playlist item ID")
	}
	return r.findPlaylistItem(ctx, device, mashup, expected)
}

func (r *mashupResource) findPlaylistItem(ctx context.Context, device, mashup, expected int64) (int64, error) {
	items, err := listPlacements[mashupPlaylistItem](ctx, r.client, device)
	if err != nil {
		return 0, err
	}
	var found int64
	for _, item := range items {
		if (expected != 0 && item.ID != expected) || (expected == 0 && item.MashupID != mashup) {
			continue
		}
		if item.ID <= 0 || item.DeviceID != device || item.MashupID != mashup || item.Mirror || found != 0 {
			return 0, errors.New("the playlist entry is ambiguous, mirrored or does not match the device and mashup IDs")
		}
		found = item.ID
	}
	return found, nil
}

func (r *mashupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state mashupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, err := r.playlistItem(ctx, state)
	if err != nil {
		resp.Diagnostics.AddError("Unable to verify mashup playlist item", err.Error())
		return
	}
	if id == 0 {
		return
	}
	var result struct {
		Success bool `json:"success"`
	}
	err = r.client.do(ctx, "DELETE", fmt.Sprintf("/playlists/items/%d", id), nil, &result)
	if errors.Is(err, errNotFound) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to remove mashup playlist item", err.Error())
	} else if !result.Success {
		resp.Diagnostics.AddError("Unable to remove mashup playlist item", "TRMNL did not confirm removal.")
	}
}
