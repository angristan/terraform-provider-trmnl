package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.ResourceWithModifyPlan = (*pluginMarkupResource)(nil)

type pluginMarkupResource struct{ resourceBase }
type markupModel struct {
	ID        types.Int64 `tfsdk:"plugin_setting_id"`
	Templates types.Map   `tfsdk:"templates"`
}

var liquidSizes = []string{"shared", "full", "half_horizontal", "half_vertical", "quadrant"}

func newPluginMarkupResource() resource.Resource { return &pluginMarkupResource{} }

func (*pluginMarkupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_plugin_markup"
}

func (*pluginMarkupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Liquid templates on an existing private plugin. Destroy leaves all templates intact.",
		Attributes: map[string]schema.Attribute{
			"plugin_setting_id": schema.Int64Attribute{
				Required: true, Description: "ID of the existing plugin setting.",
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"templates": schema.MapAttribute{
				Required: true, Sensitive: true, ElementType: types.StringType,
				Description: "Liquid source keyed by full, half_horizontal, half_vertical, quadrant or shared. Omitted templates stay on TRMNL. Stored in state.",
			},
		},
	}
}

func (m markupModel) validate() error {
	if !m.ID.IsUnknown() && m.ID.ValueInt64() <= 0 {
		return errors.New("plugin_setting_id must be positive")
	}
	if m.Templates.IsUnknown() {
		return nil
	}
	values := m.Templates.Elements()
	if len(values) == 0 {
		return errors.New("provide at least one Liquid template")
	}
	for size, value := range values {
		if !slices.Contains(liquidSizes, size) {
			return errors.New("template keys must be full, half_horizontal, half_vertical, quadrant or shared")
		}
		if !value.IsUnknown() && strings.TrimSpace(value.(types.String).ValueString()) == "" {
			return fmt.Errorf("%s must contain nonblank Liquid source", size)
		}
	}
	return nil
}

func (*pluginMarkupResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m markupModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if !resp.Diagnostics.HasError() {
		if err := m.validate(); err != nil {
			resp.Diagnostics.AddError("Invalid plugin markup", err.Error())
		}
	}
}

func (r *pluginMarkupResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.client == nil {
		return
	}
	var prior, plan markupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	}
	if resp.Diagnostics.HasError() || plan.ID.ValueInt64() <= 0 || !plan.changesTemplates(prior) {
		return
	}
	r.client.checkMarkupWritable(ctx, plan.ID.ValueInt64(), path.Root("templates"), &resp.Diagnostics)
}

func (m markupModel) changesTemplates(prior markupModel) bool {
	// Adoption and replacement target a plugin with no managed templates yet.
	if !m.ID.Equal(prior.ID) || m.Templates.IsUnknown() {
		return true
	}
	// Dropping a key only forgets it, so compare just the planned keys.
	before := prior.Templates.Elements()
	for size, want := range m.Templates.Elements() {
		if !want.Equal(before[size]) {
			return true
		}
	}
	return false
}

// Only the plugin settings list reports whether a recipe's markup is locked.
func (c *client) markupReadOnly(ctx context.Context, id int64) (bool, error) {
	var settings []struct {
		ID       int64 `json:"id"`
		ReadOnly *bool `json:"read_only?"`
	}
	if err := c.do(ctx, "GET", "/plugin_settings", nil, &settings); err != nil {
		return false, err
	}
	for _, setting := range settings {
		if setting.ID == id && setting.ReadOnly != nil {
			return *setting.ReadOnly, nil
		}
	}
	return false, fmt.Errorf("TRMNL did not report the read-only status of plugin setting %d. Check the setting ID and the API key's access to the plugin.", id)
}

func (c *client) checkMarkupWritable(ctx context.Context, id int64, attribute path.Path, diags *diag.Diagnostics) {
	locked, err := c.markupReadOnly(ctx, id)
	if err != nil {
		diags.AddAttributeError(attribute, "Cannot verify plugin markup access", err.Error())
	} else if locked {
		diags.AddAttributeError(attribute, "Plugin markup is read-only", fmt.Sprintf("TRMNL marks plugin setting %d as read-only. To customize its layout, create a separate trmnl_private_plugin with strategy = \"plugin_merge\" and reference the original plugin's data.", id))
	}
}

func (r *pluginMarkupResource) checkPlugin(ctx context.Context, id int64) error {
	var details struct {
		PluginName string `json:"plugin_name"`
	}
	if err := r.client.do(ctx, "GET", pluginPath(id)+"/details", nil, &details); err != nil {
		return err
	}
	if details.PluginName != "Private Plugin" {
		return errors.New("the selected setting is not a Private Plugin")
	}
	return nil
}

func markupPath(id int64, slot string) string { return pluginPath(id) + "/markup/" + slot }

func (c *client) readMarkup(ctx context.Context, id int64, slot string) (types.String, error) {
	var data struct {
		Size   string          `json:"size"`
		Markup json.RawMessage `json:"markup"`
	}
	if err := c.do(ctx, "GET", markupPath(id, slot), nil, &data); err != nil {
		return types.StringNull(), err
	}
	// A missing field is a malformed response. Explicit null means no source.
	var source *string
	if data.Size != slot || json.Unmarshal(data.Markup, &source) != nil {
		return types.StringNull(), fmt.Errorf("invalid %s markup response", slot)
	}
	return types.StringPointerValue(source), nil
}

func (r *pluginMarkupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m markupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := m.ID.ValueInt64()
	if err := r.checkPlugin(ctx, id); err != nil {
		if errors.Is(err, errNotFound) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Cannot verify private plugin", err.Error())
		return
	}
	managed := m.Templates.Elements()
	values := map[string]attr.Value{}
	for _, size := range liquidSizes {
		// Import starts with just the ID. Later reads follow only managed keys.
		if !m.Templates.IsNull() && managed[size] == nil {
			continue
		}
		value, err := r.client.readMarkup(ctx, id, "markup_"+size)
		if err != nil {
			resp.Diagnostics.AddError("Cannot read plugin markup", err.Error())
			return
		}
		if managed[size] != nil || value.ValueString() != "" {
			values[size] = value
		}
	}
	m.Templates = types.MapValueMust(types.StringType, values)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (r *pluginMarkupResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, prior types.Map) {
	var m markupModel
	diags.Append(plan.Get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	if err := m.validate(); err != nil {
		diags.AddError("Invalid plugin markup", err.Error())
		return
	}
	id := m.ID.ValueInt64()
	if err := r.checkPlugin(ctx, id); err != nil {
		diags.AddError("Cannot verify private plugin", err.Error())
		return
	}
	before, after := prior.Elements(), m.Templates.Elements()
	for _, size := range liquidSizes {
		want := after[size]
		if want == nil || want.Equal(before[size]) {
			continue
		}
		slot := "markup_" + size
		current, err := r.client.readMarkup(ctx, id, slot)
		if err != nil {
			diags.AddError("Cannot read plugin markup", err.Error())
			return
		}
		if want.Equal(current) {
			continue
		}
		if before[size] != nil && !before[size].Equal(current) {
			diags.AddError("Plugin markup changed", fmt.Sprintf("Refresh the plan before updating %s.", size))
			return
		}
		body := map[string]string{"content": want.(types.String).ValueString()}
		if err := r.client.do(ctx, "PUT", markupPath(id, slot), body, nil); err != nil {
			diags.AddError("Cannot save plugin markup", err.Error())
			return
		}
		saved, err := r.client.readMarkup(ctx, id, slot)
		if err != nil {
			diags.AddError("Cannot verify plugin markup", err.Error())
			return
		}
		if !want.Equal(saved) {
			diags.AddError("Plugin markup differs after saving", fmt.Sprintf("Check the %s template in TRMNL before retrying.", size))
			return
		}
	}
	diags.Append(state.Set(ctx, m)...)
}

func (r *pluginMarkupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, types.MapNull(types.StringType))
}

func (r *pluginMarkupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior markupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if !resp.Diagnostics.HasError() {
		r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, prior.Templates)
	}
}

// Forget ownership without clearing any Liquid source or deleting the plugin.
func (*pluginMarkupResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (*pluginMarkupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importID(ctx, req, resp, "plugin_setting_id")
}
