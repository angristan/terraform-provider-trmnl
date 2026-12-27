# Terraform provider for TRMNL

Unofficial Terraform and OpenTofu provider for the [TRMNL API](https://trmnl.com/api-docs).

```hcl
resource "trmnl_private_plugin" "welcome" {
  name        = "Welcome"
  strategy    = "static"
  markup_full = "<div class=\"layout\"><span class=\"title\">Hello!</span></div>"
}

resource "trmnl_playlist_item" "welcome" {
  device_id         = 42
  plugin_setting_id = trmnl_private_plugin.welcome.id
}
```

The first resource creates a plugin. The second adds it to device `42`. To manage an existing entry, [import it](docs/resources/playlist_item.md#import) first.

## Run locally

There's no registry release yet. Build from the repository root with Go 1.26 or later:

```sh
mkdir -p bin
go build -o bin/terraform-provider-trmnl .
```

Save this as `~/trmnl-dev.tfrc`, using the absolute path to `bin`:

```hcl
provider_installation {
  dev_overrides {
    "angristan/trmnl" = "/absolute/path/to/terraform-provider-trmnl/bin"
  }
  direct {}
}
```

Set `TRMNL_API_KEY` to an [account API key](https://trmnl.com/auth.md) with `read` access. The [example](examples/quickstart/main.tf) lists devices and installed plugins:

```sh
TF_CLI_CONFIG_FILE="$HOME/trmnl-dev.tfrc" tofu -chdir=examples/quickstart plan
```

For Terraform, replace `tofu` with `terraform`. Skip `init` for this example: it would look for a registry release.

## Reference

[Provider configuration and permissions](docs/index.md)

| Resource | Manages | On destroy |
| --- | --- | --- |
| [`trmnl_device`](docs/resources/device.md) | Settings on a paired device | Keeps settings |
| [`trmnl_private_plugin`](docs/resources/private_plugin.md) | Liquid template, data source and refresh interval | Deletes the plugin if unused |
| [`trmnl_plugin_markup`](docs/resources/plugin_markup.md) | Liquid templates and shared partials on an existing plugin | Keeps all templates |
| [`trmnl_plugin_transform`](docs/resources/plugin_transform.md) | Node.js Serverless transform on an existing private plugin | Keeps the script |
| [`trmnl_playlist_item`](docs/resources/playlist_item.md) | One occurrence of a plugin | Removes that entry |
| [`trmnl_playlist_item_schedule`](docs/resources/playlist_item_schedule.md) | Weekly windows, date range and priority for one entry | Keeps the schedule |
| [`trmnl_saved_playlist`](docs/resources/saved_playlist.md) | Named snapshot of a device playlist | Keeps the snapshot |
| [`trmnl_mashup`](docs/resources/mashup.md) | Split-screen layout | Removes that entry |
| [`trmnl_playlist`](docs/resources/playlist.md) | Order, visibility and duration | Keeps the playlist |

| Data source | Reads |
| --- | --- |
| [`trmnl_devices`](docs/data-sources/devices.md) | Device IDs, names and models |
| [`trmnl_device_battery`](docs/data-sources/device_battery.md) | Charge, voltage and full capacity |
| [`trmnl_device_forecast`](docs/data-sources/device_forecast.md) | Simulated check-ins and renders over the next 1–48 hours |
| [`trmnl_plugin_settings`](docs/data-sources/plugin_settings.md) | Installed plugins, refresh health and retry counts |
| [`trmnl_playlist`](docs/data-sources/playlist.md) | Playlist items in playback order |
| [`trmnl_saved_playlists`](docs/data-sources/saved_playlists.md) | Saved playlists and item counts |

## Tests

`go test ./...` uses a local mock API. On Unix, the OpenTofu lifecycle test runs when `tofu` is on `PATH`.
