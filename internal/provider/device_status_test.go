package provider

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func statusFixture(t *testing.T, name string, exchanges ...playlistExchange) (datasource.DataSource, tfsdk.State) {
	t.Helper()
	ctx := t.Context()
	for _, factory := range New("test")().DataSources(ctx) {
		d := factory()
		var metadata datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "trmnl"}, &metadata)
		if metadata.TypeName != name {
			continue
		}
		var schema datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &schema)
		if diags := schema.Schema.ValidateImplementation(ctx); diags.HasError() {
			t.Fatal(diags)
		}
		var configured datasource.ConfigureResponse
		d.(datasource.DataSourceWithConfigure).Configure(ctx, datasource.ConfigureRequest{ProviderData: playlistFixture(t, exchanges...).client}, &configured)
		if configured.Diagnostics.HasError() {
			t.Fatal(configured.Diagnostics)
		}
		state := tfsdk.State{Schema: schema.Schema}
		state.RemoveResource(ctx)
		return d, state
	}
	t.Fatalf("missing data source: %s", name)
	return nil, tfsdk.State{}
}

func statusConfig(t *testing.T, state tfsdk.State, id, hours any) tfsdk.Config {
	t.Helper()
	for name, value := range map[string]any{"device_id": id, "hours": hours} {
		if value != nil {
			if diags := state.SetAttribute(t.Context(), path.Root(name), value); diags.HasError() {
				t.Fatal(diags)
			}
		}
	}
	return tfsdk.Config{Schema: state.Schema, Raw: state.Raw}
}

func readStatus(t *testing.T, d datasource.DataSource, state tfsdk.State, config tfsdk.Config, result any) {
	t.Helper()
	resp := datasource.ReadResponse{State: state}
	d.Read(t.Context(), datasource.ReadRequest{Config: config}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	for _, marker := range []string{"private-marker", "test-token", "://"} {
		if strings.Contains(resp.State.Raw.String(), marker) {
			t.Fatal("private response data entered state")
		}
	}
	if diags := resp.State.Get(t.Context(), result); diags.HasError() {
		t.Fatal(diags)
	}
}

func TestPluginHealthInventory(t *testing.T) {
	d, state := statusFixture(t, "trmnl_plugin_settings", playlistExchange{request: "GET /api/plugin_settings", data: `[
		{"id":1,"name":"Clock","plugin_id":11,"state":"healthy","error_retry_count":0},
		{"id":2,"name":"Weather","plugin_id":12,"state":"degraded","error_retry_count":2,"error_message":"private-marker","icon_url":"https://example.invalid"},
		{"id":3,"name":"Tasks","plugin_id":13,"state":"erroring","error_retry_count":7,"polling_url":"https://example.invalid"},
		{"id":4,"name":"Calendar","plugin_id":14},
		{"id":5,"name":"//example.invalid/feed?token=private-marker","strategy":"test-token","plugin_id":15,"state":"private-marker","error_retry_count":null}
	]`})
	var result struct {
		Items []pluginSummary `tfsdk:"items"`
	}
	readStatus(t, d, state, tfsdk.Config{}, &result)
	if len(result.Items) != 5 {
		t.Fatal("unexpected plugin count")
	}
	if result.Items[0].Name != "Clock" || result.Items[4].Name != "[redacted]" {
		t.Fatal("incorrect plugin name redaction")
	}
	for i, want := range []string{"healthy", "degraded", "erroring"} {
		row := result.Items[i]
		if row.State == nil || *row.State != want || row.ErrorRetryCount == nil || *row.ErrorRetryCount != []int64{0, 2, 7}[i] {
			t.Errorf("incorrect health for plugin %d", row.ID)
		}
	}
	for _, row := range result.Items[3:] {
		if row.State != nil || row.ErrorRetryCount != nil {
			t.Error("unavailable health fields must be null")
		}
	}
}

func TestNegativeRetryCount(t *testing.T) {
	d, state := statusFixture(t, "trmnl_plugin_settings", playlistExchange{
		request: "GET /api/plugin_settings", data: `[{"id":1,"name":"Clock","plugin_id":11,"error_retry_count":-1}]`,
	})
	resp := datasource.ReadResponse{State: state}
	d.Read(t.Context(), datasource.ReadRequest{}, &resp)
	if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
		t.Error("negative retry count must fail without writing state")
	}
}

func TestDeviceBattery(t *testing.T) {
	const get = "GET /api/devices/42"
	d, state := statusFixture(t, "trmnl_device_battery",
		playlistExchange{request: get, data: `{"id":42,"percent_charged":85.5,"battery_voltage":3.74,"battery_full_capacity_mah":12000,"api_key":"test-token","ble_pairing":{"pop":"private-marker"}}`},
		playlistExchange{request: get, data: `{"id":42,"percent_charged":0,"battery_voltage":null,"battery_full_capacity_mah":null}`},
	)
	config := statusConfig(t, state, int64(42), nil)
	var result deviceBattery
	readStatus(t, d, state, config, &result)
	if result.DeviceID != 42 || result.PercentCharged == nil || *result.PercentCharged != 85.5 ||
		result.Voltage == nil || *result.Voltage != 3.74 || result.FullCapacityMAH == nil || *result.FullCapacityMAH != 12000 {
		t.Fatal("unexpected battery readings")
	}
	readStatus(t, d, state, config, &result)
	if result.PercentCharged == nil || *result.PercentCharged != 0 || result.Voltage != nil || result.FullCapacityMAH != nil {
		t.Fatal("zero charge and unavailable measurements must remain distinct")
	}
}

func TestDeviceForecast(t *testing.T) {
	const get = "GET /api/devices/42/forecast?hours="
	d, state := statusFixture(t, "trmnl_device_forecast",
		playlistExchange{request: get + "24", data: `{"steps":[
			{"at":"2026-01-01T20:00:00.000Z","playlist_item_id":31,"plugin_setting_id":11,"name":"Clock","refresh_seconds":1800,"refresh_rate_seconds":900,"reason":"extended","render_at":"2026-01-01T20:30:00Z","render_reason":null},
			{"at":"2026-01-01T20:30:00Z","playlist_item_id":null,"plugin_setting_id":null,"name":null,"refresh_seconds":3600,"refresh_rate_seconds":null,"reason":"asleep","render_at":null,"render_reason":"asleep"}
		]}`},
		playlistExchange{request: get + "1", data: `{"steps":[]}`},
		playlistExchange{request: get + "48", data: `{"steps":[{"at":"2026-01-01T20:00:00Z","name":"https://example.invalid","reason":"//example.invalid/feed?token=private-marker","render_reason":"Bearer private-marker","error_message":"private-marker","refresh_seconds":900,"refresh_rate_seconds":900}]}`},
	)
	var result deviceForecast
	readStatus(t, d, state, statusConfig(t, state, int64(42), nil), &result)
	if result.DeviceID != 42 || result.Hours != 24 || len(result.Steps) != 2 {
		t.Fatal("unexpected default forecast")
	}
	want := []forecastStep{
		{
			At: "2026-01-01T20:00:00.000Z", PlaylistItemID: new(int64(31)), PluginSettingID: new(int64(11)),
			Name: new("Clock"), RefreshSeconds: new(int64(1800)), RefreshRateSeconds: new(int64(900)),
			Reason: new("extended"), RenderAt: new("2026-01-01T20:30:00Z"),
		},
		{
			At: "2026-01-01T20:30:00Z", RefreshSeconds: new(int64(3600)),
			Reason: new("asleep"), RenderReason: new("asleep"),
		},
	}
	if !reflect.DeepEqual(result.Steps, want) {
		t.Fatal("incorrect playback or sleep step")
	}
	readStatus(t, d, state, statusConfig(t, state, int64(42), int64(1)), &result)
	if result.Hours != 1 || result.Steps == nil || len(result.Steps) != 0 {
		t.Fatal("expected an empty forecast")
	}
	readStatus(t, d, state, statusConfig(t, state, int64(42), int64(48)), &result)
	if result.Hours != 48 || len(result.Steps) != 1 || result.Steps[0].Name != nil || result.Steps[0].Reason != nil || result.Steps[0].RenderReason != nil {
		t.Fatal("expected private display text to be omitted")
	}
}

func TestDeviceStatusValidation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		id, hours any
		valid     bool
	}{
		{"battery", int64(0), nil, false},
		{"battery", types.Int64Unknown(), nil, true},
		{"forecast", int64(-1), nil, false},
		{"forecast", int64(42), int64(0), false},
		{"forecast", int64(42), int64(49), false},
		{"forecast", int64(42), types.Int64Unknown(), true},
	} {
		d, state := statusFixture(t, "trmnl_device_"+tc.name)
		config := statusConfig(t, state, tc.id, tc.hours)
		var validation datasource.ValidateConfigResponse
		d.(datasource.DataSourceWithValidateConfig).ValidateConfig(t.Context(), datasource.ValidateConfigRequest{Config: config}, &validation)
		if validation.Diagnostics.HasError() == tc.valid {
			t.Errorf("validation for %+v: %v", tc, validation.Diagnostics)
		}
		resp := datasource.ReadResponse{State: state}
		d.Read(t.Context(), datasource.ReadRequest{Config: config}, &resp)
		if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
			t.Error("read must reject invalid or unresolved inputs before contacting the API")
		}
	}
}

func TestDeviceStatusRejectsInvalidResponses(t *testing.T) {
	const battery = "GET /api/devices/42"
	const forecast = "GET /api/devices/42/forecast?hours=24"
	for _, tc := range []struct {
		name, request, data string
	}{
		{"battery", battery, `{"id":43,"percent_charged":100}`},
		{"battery", battery, `{"id":42,"percent_charged":101}`},
		{"battery", battery, `{"id":42,"battery_voltage":"private-marker"}`},
		{"battery", battery, `{"id":42,"percent_charged":10,"battery_voltage":-1}`},
		{"battery", battery, `{"id":42,"percent_charged":10,"battery_full_capacity_mah":-1}`},
		{"forecast", forecast, `{"steps":[{"at":"2026-01-01T20:00:00Z","playlist_item_id":0}]}`},
		{"forecast", forecast, `{"steps":[{"at":"2026-01-01T20:00:00Z","plugin_setting_id":-2}]}`},
		{"forecast", forecast, `{"steps":[{"at":"2026-01-01T20:00:00Z","refresh_seconds":-1}]}`},
		{"forecast", forecast, `{"steps":[{"at":"2026-01-01T20:00:00Z","refresh_rate_seconds":-1}]}`},
		{"forecast", forecast, `{"steps":null}`},
		{"forecast", forecast, `{"steps":[{"at":"private-marker"}]}`},
		{"forecast", forecast, `{"steps":[{"at":"2026-01-01T20:00:00Z","render_at":"https://example.invalid/private-marker"}]}`},
	} {
		d, state := statusFixture(t, "trmnl_device_"+tc.name, playlistExchange{request: tc.request, data: tc.data})
		resp := datasource.ReadResponse{State: state}
		d.Read(t.Context(), datasource.ReadRequest{Config: statusConfig(t, state, int64(42), nil)}, &resp)
		if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
			t.Errorf("expected %s to reject invalid data", tc.name)
		}
		if strings.Contains(fmt.Sprint(resp.Diagnostics), "private-marker") {
			t.Error("private data entered diagnostics")
		}
	}
}
