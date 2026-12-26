# trmnl_playlist

```hcl
data "trmnl_playlist" "desk" {
  device_id = 42
}

output "playlist" {
  value = data.trmnl_playlist.desk.items
}
```

`device_id` (number) is required. `items` lists entries in playback order, including hidden ones.

- `id`: playlist item ID for ordering and import.
- `visible`: whether the device shows this entry.
- `duration`: seconds on screen, or `null` for the device default.
- `plugin_setting_id`, `mashup_id`: associated IDs, either of which can be `null`.
