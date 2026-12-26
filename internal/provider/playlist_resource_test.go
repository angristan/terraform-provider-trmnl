package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	playlistListRequest = "GET /api/devices/42/playlist_items"
	playlistBefore      = `[
		{"id":302,"device_id":42,"plugin_setting_id":11,"row_order":20,"visible":false,"duration":null},
		{"id":301,"device_id":42,"plugin_setting_id":11,"row_order":10,"visible":true,"duration":900}
	]`
	playlistAfter = `[
		{"id":302,"device_id":42,"row_order":10,"visible":true,"duration":1800},
		{"id":301,"device_id":42,"row_order":20,"visible":false,"duration":null}
	]`
)

type playlistExchange struct {
	request string
	body    string
	data    string
	status  int
}

// Reject any extra request, including writes after an inventory mismatch.
func playlistFixture(t *testing.T, steps ...playlistExchange) *playlistResource {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		i := int(calls.Add(1)) - 1
		request := req.Method + " " + req.URL.RequestURI()
		if i >= len(steps) || steps[i].request != request {
			t.Errorf("unexpected request %d: %s", i+1, request)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		step := steps[i]
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if len(body) != 0 || step.body != "" {
			var got, want any
			if json.Unmarshal(body, &got) != nil || json.Unmarshal([]byte(step.body), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s: got body %s, want %s", request, body, step.body)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if step.status != 0 {
			w.WriteHeader(step.status)
			io.WriteString(w, `{"error":"request failed"}`)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, step.data)
	}))
	t.Cleanup(func() {
		server.Close()
		if got := int(calls.Load()); got != len(steps) {
			t.Errorf("got %d requests, want %d", got, len(steps))
		}
	})
	r := newPlaylistResource().(*playlistResource)
	r.client = newClient(server.URL+"/api", "test-token")
	return r
}

func playlistPlan(t *testing.T, r *playlistResource, items ...playlistResourceItem) tfsdk.Plan {
	t.Helper()
	var resp resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &resp)
	if diags := resp.Schema.ValidateImplementation(t.Context()); diags.HasError() {
		t.Fatal(diags)
	}
	plan := tfsdk.Plan{Schema: resp.Schema}
	if diags := plan.Set(t.Context(), playlistResourceModel{DeviceID: 42, Items: items}); diags.HasError() {
		t.Fatal(diags)
	}
	return plan
}

func TestPlaylistResourceAdoptsAndApplies(t *testing.T) {
	r := playlistFixture(t,
		playlistExchange{request: playlistListRequest, data: playlistBefore},
		playlistExchange{request: "PUT /api/devices/42/playlist_items/order", body: `{"playlist_item_ids":[302,301]}`, data: `{"success":true}`},
		playlistExchange{request: "PATCH /api/playlists/items/302", body: `{"visible":true,"duration":1800}`, data: `{"id":302}`},
		playlistExchange{request: "PATCH /api/playlists/items/301", body: `{"visible":false,"duration":null}`, data: `{"id":301}`},
		playlistExchange{request: playlistListRequest, data: playlistAfter},
		playlistExchange{request: playlistListRequest, data: playlistAfter},
	)
	plan := playlistPlan(t, r,
		playlistResourceItem{ID: 302, Visible: true, Duration: types.Int64Value(1800)},
		playlistResourceItem{ID: 301, Visible: false},
	)
	create := resource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
	r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &create)
	if create.Diagnostics.HasError() || !create.State.Raw.Equal(plan.Raw) {
		t.Fatalf("create: %v, state: %s", create.Diagnostics, create.State.Raw)
	}

	update := resource.UpdateResponse{State: create.State}
	r.Update(t.Context(), resource.UpdateRequest{Plan: plan, State: create.State}, &update)
	if update.Diagnostics.HasError() || !update.State.Raw.Equal(plan.Raw) {
		t.Fatalf("idempotent update: %v, state: %s", update.Diagnostics, update.State.Raw)
	}
	var destroy resource.DeleteResponse
	r.Delete(t.Context(), resource.DeleteRequest{State: update.State}, &destroy)
	if destroy.Diagnostics.HasError() {
		t.Fatal(destroy.Diagnostics)
	}
}

func TestPlaylistResourceImportAndRefresh(t *testing.T) {
	r := playlistFixture(t,
		playlistExchange{request: playlistListRequest, data: playlistBefore},
		playlistExchange{request: playlistListRequest, data: `[]`},
		playlistExchange{request: "GET /api/devices/42", data: `{"id":42}`},
		playlistExchange{request: playlistListRequest, data: `[]`},
		playlistExchange{request: "GET /api/devices/42", status: http.StatusNotFound},
	)
	want := playlistPlan(t, r,
		playlistResourceItem{ID: 301, Visible: true, Duration: types.Int64Value(900)},
		playlistResourceItem{ID: 302, Visible: false},
	)
	imported := resource.ImportStateResponse{State: tfsdk.State{Schema: want.Schema}}
	imported.State.RemoveResource(t.Context())
	r.ImportState(t.Context(), resource.ImportStateRequest{ID: "42"}, &imported)
	if imported.Diagnostics.HasError() {
		t.Fatal(imported.Diagnostics)
	}
	refresh := func(state tfsdk.State) tfsdk.State {
		t.Helper()
		resp := resource.ReadResponse{State: state}
		r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		return resp.State
	}
	state := refresh(imported.State)
	if !state.Raw.Equal(want.Raw) {
		t.Fatalf("imported playlist: %s, want %s", state.Raw, want.Raw)
	}
	state = refresh(state)
	if !state.Raw.Equal(playlistPlan(t, r, []playlistResourceItem{}...).Raw) {
		t.Fatalf("expected empty playlist, got %s", state.Raw)
	}
	denied := resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, &denied)
	if !denied.Diagnostics.HasError() || !denied.State.Raw.Equal(state.Raw) {
		t.Fatal("inaccessible device lost playlist state")
	}
}

func TestPlaylistResourceRejectsInventoryMismatchBeforeWrites(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remote string
		ids    []int64
	}{
		{"hidden item omitted", playlistBefore, []int64{301}},
		{"wrong ID with same length", playlistBefore, []int64{301, 999}},
		{"unknown extra item", playlistBefore, []int64{301, 302, 999}},
		{"empty list cannot clear", playlistBefore, []int64{}},
		{"duplicate API item", `[{"id":301,"visible":true},{"id":301,"visible":false}]`, []int64{301, 302}},
		{"wrong device", `[{"id":301,"device_id":99,"visible":true}]`, []int64{301}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := playlistFixture(t, playlistExchange{request: playlistListRequest, data: tc.remote})
			items := make([]playlistResourceItem, len(tc.ids))
			for i, id := range tc.ids {
				items[i] = playlistResourceItem{ID: id, Visible: false}
			}
			plan := playlistPlan(t, r, items...)
			resp := resource.UpdateResponse{State: tfsdk.State{Schema: plan.Schema}}
			r.Update(t.Context(), resource.UpdateRequest{Plan: plan}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected inventory error")
			}
		})
	}
}

func TestPlaylistResourceValidatesBeforeRequests(t *testing.T) {
	r := playlistFixture(t)
	for _, items := range [][]playlistResourceItem{
		{{ID: 301}, {ID: 301, Visible: true}},
		{{ID: 0}},
		{{ID: 301, Duration: types.Int64Value(-1)}},
	} {
		plan := playlistPlan(t, r, items...)
		config := tfsdk.Config{Schema: plan.Schema, Raw: plan.Raw}
		var validation resource.ValidateConfigResponse
		r.ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: config}, &validation)
		if !validation.Diagnostics.HasError() {
			t.Errorf("validation accepted invalid items: %v", items)
		}
		resp := resource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
		r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
		if !resp.Diagnostics.HasError() {
			t.Errorf("create accepted invalid items: %v", items)
		}
	}
}

func TestPlaylistResourceVerifiesWrites(t *testing.T) {
	r := playlistFixture(t,
		playlistExchange{request: playlistListRequest, data: playlistBefore},
		playlistExchange{request: "PATCH /api/playlists/items/302", body: `{"visible":true}`, data: `{"id":302}`},
		playlistExchange{request: playlistListRequest, data: playlistBefore},
	)
	plan := playlistPlan(t, r,
		playlistResourceItem{ID: 301, Visible: true, Duration: types.Int64Value(900)},
		playlistResourceItem{ID: 302, Visible: true},
	)
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: plan.Schema}}
	r.Update(t.Context(), resource.UpdateRequest{Plan: plan}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected an error when the API did not apply the patch")
	}
}

func TestPlaylistResourceStopsIfReorderRejected(t *testing.T) {
	// TRMNL also checks the inventory on PUT. A concurrent addition can invalidate the list.
	r := playlistFixture(t,
		playlistExchange{request: playlistListRequest, data: playlistBefore},
		playlistExchange{request: "PUT /api/devices/42/playlist_items/order", body: `{"playlist_item_ids":[302,301]}`, status: http.StatusUnprocessableEntity},
	)
	plan := playlistPlan(t, r,
		playlistResourceItem{ID: 302, Visible: true},
		playlistResourceItem{ID: 301, Visible: false},
	)
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: plan.Schema}}
	r.Update(t.Context(), resource.UpdateRequest{Plan: plan}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected reorder failure")
	}
}
