# trmnl_playlist

Set playback order, visibility and duration for one device. Use one resource per device.

```hcl
resource "trmnl_playlist" "desk" {
  device_id = 42

  items = [
    { id = 301, visible = true, duration = 1800 },
    { id = 302, visible = false },
    { id = 303, visible = true },
  ]
}
```

`device_id` (number) and `items` (list of objects) are required. List every entry exactly once in playback order, including hidden entries. Look up IDs with the [`trmnl_playlist` data source](../data-sources/playlist.md).

| Item field | Type | Description |
| --- | --- | --- |
| `id` | number | Required. Playlist item ID. |
| `visible` | bool | Required. `false` hides the entry without moving it. |
| `duration` | number | Optional. Whole seconds, zero or greater. Omitting it or setting it to `null` clears the override and restores the device refresh interval. |

The provider checks all IDs before writing. A missing, extra or duplicate ID stops the update. Use `trmnl_playlist_item` or `trmnl_mashup` to add or remove entries.

Reordering and editing individual entries take separate API calls. If one fails, run a new plan to see which changes took effect.

Destroying the resource or changing `device_id` leaves the original playlist intact.

## Import

The first apply can change the playlist immediately. Import by device ID to inspect it first:

```sh
terraform import trmnl_playlist.desk 42
terraform state show trmnl_playlist.desk
```
