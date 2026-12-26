package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestMarkupValidation(t *testing.T) {
	for _, tc := range []struct {
		id     int64
		values map[string]attr.Value
		valid  bool
	}{
		{0, map[string]attr.Value{"full": types.StringValue("body")}, false},
		{1, nil, false},
		{1, map[string]attr.Value{"transform": types.StringValue("body")}, false},
		{1, map[string]attr.Value{"shared": types.StringNull()}, false},
		{1, map[string]attr.Value{"full": types.StringValue(" \n")}, false},
		{1, map[string]attr.Value{"half_vertical": types.StringUnknown()}, true},
	} {
		m := markupModel{types.Int64Value(tc.id), types.MapValueMust(types.StringType, tc.values)}
		if (m.validate() == nil) != tc.valid {
			t.Errorf("unexpected validation for %v", tc)
		}
	}
}

func TestMarkupLifecycle(t *testing.T) {
	ctx := t.Context()
	var mu sync.Mutex
	remote := map[string]any{"full": "Full\r\n", "half_horizontal": "Wide", "half_vertical": "Tall", "quadrant": nil, "shared": ""}
	writes := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if req.Method == "GET" && req.URL.Path == "/plugin_settings/17/details" {
			fmt.Fprint(w, `{"data":{"plugin_name":"Private Plugin","strategy":"polling","settings":{"polling_verb":"post"}}}`)
			return
		}
		size := strings.TrimPrefix(req.URL.Path, "/plugin_settings/17/markup/markup_")
		if _, ok := remote[size]; !ok {
			t.Errorf("unexpected request %s", req.URL.Path)
			w.WriteHeader(404)
			return
		}
		switch req.Method {
		case "GET":
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"size": "markup_" + size, "markup": remote[size], "shared_markup": "ignore me"}})
		case "PUT":
			var body map[string]string
			if json.NewDecoder(req.Body).Decode(&body) != nil || len(body) != 1 || body["content"] == "" {
				t.Error("wrong body")
				w.WriteHeader(422)
				return
			}
			writes = append(writes, size)
			remote[size] = body["content"]
			fmt.Fprint(w, `{"data":{"success":true}}`)
		default:
			t.Error("unexpected mutation")
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	r := &pluginMarkupResource{resourceBase{client: newClient(server.URL, "test")}}
	var schema resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schema)
	state := tfsdk.State{Schema: schema.Schema}
	if d := state.Set(ctx, markupModel{Templates: types.MapNull(types.StringType)}); d.HasError() {
		t.Fatal(d)
	}
	imported := resource.ImportStateResponse{State: state}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "17"}, &imported)
	if imported.Diagnostics.HasError() {
		t.Fatal(imported.Diagnostics)
	}
	refresh := func(prev tfsdk.State) (tfsdk.State, markupModel) {
		t.Helper()
		read := resource.ReadResponse{State: prev}
		r.Read(ctx, resource.ReadRequest{State: prev}, &read)
		if read.Diagnostics.HasError() {
			t.Fatal(read.Diagnostics)
		}
		var got markupModel
		if d := read.State.Get(ctx, &got); d.HasError() {
			t.Fatal(d)
		}
		return read.State, got
	}
	state, initial := refresh(imported.State)
	if initial.ID.ValueInt64() != 17 || len(initial.Templates.Elements()) != 3 || !initial.Templates.Elements()["full"].Equal(types.StringValue("Full\r\n")) {
		t.Fatal("incorrect import")
	}
	desired := initial.Templates.Elements()
	delete(desired, "half_vertical")
	desired["quadrant"] = types.StringValue("Square")
	desired["shared"] = types.StringValue("{% template header %}Hello{% endtemplate %}")
	model := markupModel{initial.ID, types.MapValueMust(types.StringType, desired)}
	plan := tfsdk.Plan{Schema: schema.Schema}
	if d := plan.Set(ctx, model); d.HasError() {
		t.Fatal(d)
	}
	updated := resource.UpdateResponse{State: state}
	r.Update(ctx, resource.UpdateRequest{State: state, Plan: plan}, &updated)
	if updated.Diagnostics.HasError() {
		t.Fatal(updated.Diagnostics)
	}
	state, got := refresh(updated.State)
	if !got.Templates.Equal(model.Templates) {
		t.Fatal("omitted template came back or content differs")
	}
	created := resource.CreateResponse{State: tfsdk.State{Schema: schema.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &created)
	if created.Diagnostics.HasError() {
		t.Fatal(created.Diagnostics)
	}
	mu.Lock()
	remote["full"] = "External edit"
	mu.Unlock()
	conflict := resource.UpdateResponse{State: state}
	changed := model.Templates.Elements()
	changed["full"] = types.StringValue("Planned edit")
	if d := plan.Set(ctx, markupModel{model.ID, types.MapValueMust(types.StringType, changed)}); d.HasError() {
		t.Fatal(d)
	}
	r.Update(ctx, resource.UpdateRequest{State: state, Plan: plan}, &conflict)
	if !conflict.Diagnostics.HasError() {
		t.Fatal("overwrote concurrent edit")
	}
	_, drift := refresh(state)
	if !drift.Templates.Elements()["full"].Equal(types.StringValue("External edit")) {
		t.Fatal("missed drift")
	}
	// If a managed template disappears, keep its key to detect a restoration
	// between refresh and apply.
	mu.Lock()
	remote["full"] = nil
	remote["quadrant"] = ""
	mu.Unlock()
	missing, empty := refresh(state)
	if !empty.Templates.Elements()["full"].IsNull() || !empty.Templates.Elements()["quadrant"].Equal(types.StringValue("")) {
		t.Fatal("lost ownership of missing or empty template")
	}
	mu.Lock()
	remote["full"] = "Restored"
	mu.Unlock()
	restored := resource.UpdateResponse{State: missing}
	r.Update(ctx, resource.UpdateRequest{State: missing, Plan: plan}, &restored)
	if !restored.Diagnostics.HasError() {
		t.Fatal("overwrote restored template")
	}
	r.Delete(ctx, resource.DeleteRequest{State: state}, &resource.DeleteResponse{})
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(writes, ",") != "shared,quadrant" || remote["half_vertical"] != "Tall" {
		t.Fatalf("unexpected writes: %v", writes)
	}
}

func TestMarkupWriteFailure(t *testing.T) {
	for _, mode := range []string{"rejected", "lost", "malformed", "wrong size", "wrong plugin"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.Method + " " + req.URL.Path {
				case "GET /plugin_settings/17/details":
					if mode == "wrong plugin" {
						fmt.Fprint(w, `{"data":{"plugin_name":"Other"}}`)
						return
					}
					fmt.Fprint(w, `{"data":{"plugin_name":"Private Plugin"}}`)
				case "GET /plugin_settings/17/markup/markup_full":
					switch mode {
					case "malformed":
						fmt.Fprint(w, `{"data":{"size":"markup_full"}}`)
					case "wrong size":
						fmt.Fprint(w, `{"data":{"size":"markup_shared","markup":null}}`)
					default:
						fmt.Fprint(w, `{"data":{"size":"markup_full","markup":"old"}}`)
					}
				case "PUT /plugin_settings/17/markup/markup_full":
					if mode == "rejected" {
						http.Error(w, "private-source", 422)
						return
					}
					if mode != "lost" {
						t.Error("unsafe write")
					}
					fmt.Fprint(w, `{"data":{"success":true}}`)
				default:
					t.Error("unexpected request")
					w.WriteHeader(400)
				}
			}))
			defer s.Close()
			r := &pluginMarkupResource{resourceBase{client: newClient(s.URL, "test")}}
			var schema resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schema)
			plan := tfsdk.Plan{Schema: schema.Schema}
			model := markupModel{types.Int64Value(17), types.MapValueMust(types.StringType, map[string]attr.Value{"full": types.StringValue("private-source")})}
			if d := plan.Set(ctx, model); d.HasError() {
				t.Fatal(d)
			}
			resp := resource.CreateResponse{State: tfsdk.State{Schema: schema.Schema}}
			r.Create(ctx, resource.CreateRequest{Plan: plan}, &resp)
			if !resp.Diagnostics.HasError() || strings.Contains(fmt.Sprint(resp.Diagnostics), "private-source") {
				t.Fatal("missing or unsafe diagnostics")
			}
		})
	}
}

func TestMarkupPartialCreateRetry(t *testing.T) {
	ctx := t.Context()
	var mu sync.Mutex
	remote := map[string]string{}
	var writes []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if req.Method == "GET" && req.URL.Path == "/plugin_settings/17/details" {
			fmt.Fprint(w, `{"data":{"plugin_name":"Private Plugin"}}`)
			return
		}
		size := strings.TrimPrefix(req.URL.Path, "/plugin_settings/17/markup/markup_")
		switch req.Method {
		case "GET":
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"size": "markup_" + size, "markup": remote[size]}})
		case "PUT":
			writes = append(writes, size)
			if len(writes) == 2 {
				w.WriteHeader(422)
				return
			}
			var body map[string]string
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			remote[size] = body["content"]
			fmt.Fprint(w, `{"data":{"success":true}}`)
		default:
			t.Error("unexpected request")
			w.WriteHeader(400)
		}
	}))
	defer s.Close()
	r := &pluginMarkupResource{resourceBase{client: newClient(s.URL, "test")}}
	var schema resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schema)
	plan := tfsdk.Plan{Schema: schema.Schema}
	model := markupModel{types.Int64Value(17), types.MapValueMust(types.StringType, map[string]attr.Value{
		"shared": types.StringValue("Partial"), "full": types.StringValue("Full"),
	})}
	if d := plan.Set(ctx, model); d.HasError() {
		t.Fatal(d)
	}
	for i := range 2 {
		resp := resource.CreateResponse{State: tfsdk.State{Schema: schema.Schema}}
		r.Create(ctx, resource.CreateRequest{Plan: plan}, &resp)
		if resp.Diagnostics.HasError() != (i == 0) {
			t.Fatalf("attempt %d: %v", i, resp.Diagnostics)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(writes, ",") != "shared,full,full" {
		t.Fatalf("unexpected writes: %v", writes)
	}
}
