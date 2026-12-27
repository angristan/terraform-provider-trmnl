# trmnl_device_forecast

```hcl
data "trmnl_device_forecast" "desk" {
  device_id = 42
  hours     = 6
}

output "predicted_check_ins" {
  value = data.trmnl_device_forecast.desk.steps
}
```

Set `device_id` (required) to a positive numeric ID from [`trmnl_devices`](devices.md). `hours` is an optional whole number from 1 to 48 and defaults to 24.

TRMNL simulates upcoming check-ins without advancing the playlist. The forecast moves forward on each read, so saved output values can change between plans.

`steps` lists check-ins in API order, including sleep periods. It can be empty. Each step contains:

- `at`: predicted check-in time as an RFC 3339 timestamp.
- `playlist_item_id`, `plugin_setting_id`, `name`: the playlist entry, plugin instance and display name. These can be `null`, for example during sleep. A mashup may have no plugin instance ID.
- `refresh_seconds`: seconds until the next check-in, including any extension.
- `refresh_rate_seconds`: the item's wake interval in seconds before any extension.
- `reason`: why the device waits, or `null` if no reason was reported.
- `render_at`: predicted next render time as an RFC 3339 timestamp, or `null`.
- `render_reason`: why no render is predicted, or `null` if unavailable.

The provider preserves missing intervals as `null`. It also returns `null` for text containing a URL, bearer token or the account key. Keep secrets out of display names: Terraform and OpenTofu store forecast text in state.
