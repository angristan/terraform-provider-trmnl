package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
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

var _ resource.ResourceWithModifyPlan = (*privatePluginResource)(nil)

type privatePluginResource struct{ resourceBase }
type pluginModel struct {
	ID       types.Int64  `tfsdk:"id"`
	Name     types.String `tfsdk:"name"`
	Strategy types.String `tfsdk:"strategy"`
	Interval types.Int64  `tfsdk:"refresh_interval"`
	URLs     types.List   `tfsdk:"polling_urls"`
	Markup   types.String `tfsdk:"markup_full"`
}
type pluginDetails struct {
	Name       string `json:"name"`
	PluginName string `json:"plugin_name"`
	Strategy   string `json:"strategy"`
	Interval   *int64 `json:"refresh_interval"`
	Settings   struct {
		URL  string `json:"polling_url"`
		Verb string `json:"polling_verb"`
	} `json:"settings"`
}

func newPrivatePluginResource() resource.Resource { return &privatePluginResource{} }

func (*privatePluginResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_private_plugin"
}

func (*privatePluginResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{Description: "A TRMNL private plugin with full-screen Liquid markup. Destroy deletes the plugin if it has no playlist placements.", Attributes: map[string]schema.Attribute{
		"id":               schema.Int64Attribute{Computed: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}, Description: "Plugin setting ID."},
		"name":             schema.StringAttribute{Required: true, Description: "Display name."},
		"strategy":         schema.StringAttribute{Required: true, Description: "Data source: polling (GET), webhook, static or plugin_merge."},
		"polling_urls":     schema.ListAttribute{Optional: true, ElementType: types.StringType, Sensitive: true, Description: "Ordered HTTPS feeds, required for polling. Stored in state."},
		"refresh_interval": schema.Int64Attribute{Optional: true, Computed: true, Description: "Minutes between renders. Omit to keep the service setting."},
		"markup_full":      schema.StringAttribute{Required: true, Sensitive: true, Description: "Full-screen Liquid template. Stored in state."},
	}}
}

// Validate a sample URL, preserving Liquid verbatim on write.
// Only allow date substitutions after the authority.
var pollingDate = regexp.MustCompile(`\{\{ *(?:'now'|"now") *\| *date *: *(?:'[A-Za-z0-9%_:/.-]+'|"[A-Za-z0-9%_:/.-]+") *\}\}`)

func sampleFeed(raw string) string {
	if rest, ok := strings.CutPrefix(raw, "https://"); ok {
		if i := strings.IndexAny(rest, "/?"); i >= 0 {
			return "https://" + rest[:i] + pollingDate.ReplaceAllString(rest[i:], "20000101")
		}
	}
	return raw
}

func (m pluginModel) validate() error {
	if (!m.Name.IsUnknown() && strings.TrimSpace(m.Name.ValueString()) == "") || (!m.Markup.IsUnknown() && strings.TrimSpace(m.Markup.ValueString()) == "") {
		return errors.New("name and markup_full must not be blank")
	}
	if !m.Interval.IsNull() && !m.Interval.IsUnknown() && !slices.Contains([]int64{5, 10, 15, 30, 60, 120, 240, 360, 480, 720, 1440}, m.Interval.ValueInt64()) {
		return errors.New("refresh_interval must be one of 5, 10, 15, 30, 60, 120, 240, 360, 480, 720, or 1440 minutes")
	}
	if m.Strategy.IsUnknown() {
		return nil
	}
	switch m.Strategy.ValueString() {
	case "polling":
		if m.URLs.IsUnknown() {
			return nil
		}
		if len(m.URLs.Elements()) == 0 {
			return errors.New("polling requires a nonempty polling_urls list")
		}
		for _, v := range m.URLs.Elements() {
			if v.IsUnknown() {
				continue
			}
			raw := sampleFeed(v.(types.String).ValueString())
			u, err := url.Parse(raw)
			if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, " \r\n\t") || strings.ContainsAny(u.Host, "{}") || maskedFeed(raw) {
				return errors.New("use complete HTTPS polling URLs without userinfo, whitespace or masked [set] values")
			}
		}
	case "webhook", "static", "plugin_merge":
		if !m.URLs.IsNull() && !m.URLs.IsUnknown() {
			return errors.New("omit polling_urls unless strategy is polling")
		}
	default:
		return errors.New("strategy must be polling, webhook, static or plugin_merge")
	}
	return nil
}

func (*privatePluginResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m pluginModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if !resp.Diagnostics.HasError() {
		if err := m.validate(); err != nil {
			resp.Diagnostics.AddError("Invalid private plugin", err.Error())
		}
	}
}

func (r *privatePluginResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() || r.client == nil {
		return
	}
	var prior, plan pluginModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || prior.ID.ValueInt64() <= 0 || plan.Markup.Equal(prior.Markup) {
		return
	}
	r.client.checkMarkupWritable(ctx, prior.ID.ValueInt64(), path.Root("markup_full"), &resp.Diagnostics)
}

func pluginPath(id int64) string { return fmt.Sprintf("/plugin_settings/%d", id) }

func (r *privatePluginResource) details(ctx context.Context, id int64) (pluginDetails, error) {
	var d pluginDetails
	if err := r.client.do(ctx, "GET", pluginPath(id)+"/details", nil, &d); err != nil {
		return d, err
	}
	if d.PluginName != "Private Plugin" {
		return d, errors.New("the selected setting is not a Private Plugin")
	}
	if d.Strategy == "polling" && d.Settings.Verb != "" && !strings.EqualFold(d.Settings.Verb, "get") {
		return d, errors.New("only GET polling is supported")
	}
	return d, nil
}

// Date directives contain literal percent signs. Preserve the full expression
// when comparing masked feeds, including the date format.
func escapeDates(raw string) string {
	return pollingDate.ReplaceAllStringFunc(raw, func(expr string) string {
		return strings.ReplaceAll(expr, "%", "%25")
	})
}

func maskedFeed(raw string) bool {
	decoded, err := url.PathUnescape(escapeDates(raw))
	return strings.Contains(raw, "[set]") || (err == nil && strings.Contains(decoded, "[set]"))
}

// TRMNL masks query parameters such as token_id. Only substitute prior values
// when all visible components still match the corresponding feed.
func unmaskFeed(remote, prior string) (string, bool) {
	if !maskedFeed(remote) {
		return remote, true
	}
	a, ea := url.Parse(escapeDates(remote))
	b, eb := url.Parse(escapeDates(prior))
	if ea != nil || eb != nil || prior == "" || maskedFeed(prior) {
		return "", false
	}
	aq, ea := url.ParseQuery(a.RawQuery)
	bq, eb := url.ParseQuery(b.RawQuery)
	a.RawQuery, b.RawQuery = "", ""
	if ea != nil || eb != nil || a.String() != b.String() || len(aq) != len(bq) {
		return "", false
	}
	for k, values := range aq {
		if len(values) != len(bq[k]) {
			return "", false
		}
		for i, v := range values {
			if v != "[set]" && v != bq[k][i] {
				return "", false
			}
		}
	}
	return prior, true
}

func readFeeds(raw string, prior types.List) types.List {
	var feeds []attr.Value
	prev := prior.Elements()
	for i, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		var old string
		if i < len(prev) {
			old = prev[i].(types.String).ValueString()
		}
		value, ok := unmaskFeed(strings.TrimSpace(line), old)
		if !ok || value == "" {
			return types.ListNull(types.StringType)
		}
		feeds = append(feeds, types.StringValue(value))
	}
	return types.ListValueMust(types.StringType, feeds)
}

func (r *privatePluginResource) read(ctx context.Context, m *pluginModel, d pluginDetails) error {
	id := m.ID.ValueInt64()
	if d.Interval == nil {
		// The documented details response may omit the render interval.
		var items []pluginSummary
		if err := r.client.do(ctx, "GET", "/plugin_settings", nil, &items); err != nil {
			return err
		}
		for _, item := range items {
			if item.ID == id {
				d.Interval = item.Interval
				break
			}
		}
	}
	var markup struct {
		Markup *string `json:"markup"`
	}
	if err := r.client.do(ctx, "GET", pluginPath(id)+"/markup/markup_full", nil, &markup); err != nil {
		return err
	}
	m.Markup = types.StringPointerValue(markup.Markup)
	m.Name = types.StringValue(d.Name)
	m.Interval = types.Int64PointerValue(d.Interval)
	m.Strategy = types.StringValue(d.Strategy)
	if d.Strategy == "polling" {
		m.URLs = readFeeds(d.Settings.URL, m.URLs)
	} else {
		m.URLs = types.ListNull(types.StringType)
	}
	return nil
}

func (r *privatePluginResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m pluginModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	d, err := r.details(ctx, m.ID.ValueInt64())
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err == nil {
		err = r.read(ctx, &m, d)
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read private plugin", err.Error())
		return
	}
	if d.Strategy == "polling" && m.URLs.IsNull() {
		resp.Diagnostics.AddWarning("Polling URLs unavailable", "TRMNL concealed part of the polling configuration. Provide complete polling_urls before applying.")
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

func (m pluginModel) fields() map[string]string {
	f := map[string]string{"strategy": m.Strategy.ValueString()}
	if f["strategy"] == "polling" {
		var urls []string
		for _, v := range m.URLs.Elements() {
			urls = append(urls, v.(types.String).ValueString())
		}
		f["polling_url"] = strings.Join(urls, "\n")
		f["polling_verb"] = "get"
	}
	return f
}

func (r *privatePluginResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, prev *pluginModel) {
	var m pluginModel
	diags.Append(plan.Get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	if err := m.validate(); err != nil {
		diags.AddError("Invalid private plugin", err.Error())
		return
	}
	if prev == nil {
		var created struct {
			ID int64 `json:"id"`
		}
		body := map[string]any{"name": m.Name.ValueString(), "plugin_keyname": "private_plugin", "fields": m.fields()}
		if err := r.client.do(ctx, "POST", "/plugin_settings", body, &created); err != nil {
			diags.AddError("Cannot create private plugin", err.Error())
			return
		}
		if created.ID <= 0 {
			diags.AddError("Missing plugin ID", "Check the dashboard before retrying creation.")
			return
		}
		m.ID = types.Int64Value(created.ID)
		// Preserve the ID on a partial failure so the object can be recovered.
		initial := pluginModel{ID: m.ID, URLs: types.ListNull(types.StringType)}
		diags.Append(state.Set(ctx, initial)...)
		if diags.HasError() {
			return
		}
	} else {
		m.ID = prev.ID
		if _, err := r.details(ctx, m.ID.ValueInt64()); err != nil {
			diags.AddError("Cannot verify private plugin", err.Error())
			return
		}
	}
	base := pluginPath(m.ID.ValueInt64())
	fail := func(err error) {
		diags.AddError("Cannot configure private plugin", fmt.Sprintf("Plugin setting %d: %s", m.ID.ValueInt64(), err))
	}
	if prev != nil && (!m.Strategy.Equal(prev.Strategy) || !m.URLs.Equal(prev.URLs)) {
		if err := r.client.do(ctx, "PATCH", base+"/settings", map[string]any{"fields": m.fields()}, nil); err != nil {
			fail(err)
			return
		}
	}
	changes := map[string]any{}
	if prev != nil && !m.Name.Equal(prev.Name) {
		changes["name"] = m.Name.ValueString()
	}
	if !m.Interval.IsUnknown() && !m.Interval.IsNull() && (prev == nil || !m.Interval.Equal(prev.Interval)) {
		changes["refresh_interval"] = m.Interval.ValueInt64()
	}
	if len(changes) > 0 {
		if err := r.client.do(ctx, "PATCH", base, changes, nil); err != nil {
			fail(err)
			return
		}
	}
	if prev == nil || !m.Markup.Equal(prev.Markup) {
		if err := r.client.do(ctx, "PUT", base+"/markup/markup_full", map[string]string{"content": m.Markup.ValueString()}, nil); err != nil {
			fail(err)
			return
		}
	}
	requested := m
	d, err := r.details(ctx, m.ID.ValueInt64())
	if err == nil {
		err = r.read(ctx, &m, d)
	}
	if err != nil {
		fail(err)
		return
	}
	diags.Append(state.Set(ctx, m)...)
	if !requested.Interval.IsUnknown() && !requested.Interval.IsNull() && !requested.Interval.Equal(m.Interval) {
		diags.AddAttributeError(path.Root("refresh_interval"), "Refresh interval was adjusted", "Choose a refresh interval supported by the TRMNL account plan.")
	}
	if !requested.Name.Equal(m.Name) || !requested.Strategy.Equal(m.Strategy) || !requested.Markup.Equal(m.Markup) || !requested.URLs.Equal(m.URLs) {
		diags.AddError("Private plugin differs after saving", "Review the name, strategy, polling configuration and Liquid markup in TRMNL before retrying.")
	}
}

func (r *privatePluginResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, nil)
}

func (r *privatePluginResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prev pluginModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prev)...)
	if !resp.Diagnostics.HasError() {
		r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, &prev)
	}
}

func (r *privatePluginResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var id int64
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	_, err := r.details(ctx, id)
	if errors.Is(err, errNotFound) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot verify private plugin", err.Error())
		return
	}
	var preview struct {
		Placements *[]json.RawMessage `json:"placements"`
	}
	base := pluginPath(id)
	if err := r.client.do(ctx, "GET", base+"/removal_preview", nil, &preview); err != nil {
		resp.Diagnostics.AddError("Cannot check playlist placements", err.Error())
		return
	}
	if preview.Placements == nil || len(*preview.Placements) > 0 {
		resp.Diagnostics.AddError("Cannot safely delete private plugin", "Verify the plugin has no playlist or mashup placements before deleting it.")
		return
	}
	if err := r.client.do(ctx, "DELETE", base, nil, nil); err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("Cannot delete private plugin", err.Error())
	}
}

func (*privatePluginResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importID(ctx, req, resp, "id")
}
