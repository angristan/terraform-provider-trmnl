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
	ItemID    int64              `tfsdk:"item_id" json:"-"`
	Windows   []weekWindow       `tfsdk:"week_schedules" json:"week_schedules"`
	DateRange *scheduleDateRange `tfsdk:"date_range" json:"-"`
	Important *bool              `tfsdk:"important" json:"important"`
}

type scheduleDateRange struct {
	StartOn       *string `tfsdk:"start_on" json:"start_on"`
	EndOn         *string `tfsdk:"end_on" json:"end_on"`
	RepeatsYearly *bool   `tfsdk:"repeats_yearly" json:"repeats_yearly"`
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
		Description: "Weekly display windows and dates for one existing playlist item. Destroy leaves the schedule in place.",
		Attributes: map[string]schema.Attribute{
			"item_id": schema.Int64Attribute{
				Required: true, Description: "Playlist item ID. Changing the ID replaces the resource.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"week_schedules": schema.SetNestedAttribute{
				Required: true, Description: "Display windows in the account time zone. An empty set allows display all day on eligible dates.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"week_days":  schema.SetAttribute{Required: true, ElementType: types.Int64Type, Description: "Days from Sunday (0) to Saturday (6)."},
					"start_time": schema.StringAttribute{Required: true, Description: "Start time in HH:MM format."},
					"end_time":   schema.StringAttribute{Required: true, Description: "End time in HH:MM format."},
				}},
			},
			"date_range": schema.SingleNestedAttribute{
				Optional: true, Description: "Limit display to an inclusive date range. Provide at least one date.",
				Attributes: map[string]schema.Attribute{
					"start_on": schema.StringAttribute{Optional: true, Description: "First eligible day, YYYY-MM-DD. Omit for no start date."},
					"end_on":   schema.StringAttribute{Optional: true, Description: "Last eligible day, YYYY-MM-DD. Omit for no end date."},
					"repeats_yearly": schema.BoolAttribute{
						Optional: true, Computed: true, Default: booldefault.StaticBool(false),
						Description: "Repeat each year using both dates' months and days. The range can cross New Year.",
					},
				},
			},
			"important": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				Description: "While active, only important items can display. Requires a weekly window or a date range.",
			},
		},
	}
}

func (d *scheduleDateRange) normalize() error {
	if d.StartOn == nil && d.EndOn == nil {
		return errors.New("date_range needs start_on or end_on")
	}
	for _, date := range []*string{d.StartOn, d.EndOn} {
		if date != nil {
			if _, err := time.Parse(time.DateOnly, *date); err != nil {
				return errors.New("use valid YYYY-MM-DD calendar dates for start_on and end_on")
			}
		}
	}
	if d.RepeatsYearly == nil {
		d.RepeatsYearly = new(false)
	}
	if *d.RepeatsYearly {
		if d.StartOn == nil || d.EndOn == nil {
			return errors.New("repeats_yearly requires both start_on and end_on")
		}
	} else if d.StartOn != nil && d.EndOn != nil && *d.StartOn > *d.EndOn {
		return errors.New("start_on must be on or before end_on unless repeats_yearly is true")
	}
	return nil
}

func (m scheduleModel) alwaysActive() bool {
	return len(m.Windows) == 0 && m.DateRange == nil
}

func (m *scheduleModel) normalize() error {
	if m.Windows == nil {
		return errors.New("provide a set of week_schedules")
	}
	if m.DateRange != nil {
		if err := m.DateRange.normalize(); err != nil {
			return err
		}
	}
	if m.alwaysActive() && m.Important != nil && *m.Important {
		return errors.New("important requires a weekly window or a date range")
	}
	// Both collections are sets. TRMNL may return days or windows in a different order.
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
	// An item reference is often unknown until apply. Check static windows and dates anyway.
	var cfg struct {
		ItemID    types.Int64  `tfsdk:"item_id"`
		Windows   types.Set    `tfsdk:"week_schedules"`
		DateRange types.Object `tfsdk:"date_range"`
		Important types.Bool   `tfsdk:"important"`
	}
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !cfg.ItemID.IsUnknown() && cfg.ItemID.ValueInt64() <= 0 {
		resp.Diagnostics.AddAttributeError(path.Root("item_id"), "Invalid item ID", "Use a positive playlist item ID.")
	}
	windows, err := cfg.Windows.ToTerraformValue(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot decode schedule", err.Error())
		return
	}
	dates, err := cfg.DateRange.ToTerraformValue(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot decode date range", err.Error())
		return
	}
	// Validate the known parts independently. Priority depends on both constraints.
	m := scheduleModel{Windows: []weekWindow{}}
	if windows.IsFullyKnown() {
		resp.Diagnostics.Append(cfg.Windows.ElementsAs(ctx, &m.Windows, false)...)
	}
	if dates.IsFullyKnown() {
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("date_range"), &m.DateRange)...)
	}
	if windows.IsFullyKnown() && dates.IsFullyKnown() {
		m.Important = cfg.Important.ValueBoolPointer()
	}
	if !resp.Diagnostics.HasError() {
		if err := m.normalize(); err != nil {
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
		RawDates     json.RawMessage `json:"date_range"`
		AlwaysActive *bool           `json:"always_active"`
	}
	data.ItemID = id
	url := fmt.Sprintf("/playlists/items/%d/schedule", id)
	if err := r.client.do(ctx, method, url, body, &data); err != nil {
		return scheduleModel{}, err
	}
	if len(data.RawDates) == 0 || data.Important == nil || data.AlwaysActive == nil {
		return scheduleModel{}, errors.New("incomplete schedule response")
	}
	if json.Unmarshal(data.RawDates, &data.DateRange) != nil {
		return scheduleModel{}, errors.New("invalid schedule date range")
	}
	if *data.AlwaysActive != data.alwaysActive() {
		return scheduleModel{}, errors.New("inconsistent schedule response")
	}
	if err := data.normalize(); err != nil {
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
	if err := want.normalize(); err != nil {
		diags.AddError("Invalid playlist item schedule", err.Error())
		return
	}
	current, err := r.request(ctx, "GET", want.ItemID, nil)
	if err != nil {
		diags.AddError("Cannot read playlist item schedule", err.Error())
		return
	}
	if !reflect.DeepEqual(current, want) {
		if prior == nil && !current.alwaysActive() {
			diags.AddError("Existing playlist item schedule", "Import the item’s schedule before replacing its windows or dates.")
			return
		}
		if prior != nil && !reflect.DeepEqual(*prior, current) {
			diags.AddError("Playlist item schedule changed", "Refresh the plan before replacing the schedule.")
			return
		}
		body := map[string]any{"week_schedules": want.Windows, "important": want.Important}
		// Send null only when clearing existing dates. Keep weekly-only requests unchanged.
		if current.DateRange != nil || want.DateRange != nil {
			body["date_range"] = want.DateRange
		}
		saved, err := r.request(ctx, "PUT", want.ItemID, body)
		if err != nil {
			diags.AddError("Cannot save playlist item schedule", err.Error())
			return
		}
		if !reflect.DeepEqual(saved, want) {
			diags.AddError("Playlist item schedule differs after saving", "Check the saved windows and dates in TRMNL before retrying.")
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
	if err := prior.normalize(); err != nil {
		resp.Diagnostics.AddError("Invalid previous playlist item schedule", err.Error())
		return
	}
	r.apply(ctx, req.Plan, &prior, &resp.State, &resp.Diagnostics)
}

// Leave the schedule intact when Terraform stops managing it.
func (*scheduleResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}
