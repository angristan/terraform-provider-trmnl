package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	mashupTestItem        = `{"id":91,"device_id":42,"mashup_id":73}`
	mashupTestList        = `[{"id":73,"device_id":42,"mashup_id":null},` + mashupTestItem + `]`
	mashupTestDetails     = `{"id":73,"layout":"1Lx1R","contents":{"a":101},"version":"v1"}`
	mashupTestListRequest = "GET /api/devices/42/playlist_items"
)

type mashupCall struct {
	request, body string
	status        int
	data          string
}

// Assert every call, including that no extra writes occur after a conflict.
func mashupTestResource(t *testing.T, calls ...mashupCall) (*mashupResource, schema.Schema) {
	t.Helper()
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		i := int(count.Add(1)) - 1
		request := req.Method + " " + req.URL.RequestURI()
		if i >= len(calls) || request != calls[i].request {
			t.Errorf("unexpected request %d: %s", i, request)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		call := calls[i]
		if call.body != "" {
			var got, want any
			if json.NewDecoder(req.Body).Decode(&got) != nil || json.Unmarshal([]byte(call.body), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s body = %v, want %s", request, got, call.body)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(call.status)
		fmt.Fprintf(w, `{"data":%s}`, call.data)
	}))
	t.Cleanup(func() {
		server.Close()
		if got := int(count.Load()); got != len(calls) {
			t.Errorf("got %d requests, want %d", got, len(calls))
		}
	})
	r := newMashupResource().(*mashupResource)
	r.client = newClient(server.URL+"/api", "test")
	var resp resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &resp)
	checkMashupDiags(t, resp.Diagnostics)
	checkMashupDiags(t, resp.Schema.ValidateImplementation(t.Context()))
	return r, resp.Schema
}

func checkMashupDiags(t *testing.T, d diag.Diagnostics) {
	t.Helper()
	if d.HasError() {
		t.Fatal(d)
	}
}

func mashupTestModel() mashupModel {
	return mashupModel{
		DeviceID: types.Int64Value(42), ID: types.Int64Value(73), PlaylistItemID: types.Int64Value(91),
		Layout: types.StringValue("1Lx1R"), Version: types.StringValue("v1"),
		Contents: types.MapValueMust(types.Int64Type, map[string]attr.Value{"a": types.Int64Value(101)}),
	}
}

func TestMashupCreateAndUpdate(t *testing.T) {
	r, s := mashupTestResource(t,
		mashupCall{"POST /api/devices/42/mashups", `{"layout":"1Lx1R","contents":{"a":101}}`, 200, mashupTestItem},
		mashupCall{"GET /api/mashups/73", "", 200, mashupTestDetails},
		mashupCall{mashupTestListRequest, "", 200, mashupTestList},
		mashupCall{"PATCH /api/mashups/73", `{"contents":{"a":103,"b":102},"version":"v1"}`, 200,
			`{"id":73,"layout":"1Lx1R","contents":{"a":103,"b":102},"version":"v2"}`},
	)
	ctx := t.Context()
	model := mashupTestModel()
	model.ID, model.PlaylistItemID, model.Version = types.Int64Unknown(), types.Int64Unknown(), types.StringUnknown()
	plan := tfsdk.Plan{Schema: s}
	checkMashupDiags(t, plan.Set(ctx, &model))
	created := resource.CreateResponse{State: tfsdk.State{Schema: s}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &created)
	checkMashupDiags(t, created.Diagnostics)
	checkMashupDiags(t, created.State.Get(ctx, &model))
	if model.ID.ValueInt64() != 73 || model.PlaylistItemID.ValueInt64() != 91 || model.Version.ValueString() != "v1" {
		t.Fatalf("unexpected created state: %+v", model)
	}

	model.Contents = types.MapValueMust(types.Int64Type, map[string]attr.Value{"a": types.Int64Value(103), "b": types.Int64Value(102)})
	model.Version = types.StringUnknown()
	checkMashupDiags(t, plan.Set(ctx, &model))
	updated := resource.UpdateResponse{State: created.State}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: created.State}, &updated)
	checkMashupDiags(t, updated.Diagnostics)
	var got mashupModel
	checkMashupDiags(t, updated.State.Get(ctx, &got))
	if !got.Contents.Equal(model.Contents) || got.Version.ValueString() != "v2" || got.PlaylistItemID.ValueInt64() != 91 {
		t.Fatalf("unexpected updated state: %+v", got)
	}
}

func TestMashupVersionProtection(t *testing.T) {
	for _, version := range []string{"", "stale"} {
		t.Run("version="+version, func(t *testing.T) {
			var calls []mashupCall
			if version != "" {
				calls = []mashupCall{
					{mashupTestListRequest, "", 200, mashupTestList},
					{"PATCH /api/mashups/73", `{"contents":{"a":102},"version":"stale"}`, 409, `null`},
				}
			}
			r, s := mashupTestResource(t, calls...)
			ctx := t.Context()
			model := mashupTestModel()
			model.Version = types.StringValue(version)
			state := tfsdk.State{Schema: s}
			checkMashupDiags(t, state.Set(ctx, &model))
			model.Version = types.StringUnknown()
			model.Contents = types.MapValueMust(types.Int64Type, map[string]attr.Value{"a": types.Int64Value(102)})
			plan := tfsdk.Plan{Schema: s}
			checkMashupDiags(t, plan.Set(ctx, &model))
			resp := resource.UpdateResponse{State: state}
			r.Update(ctx, resource.UpdateRequest{State: state, Plan: plan}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected update failure")
			}
		})
	}
}

func TestMashupImportReadAndDestroy(t *testing.T) {
	r, s := mashupTestResource(t,
		mashupCall{mashupTestListRequest, "", 200, mashupTestList},
		mashupCall{mashupTestListRequest, "", 200, mashupTestList},
		mashupCall{"GET /api/mashups/73", "", 200, mashupTestDetails},
		mashupCall{mashupTestListRequest, "", 200, mashupTestList},
		mashupCall{"DELETE /api/playlists/items/91", "", 200, `{"success":true}`},
	)
	ctx := t.Context()
	imp := resource.ImportStateResponse{State: tfsdk.State{Schema: s}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "42/73"}, &imp)
	checkMashupDiags(t, imp.Diagnostics)
	read := resource.ReadResponse{State: imp.State}
	r.Read(ctx, resource.ReadRequest{State: imp.State}, &read)
	checkMashupDiags(t, read.Diagnostics)
	var got mashupModel
	checkMashupDiags(t, read.State.Get(ctx, &got))
	if got.PlaylistItemID.ValueInt64() != 91 || got.ID.ValueInt64() != 73 || got.DeviceID.ValueInt64() != 42 || !got.Contents.Equal(mashupTestModel().Contents) || got.Version.ValueString() != "v1" {
		t.Fatalf("unexpected import: %+v", got)
	}
	destroy := resource.DeleteResponse{State: read.State}
	r.Delete(ctx, resource.DeleteRequest{State: read.State}, &destroy)
	checkMashupDiags(t, destroy.Diagnostics)
}

func TestMashupImportRejectsInvalidOrAmbiguousIDs(t *testing.T) {
	for _, tc := range []struct{ id, list string }{
		{"73", ""}, {"42/73/91", ""}, {"0/73", ""}, {"42/-1", ""}, {"42/a", ""},
		{"42/73", `[]`},
		{"42/73", `[` + mashupTestItem + `,{"id":92,"device_id":42,"mashup_id":73}]`},
	} {
		t.Run(tc.id, func(t *testing.T) {
			var calls []mashupCall
			if tc.list != "" {
				calls = []mashupCall{{mashupTestListRequest, "", 200, tc.list}}
				if tc.list == "[]" {
					calls = append(calls, mashupCall{"GET /api/devices/42", "", 200, `{"id":42}`})
				}
			}
			r, s := mashupTestResource(t, calls...)
			resp := resource.ImportStateResponse{State: tfsdk.State{Schema: s}}
			r.ImportState(t.Context(), resource.ImportStateRequest{ID: tc.id}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected import error")
			}
		})
	}
}

func TestMashupReadMissing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		calls []mashupCall
	}{
		{"playlist item", []mashupCall{{mashupTestListRequest, "", 200, `[]`}, {"GET /api/devices/42", "", 200, `{"id":42}`}}},
		{"access", []mashupCall{{mashupTestListRequest, "", 200, `[]`}, {"GET /api/devices/42", "", 404, `null`}}},
		{"mashup", []mashupCall{
			{mashupTestListRequest, "", 200, mashupTestList},
			{"GET /api/mashups/73", "", 404, `null`},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s := mashupTestResource(t, tc.calls...)
			state := tfsdk.State{Schema: s}
			checkMashupDiags(t, state.Set(t.Context(), mashupTestModel()))
			resp := resource.ReadResponse{State: state}
			r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
			if tc.name != "playlist item" {
				if !resp.Diagnostics.HasError() || !resp.State.Raw.Equal(state.Raw) {
					t.Error("lost state after failed access check")
				}
				return
			}
			checkMashupDiags(t, resp.Diagnostics)
			if !resp.State.Raw.IsNull() {
				t.Fatal("expected missing resource to be removed from state")
			}
		})
	}
}

func TestMashupDeleteSafety(t *testing.T) {
	for _, tc := range []struct {
		name, list string
		wantError  bool
	}{
		{"missing state ID", "", true},
		{"empty playlist", `[]`, false},
		{"another item for same mashup", `[{"id":92,"device_id":42,"mashup_id":73}]`, false},
		{"different mashup", `[{"id":91,"device_id":42,"mashup_id":74}]`, true},
		{"different device", `[{"id":91,"device_id":43,"mashup_id":73}]`, true},
		{"plain plugin", `[{"id":91,"device_id":42,"plugin_setting_id":73}]`, true},
		{"mirror", `[{"id":91,"device_id":42,"mashup_id":73,"mirror":true}]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := mashupTestModel()
			var calls []mashupCall
			if tc.list == "" {
				model.PlaylistItemID = types.Int64Null()
			} else {
				calls = []mashupCall{{mashupTestListRequest, "", 200, tc.list}}
				if tc.list == "[]" {
					calls = append(calls, mashupCall{"GET /api/devices/42", "", 200, `{"id":42}`})
				}
			}
			r, s := mashupTestResource(t, calls...)
			state := tfsdk.State{Schema: s}
			checkMashupDiags(t, state.Set(t.Context(), &model))
			resp := resource.DeleteResponse{State: state}
			r.Delete(t.Context(), resource.DeleteRequest{State: state}, &resp)
			if resp.Diagnostics.HasError() != tc.wantError {
				t.Fatalf("diagnostics: %v", resp.Diagnostics)
			}
		})
	}
}

func TestMashupLayoutValidation(t *testing.T) {
	r, s := mashupTestResource(t)
	for _, tc := range []struct {
		layout, key string
		value       types.Int64
		valid       bool
	}{
		{"1Tx1B", "b", types.Int64Value(1), true},
		{"1Lx1R", "a", types.Int64Unknown(), true},
		{"1Tx2B", "c", types.Int64Value(1), true},
		{"2Tx1B", "c", types.Int64Value(1), true},
		{"1Lx2R", "c", types.Int64Value(1), true},
		{"2Lx1R", "c", types.Int64Value(1), true},
		{"2x2", "d", types.Int64Value(1), true},
		{"1x1", "a", types.Int64Value(1), false},
		{"3x3", "a", types.Int64Value(1), false},
		{"1Lx1R", "c", types.Int64Unknown(), false},
		{"2x2", "ab", types.Int64Value(1), false},
		{"2x2", "a", types.Int64Null(), false},
		{"2x2", "a", types.Int64Value(0), false},
	} {
		model := mashupTestModel()
		model.Layout = types.StringValue(tc.layout)
		model.Contents = types.MapValueMust(types.Int64Type, map[string]attr.Value{tc.key: tc.value})
		plan := tfsdk.Plan{Schema: s}
		checkMashupDiags(t, plan.Set(t.Context(), &model))
		var resp resource.ValidateConfigResponse
		r.ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: s, Raw: plan.Raw}}, &resp)
		if resp.Diagnostics.HasError() == tc.valid {
			t.Errorf("%+v: %v", tc, resp.Diagnostics)
		}
	}
}

func TestMashupReplacementOnPositionRemoval(t *testing.T) {
	_, s := mashupTestResource(t)
	modifier := s.Attributes["contents"].(schema.MapAttribute).PlanModifiers[0]
	model := mashupTestModel()
	state := tfsdk.State{Schema: s}
	checkMashupDiags(t, state.Set(t.Context(), &model))
	for _, tc := range []struct {
		next    types.Map
		replace bool
	}{
		{types.MapValueMust(types.Int64Type, map[string]attr.Value{"a": types.Int64Unknown(), "b": types.Int64Value(9)}), false},
		{types.MapValueMust(types.Int64Type, map[string]attr.Value{"b": types.Int64Value(9)}), true},
		{types.MapUnknown(types.Int64Type), true},
	} {
		req := planmodifier.MapRequest{
			State: state, StateValue: model.Contents, Plan: tfsdk.Plan{Schema: s, Raw: state.Raw}, PlanValue: tc.next,
		}
		var resp planmodifier.MapResponse
		modifier.PlanModifyMap(t.Context(), req, &resp)
		checkMashupDiags(t, resp.Diagnostics)
		if resp.RequiresReplace != tc.replace {
			t.Errorf("planned %v: got replacement=%v", tc.next, resp.RequiresReplace)
		}
	}
}
