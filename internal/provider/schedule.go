package provider

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type scheduleResource struct{ resourceBase }

type scheduleModel struct {
	ItemID    int64        `tfsdk:"item_id" json:"-"`
	Windows   []weekWindow `tfsdk:"week_schedules" json:"week_schedules"`
	Important *bool        `tfsdk:"important" json:"important"`
}

type weekWindow struct {
	Days  []int64 `tfsdk:"week_days" json:"week_days"`
	Start string  `tfsdk:"start_time" json:"start_time"`
	End   string  `tfsdk:"end_time" json:"end_time"`
}

func newScheduleResource() resource.Resource { return &scheduleResource{} }

func (*scheduleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_playlist_item_schedule"
}

func (*scheduleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Weekly display windows for one existing playlist item. Destroy leaves the schedule in place.",
		Attributes: map[string]schema.Attribute{
			"item_id": schema.Int64Attribute{
				Required: true, Description: "Playlist item ID. Changing the ID replaces the resource.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"week_schedules": schema.SetNestedAttribute{
				Required: true, Description: "Display windows in the account time zone. An empty set allows display at all times.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"week_days":  schema.SetAttribute{Required: true, ElementType: types.Int64Type, Description: "Days from Sunday (0) to Saturday (6)."},
					"start_time": schema.StringAttribute{Required: true, Description: "Start time in HH:MM format."},
					"end_time":   schema.StringAttribute{Required: true, Description: "End time in HH:MM format."},
				}},
			},
			"important": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				Description: "While active, only important items can display. Requires at least one window.",
			},
		},
	}
}

// Both collections are sets. TRMNL may return days or windows in a different order.
func (m *scheduleModel) normalizeWindows() error {
	if m.Windows == nil {
		return errors.New("provide a set of week_schedules")
	}
	if len(m.Windows) == 0 && m.Important != nil && *m.Important {
		return errors.New("important requires at least one weekly window")
	}
	for _, w := range m.Windows {
		slices.Sort(w.Days)
		if len(w.Days) == 0 || w.Days[0] < 0 || w.Days[len(w.Days)-1] > 6 {
			return errors.New("each window needs week_days from 0 (Sunday) to 6 (Saturday)")
		}
		for i := 1; i < len(w.Days); i++ {
			if w.Days[i] == w.Days[i-1] {
				return errors.New("duplicate day in schedule")
			}
		}
		for _, clock := range []string{w.Start, w.End} {
			if _, err := time.Parse("15:04", clock); err != nil || len(clock) != 5 {
				return errors.New("use HH:MM times from 00:00 to 23:59")
			}
		}
	}
	slices.SortFunc(m.Windows, func(a, b weekWindow) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(a.End, b.End), slices.Compare(a.Days, b.Days))
	})
	return nil
}

func (*scheduleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	// An item reference is often unknown until apply. Check static windows anyway.
	var cfg struct {
		ItemID    types.Int64 `tfsdk:"item_id"`
		Windows   types.Set   `tfsdk:"week_schedules"`
		Important types.Bool  `tfsdk:"important"`
	}
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !cfg.ItemID.IsUnknown() && cfg.ItemID.ValueInt64() <= 0 {
		resp.Diagnostics.AddAttributeError(path.Root("item_id"), "Invalid item ID", "Use a positive playlist item ID.")
	}
	raw, err := cfg.Windows.ToTerraformValue(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot decode schedule", err.Error())
		return
	}
	if !raw.IsFullyKnown() {
		return
	}
	var m scheduleModel
	resp.Diagnostics.Append(cfg.Windows.ElementsAs(ctx, &m.Windows, false)...)
	m.Important = cfg.Important.ValueBoolPointer()
	if !resp.Diagnostics.HasError() {
		if err := m.normalizeWindows(); err != nil {
			resp.Diagnostics.AddError("Invalid playlist item schedule", err.Error())
		}
	}
}

func (*scheduleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importID(ctx, req, resp, "item_id")
}

func (r *scheduleResource) request(ctx context.Context, method string, id int64, body any) (scheduleModel, error) {
	var data struct {
		scheduleModel
		DateRange    json.RawMessage `json:"date_range"`
		AlwaysActive *bool           `json:"always_active"`
	}
	data.ItemID = id
	url := fmt.Sprintf("/playlists/items/%d/schedule", id)
	if err := r.client.do(ctx, method, url, body, &data); err != nil {
		return scheduleModel{}, err
	}
	if len(data.DateRange) == 0 || data.Important == nil || data.AlwaysActive == nil {
		return scheduleModel{}, errors.New("incomplete schedule response")
	}
	if string(data.DateRange) != "null" {
		return scheduleModel{}, errors.New("this item has a date range; managing weekly windows would replace it")
	}
	if *data.AlwaysActive != (len(data.Windows) == 0) {
		return scheduleModel{}, errors.New("inconsistent schedule response")
	}
	if err := data.normalizeWindows(); err != nil {
		return scheduleModel{}, err
	}
	return data.scheduleModel, nil
}

func (r *scheduleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var id int64
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("item_id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.request(ctx, "GET", id, nil)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read playlist item schedule", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, current)...)
}

func (r *scheduleResource) apply(ctx context.Context, plan tfsdk.Plan, prior *scheduleModel, state *tfsdk.State, diags *diag.Diagnostics) {
	var want scheduleModel
	diags.Append(plan.Get(ctx, &want)...)
	if diags.HasError() {
		return
	}
	if want.ItemID <= 0 || want.Important == nil {
		diags.AddError("Invalid playlist item schedule", "Expected a positive item ID and a resolved priority.")
		return
	}
	if err := want.normalizeWindows(); err != nil {
		diags.AddError("Invalid playlist item schedule", err.Error())
		return
	}
	current, err := r.request(ctx, "GET", want.ItemID, nil)
	if err != nil {
		diags.AddError("Cannot read playlist item schedule", err.Error())
		return
	}
	if !reflect.DeepEqual(current, want) {
		if prior == nil && len(current.Windows) > 0 {
			diags.AddError("Existing playlist item schedule", "Import the item’s schedule before replacing its windows.")
			return
		}
		if prior != nil && !reflect.DeepEqual(*prior, current) {
			diags.AddError("Playlist item schedule changed", "Refresh the plan before replacing the schedule.")
			return
		}
		saved, err := r.request(ctx, "PUT", want.ItemID, want)
		if err != nil {
			diags.AddError("Cannot save playlist item schedule", err.Error())
			return
		}
		if !reflect.DeepEqual(saved, want) {
			diags.AddError("Playlist item schedule differs after saving", "Check the saved windows in TRMNL before retrying.")
			return
		}
	}
	diags.Append(state.Set(ctx, want)...)
}

func (r *scheduleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, nil, &resp.State, &resp.Diagnostics)
}

func (r *scheduleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior scheduleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := prior.normalizeWindows(); err != nil {
		resp.Diagnostics.AddError("Invalid previous playlist item schedule", err.Error())
		return
	}
	r.apply(ctx, req.Plan, &prior, &resp.State, &resp.Diagnostics)
}

// Leave the schedule intact when Terraform stops managing it.
func (*scheduleResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}
