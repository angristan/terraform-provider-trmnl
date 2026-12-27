package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestPacing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &requestPacer{gate: make(chan struct{}, 1)}
		start := time.Now()
		if err := p.wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if err := p.wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waiting: %v", err)
		}
		done := make(chan error, 3)
		for range 3 {
			go func() { done <- p.wait(t.Context()) }()
		}
		for i := 1; i <= 3; i++ {
			if err := <-done; err != nil || time.Since(start) != time.Duration(i)*550*time.Millisecond {
				t.Fatalf("request %d after %v: %v", i, time.Since(start), err)
			}
		}
	})
}

func TestPollingDates(t *testing.T) {
	const feed = "https://example.org/{{ 'now' | date: '%Y%m%d' }}/data.csv"
	for _, tc := range []struct {
		url   string
		valid bool
	}{
		{feed, true},
		{"https://example.org/?since={{\"now\"|date:\"%Y-%m-%d\"}}", true},
		{"https://{{ 'now' | date: '%Y' }}/data", false},
		{feed + " file", false},
		{feed + "\nhttps://example.org/", false},
		{feed + "?token=%5Bset%5D", false},
		{feed + "%xy", false},
	} {
		m := pluginModel{Name: types.StringValue("Feed"), Markup: types.StringValue("OK"), Strategy: types.StringValue("polling"),
			URLs: types.ListValueMust(types.StringType, []attr.Value{types.StringValue(tc.url)})}
		if (m.validate() == nil) != tc.valid {
			t.Errorf("unexpected validation for %q", tc.url)
		}
		if m.fields()["polling_url"] != tc.url {
			t.Error("polling URL changed")
		}
	}
}

func TestClientBoundaries(t *testing.T) {
	const secret = "redaction-sentinel"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("wrong authorization")
		}
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/leak", http.StatusTemporaryRedirect)
		case "/leak":
			t.Error("redirect followed")
		case "/missing":
			http.Error(w, secret, 404)
		case "/bad":
			http.Error(w, secret, 422)
		case "/refused":
			fmt.Fprint(w, `{"data":{"success":false}}`)
		case "/empty":
			fmt.Fprint(w, `{"data":null}`)
		case "/invalid":
			fmt.Fprint(w, secret)
		case "/canceled":
			t.Error("sent canceled request")
		}
	}))
	defer s.Close()
	c := newClient(s.URL, secret)
	for _, path := range []string{"/start", "/missing", "/bad", "/refused", "/empty", "/invalid"} {
		err := c.do(t.Context(), "GET", path, nil, nil)
		if err == nil || strings.Contains(err.Error(), secret) || errors.Is(err, errNotFound) != (path == "/missing") {
			t.Fatalf("%s: unexpected error or leaked response", path)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.do(ctx, "GET", "/canceled", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestMaskedPollingURL(t *testing.T) {
	prior := "https://example.org/data?token_id=42&days=7"
	const dated = "https://example.org/{{ 'now' | date: '%Y%m%d' }}/data?token_id="
	for _, tc := range []struct{ url, old, want string }{
		{dated + "[set]", dated + "42", dated + "42"},
		{dated + "%5Bset%5D", dated + "42", dated + "42"},
		{strings.Replace(dated, "%m", "%j", 1) + "[set]", dated + "42", ""},
		{"https://example.org/data?token_id=[set]&days=7", prior, prior},
		{"https://example.org/data?token_id=%5Bset%5D&days=7", prior, prior},
		{"https://example.org/data?token_id=%5Bset%5D&days=7", "", ""},
		{"https://example.org/data?token_id=[set]&days=7", "", ""},
		{"https://example.org/data?token_id=[set]&days=8", prior, ""},
		{"https://other.example.org/data?token_id=[set]&days=7", prior, ""},
		{"https://example.org/data?token_id=[set]", prior, ""},
		{"https://example.org/changed", prior, "https://example.org/changed"},
	} {
		got, ok := unmaskFeed(tc.url, tc.old)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("unmaskFeed(%s): %q, %t", tc.url, got, ok)
		}
	}
}

func TestFailedPluginCreatePreservesOnlyID(t *testing.T) {
	ctx := t.Context()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/plugin_settings" {
			fmt.Fprint(w, `{"data":{"id":17}}`)
			return
		}
		http.Error(w, "unavailable", 500)
	}))
	defer s.Close()
	r := &privatePluginResource{resourceBase{client: newClient(s.URL, "mock")}}
	var schema resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schema)
	model := pluginModel{ID: types.Int64Unknown(), Name: types.StringValue("Partial"), Strategy: types.StringValue("static"), Interval: types.Int64Value(60), Markup: types.StringValue("Welcome"), URLs: types.ListNull(types.StringType)}
	plan := tfsdk.Plan{Schema: schema.Schema}
	if d := plan.Set(ctx, model); d.HasError() {
		t.Fatal(d)
	}
	created := resource.CreateResponse{State: tfsdk.State{Schema: schema.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &created)
	var got pluginModel
	if d := created.State.Get(ctx, &got); d.HasError() {
		t.Fatal(d)
	}
	if !created.Diagnostics.HasError() || got.ID.ValueInt64() != 17 || !got.Markup.IsNull() || !got.Interval.IsNull() {
		t.Fatal("unconfirmed values saved on partial failure")
	}
}

func TestPrivatePluginLifecycle(t *testing.T) {
	ctx := t.Context()
	const feed = "https://example.org/metrics?token_id=42"
	posted := false
	deleted := false
	attached := true
	content := ""
	name := "Metrics"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		if r.Body != http.NoBody {
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
		}
		var data any = map[string]bool{"success": true}
		switch r.Method + " " + r.URL.Path {
		case "POST /api/plugin_settings":
			posted = true
			fields, _ := in["fields"].(map[string]any)
			if in["plugin_keyname"] != "private_plugin" || fields["polling_url"] != feed || fields["polling_verb"] != "get" || fields["strategy"] != "polling" {
				t.Error("unexpected create request")
			}
			data = map[string]int{"id": 17}
		case "GET /api/plugin_settings/17/details":
			if !posted {
				t.Error("read before create")
			}
			data = map[string]any{"name": name, "plugin_name": "Private Plugin", "strategy": "polling", "settings": map[string]string{"polling_url": "https://example.org/metrics?token_id=[set]"}}
		case "GET /api/plugin_settings":
			data = []map[string]int{{"id": 20, "refresh_interval": 30}, {"id": 17, "refresh_interval": 60}}
		case "PATCH /api/plugin_settings/17":
			if len(in) != 1 || in["name"] != "Updated" {
				t.Error("unexpected patch")
			}
			name = "Updated"
		case "PUT /api/plugin_settings/17/markup/markup_full":
			if content != "" {
				t.Error("redundant markup write")
			}
			content, _ = in["content"].(string)
		case "GET /api/plugin_settings/17/markup/markup_full":
			data = map[string]string{"markup": content}
		case "GET /api/plugin_settings/17/removal_preview":
			data = map[string]any{"placements": []any{}}
			if attached {
				data = map[string]any{"placements": []any{map[string]int{"id": 1}}}
			}
		case "DELETE /api/plugin_settings/17":
			if attached {
				t.Error("deleted attached plugin")
			}
			deleted = true
			w.WriteHeader(204)
			return
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer server.Close()
	r := &privatePluginResource{resourceBase{client: newClient(server.URL+"/api", "mock")}}
	var schema resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schema)
	model := pluginModel{ID: types.Int64Unknown(), Name: types.StringValue(name), Strategy: types.StringValue("polling"), Interval: types.Int64Unknown(), Markup: types.StringValue("<p>{{ value }}</p>"), URLs: types.ListValueMust(types.StringType, []attr.Value{types.StringValue(feed)})}
	plan := tfsdk.Plan{Schema: schema.Schema}
	if d := plan.Set(ctx, model); d.HasError() {
		t.Fatal(d)
	}
	created := resource.CreateResponse{State: tfsdk.State{Schema: schema.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &created)
	if created.Diagnostics.HasError() {
		t.Fatal(created.Diagnostics)
	}
	var got pluginModel
	if d := created.State.Get(ctx, &got); d.HasError() {
		t.Fatal(d)
	}
	if got.ID.ValueInt64() != 17 || got.Interval.ValueInt64() != 60 || !got.URLs.Equal(model.URLs) || content != model.Markup.ValueString() {
		t.Fatal("state did not round-trip")
	}
	got.Name = types.StringValue("Updated")
	if d := plan.Set(ctx, got); d.HasError() {
		t.Fatal(d)
	}
	updated := resource.UpdateResponse{State: created.State}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: created.State}, &updated)
	if updated.Diagnostics.HasError() || name != "Updated" {
		t.Fatal(updated.Diagnostics)
	}
	var blocked resource.DeleteResponse
	r.Delete(ctx, resource.DeleteRequest{State: updated.State}, &blocked)
	if !blocked.Diagnostics.HasError() || deleted {
		t.Fatal("expected blocked deletion")
	}
	attached = false
	var removed resource.DeleteResponse
	r.Delete(ctx, resource.DeleteRequest{State: updated.State}, &removed)
	if removed.Diagnostics.HasError() || !deleted {
		t.Fatal(removed.Diagnostics)
	}
}

func TestPluginMerge(t *testing.T) {
	m := pluginModel{Name: types.StringValue("Summary"), Strategy: types.StringValue("plugin_merge"), Markup: types.StringValue("{{ private_plugin_101.data.total }}"), URLs: types.ListNull(types.StringType), Interval: types.Int64Null()}
	if err := m.validate(); err != nil {
		t.Fatal(err)
	}
	if f := m.fields(); len(f) != 1 || f["strategy"] != "plugin_merge" {
		t.Fatalf("unexpected fields: %v", f)
	}
	m.URLs = types.ListValueMust(types.StringType, []attr.Value{types.StringValue("https://example.org/data")})
	if err := m.validate(); err == nil {
		t.Fatal("plugin_merge accepted polling_urls")
	}
}
