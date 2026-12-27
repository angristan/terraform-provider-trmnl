package provider

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	transformDetails = "GET /api/plugin_settings/17/details"
	transformGet     = "GET /api/plugin_settings/17/markup/transform_js"
	transformPut     = "PUT /api/plugin_settings/17/markup/transform_js"
	transformBody    = `{"content":"new-source\r\n","language":"node"}`
)

var (
	transformNode     = playlistExchange{request: transformDetails, data: `{"plugin_name":"Private Plugin","transform_runtime":"serverless","serverless_language":"node"}`}
	transformEmpty    = playlistExchange{request: transformGet, data: `{"size":"transform_js","markup":null}`}
	transformOld      = playlistExchange{request: transformGet, data: `{"size":"transform_js","markup":"old-source"}`}
	transformNew      = playlistExchange{request: transformGet, data: `{"size":"transform_js","markup":"new-source\r\n"}`}
	transformWritable = playlistExchange{request: "GET /api/plugin_settings", data: `[{"id":17,"read_only?":false}]`}
	transformSave     = playlistExchange{request: transformPut, body: transformBody, data: `{"success":true}`}
)

func transformFixture(t *testing.T, steps ...playlistExchange) (*pluginTransformResource, tfsdk.Plan) {
	t.Helper()
	r := newPluginTransformResource().(*pluginTransformResource)
	r.client = playlistFixture(t, steps...).client
	var resp resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &resp)
	if d := resp.Schema.ValidateImplementation(t.Context()); d.HasError() {
		t.Fatal(d)
	}
	plan := tfsdk.Plan{Schema: resp.Schema}
	if d := plan.Set(t.Context(), transformModel{types.Int64Value(17), types.StringValue("new-source\r\n")}); d.HasError() {
		t.Fatal(d)
	}
	return r, plan
}

func TestTransformValidation(t *testing.T) {
	r, plan := transformFixture(t)
	attrs := plan.Schema.(schema.Schema).Attributes
	id := attrs["plugin_setting_id"].(schema.Int64Attribute)
	source := attrs["source"].(schema.StringAttribute)
	if len(attrs) != 2 || !id.Required || len(id.PlanModifiers) != 1 || !source.Required || !source.Sensitive {
		t.Fatal("expected a replacement ID and sensitive source")
	}
	for _, tc := range []struct {
		id     types.Int64
		source types.String
		valid  bool
	}{
		{types.Int64Value(0), types.StringValue("value"), false},
		{types.Int64Value(-1), types.StringValue("value"), false},
		{types.Int64Value(17), types.StringValue(" \t\n"), false},
		{types.Int64Value(17), types.StringNull(), false},
		{types.Int64Unknown(), types.StringUnknown(), true},
	} {
		m := transformModel{tc.id, tc.source}
		if (m.validate() == nil) != tc.valid {
			t.Error("unexpected transform validation result")
		}
	}
	for _, id := range []string{"0", "-1", "invalid"} {
		resp := resource.ImportStateResponse{State: tfsdk.State{Schema: plan.Schema}}
		r.ImportState(t.Context(), resource.ImportStateRequest{ID: id}, &resp)
		if !resp.Diagnostics.HasError() {
			t.Error("accepted invalid import ID")
		}
	}
}

func TestTransformCreateAndAdopt(t *testing.T) {
	ctx := t.Context()
	r, plan := transformFixture(t,
		playlistExchange{request: transformDetails, data: `{"plugin_name":"Private Plugin","transform_runtime":"serverless","serverless_language":null}`},
		transformEmpty, transformWritable, transformSave, transformNode, transformNew,
		playlistExchange{request: transformDetails, data: `{"plugin_name":"Private Plugin","transform_runtime":"serverless","serverless_language":"javascript"}`},
		transformNew,
	)
	for range 2 {
		create := resource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
		r.Create(ctx, resource.CreateRequest{Plan: plan}, &create)
		if create.Diagnostics.HasError() || !create.State.Raw.Equal(plan.Raw) {
			t.Fatal("failed to create or adopt matching source")
		}
		var destroy resource.DeleteResponse
		r.Delete(ctx, resource.DeleteRequest{State: create.State}, &destroy)
		if destroy.Diagnostics.HasError() {
			t.Fatal("failed to forget transform")
		}
	}
}

func TestTransformImportAndUpdate(t *testing.T) {
	ctx := t.Context()
	r, plan := transformFixture(t,
		transformNode, transformOld,
		transformNode, transformOld, transformWritable, transformSave, transformNode, transformNew,
		transformNode, transformOld,
		transformNode, transformEmpty,
	)
	state := tfsdk.State{Schema: plan.Schema}
	if d := state.Set(ctx, transformModel{}); d.HasError() {
		t.Fatal(d)
	}
	imported := resource.ImportStateResponse{State: state}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "17"}, &imported)
	if imported.Diagnostics.HasError() {
		t.Fatal("failed to import by plugin setting ID")
	}
	read := resource.ReadResponse{State: imported.State}
	r.Read(ctx, resource.ReadRequest{State: imported.State}, &read)
	var got transformModel
	if read.Diagnostics.HasError() || read.State.Get(ctx, &got).HasError() || got.ID.ValueInt64() != 17 || got.Source.ValueString() != "old-source" {
		t.Fatal("import did not read the existing script")
	}
	update := resource.UpdateResponse{State: read.State}
	r.Update(ctx, resource.UpdateRequest{State: read.State, Plan: plan}, &update)
	if update.Diagnostics.HasError() || !update.State.Raw.Equal(plan.Raw) {
		t.Fatal("failed to update imported transform")
	}
	// A subsequent plan must not overwrite an external edit or deletion.
	if d := plan.Set(ctx, transformModel{got.ID, types.StringValue("next-source")}); d.HasError() {
		t.Fatal(d)
	}
	for range 2 {
		conflict := resource.UpdateResponse{State: update.State}
		r.Update(ctx, resource.UpdateRequest{State: update.State, Plan: plan}, &conflict)
		if !conflict.Diagnostics.HasError() || !conflict.State.Raw.Equal(update.State.Raw) {
			t.Fatal("stale update did not preserve state")
		}
	}
}

func TestTransformMissing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		steps   []playlistExchange
		removed bool
	}{
		{"missing plugin", []playlistExchange{{request: transformDetails, status: 404}}, true},
		{"cleared", []playlistExchange{transformNode, transformEmpty}, true},
		{"empty", []playlistExchange{transformNode, {request: transformGet, data: `{"size":"transform_js","markup":""}`}}, true},
		{"unavailable slot", []playlistExchange{transformNode, {request: transformGet, status: 404}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, plan := transformFixture(t, tc.steps...)
			state := tfsdk.State{Schema: plan.Schema, Raw: plan.Raw}
			resp := resource.ReadResponse{State: state}
			r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
			if resp.Diagnostics.HasError() == tc.removed || resp.State.Raw.IsNull() != tc.removed {
				t.Fatal("unexpected state or diagnostic for missing transform")
			}
		})
	}
}

func TestTransformWriteGuards(t *testing.T) {
	otherRuntime := playlistExchange{request: transformDetails, data: `{"plugin_name":"Private Plugin","transform_runtime":"other","serverless_language":"node"}`}
	for _, tc := range []struct {
		name  string
		steps []playlistExchange
		want  string
	}{
		{"existing", []playlistExchange{transformNode, transformOld}, "Import"},
		{"wrong plugin", []playlistExchange{{request: transformDetails, data: `{"plugin_name":"Other","transform_runtime":"serverless","serverless_language":"node"}`}}, "Private Plugin"},
		{"wrong runtime", []playlistExchange{otherRuntime}, "Serverless"},
		{"wrong language", []playlistExchange{{request: transformDetails, data: `{"plugin_name":"Private Plugin","transform_runtime":"serverless","serverless_language":"python"}`}}, "Serverless"},
		{"missing language", []playlistExchange{{request: transformDetails, data: `{"plugin_name":"Private Plugin","transform_runtime":"serverless"}`}}, "Serverless"},
		{"missing markup", []playlistExchange{transformNode, {request: transformGet, data: `{"size":"transform_js"}`}}, "invalid"},
		{"wrong slot", []playlistExchange{transformNode, {request: transformGet, data: `{"size":"markup_full","markup":null}`}}, "invalid"},
		{"locked", []playlistExchange{transformNode, transformEmpty, {request: "GET /api/plugin_settings", data: `[{"id":17,"read_only?":true}]`}}, "read-only"},
		{"unknown access", []playlistExchange{transformNode, transformEmpty, {request: "GET /api/plugin_settings", data: `[{"id":17}]`}}, "Cannot verify"},
		{"rejected", []playlistExchange{transformNode, transformEmpty, transformWritable, {request: transformPut, body: transformBody, data: `{"success":false,"error":"private-source"}`}}, "rejected"},
		{"runtime changed", []playlistExchange{transformNode, transformEmpty, transformWritable, transformSave, otherRuntime}, "after saving"},
		{"source changed", []playlistExchange{transformNode, transformEmpty, transformWritable, transformSave, transformNode, transformOld}, "differs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, plan := transformFixture(t, tc.steps...)
			resp := resource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
			r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected failure")
			}
			msg := resp.Diagnostics[0].Summary() + " " + resp.Diagnostics[0].Detail()
			if !strings.Contains(msg, tc.want) || strings.Contains(msg, "-source") {
				t.Fatal("unexpected or unsafe diagnostic")
			}
		})
	}
}
