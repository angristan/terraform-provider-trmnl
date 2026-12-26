package provider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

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
	_ resource.ResourceWithConfigure      = (*playlistResource)(nil)
	_ resource.ResourceWithImportState    = (*playlistResource)(nil)
	_ resource.ResourceWithValidateConfig = (*playlistResource)(nil)
)

type playlistResource struct{ resourceBase }

type playlistResourceModel struct {
	DeviceID int64                  `tfsdk:"device_id"`
	Items    []playlistResourceItem `tfsdk:"items"`
}

type playlistResourceItem struct {
	ID       int64       `tfsdk:"id"`
	Visible  bool        `tfsdk:"visible"`
	Duration types.Int64 `tfsdk:"duration"`
}

func newPlaylistResource() resource.Resource { return &playlistResource{} }

func (r *playlistResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_playlist"
}

func (r *playlistResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages the order, visibility and duration of all existing playlist items on one device. Destroy leaves the playlist intact.",
		Attributes: map[string]schema.Attribute{
			"device_id": schema.Int64Attribute{
				Required:      true,
				Description:   "Numeric device ID. Changing this replaces the resource.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"items": schema.ListNestedAttribute{
				Required:    true,
				Description: "Every playlist item, including hidden items, in playback order.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id": schema.Int64Attribute{
						Required:    true,
						Description: "Unique numeric ID of an existing playlist item on this device.",
					},
					"visible": schema.BoolAttribute{
						Required:    true,
						Description: "Whether the device shows this item.",
					},
					"duration": schema.Int64Attribute{
						Optional:    true,
						Description: "Display duration in seconds. Omit or set to null to use the device refresh rate.",
					},
				}},
			},
		},
	}
}

func (r *playlistResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importID(ctx, req, resp, "device_id")
}

func (r *playlistResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	// Expressions can still be unknown here. Apply always validates the resolved plan.
	if !req.Config.Raw.IsFullyKnown() {
		return
	}
	var config playlistResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if !resp.Diagnostics.HasError() {
		config.validate(&resp.Diagnostics)
	}
}

func (m playlistResourceModel) validate(diags *diag.Diagnostics) {
	if m.DeviceID <= 0 {
		diags.AddAttributeError(path.Root("device_id"), "Invalid device ID", "Use a positive numeric device ID.")
	}
	if m.Items == nil {
		diags.AddAttributeError(path.Root("items"), "Missing playlist items", "List every item on the device, including hidden items.")
	}
	seen := make(map[int64]bool, len(m.Items))
	for i, item := range m.Items {
		p := path.Root("items").AtListIndex(i)
		if item.ID <= 0 {
			diags.AddAttributeError(p.AtName("id"), "Invalid playlist item ID", "Use a positive numeric playlist item ID.")
		} else if seen[item.ID] {
			diags.AddAttributeError(p.AtName("id"), "Duplicate playlist item ID", fmt.Sprintf("Include playlist item %d only once.", item.ID))
		}
		seen[item.ID] = true
		if item.Duration.ValueInt64() < 0 {
			diags.AddAttributeError(p.AtName("duration"), "Invalid duration", "Duration cannot be negative.")
		}
	}
}

func (r *playlistResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var deviceID int64
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("device_id"), &deviceID)...)
	if resp.Diagnostics.HasError() {
		return
	}
	items, err := r.loadItems(ctx, deviceID)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read playlist", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, playlistResourceModel{DeviceID: deviceID, Items: items})...)
}

type playlistRow struct {
	PluginSettingID *int64 `json:"plugin_setting_id"`
	MashupID        *int64 `json:"mashup_id"`
	ID              int64  `json:"id"`
	DeviceID        *int64 `json:"device_id"`
	RowOrder        int64  `json:"row_order"`
	Visible         *bool  `json:"visible"`
	Duration        *int64 `json:"duration"`
}

// A device outside the account can return an empty list. Confirm access
// before treating an empty result as evidence that placements are gone.
func listPlacements[T any](ctx context.Context, c *client, deviceID int64) ([]T, error) {
	if deviceID <= 0 {
		return nil, errors.New("device_id must be positive")
	}
	var rows []T
	device := fmt.Sprintf("/devices/%d", deviceID)
	if err := c.do(ctx, "GET", device+"/playlist_items", nil, &rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		var result struct {
			ID int64 `json:"id"`
		}
		if err := c.do(ctx, "GET", device, nil, &result); err != nil {
			return nil, fmt.Errorf("cannot confirm access to device %d: %s", deviceID, err)
		}
		if result.ID != deviceID {
			return nil, fmt.Errorf("TRMNL returned a missing or unexpected ID for device %d", deviceID)
		}
	}
	return rows, nil
}

func (c *client) playlistRows(ctx context.Context, deviceID int64) ([]playlistRow, error) {
	rows, err := listPlacements[playlistRow](ctx, c, deviceID)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(rows, func(a, b playlistRow) int { return cmp.Compare(a.RowOrder, b.RowOrder) })

	seen := make(map[int64]bool, len(rows))
	for _, row := range rows {
		if row.ID <= 0 || seen[row.ID] || row.Visible == nil || (row.DeviceID != nil && *row.DeviceID != deviceID) {
			return nil, fmt.Errorf("TRMNL returned an invalid or duplicate playlist item (ID %d) for device %d", row.ID, deviceID)
		}
		seen[row.ID] = true
	}
	return rows, nil
}

func (r *playlistResource) loadItems(ctx context.Context, deviceID int64) ([]playlistResourceItem, error) {
	rows, err := r.client.playlistRows(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	items := make([]playlistResourceItem, len(rows))
	for i, row := range rows {
		items[i] = playlistResourceItem{ID: row.ID, Visible: *row.Visible, Duration: types.Int64PointerValue(row.Duration)}
	}
	return items, nil
}

func (r *playlistResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *playlistResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *playlistResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics) {
	if !plan.Raw.IsFullyKnown() {
		diags.AddError("Incomplete playlist plan", "All playlist values must be known before applying changes.")
		return
	}
	var desired playlistResourceModel
	diags.Append(plan.Get(ctx, &desired)...)
	if diags.HasError() {
		return
	}
	desired.validate(diags)
	if diags.HasError() {
		return
	}
	if err := r.reconcile(ctx, desired); err != nil {
		diags.AddError("Unable to apply playlist", err.Error())
		return
	}
	diags.Append(state.Set(ctx, desired)...)
}

func (r *playlistResource) reconcile(ctx context.Context, desired playlistResourceModel) error {
	current, err := r.loadItems(ctx, desired.DeviceID)
	if err != nil {
		return err
	}
	if slices.Equal(current, desired.Items) {
		return nil
	}

	// Both lists have unique IDs. Check the entire inventory before the first write.
	byID := make(map[int64]playlistResourceItem, len(current))
	currentIDs := make([]int64, len(current))
	for i, item := range current {
		byID[item.ID] = item
		currentIDs[i] = item.ID
	}
	ids := make([]int64, len(desired.Items))
	match := len(current) == len(desired.Items)
	for i, item := range desired.Items {
		ids[i] = item.ID
		if _, ok := byID[item.ID]; !ok {
			match = false
		}
	}
	if !match {
		return fmt.Errorf("device %d has playlist item IDs %v; configuration lists %v. Include every existing item exactly once, including hidden items. No changes were made", desired.DeviceID, currentIDs, ids)
	}

	if !slices.Equal(currentIDs, ids) {
		endpoint := fmt.Sprintf("/devices/%d/playlist_items/order", desired.DeviceID)
		if err := r.client.do(ctx, "PUT", endpoint, map[string]any{"playlist_item_ids": ids}, nil); err != nil {
			return fmt.Errorf("reordering playlist: %w", err)
		}
	}
	for _, item := range desired.Items {
		old := byID[item.ID]
		patch := map[string]any{}
		if item.Visible != old.Visible {
			patch["visible"] = item.Visible
		}
		if !item.Duration.Equal(old.Duration) {
			patch["duration"] = item.Duration.ValueInt64Pointer()
		}
		if len(patch) > 0 {
			endpoint := fmt.Sprintf("/playlists/items/%d", item.ID)
			if err := r.client.do(ctx, "PATCH", endpoint, patch, nil); err != nil {
				return fmt.Errorf("updating playlist item %d: %w", item.ID, err)
			}
		}
	}

	actual, err := r.loadItems(ctx, desired.DeviceID)
	if err != nil {
		return fmt.Errorf("verifying playlist: %w", err)
	}
	if !slices.Equal(actual, desired.Items) {
		return fmt.Errorf("device %d playlist differs from the plan after applying changes. Refresh the playlist and check for concurrent edits", desired.DeviceID)
	}
	return nil
}

// Terraform removes the resource from state after a successful Delete.
func (r *playlistResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}
