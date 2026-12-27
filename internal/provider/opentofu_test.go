package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
)

// A subprocess copy of this test binary acts as a protocol 6 provider.
// The production executable never accepts an alternate API host.
func TestMain(m *testing.M) {
	if endpoint := os.Getenv("TRMNL_TEST_SERVER"); strings.HasPrefix(endpoint, "http://127.0.0.1:") && os.Getenv("TF_PLUGIN_MAGIC_COOKIE") != "" {
		factory := func() provider.Provider { return &trmnlProvider{version: "0.0.1", endpoint: endpoint + "/api"} }
		if err := providerserver.Serve(context.Background(), factory, providerserver.ServeOpts{Address: "registry.terraform.io/angristan/trmnl"}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestOpenTofu(t *testing.T) {
	cli, err := exec.LookPath("tofu")
	if err != nil {
		t.Skip("OpenTofu unavailable")
	}
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix plugin mirror")
	}
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mirror := filepath.Join(dir, "mirror")
	plugins := filepath.Join(mirror, "registry.opentofu.org", "angristan", "trmnl", "0.0.1", runtime.GOOS+"_"+runtime.GOARCH)
	if err := os.MkdirAll(plugins, 0700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(plugins, "terraform-provider-trmnl_v0.0.1")); err != nil {
		t.Fatal(err)
	}
	write("tofu.rc", fmt.Sprintf(`provider_installation {
  filesystem_mirror {
    path = %q
  }
}
`, mirror))
	var mu sync.Mutex
	device := map[string]any{"id": 42, "name": "Desk", "model": "og", "refresh_interval": 900, "ota_enabled": true}
	writes := 0
	placements := map[int]map[string]any{
		7: {"id": 7, "device_id": 42, "plugin_setting_id": 21, "visible": true, "row_order": 1},
		8: {"id": 8, "device_id": 42, "mashup_id": 31, "visible": true, "row_order": 2},
	}
	pluginPresent := true
	templates := map[string]any{"markup_shared": "Original", "markup_full": "Preserve"}
	schedule := map[string]any{"week_schedules": []any{}, "date_range": nil, "always_active": true, "important": false}
	replaced, reordered := false, false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("wrong credential")
			w.WriteHeader(401)
			return
		}
		var data any
		switch r.Method + " " + r.URL.Path {
		case "GET /api/devices":
			data = []any{device}
		case "GET /api/plugin_settings":
			data = []map[string]any{
				{"id": 21, "plugin_id": 5, "name": "Example", "read_only?": false},
				{"id": 22, "plugin_id": 5, "name": "Existing", "read_only?": false},
			}
		case "GET /api/devices/42/playlist_items":
			items := []any{}
			for _, id := range []int{7, 8, 9} {
				if row, ok := placements[id]; ok {
					items = append(items, row)
				}
			}
			data = items
		case "POST /api/devices/42/playlist_items":
			var body map[string]int
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["plugin_setting_id"] != 21 || placements[7] != nil || replaced {
				t.Error("unexpected placement create")
			}
			replaced = true
			placements[9] = map[string]any{"id": 9, "device_id": 42, "plugin_setting_id": 21, "visible": true, "row_order": 3}
			data = placements[9]
		case "PUT /api/devices/42/playlist_items/order":
			var body struct {
				IDs []int `json:"playlist_item_ids"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.IDs) != 2 || body.IDs[0] != 9 || body.IDs[1] != 8 || !replaced || reordered {
				t.Error("unexpected order")
				w.WriteHeader(422)
				return
			}
			reordered = true
			placements[9]["row_order"] = 1
			data = map[string]bool{"success": true}
		case "GET /api/playlists/items/8/schedule":
			data = schedule
		case "PUT /api/playlists/items/8/schedule":
			var body, want map[string]any
			const update = `{"week_schedules":[{"week_days":[1,2],"start_time":"09:00","end_time":"17:00"}],"important":true}`
			if json.NewDecoder(r.Body).Decode(&body) != nil || json.Unmarshal([]byte(update), &want) != nil || !reflect.DeepEqual(body, want) || schedule["important"] != false {
				t.Errorf("unexpected schedule update %v", body)
				w.WriteHeader(422)
				return
			}
			schedule = body
			schedule["date_range"] = nil
			schedule["always_active"] = false
			data = schedule
		case "GET /api/mashups/31":
			data = map[string]any{"id": 31, "layout": "1Lx1R", "version": "one", "contents": map[string]int{"a": 21, "b": 22}}
		case "GET /api/plugin_settings/22/details":
			data = map[string]string{"plugin_name": "Private Plugin"}
		case "GET /api/plugin_settings/22/markup/markup_full", "GET /api/plugin_settings/22/markup/markup_shared",
			"GET /api/plugin_settings/22/markup/markup_half_horizontal", "GET /api/plugin_settings/22/markup/markup_half_vertical",
			"GET /api/plugin_settings/22/markup/markup_quadrant":
			size := strings.TrimPrefix(r.URL.Path, "/api/plugin_settings/22/markup/")
			data = map[string]any{"size": size, "markup": templates[size]}
		case "PUT /api/plugin_settings/22/markup/markup_shared":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["content"] != "Updated" || templates["markup_shared"] != "Original" {
				t.Error("unexpected template update")
			}
			templates["markup_shared"] = body["content"]
			data = map[string]bool{"success": true}
		case "GET /api/plugin_settings/21/details":
			data = map[string]any{"name": "Example", "plugin_name": "Private Plugin", "strategy": "static", "refresh_interval": 60}
		case "GET /api/plugin_settings/21/markup/markup_full":
			data = map[string]string{"markup": "Hello"}
		case "DELETE /api/playlists/items/9":
			delete(placements, 9)
			data = map[string]bool{"success": true}
		case "DELETE /api/playlists/items/7", "DELETE /api/playlists/items/8":
			if r.URL.Path == "/api/playlists/items/7" {
				delete(placements, 7)
			} else {
				delete(placements, 8)
			}
			data = map[string]bool{"success": true}
		case "GET /api/plugin_settings/21/removal_preview":
			if len(placements) != 0 {
				t.Error("plugin deletion attempted before dependent placements were removed")
			}
			data = map[string]any{"placements": []any{}}
		case "DELETE /api/plugin_settings/21":
			pluginPresent = false
			w.WriteHeader(204)
			return
		case "GET /api/devices/42":
			data = device
		case "PATCH /api/devices/42":
			var patch map[string]int
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil || len(patch) != 1 || patch["refresh_interval"] != 1200 {
				t.Errorf("unexpected update %v", patch)
			}
			device["refresh_interval"] = 1200
			data = device
			writes++
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer server.Close()

	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), cli, args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "CHECKPOINT_DISABLE=1", "TF_IN_AUTOMATION=1", "TF_INPUT=0", "TF_CLI_CONFIG_FILE=" + filepath.Join(dir, "tofu.rc"), "TRMNL_API_KEY=test-only", "TRMNL_TEST_SERVER=" + server.URL}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("tofu %v: %v\n%s", args, err, out)
		}
	}
	write("main.tf", `terraform {
  required_providers {
    trmnl = { source = "angristan/trmnl" }
  }
}
data "trmnl_devices" "all" {}
data "trmnl_plugin_settings" "all" {}
data "trmnl_playlist" "desk" { device_id = 42 }
resource "trmnl_device" "desk" {
  device_id        = 42
  refresh_interval = 1200
}
resource "trmnl_private_plugin" "example" {
  name        = "Example"
  strategy    = "static"
  markup_full = "Hello"
}
resource "trmnl_plugin_markup" "existing" {
  plugin_setting_id = 22
  templates         = { shared = "Updated" }
}
resource "trmnl_playlist_item" "single" {
  device_id         = 42
  plugin_setting_id = trmnl_private_plugin.example.id
}
resource "trmnl_mashup" "pair" {
  device_id = 42
  layout    = "1Lx1R"
  contents  = { a = trmnl_private_plugin.example.id, b = 22 }
}
resource "trmnl_playlist_item_schedule" "pair" {
  item_id        = trmnl_mashup.pair.playlist_item_id
  week_schedules = [{ week_days = [1, 2], start_time = "09:00", end_time = "17:00" }]
  important      = true
}
resource "trmnl_playlist" "desk" {
  device_id = 42
  items = [
    { id = trmnl_playlist_item.single.id, visible = true },
    { id = trmnl_mashup.pair.playlist_item_id, visible = true },
  ]
}
output "inventory" {
  value = [data.trmnl_devices.all.items[0].name, data.trmnl_plugin_settings.all.items[0].name, length(data.trmnl_playlist.desk.items)]
}
`)
	run("init", "-backend=false")
	run("validate")
	run("import", "trmnl_device.desk", "42")
	run("import", "trmnl_private_plugin.example", "21")
	run("import", "trmnl_plugin_markup.existing", "22")
	run("import", "trmnl_playlist_item.single", "42/7")
	run("import", "trmnl_mashup.pair", "42/31")
	run("import", "trmnl_playlist_item_schedule.pair", "8")
	run("import", "trmnl_playlist.desk", "42")
	run("apply", "-auto-approve")
	run("plan", "-detailed-exitcode")
	run("apply", "-auto-approve", "-replace=trmnl_playlist_item.single")
	run("plan", "-detailed-exitcode")
	run("destroy", "-auto-approve")
	mu.Lock()
	defer mu.Unlock()
	if !replaced || !reordered {
		t.Error("replacement did not update playlist order")
	}
	if pluginPresent || len(placements) != 0 {
		t.Fatal("destroy missed managed objects")
	}
	if templates["markup_shared"] != "Updated" || templates["markup_full"] != "Preserve" {
		t.Error("wrong templates after destroy")
	}
	if schedule["important"] != true || schedule["always_active"] != false {
		t.Error("updated schedule was not retained on destroy")
	}
	if writes != 1 {
		t.Errorf("got %d device patches, expected one", writes)
	}
}
