package provider

import (
	"context"
	"os"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type trmnlProvider struct {
	version  string
	endpoint string
}

func New(version string) func() provider.Provider {
	return func() provider.Provider { return &trmnlProvider{version: version, endpoint: "https://trmnl.com/api"} }
}

func (p *trmnlProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "trmnl"
	resp.Version = p.version
}

func (*trmnlProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage ePaper display settings, private plugins and playlists through the TRMNL account API.",
		Attributes: map[string]schema.Attribute{
			"api_key": schema.StringAttribute{Optional: true, Sensitive: true, Description: "Account API key. Defaults to TRMNL_API_KEY."},
		}}
}

func (p *trmnlProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var key types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("api_key"), &key)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if key.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "Unknown TRMNL API key", "Supply the key before planning or use TRMNL_API_KEY.")
		return
	}
	token := key.ValueString()
	if key.IsNull() {
		token = os.Getenv("TRMNL_API_KEY")
	}
	if strings.TrimSpace(token) == "" {
		resp.Diagnostics.AddError("Missing TRMNL API key", "Set TRMNL_API_KEY to an account API key or configure api_key.")
		return
	}
	c := newClient(p.endpoint, strings.TrimSpace(token))
	c.pacer = &requestPacer{gate: make(chan struct{}, 1)}
	resp.DataSourceData = c
	resp.ResourceData = c
}

func (*trmnlProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{newDeviceResource, newPrivatePluginResource, newPluginMarkupResource, newPluginTransformResource, newPlaylistResource, newPlaylistItemResource, newScheduleResource, newSavedPlaylistResource, newMashupResource}
}

func (*trmnlProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{newDevicesSource, newDeviceBatterySource, newDeviceForecastSource, newPluginsSource, newPlaylistSource, newSavedPlaylistsSource}
}

type resourceBase struct{ client *client }

func (r *resourceBase) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", "Expected a TRMNL API client.")
		return
	}
	r.client = c
}

func importID(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse, attr string) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id < 1 {
		resp.Diagnostics.AddError("Invalid import ID", "Use a positive numeric "+attr+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(attr), id)...)
}
