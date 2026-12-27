package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type deviceStatusSource struct{ inventorySource }

var (
	_ datasource.DataSourceWithConfigure      = (*deviceStatusSource)(nil)
	_ datasource.DataSourceWithValidateConfig = (*deviceStatusSource)(nil)
)

func newDeviceBatterySource() datasource.DataSource {
	return &deviceStatusSource{inventorySource{name: "device_battery"}}
}

func newDeviceForecastSource() datasource.DataSource {
	return &deviceStatusSource{inventorySource{name: "device_forecast"}}
}

func (d *deviceStatusSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"device_id": schema.Int64Attribute{Required: true, Description: "Positive numeric ID of an existing device."},
	}
	var desc string
	switch d.name {
	case "device_battery":
		desc = "Battery readings last reported for a device."
		attrs["percent_charged"] = schema.Float64Attribute{Computed: true, Description: "Battery charge from 0 to 100 percent."}
		attrs["battery_voltage"] = schema.Float64Attribute{Computed: true, Description: "Battery voltage in volts, if available."}
		attrs["battery_full_capacity_mah"] = schema.Int64Attribute{Computed: true, Description: "Full battery capacity in mAh, if the device has a gauge."}
	case "device_forecast":
		desc = "Simulated upcoming device check-ins in playback order."
		attrs["hours"] = schema.Int64Attribute{Optional: true, Computed: true, Description: "Hours to simulate, from 1 to 48. Defaults to 24."}
		attrs["steps"] = schema.ListNestedAttribute{
			Computed:    true,
			Description: "Predicted check-ins, including periods of sleep.",
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"at":                   schema.StringAttribute{Computed: true, Description: "Predicted check-in time (RFC 3339)."},
				"playlist_item_id":     schema.Int64Attribute{Computed: true, Description: "Playlist item shown, if any."},
				"plugin_setting_id":    schema.Int64Attribute{Computed: true, Description: "Plugin instance shown, if any."},
				"name":                 schema.StringAttribute{Computed: true, Description: "Plugin or mashup name, if any."},
				"refresh_seconds":      schema.Int64Attribute{Computed: true, Description: "Seconds until the following check-in, including extensions."},
				"refresh_rate_seconds": schema.Int64Attribute{Computed: true, Description: "Wake interval in seconds before extensions."},
				"reason":               schema.StringAttribute{Computed: true, Description: "Explanation for the wait, if any."},
				"render_at":            schema.StringAttribute{Computed: true, Description: "Predicted next render time (RFC 3339), if any."},
				"render_reason":        schema.StringAttribute{Computed: true, Description: "Why no render is predicted, if reported."},
			}},
		}
	}
	resp.Schema = schema.Schema{Description: desc, Attributes: attrs}
}

func (d *deviceStatusSource) inputs(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) (types.Int64, types.Int64) {
	var id, hours types.Int64
	diags.Append(config.GetAttribute(ctx, path.Root("device_id"), &id)...)
	if !id.IsUnknown() && id.ValueInt64() < 1 {
		diags.AddAttributeError(path.Root("device_id"), "Invalid device ID", "Use a positive numeric device_id.")
	}
	if d.name == "device_forecast" {
		diags.Append(config.GetAttribute(ctx, path.Root("hours"), &hours)...)
		if hours.IsNull() {
			hours = types.Int64Value(24)
		}
		if !hours.IsUnknown() && (hours.ValueInt64() < 1 || hours.ValueInt64() > 48) {
			diags.AddAttributeError(path.Root("hours"), "Invalid forecast duration", "Use between 1 and 48 hours, inclusive.")
		}
	}
	return id, hours
}

func (d *deviceStatusSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	d.inputs(ctx, req.Config, &resp.Diagnostics)
}

// Decode only the readings. The device response also contains pairing credentials.
type deviceBattery struct {
	DeviceID        int64    `json:"id" tfsdk:"device_id"`
	PercentCharged  *float64 `json:"percent_charged" tfsdk:"percent_charged"`
	Voltage         *float64 `json:"battery_voltage" tfsdk:"battery_voltage"`
	FullCapacityMAH *int64   `json:"battery_full_capacity_mah" tfsdk:"battery_full_capacity_mah"`
}

type deviceForecast struct {
	DeviceID int64          `json:"-" tfsdk:"device_id"`
	Hours    int64          `json:"-" tfsdk:"hours"`
	Steps    []forecastStep `json:"steps" tfsdk:"steps"`
}

type forecastStep struct {
	At                 string  `json:"at" tfsdk:"at"`
	PlaylistItemID     *int64  `json:"playlist_item_id" tfsdk:"playlist_item_id"`
	PluginSettingID    *int64  `json:"plugin_setting_id" tfsdk:"plugin_setting_id"`
	Name               *string `json:"name" tfsdk:"name"`
	RefreshSeconds     *int64  `json:"refresh_seconds" tfsdk:"refresh_seconds"`
	RefreshRateSeconds *int64  `json:"refresh_rate_seconds" tfsdk:"refresh_rate_seconds"`
	Reason             *string `json:"reason" tfsdk:"reason"`
	RenderAt           *string `json:"render_at" tfsdk:"render_at"`
	RenderReason       *string `json:"render_reason" tfsdk:"render_reason"`
}

func (s forecastStep) valid() bool {
	if _, err := time.Parse(time.RFC3339, s.At); err != nil {
		return false
	}
	if s.RenderAt != nil {
		if _, err := time.Parse(time.RFC3339, *s.RenderAt); err != nil {
			return false
		}
	}
	return (s.PlaylistItemID == nil || *s.PlaylistItemID > 0) &&
		(s.PluginSettingID == nil || *s.PluginSettingID > 0) &&
		(s.RefreshSeconds == nil || *s.RefreshSeconds >= 0) &&
		(s.RefreshRateSeconds == nil || *s.RefreshRateSeconds >= 0)
}

func (d *deviceStatusSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	id, hours := d.inputs(ctx, req.Config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if id.IsUnknown() || hours.IsUnknown() {
		resp.Diagnostics.AddError("Unknown device query", "Resolve the device ID and any forecast duration before reading.")
		return
	}

	endpoint := fmt.Sprintf("/devices/%d", id.ValueInt64())
	switch d.name {
	case "device_battery":
		var result deviceBattery
		if err := d.client.do(ctx, "GET", endpoint, nil, &result); err != nil {
			resp.Diagnostics.AddError("Cannot read device battery", err.Error())
			return
		}
		if result.DeviceID != id.ValueInt64() || result.PercentCharged == nil ||
			*result.PercentCharged < 0 || *result.PercentCharged > 100 ||
			(result.Voltage != nil && *result.Voltage < 0) || (result.FullCapacityMAH != nil && *result.FullCapacityMAH < 0) {
			resp.Diagnostics.AddError("Cannot read device battery", "TRMNL returned an unexpected device ID or invalid battery readings.")
			return
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, result)...)
	case "device_forecast":
		result := deviceForecast{DeviceID: id.ValueInt64(), Hours: hours.ValueInt64()}
		if err := d.client.do(ctx, "GET", fmt.Sprintf("%s/forecast?hours=%d", endpoint, result.Hours), nil, &result); err != nil {
			resp.Diagnostics.AddError("Cannot read device forecast", err.Error())
			return
		}
		if result.Steps == nil {
			resp.Diagnostics.AddError("Cannot read device forecast", "TRMNL returned no steps array.")
			return
		}
		for i := range result.Steps {
			step := &result.Steps[i]
			if !step.valid() {
				resp.Diagnostics.AddError("Cannot read device forecast", "TRMNL returned an invalid forecast step.")
				return
			}
			step.Name = d.client.displayText(step.Name)
			step.Reason = d.client.displayText(step.Reason)
			step.RenderReason = d.client.displayText(step.RenderReason)
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, result)...)
	}
}
