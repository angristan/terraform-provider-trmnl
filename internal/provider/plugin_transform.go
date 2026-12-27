package provider

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type pluginTransformResource struct{ resourceBase }
type transformModel struct {
	ID     types.Int64  `tfsdk:"plugin_setting_id"`
	Source types.String `tfsdk:"source"`
}

func newPluginTransformResource() resource.Resource { return &pluginTransformResource{} }

func (*pluginTransformResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_plugin_transform"
}

func (*pluginTransformResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Node.js Serverless transform on an existing private plugin. Destroy leaves the script intact.",
		Attributes: map[string]schema.Attribute{
			"plugin_setting_id": schema.Int64Attribute{
				Required: true, Description: "ID of the existing private plugin configured for Serverless.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"source": schema.StringAttribute{
				Required: true, Sensitive: true, Description: "Nonblank JavaScript source. Stored in state.",
			},
		},
	}
}

func (m transformModel) validate() error {
	if !m.ID.IsUnknown() && m.ID.ValueInt64() <= 0 {
		return errors.New("plugin_setting_id must be positive")
	}
	if !m.Source.IsUnknown() && strings.TrimSpace(m.Source.ValueString()) == "" {
		return errors.New("source must contain nonblank JavaScript")
	}
	return nil
}

func (*pluginTransformResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m transformModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if !resp.Diagnostics.HasError() {
		if err := m.validate(); err != nil {
			resp.Diagnostics.AddError("Invalid plugin transform", err.Error())
		}
	}
}

func (r *pluginTransformResource) checkRuntime(ctx context.Context, id int64) error {
	var details struct {
		PluginName string          `json:"plugin_name"`
		Runtime    string          `json:"transform_runtime"`
		Language   json.RawMessage `json:"serverless_language"`
	}
	if err := r.client.do(ctx, "GET", pluginPath(id)+"/details", nil, &details); err != nil {
		return err
	}
	if details.PluginName != "Private Plugin" {
		return errors.New("the selected setting is not a Private Plugin")
	}
	// Explicit null is compatible. A missing language cannot be verified.
	var language *string
	if details.Runtime != "serverless" || json.Unmarshal(details.Language, &language) != nil ||
		(language != nil && *language != "node" && *language != "javascript") {
		return errors.New("configure the private plugin for Serverless with Node.js in TRMNL")
	}
	return nil
}

func (r *pluginTransformResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m transformModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := m.ID.ValueInt64()
	if err := r.checkRuntime(ctx, id); err != nil {
		if errors.Is(err, errNotFound) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Cannot verify plugin transform runtime", err.Error())
		return
	}
	source, err := r.client.readMarkup(ctx, id, "transform_js")
	if err != nil {
		resp.Diagnostics.AddError("Cannot read plugin transform", err.Error())
		return
	}
	if source.ValueString() == "" {
		resp.State.RemoveResource(ctx)
		return
	}
	m.Source = source
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *pluginTransformResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, prior *transformModel) {
	var m transformModel
	diags.Append(plan.Get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	if err := m.validate(); err != nil {
		diags.AddError("Invalid plugin transform", err.Error())
		return
	}
	if m.ID.IsUnknown() || m.Source.IsUnknown() {
		diags.AddError("Invalid plugin transform", "plugin_setting_id and source must be known before applying.")
		return
	}
	id := m.ID.ValueInt64()
	if err := r.checkRuntime(ctx, id); err != nil {
		diags.AddError("Cannot verify plugin transform runtime", err.Error())
		return
	}
	current, err := r.client.readMarkup(ctx, id, "transform_js")
	if err != nil {
		diags.AddError("Cannot read plugin transform", err.Error())
		return
	}
	if current.Equal(m.Source) {
		diags.Append(state.Set(ctx, m)...)
		return
	}
	if prior == nil && current.ValueString() != "" {
		diags.AddError("Plugin transform already exists", "Import the existing transform using its plugin setting ID before changing the source.")
		return
	}
	if prior != nil && (!prior.ID.Equal(m.ID) || !prior.Source.Equal(current)) {
		diags.AddError("Plugin transform changed", "Refresh the plan before updating the transform.")
		return
	}
	locked, err := r.client.markupReadOnly(ctx, id)
	if err != nil {
		diags.AddError("Cannot verify plugin transform access", err.Error())
		return
	}
	if locked {
		diags.AddError("Plugin transform is read-only", "TRMNL marks the selected plugin setting as read-only.")
		return
	}
	body := map[string]string{"content": m.Source.ValueString(), "language": "node"}
	if err := r.client.do(ctx, "PUT", markupPath(id, "transform_js"), body, nil); err != nil {
		diags.AddError("Cannot save plugin transform", err.Error())
		return
	}
	if err := r.checkRuntime(ctx, id); err != nil {
		diags.AddError("Cannot verify plugin transform runtime after saving", err.Error())
		return
	}
	saved, err := r.client.readMarkup(ctx, id, "transform_js")
	if err != nil {
		diags.AddError("Cannot verify plugin transform", err.Error())
		return
	}
	if !saved.Equal(m.Source) {
		diags.AddError("Plugin transform differs after saving", "Check the transform in TRMNL before retrying.")
		return
	}
	diags.Append(state.Set(ctx, m)...)
}

func (r *pluginTransformResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, nil)
}

func (r *pluginTransformResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior transformModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if !resp.Diagnostics.HasError() {
		r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, &prior)
	}
}

// Forget ownership without clearing the transform or changing the plugin.
func (*pluginTransformResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (*pluginTransformResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importID(ctx, req, resp, "plugin_setting_id")
}
