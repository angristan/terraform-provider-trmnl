package provider

import (
	"context"
	"errors"
	"fmt"
	"math"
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
	_ resource.ResourceWithConfigure      = (*deviceResource)(nil)
	_ resource.ResourceWithImportState    = (*deviceResource)(nil)
	_ resource.ResourceWithValidateConfig = (*deviceResource)(nil)
)

type deviceResource struct {
	resourceBase
}

func newDeviceResource() resource.Resource {
	return &deviceResource{}
}

func (r *deviceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_device"
}

func (r *deviceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	toggle := func(description string) schema.BoolAttribute {
		return schema.BoolAttribute{Optional: true, Computed: true, Description: description}
	}
	resp.Schema = schema.Schema{
		Description: "Manages settings on an existing TRMNL device. Destroying the resource leaves the device and its settings intact.",
		Attributes: map[string]schema.Attribute{
			"device_id": schema.Int64Attribute{
				Required:      true,
				Description:   "Positive numeric ID of an existing device. Changing it selects another device.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"model":                            schema.StringAttribute{Computed: true, Description: "Model key reported by TRMNL."},
			"name":                             schema.StringAttribute{Optional: true, Computed: true, Description: "Device name."},
			"refresh_interval":                 schema.Int64Attribute{Optional: true, Computed: true, Description: "Seconds between check-ins (300 to 86400)."},
			"sleep_mode_enabled":               toggle("Enable the daily sleep schedule."),
			"sleep_screen_enabled":             toggle("Display the sleep screen during sleep."),
			"sleep_start_time":                 schema.Int64Attribute{Optional: true, Computed: true, Description: "Start of sleep in minutes after midnight (0 to 1439)."},
			"sleep_end_time":                   schema.Int64Attribute{Optional: true, Computed: true, Description: "End of sleep in minutes after midnight (0 to 1439)."},
			"low_battery_notification_enabled": toggle("Send low battery notifications."),
			"offline_notification_enabled":     toggle("Send email when the device stops checking in."),
			"ota_enabled":                      toggle("Allow over-the-air firmware updates."),
			"auto_advance":                     toggle("Advance the playlist automatically. Available only on supported devices (beta)."),
		},
	}
}

func (r *deviceResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	validateDeviceConfig(ctx, req.Config, &resp.Diagnostics)
}

func validateDeviceConfig(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) {
	check := func(name string, min, max int64) {
		p := path.Root(name)
		var value types.Int64
		diags.Append(config.GetAttribute(ctx, p, &value)...)
		if value.IsNull() || value.IsUnknown() {
			return
		}
		if value.ValueInt64() < min || value.ValueInt64() > max {
			diags.AddAttributeError(p, "Invalid device setting", fmt.Sprintf("%s must be between %d and %d, inclusive.", name, min, max))
		}
	}
	check("device_id", 1, math.MaxInt64)
	check("refresh_interval", 300, 86400)
	check("sleep_start_time", 0, 1439)
	check("sleep_end_time", 0, 1439)
}

// Keep missing values distinct from false and midnight. Only fields in this
// allowlist enter Terraform state; the API can also return pairing credentials.
type deviceState struct {
	DeviceID                      int64   `tfsdk:"device_id" json:"id"`
	Model                         *string `tfsdk:"model" json:"model"`
	Name                          *string `tfsdk:"name" json:"name"`
	RefreshInterval               *int64  `tfsdk:"refresh_interval" json:"refresh_interval"`
	SleepModeEnabled              *bool   `tfsdk:"sleep_mode_enabled" json:"sleep_mode_enabled"`
	SleepScreenEnabled            *bool   `tfsdk:"sleep_screen_enabled" json:"sleep_screen_enabled"`
	SleepStartTime                *int64  `tfsdk:"sleep_start_time" json:"sleep_start_time"`
	SleepEndTime                  *int64  `tfsdk:"sleep_end_time" json:"sleep_end_time"`
	LowBatteryNotificationEnabled *bool   `tfsdk:"low_battery_notification_enabled" json:"low_battery_notification_enabled"`
	OfflineNotificationEnabled    *bool   `tfsdk:"offline_notification_enabled" json:"offline_notification_enabled"`
	OTAEnabled                    *bool   `tfsdk:"ota_enabled" json:"ota_enabled"`
	AutoAdvance                   *bool   `tfsdk:"auto_advance" json:"auto_advance"`
}

type deviceResponse struct {
	deviceState
	Management struct {
		WritableFields []string `json:"writable_fields"`
	} `json:"management"`
}

func (r *deviceResource) request(ctx context.Context, method string, id int64, body any) (deviceResponse, error) {
	var result deviceResponse
	if id <= 0 {
		return result, errors.New("device_id must be positive")
	}
	if err := r.client.do(ctx, method, fmt.Sprintf("/devices/%d", id), body, &result); err != nil {
		return result, err
	}
	if result.DeviceID != id {
		return result, fmt.Errorf("TRMNL returned a missing or unexpected ID for device %d", id)
	}
	return result, nil
}

func deviceChange[T comparable](patch map[string]any, diags *diag.Diagnostics, name string, want, have *T) {
	if want == nil {
		return
	}
	if have == nil {
		diags.AddAttributeError(path.Root(name), "Unavailable device setting", fmt.Sprintf("TRMNL did not return %s for this device. Omit this setting or check device support.", name))
	} else if *want != *have {
		patch[name] = *want
	}
}

func (d deviceResponse) changes(want deviceState, diags *diag.Diagnostics) map[string]any {
	patch := make(map[string]any)
	deviceChange(patch, diags, "name", want.Name, d.Name)
	deviceChange(patch, diags, "refresh_interval", want.RefreshInterval, d.RefreshInterval)
	deviceChange(patch, diags, "sleep_mode_enabled", want.SleepModeEnabled, d.SleepModeEnabled)
	deviceChange(patch, diags, "sleep_screen_enabled", want.SleepScreenEnabled, d.SleepScreenEnabled)
	deviceChange(patch, diags, "sleep_start_time", want.SleepStartTime, d.SleepStartTime)
	deviceChange(patch, diags, "sleep_end_time", want.SleepEndTime, d.SleepEndTime)
	deviceChange(patch, diags, "low_battery_notification_enabled", want.LowBatteryNotificationEnabled, d.LowBatteryNotificationEnabled)
	deviceChange(patch, diags, "offline_notification_enabled", want.OfflineNotificationEnabled, d.OfflineNotificationEnabled)
	deviceChange(patch, diags, "ota_enabled", want.OTAEnabled, d.OTAEnabled)
	deviceChange(patch, diags, "auto_advance", want.AutoAdvance, d.AutoAdvance)
	return patch
}

func (r *deviceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Config, &resp.State, &resp.Diagnostics)
}

func (r *deviceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.apply(ctx, req.Config, &resp.State, &resp.Diagnostics)
}

func (r *deviceResource) apply(ctx context.Context, config tfsdk.Config, state *tfsdk.State, diags *diag.Diagnostics) {
	// Optional+computed attributes in the plan can inherit prior values.
	// Only configuration tells us which settings the user still manages.
	var want deviceState
	validateDeviceConfig(ctx, config, diags)
	diags.Append(config.Get(ctx, &want)...)
	if diags.HasError() {
		return
	}
	current, err := r.request(ctx, "GET", want.DeviceID, nil)
	if err != nil {
		diags.AddError("Unable to read existing TRMNL device", err.Error())
		return
	}
	patch := current.changes(want, diags)
	if _, changing := patch["auto_advance"]; changing && !slices.Contains(current.Management.WritableFields, "auto_advance") {
		diags.AddAttributeError(path.Root("auto_advance"), "Unavailable device setting", "TRMNL does not list auto_advance as writable on this device.")
	}
	if diags.HasError() {
		return
	}
	if len(patch) > 0 {
		current, err = r.request(ctx, "PATCH", want.DeviceID, patch)
		if err != nil {
			diags.AddError("Unable to update TRMNL device", err.Error())
			return
		}
		for name := range current.changes(want, diags) {
			diags.AddAttributeError(path.Root(name), "Device setting unchanged", fmt.Sprintf("TRMNL did not apply the requested value for %s.", name))
		}
		if diags.HasError() {
			return
		}
	}
	diags.Append(state.Set(ctx, current.deviceState)...)
}

func (r *deviceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var id int64
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("device_id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.request(ctx, "GET", id, nil)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read TRMNL device", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, current.deviceState)...)
}

func (r *deviceResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
	// The framework forgets the device after a successful delete.
}

func (r *deviceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importID(ctx, req, resp, "device_id")
}
