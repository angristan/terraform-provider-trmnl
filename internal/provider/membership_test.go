package provider

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	membershipCreate = "POST /api/devices/42/playlist_items"
	membershipBody   = `{"plugin_setting_id":11}`
	membershipItem   = `{"id":301,"device_id":42,"plugin_setting_id":11,"mirror":false,"mashup_id":null,"visible":false,"duration":600}`
	membershipOther  = `{"id":302,"device_id":42,"plugin_setting_id":11}`
	membershipList   = `[` + membershipOther + `,` + membershipItem + `]`
	membershipDelete = "DELETE /api/playlists/items/301"
)

// Reuse the strict request sequence checks for the playlist endpoints.
func membershipFixture(t *testing.T, steps ...playlistExchange) (*playlistItemResource, tfsdk.State) {
	t.Helper()
	r := newPlaylistItemResource().(*playlistItemResource)
	r.client = playlistFixture(t, steps...).client
	var resp resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &resp)
	if diags := resp.Schema.ValidateImplementation(t.Context()); diags.HasError() {
		t.Fatal(diags)
	}
	state := tfsdk.State{Schema: resp.Schema}
	if diags := state.Set(t.Context(), membershipModel{
		ID: types.Int64Value(301), DeviceID: types.Int64Value(42), PluginSettingID: types.Int64Value(11),
	}); diags.HasError() {
		t.Fatal(diags)
	}
	return r, state
}

func membershipPlan(t *testing.T, state tfsdk.State) tfsdk.Plan {
	t.Helper()
	plan := tfsdk.Plan{Schema: state.Schema}
	if diags := plan.Set(t.Context(), membershipModel{
		ID: types.Int64Unknown(), DeviceID: types.Int64Value(42), PluginSettingID: types.Int64Value(11),
	}); diags.HasError() {
		t.Fatal(diags)
	}
	return plan
}

func TestPlaylistItemResourceSchema(t *testing.T) {
	r, want := membershipFixture(t)
	var metadata resource.MetadataResponse
	r.Metadata(t.Context(), resource.MetadataRequest{ProviderTypeName: "trmnl"}, &metadata)
	if metadata.TypeName != "trmnl_playlist_item" {
		t.Fatalf("unexpected resource name: %s", metadata.TypeName)
	}
	attrs := want.Schema.(schema.Schema).Attributes
	id := attrs["id"].(schema.Int64Attribute)
	if len(attrs) != 3 || !id.Computed || len(id.PlanModifiers) != 0 {
		t.Fatal("expected exactly three attributes and a computed ID with no plan modifier")
	}
	for name, current := range map[string]int64{"device_id": 42, "plugin_setting_id": 11} {
		field := attrs[name].(schema.Int64Attribute)
		if !field.Required || len(field.PlanModifiers) != 1 {
			t.Fatalf("%s must be required and trigger replacement", name)
		}
		var resp planmodifier.Int64Response
		field.PlanModifiers[0].PlanModifyInt64(t.Context(), planmodifier.Int64Request{
			State: want, StateValue: types.Int64Value(current),
			Plan: membershipPlan(t, want), PlanValue: types.Int64Value(current + 1),
		}, &resp)
		if !resp.RequiresReplace {
			t.Errorf("changing %s must replace the placement", name)
		}
	}
}

func TestPlaylistItemResourceLifecycle(t *testing.T) {
	r, want := membershipFixture(t,
		playlistExchange{request: membershipCreate, body: membershipBody, data: membershipItem},
		playlistExchange{request: playlistListRequest, data: membershipList},
		playlistExchange{request: playlistListRequest, data: membershipList},
		playlistExchange{request: membershipDelete, data: `{"success":true}`},
	)
	create := resource.CreateResponse{State: tfsdk.State{Schema: want.Schema}}
	r.Create(t.Context(), resource.CreateRequest{Plan: membershipPlan(t, want)}, &create)
	if create.Diagnostics.HasError() || !create.State.Raw.Equal(want.Raw) {
		t.Fatalf("create: %v, state: %s", create.Diagnostics, create.State.Raw)
	}
	read := resource.ReadResponse{State: create.State}
	r.Read(t.Context(), resource.ReadRequest{State: create.State}, &read)
	if read.Diagnostics.HasError() || !read.State.Raw.Equal(want.Raw) {
		t.Fatalf("read: %v, state: %s", read.Diagnostics, read.State.Raw)
	}
	var destroy resource.DeleteResponse
	r.Delete(t.Context(), resource.DeleteRequest{State: read.State}, &destroy)
	if destroy.Diagnostics.HasError() {
		t.Fatal(destroy.Diagnostics)
	}
}

func TestPlaylistItemResourceImport(t *testing.T) {
	r, want := membershipFixture(t, playlistExchange{request: playlistListRequest, data: membershipList})
	for _, invalid := range []string{"301", "0/301", "42/-1", "42/x", "42/301/11"} {
		resp := resource.ImportStateResponse{State: tfsdk.State{Schema: want.Schema}}
		r.ImportState(t.Context(), resource.ImportStateRequest{ID: invalid}, &resp)
		if !resp.Diagnostics.HasError() {
			t.Errorf("accepted malformed import ID %q", invalid)
		}
	}
	resp := resource.ImportStateResponse{State: tfsdk.State{Schema: want.Schema}}
	r.ImportState(t.Context(), resource.ImportStateRequest{ID: "42/301"}, &resp)
	if resp.Diagnostics.HasError() || !resp.State.Raw.Equal(want.Raw) {
		t.Fatalf("import: %v, state: %s", resp.Diagnostics, resp.State.Raw)
	}
}

func TestPlaylistItemResourceRejectsUnsafeRecords(t *testing.T) {
	for name, row := range map[string]string{
		"mirror":              `{"id":301,"device_id":42,"plugin_setting_id":11,"mirror":true}`,
		"mashup":              `{"id":301,"device_id":42,"plugin_setting_id":11,"mashup_id":88}`,
		"wrong device":        `{"id":301,"device_id":43,"plugin_setting_id":11}`,
		"missing setting":     `{"id":301,"device_id":42,"plugin_id":11}`,
		"conflicting setting": `{"id":301,"device_id":42,"plugin_setting_id":11,"plugin_setting":{"id":12}}`,
	} {
		t.Run(name, func(t *testing.T) {
			list := playlistExchange{request: playlistListRequest, data: `[` + row + `]`}
			r, state := membershipFixture(t,
				playlistExchange{request: membershipCreate, body: membershipBody, data: row},
				list, list, list,
			)
			create := resource.CreateResponse{State: tfsdk.State{Schema: state.Schema}}
			r.Create(t.Context(), resource.CreateRequest{Plan: membershipPlan(t, state)}, &create)
			if !create.Diagnostics.HasError() {
				t.Error("accepted unexpected POST result")
			}
			imported := resource.ImportStateResponse{State: tfsdk.State{Schema: state.Schema}}
			r.ImportState(t.Context(), resource.ImportStateRequest{ID: "42/301"}, &imported)
			if !imported.Diagnostics.HasError() {
				t.Error("imported unsafe placement")
			}
			checkMembershipRefusesChange(t, r, state)
		})
	}
}

func checkMembershipRefusesChange(t *testing.T, r *playlistItemResource, state tfsdk.State) {
	t.Helper()
	read := resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, &read)
	if !read.Diagnostics.HasError() || !read.State.Raw.Equal(state.Raw) {
		t.Error("refresh must reject conflicting identity and preserve state")
	}
	var destroy resource.DeleteResponse
	r.Delete(t.Context(), resource.DeleteRequest{State: state}, &destroy)
	if !destroy.Diagnostics.HasError() {
		t.Error("destroy accepted unsafe placement")
	}
}

func TestPlaylistItemResourceRefusesChangedSetting(t *testing.T) {
	const otherSetting = `{"id":301,"device_id":42,"plugin_setting_id":12}`
	list := playlistExchange{request: playlistListRequest, data: `[` + otherSetting + `]`}
	r, state := membershipFixture(t, playlistExchange{request: membershipCreate, body: membershipBody, data: otherSetting}, list, list)
	create := resource.CreateResponse{State: tfsdk.State{Schema: state.Schema}}
	r.Create(t.Context(), resource.CreateRequest{Plan: membershipPlan(t, state)}, &create)
	if !create.Diagnostics.HasError() {
		t.Error("accepted a placement for a different plugin setting")
	}
	checkMembershipRefusesChange(t, r, state)
}

func TestPlaylistItemResourceRejectsDuplicateID(t *testing.T) {
	list := playlistExchange{request: playlistListRequest, data: `[` + membershipItem + `,` + membershipItem + `]`}
	r, state := membershipFixture(t, list, list, list)
	imported := resource.ImportStateResponse{State: tfsdk.State{Schema: state.Schema}}
	r.ImportState(t.Context(), resource.ImportStateRequest{ID: "42/301"}, &imported)
	if !imported.Diagnostics.HasError() {
		t.Error("imported duplicate item ID")
	}
	checkMembershipRefusesChange(t, r, state)
}

func TestPlaylistItemResourceMissingNeverAdoptsSibling(t *testing.T) {
	list := playlistExchange{request: playlistListRequest, data: `[` + membershipOther + `]`}
	r, state := membershipFixture(t, list, list, list)
	read := resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, &read)
	if read.Diagnostics.HasError() || !read.State.Raw.IsNull() {
		t.Fatalf("expected missing placement: %v, state: %s", read.Diagnostics, read.State.Raw)
	}
	var destroy resource.DeleteResponse
	r.Delete(t.Context(), resource.DeleteRequest{State: state}, &destroy)
	if destroy.Diagnostics.HasError() {
		t.Fatal(destroy.Diagnostics)
	}
	imported := resource.ImportStateResponse{State: tfsdk.State{Schema: state.Schema}}
	r.ImportState(t.Context(), resource.ImportStateRequest{ID: "42/301"}, &imported)
	if !imported.Diagnostics.HasError() {
		t.Error("imported sibling placement")
	}
}

func TestPlaylistItemResourceDeleteResult(t *testing.T) {
	for _, tc := range []struct {
		name      string
		result    playlistExchange
		wantError bool
	}{
		{"already gone", playlistExchange{request: membershipDelete, status: http.StatusNotFound}, false},
		{"missing confirmation", playlistExchange{request: membershipDelete, data: `{}`}, true},
		{"forbidden", playlistExchange{request: membershipDelete, status: http.StatusForbidden}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, state := membershipFixture(t, playlistExchange{request: playlistListRequest, data: membershipList}, tc.result)
			var resp resource.DeleteResponse
			r.Delete(t.Context(), resource.DeleteRequest{State: state}, &resp)
			if resp.Diagnostics.HasError() != tc.wantError {
				t.Fatalf("want error %t, got %v", tc.wantError, resp.Diagnostics)
			}
		})
	}
}

func TestPlacementAccessDeniedDoesNotForgetItem(t *testing.T) {
	list := playlistExchange{request: playlistListRequest, data: `[]`}
	denied := playlistExchange{request: "GET /api/devices/42", status: 404}
	r, state := membershipFixture(t, list, denied, list, denied)
	checkMembershipRefusesChange(t, r, state)
}
