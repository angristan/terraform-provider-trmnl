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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.ResourceWithConfigure      = (*playlistItemResource)(nil)
	_ resource.ResourceWithImportState    = (*playlistItemResource)(nil)
	_ resource.ResourceWithValidateConfig = (*playlistItemResource)(nil)
)

type playlistItemResource struct{ resourceBase }

type membershipModel struct {
	ID              types.Int64 `tfsdk:"id"`
	DeviceID        types.Int64 `tfsdk:"device_id"`
	PluginSettingID types.Int64 `tfsdk:"plugin_setting_id"`
}

type membershipRecord struct {
	ID              int64  `json:"id"`
	DeviceID        int64  `json:"device_id"`
	PluginSettingID int64  `json:"plugin_setting_id"`
	Mirror          bool   `json:"mirror"`
	MashupID        *int64 `json:"mashup_id"`
	PluginSetting   *struct {
		ID int64 `json:"id"`
	} `json:"plugin_setting"`
}

func newPlaylistItemResource() resource.Resource { return &playlistItemResource{} }

func (*playlistItemResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_playlist_item"
}

func (*playlistItemResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Places one plugin setting in a device playlist. Destroy removes this placement and leaves the plugin setting intact.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Computed:    true,
				Description: "Playlist item ID assigned by TRMNL. Replacement creates a new item.",
			},
			"device_id": schema.Int64Attribute{
				Required:      true,
				Description:   "Positive device ID. Changing it replaces the placement.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"plugin_setting_id": schema.Int64Attribute{
				Required:      true,
				Description:   "Positive ID of the plugin setting to display. Changing it replaces the placement.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
		},
	}
}

func (m membershipModel) validate(allowUnknown bool, diags *diag.Diagnostics) {
	if !(allowUnknown && m.DeviceID.IsUnknown()) && m.DeviceID.ValueInt64() <= 0 {
		diags.AddAttributeError(path.Root("device_id"), "Invalid device ID", "Use a positive device ID.")
	}
	if !(allowUnknown && m.PluginSettingID.IsUnknown()) && m.PluginSettingID.ValueInt64() <= 0 {
		diags.AddAttributeError(path.Root("plugin_setting_id"), "Invalid plugin setting ID", "Use a positive plugin setting ID.")
	}
}

func (*playlistItemResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config membershipModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if !resp.Diagnostics.HasError() {
		config.validate(true, &resp.Diagnostics)
	}
}

func (item membershipRecord) validate(deviceID int64) error {
	switch {
	case item.ID <= 0 || item.DeviceID != deviceID:
		return errors.New("missing playlist item ID or unexpected device ID")
	case item.Mirror || item.MashupID != nil:
		return errors.New("mirrors and mashups cannot be managed as plugin placements")
	case item.PluginSettingID <= 0 || (item.PluginSetting != nil && item.PluginSetting.ID != item.PluginSettingID):
		return errors.New("missing or inconsistent plugin setting ID")
	}
	return nil
}

func (r *playlistItemResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan membershipModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.validate(false, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	var item membershipRecord
	endpoint := fmt.Sprintf("/devices/%d/playlist_items", plan.DeviceID.ValueInt64())
	body := map[string]int64{"plugin_setting_id": plan.PluginSettingID.ValueInt64()}
	if err := r.client.do(ctx, "POST", endpoint, body, &item); err != nil {
		resp.Diagnostics.AddError("Unable to create playlist item", err.Error()+". Check the device playlist before retrying.")
		return
	}
	if err := item.validate(plan.DeviceID.ValueInt64()); err != nil {
		resp.Diagnostics.AddError("Invalid playlist item returned by TRMNL", err.Error()+". Check the device playlist before retrying.")
		return
	}
	if item.PluginSettingID != plan.PluginSettingID.ValueInt64() {
		resp.Diagnostics.AddError("Unexpected plugin setting", "TRMNL returned a different plugin setting ID. Check the device playlist before retrying.")
		return
	}
	plan.ID = types.Int64Value(item.ID)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// Multiple items can display the same plugin setting. Only the exact item ID
// identifies this placement. Return zero when that item has disappeared.
func (r *playlistItemResource) find(ctx context.Context, deviceID, itemID int64) (int64, error) {
	items, err := listPlacements[membershipRecord](ctx, r.client, deviceID)
	if err != nil {
		return 0, err
	}
	var settingID int64
	for _, item := range items {
		if item.ID != itemID {
			continue
		}
		if settingID != 0 {
			return 0, fmt.Errorf("playlist item ID %d appears more than once on device %d", itemID, deviceID)
		}
		if err := item.validate(deviceID); err != nil {
			return 0, err
		}
		settingID = item.PluginSettingID
	}
	return settingID, nil
}

// Only import may discover the plugin setting. Refresh and destroy must verify
// the saved setting before trusting a device-scoped list for an account-wide DELETE.
func (r *playlistItemResource) verify(ctx context.Context, state tfsdk.State, diags *diag.Diagnostics) int64 {
	var m membershipModel
	diags.Append(state.Get(ctx, &m)...)
	if diags.HasError() {
		return 0
	}
	m.validate(false, diags)
	if m.ID.ValueInt64() <= 0 {
		diags.AddError("Invalid playlist item ID", "The saved playlist item ID must be positive.")
	}
	if diags.HasError() {
		return 0
	}
	settingID, err := r.find(ctx, m.DeviceID.ValueInt64(), m.ID.ValueInt64())
	if err != nil {
		diags.AddError("Unable to verify playlist item", err.Error())
		return 0
	}
	if settingID == 0 {
		return 0
	}
	if settingID != m.PluginSettingID.ValueInt64() {
		diags.AddError("Playlist item mismatch", "The playlist item now references a different plugin setting. Check the device playlist and Terraform state.")
		return 0
	}
	return m.ID.ValueInt64()
}

func (r *playlistItemResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	id := r.verify(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if id == 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.State = req.State
}

func (*playlistItemResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Unexpected playlist item update", "Changing either the device or the plugin setting requires replacement.")
}

func (r *playlistItemResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	id := r.verify(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() || id == 0 {
		return
	}
	var result struct {
		Success bool `json:"success"`
	}
	err := r.client.do(ctx, "DELETE", fmt.Sprintf("/playlists/items/%d", id), nil, &result)
	if errors.Is(err, errNotFound) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to remove playlist item", err.Error())
	} else if !result.Success {
		resp.Diagnostics.AddError("Unable to remove playlist item", "TRMNL did not confirm removal.")
	}
}

func (r *playlistItemResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	device, item, ok := strings.Cut(req.ID, "/")
	deviceID, deviceErr := strconv.ParseInt(device, 10, 64)
	itemID, itemErr := strconv.ParseInt(item, 10, 64)
	if !ok || deviceErr != nil || itemErr != nil || deviceID <= 0 || itemID <= 0 {
		resp.Diagnostics.AddError("Invalid playlist item import ID", "Use device_id/item_id with two positive integers.")
		return
	}
	settingID, err := r.find(ctx, deviceID, itemID)
	if err != nil {
		resp.Diagnostics.AddError("Unable to import playlist item", err.Error())
		return
	}
	if settingID == 0 {
		resp.Diagnostics.AddError("Playlist item missing from device", "Check the device ID, playlist item ID and account access.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, membershipModel{
		ID:              types.Int64Value(itemID),
		DeviceID:        types.Int64Value(deviceID),
		PluginSettingID: types.Int64Value(settingID),
	})...)
}
