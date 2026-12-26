package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type deviceExchange struct {
	method string
	patch  map[string]any
	status int
	data   string
}

func deviceFixture(t *testing.T, exchanges ...deviceExchange) (*deviceResource, tfsdk.State) {
	t.Helper()
	r := newDeviceResource().(*deviceResource)
	var schema resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &schema)
	if diags := schema.Schema.ValidateImplementation(t.Context()); diags.HasError() {
		t.Fatal(diags)
	}
	state := tfsdk.State{Schema: schema.Schema}
	state.RemoveResource(t.Context())

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		i := int(requests.Add(1)) - 1
		if i >= len(exchanges) || req.Method != exchanges[i].method || req.URL.RequestURI() != "/api/devices/42" {
			t.Errorf("unexpected request %d: %s %s", i+1, req.Method, req.URL.RequestURI())
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		want := exchanges[i]
		if req.Method == "PATCH" {
			var got map[string]any
			if err := json.NewDecoder(req.Body).Decode(&got); err != nil || !reflect.DeepEqual(got, want.patch) {
				t.Errorf("PATCH = %v (decode error: %v), want %v", got, err, want.patch)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(want.status)
		fmt.Fprintf(w, `{"data":%s}`, want.data)
	}))
	t.Cleanup(func() {
		server.Close()
		if got := int(requests.Load()); got != len(exchanges) {
			t.Errorf("got %d requests, want %d", got, len(exchanges))
		}
	})
	r.client = newClient(server.URL+"/api", "test")
	return r, state
}

func deviceTestConfig(t *testing.T, state tfsdk.State, settings map[string]any) tfsdk.Config {
	t.Helper()
	ctx := t.Context()
	if diags := state.Set(ctx, deviceState{DeviceID: 42}); diags.HasError() {
		t.Fatal(diags)
	}
	for name, value := range settings {
		if diags := state.SetAttribute(ctx, path.Root(name), value); diags.HasError() {
			t.Fatal(diags)
		}
	}
	return tfsdk.Config{Raw: state.Raw, Schema: state.Schema}
}

func TestDeviceCreateAndForget(t *testing.T) {
	ctx := t.Context()
	r, state := deviceFixture(t,
		deviceExchange{"GET", nil, 200, `{"id":42,"name":"Desk","model":"og_png","sleep_start_time":1320,"ota_enabled":true,"refresh_interval":900,"auto_advance":true,"management":{"writable_fields":["auto_advance"]}}`},
		deviceExchange{"PATCH", map[string]any{"sleep_start_time": float64(0), "ota_enabled": false, "auto_advance": false}, 200, `{"id":42,"name":"Desk","model":"og_png","sleep_start_time":0,"ota_enabled":false,"refresh_interval":900,"auto_advance":false}`},
	)
	config := deviceTestConfig(t, state, map[string]any{"name": "Desk", "sleep_start_time": int64(0), "ota_enabled": false, "auto_advance": false})
	resp := resource.CreateResponse{State: state}
	r.Create(ctx, resource.CreateRequest{Config: config}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	var got deviceState
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	if got.DeviceID != 42 || got.Model == nil || *got.Model != "og_png" || got.RefreshInterval == nil || *got.RefreshInterval != 900 ||
		got.SleepStartTime == nil || *got.SleepStartTime != 0 || got.SleepEndTime != nil || got.OTAEnabled == nil || *got.OTAEnabled || got.AutoAdvance == nil || *got.AutoAdvance {
		t.Fatalf("unexpected state: %s", resp.State.Raw)
	}
	del := resource.DeleteResponse{State: resp.State}
	r.Delete(ctx, resource.DeleteRequest{State: resp.State}, &del)
	if del.Diagnostics.HasError() {
		t.Fatal(del.Diagnostics)
	}
}

func TestDeviceUpdateLeavesOmittedSettingsAlone(t *testing.T) {
	ctx := t.Context()
	const updated = `{"id":42,"name":"New","refresh_interval":600,"offline_notification_enabled":true}`
	r, state := deviceFixture(t,
		deviceExchange{"GET", nil, 200, `{"id":42,"name":"Old","refresh_interval":600,"offline_notification_enabled":false}`},
		deviceExchange{"PATCH", map[string]any{"name": "New", "offline_notification_enabled": true}, 200, updated},
		deviceExchange{"GET", nil, 200, updated},
	)
	config := deviceTestConfig(t, state, map[string]any{"name": "New", "offline_notification_enabled": true})
	plan := tfsdk.Plan{Schema: state.Schema, Raw: config.Raw}
	if diags := plan.SetAttribute(ctx, path.Root("refresh_interval"), int64(900)); diags.HasError() {
		t.Fatal(diags)
	}
	for range 2 {
		resp := resource.UpdateResponse{State: state}
		r.Update(ctx, resource.UpdateRequest{Config: config, Plan: plan, State: state}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		state = resp.State
	}
}

func TestDeviceImportReadAndDisappearance(t *testing.T) {
	ctx := t.Context()
	r, state := deviceFixture(t,
		deviceExchange{"GET", nil, 200, `{"id":42,"name":"Desk","ble_pairing":{"pop":"unused"}}`},
		deviceExchange{"GET", nil, 404, `null`},
	)
	imp := resource.ImportStateResponse{State: state}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "42"}, &imp)
	if imp.Diagnostics.HasError() {
		t.Fatal(imp.Diagnostics)
	}
	read := resource.ReadResponse{State: imp.State}
	r.Read(ctx, resource.ReadRequest{State: imp.State}, &read)
	if read.Diagnostics.HasError() {
		t.Fatal(read.Diagnostics)
	}
	var got deviceState
	if diags := read.State.Get(ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	if got.Name == nil || *got.Name != "Desk" || got.AutoAdvance != nil || got.OTAEnabled != nil || got.RefreshInterval != nil {
		t.Fatalf("unexpected state: %s", read.State.Raw)
	}
	r.Read(ctx, resource.ReadRequest{State: read.State}, &read)
	if read.Diagnostics.HasError() || !read.State.Raw.IsNull() {
		t.Fatalf("expected 404 to remove device: %v, %s", read.Diagnostics, read.State.Raw)
	}
}

func TestDeviceRejectsUnsafeChanges(t *testing.T) {
	for _, tc := range []struct {
		name string
		get  deviceExchange
	}{
		{"missing device", deviceExchange{"GET", nil, 404, `null`}},
		{"missing ID", deviceExchange{"GET", nil, 200, `{"name":"Old","auto_advance":false}`}},
		{"wrong ID", deviceExchange{"GET", nil, 200, `{"id":43,"name":"Old","auto_advance":false}`}},
		{"missing name", deviceExchange{"GET", nil, 200, `{"id":42,"auto_advance":false}`}},
		{"unsupported auto advance", deviceExchange{"GET", nil, 200, `{"id":42,"name":"Old"}`}},
		{"read-only auto advance", deviceExchange{"GET", nil, 200, `{"id":42,"name":"Old","auto_advance":true,"management":{"writable_fields":["name"]}}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, state := deviceFixture(t, tc.get)
			config := deviceTestConfig(t, state, map[string]any{"name": "New", "auto_advance": false})
			resp := resource.CreateResponse{State: state}
			r.Create(t.Context(), resource.CreateRequest{Config: config}, &resp)
			if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
				t.Fatalf("expected create to fail: %v", resp.Diagnostics)
			}
		})
	}
}

func TestDeviceRejectsIgnoredPatch(t *testing.T) {
	r, state := deviceFixture(t,
		deviceExchange{"GET", nil, 200, `{"id":42,"name":"Old"}`},
		deviceExchange{"PATCH", map[string]any{"name": "New"}, 200, `{"id":42,"name":"Old"}`},
	)
	config := deviceTestConfig(t, state, map[string]any{"name": "New"})
	resp := resource.CreateResponse{State: state}
	r.Create(t.Context(), resource.CreateRequest{Config: config}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected an error when TRMNL ignored the change")
	}
}

func TestDeviceValidation(t *testing.T) {
	r, state := deviceFixture(t)
	for _, tc := range []struct {
		field string
		value any
		valid bool
	}{
		{"device_id", int64(0), false},
		{"device_id", types.Int64Unknown(), true},
		{"refresh_interval", int64(299), false},
		{"refresh_interval", int64(300), true},
		{"refresh_interval", int64(86400), true},
		{"refresh_interval", int64(86401), false},
		{"sleep_start_time", int64(-1), false},
		{"sleep_start_time", int64(0), true},
		{"sleep_end_time", int64(1439), true},
		{"sleep_end_time", int64(1440), false},
	} {
		config := deviceTestConfig(t, state, map[string]any{tc.field: tc.value})
		var resp resource.ValidateConfigResponse
		r.ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: config}, &resp)
		if resp.Diagnostics.HasError() == tc.valid {
			t.Errorf("%s=%v: expected valid=%t, got %v", tc.field, tc.value, tc.valid, resp.Diagnostics)
		}
	}
}
