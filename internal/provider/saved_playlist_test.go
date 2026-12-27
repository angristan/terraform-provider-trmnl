package provider

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	savedList  = "GET /api/saved_playlists"
	savedPost  = "POST /api/devices/42/saved_playlists"
	savedBody  = `{"name":"Desk"}`
	savedDesk  = `{"id":21,"name":"Desk","item_count":3}`
	savedOther = `{"id":20,"name":"Other","item_count":0}`
)

func savedPlaylistFixture(t *testing.T, steps ...playlistExchange) (*savedPlaylistResource, tfsdk.Plan) {
	t.Helper()
	r := newSavedPlaylistResource().(*savedPlaylistResource)
	r.client = playlistFixture(t, steps...).client
	var resp resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &resp)
	if diags := resp.Schema.ValidateImplementation(t.Context()); diags.HasError() {
		t.Fatal(diags)
	}
	plan := tfsdk.Plan{Schema: resp.Schema}
	if diags := plan.Set(t.Context(), savedPlaylistModel{
		DeviceID: types.Int64Value(42), Name: types.StringValue(" Desk "),
		ID: types.Int64Unknown(), ItemCount: types.Int64Unknown(),
	}); diags.HasError() {
		t.Fatal(diags)
	}
	return r, plan
}

func TestSavedPlaylistLifecycle(t *testing.T) {
	ctx := t.Context()
	r, plan := savedPlaylistFixture(t,
		playlistExchange{request: savedList, data: `[` + savedOther + `]`},
		playlistExchange{request: savedPost, body: savedBody, data: savedDesk},
		playlistExchange{request: savedList, data: `[` + savedOther + `,{"id":21,"name":"Desk","item_count":0}]`},
	)
	if _, ok := any(r).(resource.ResourceWithImportState); ok {
		t.Fatal("source device is unavailable on import")
	}
	attrs := plan.Schema.(schema.Schema).Attributes
	device := attrs["device_id"].(schema.Int64Attribute)
	name := attrs["name"].(schema.StringAttribute)
	if !device.Required || !name.Required || len(device.PlanModifiers) != 1 || len(name.PlanModifiers) != 1 {
		t.Fatal("both inputs must be required and trigger replacement")
	}
	create := resource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &create)
	want := plan
	if diags := want.SetAttribute(ctx, path.Root("id"), int64(21)); diags.HasError() {
		t.Fatal(diags)
	}
	if diags := want.SetAttribute(ctx, path.Root("item_count"), int64(3)); diags.HasError() {
		t.Fatal(diags)
	}
	if create.Diagnostics.HasError() || !create.State.Raw.Equal(want.Raw) {
		t.Fatalf("create: %v, state: %s", create.Diagnostics, create.State.Raw)
	}
	read := resource.ReadResponse{State: create.State}
	r.Read(ctx, resource.ReadRequest{State: create.State}, &read)
	if diags := want.SetAttribute(ctx, path.Root("item_count"), int64(0)); diags.HasError() {
		t.Fatal(diags)
	}
	if read.Diagnostics.HasError() || !read.State.Raw.Equal(want.Raw) {
		t.Fatalf("read: %v, state: %s", read.Diagnostics, read.State.Raw)
	}
	var destroy resource.DeleteResponse
	r.Delete(ctx, resource.DeleteRequest{State: read.State}, &destroy)
	if destroy.Diagnostics.HasError() {
		t.Fatal(destroy.Diagnostics)
	}
}

func TestSavedPlaylistValidate(t *testing.T) {
	for _, tc := range []struct {
		name   types.String
		device types.Int64
		valid  bool
	}{
		{types.StringValue("   "), types.Int64Value(42), false},
		{types.StringValue(strings.Repeat("é", 81)), types.Int64Value(42), false},
		{types.StringValue(strings.Repeat("é", 80)), types.Int64Value(42), true},
		{types.StringValue("Desk"), types.Int64Value(0), false},
		{types.StringUnknown(), types.Int64Unknown(), true},
	} {
		r, plan := savedPlaylistFixture(t)
		model := savedPlaylistModel{DeviceID: tc.device, Name: tc.name}
		if diags := plan.Set(t.Context(), model); diags.HasError() {
			t.Fatal(diags)
		}
		var resp resource.ValidateConfigResponse
		r.ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: plan.Schema, Raw: plan.Raw}}, &resp)
		if resp.Diagnostics.HasError() == tc.valid {
			t.Errorf("config %+v: %v", model, resp.Diagnostics)
		}
		if !tc.valid || tc.name.IsUnknown() {
			create := resource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
			r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &create)
			if !create.Diagnostics.HasError() {
				t.Errorf("accepted invalid or unresolved plan: %+v", model)
			}
		}
	}
}

func TestSavedPlaylistPreflightFailureNeverWrites(t *testing.T) {
	for name, step := range map[string]playlistExchange{
		"collision":     {data: `[` + savedOther + `,{"id":21,"name":" deSK  ","item_count":1}]`},
		"missing name":  {data: `[{"id":20,"item_count":0}]`},
		"missing count": {data: `[{"id":20,"name":"Other"}]`},
		"duplicate ID":  {data: `[` + savedOther + `,` + savedOther + `]`},
		"unavailable":   {status: http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			step.request = savedList
			r, plan := savedPlaylistFixture(t, step)
			resp := resource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
			r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected a preflight error")
			}
		})
	}
}

func TestSavedPlaylistParallelCreate(t *testing.T) {
	r, plan := savedPlaylistFixture(t,
		playlistExchange{request: savedList, data: `[]`},
		playlistExchange{request: savedPost, body: savedBody, data: savedDesk},
		playlistExchange{request: savedList, data: `[` + savedDesk + `]`},
	)
	results := make(chan bool, 2)
	for range 2 {
		go func() {
			resp := resource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
			r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
			results <- resp.Diagnostics.HasError()
		}()
	}
	if <-results == <-results {
		t.Fatal("expected exactly one successful create")
	}
}

func TestSavedPlaylistFailedSaveNeverRetries(t *testing.T) {
	for name, step := range map[string]playlistExchange{
		"wrong name":    {data: `{"id":21,"name":"Unexpected","item_count":3}`},
		"invalid count": {data: `{"id":21,"name":"Desk","item_count":-1}`},
		"existing ID":   {data: `{"id":20,"name":"Desk","item_count":3}`},
		"server error":  {status: http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			step.request, step.body = savedPost, savedBody
			r, plan := savedPlaylistFixture(t, playlistExchange{request: savedList, data: `[` + savedOther + `]`}, step)
			resp := resource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
			r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected a save error")
			}
		})
	}
}

func TestSavedPlaylistDriftKeepsState(t *testing.T) {
	for name, step := range map[string]playlistExchange{
		"missing":     {data: `[]`},
		"name reused": {data: `[{"id":22,"name":"Desk","item_count":3}]`},
		"renamed":     {data: `[{"id":21,"name":"Other","item_count":3}]`},
		"unavailable": {status: http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			step.request = savedList
			r, plan := savedPlaylistFixture(t, step)
			state := tfsdk.State{Schema: plan.Schema}
			if diags := state.Set(t.Context(), savedPlaylistModel{
				ID: types.Int64Value(21), DeviceID: types.Int64Value(42),
				Name: types.StringValue("Desk"), ItemCount: types.Int64Value(3),
			}); diags.HasError() {
				t.Fatal(diags)
			}
			resp := resource.ReadResponse{State: state}
			r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
			if !resp.Diagnostics.HasError() || !resp.State.Raw.Equal(state.Raw) {
				t.Fatalf("expected refresh to stop with original state: %v, %s", resp.Diagnostics, resp.State.Raw)
			}
		})
	}
}

func TestSavedPlaylistsInventory(t *testing.T) {
	ctx := t.Context()
	d := newSavedPlaylistsSource().(*savedPlaylistsSource)
	var metadata datasource.MetadataResponse
	d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "trmnl"}, &metadata)
	if metadata.TypeName != "trmnl_saved_playlists" {
		t.Fatal(metadata.TypeName)
	}
	var schema datasource.SchemaResponse
	d.Schema(ctx, datasource.SchemaRequest{}, &schema)
	if diags := schema.Schema.ValidateImplementation(ctx); diags.HasError() {
		t.Fatal(diags)
	}
	d.client = playlistFixture(t,
		playlistExchange{request: savedList, data: `[` + savedDesk + `,` + savedOther + `]`},
		playlistExchange{request: savedList, data: `[]`},
	).client
	for _, count := range []int{2, 0} {
		resp := datasource.ReadResponse{State: tfsdk.State{Schema: schema.Schema}}
		d.Read(ctx, datasource.ReadRequest{}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		var rows []savedPlaylistRow
		if diags := resp.State.GetAttribute(ctx, path.Root("items"), &rows); diags.HasError() {
			t.Fatal(diags)
		}
		if rows == nil || len(rows) != count || (count == 2 && (rows[0].ID != 21 || rows[0].Name != "Desk" || *rows[0].ItemCount != 3 || rows[1].ID != 20 || rows[1].Name != "Other" || *rows[1].ItemCount != 0)) {
			t.Fatalf("unexpected inventory: %s", resp.State.Raw)
		}
	}
}

func TestSavedPlaylistReplacementName(t *testing.T) {
	ctx := t.Context()
	r, plan := savedPlaylistFixture(t)
	state := tfsdk.State{Schema: plan.Schema, Raw: plan.Raw}
	for _, tc := range []struct {
		id   int64
		name string
		fail bool
	}{
		{42, " Desk ", false}, {43, " Desk ", true}, {42, "Desk", true}, {42, "desk", true}, {43, "Office", false},
	} {
		if d := plan.SetAttribute(ctx, path.Root("device_id"), tc.id); d.HasError() {
			t.Fatal(d)
		}
		if d := plan.SetAttribute(ctx, path.Root("name"), tc.name); d.HasError() {
			t.Fatal(d)
		}
		var resp resource.ModifyPlanResponse
		r.ModifyPlan(ctx, resource.ModifyPlanRequest{State: state, Plan: plan}, &resp)
		if resp.Diagnostics.HasError() != tc.fail {
			t.Fatalf("%+v: %v", tc, resp.Diagnostics)
		}
	}
}
