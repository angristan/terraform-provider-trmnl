package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
)

type inventorySource struct {
	name   string
	client *client
}

func newDevicesSource() datasource.DataSource { return &inventorySource{name: "devices"} }

func newPluginsSource() datasource.DataSource { return &inventorySource{name: "plugin_settings"} }

func newPlaylistSource() datasource.DataSource { return &inventorySource{name: "playlist"} }

func (d *inventorySource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.name
}

func (d *inventorySource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", "Expected a TRMNL API client.")
		return
	}
	d.client = c
}

func (d *inventorySource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := map[string]schema.Attribute{}
	integer := schema.Int64Attribute{Computed: true}
	text := schema.StringAttribute{Computed: true}
	fields := map[string]schema.Attribute{"id": integer}
	var desc string
	switch d.name {
	case "devices":
		desc = "Devices accessible to the account API key."
		fields["name"], fields["model"] = text, text
	case "plugin_settings":
		desc = "Plugin instances accessible to the account API key."
		fields["name"], fields["plugin_id"], fields["strategy"], fields["refresh_interval"] = text, integer, text, integer
		fields["state"] = schema.StringAttribute{Computed: true, Description: "Refresh health: healthy, degraded or erroring. Refreshes stop when erroring."}
		fields["error_retry_count"] = schema.Int64Attribute{Computed: true, Description: "Failed refreshes since the last success."}
	case "playlist":
		desc = "All playlist items on a device in playback order, including hidden entries."
		attrs["device_id"] = schema.Int64Attribute{Required: true, Description: "Numeric ID of an existing device."}
		fields["visible"] = schema.BoolAttribute{Computed: true}
		fields["duration"], fields["plugin_setting_id"], fields["mashup_id"] = integer, integer, integer
	}
	attrs["items"] = schema.ListNestedAttribute{Computed: true, Description: desc, NestedObject: schema.NestedAttributeObject{Attributes: fields}}
	resp.Schema = schema.Schema{Description: desc, Attributes: attrs}
}

type deviceSummary struct {
	ID    int64  `json:"id" tfsdk:"id"`
	Name  string `json:"name" tfsdk:"name"`
	Model string `json:"model" tfsdk:"model"`
}
type pluginSummary struct {
	ID              int64   `json:"id" tfsdk:"id"`
	Name            string  `json:"name" tfsdk:"name"`
	PluginID        int64   `json:"plugin_id" tfsdk:"plugin_id"`
	Strategy        *string `json:"strategy" tfsdk:"strategy"`
	Interval        *int64  `json:"refresh_interval" tfsdk:"refresh_interval"`
	State           *string `json:"state" tfsdk:"state"`
	ErrorRetryCount *int64  `json:"error_retry_count" tfsdk:"error_retry_count"`
}
type playlistSummary struct {
	ID              int64  `tfsdk:"id"`
	Visible         bool   `tfsdk:"visible"`
	Duration        *int64 `tfsdk:"duration"`
	PluginSettingID *int64 `tfsdk:"plugin_setting_id"`
	MashupID        *int64 `tfsdk:"mashup_id"`
}

// Drop display text containing links, bearer credentials or the account key.
func (c *client) displayText(value *string) *string {
	if value == nil {
		return nil
	}
	lower := strings.ToLower(*value)
	if strings.Contains(lower, "//") || strings.Contains(lower, "bearer ") ||
		strings.Contains(lower, "www.") || (c.apiKey != "" && strings.Contains(*value, c.apiKey)) {
		return nil
	}
	return value
}

func (d *inventorySource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var err error
	var items any
	switch d.name {
	case "devices":
		var rows []deviceSummary
		err = d.client.do(ctx, "GET", "/devices", nil, &rows)
		items = rows
	case "plugin_settings":
		var rows []pluginSummary
		err = d.client.do(ctx, "GET", "/plugin_settings", nil, &rows)
		for i := range rows {
			row := &rows[i]
			if d.client.displayText(&row.Name) == nil {
				row.Name = "[redacted]"
			}
			row.Strategy = d.client.displayText(row.Strategy)
			if row.State != nil && *row.State != "healthy" && *row.State != "degraded" && *row.State != "erroring" {
				row.State = nil
			}
			if row.ErrorRetryCount != nil && *row.ErrorRetryCount < 0 {
				resp.Diagnostics.AddError("Cannot list TRMNL plugin settings", "TRMNL returned a negative retry count.")
				return
			}
		}
		items = rows
	case "playlist":
		var id int64
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("device_id"), &id)...)
		if resp.Diagnostics.HasError() {
			return
		}
		var rows []playlistRow
		rows, err = d.client.playlistRows(ctx, id)
		if err == nil {
			result := make([]playlistSummary, len(rows))
			for i, row := range rows {
				result[i] = playlistSummary{ID: row.ID, Visible: *row.Visible, Duration: row.Duration, PluginSettingID: row.PluginSettingID, MashupID: row.MashupID}
			}
			items = result
			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("device_id"), id)...)
		}
	}
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Cannot list TRMNL %s", d.name), err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("items"), items)...)
}
