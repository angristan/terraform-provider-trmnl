# trmnl_playlist_item

Add one plugin to a device playlist. The same plugin can appear several times, each with a distinct `id`.

```hcl
resource "trmnl_playlist_item" "weather" {
  device_id         = 42
  plugin_setting_id = 101
}
```

Both arguments are required numeric IDs. `plugin_setting_id` identifies an installed instance, such as `trmnl_private_plugin.weather.id`. Changing either argument replaces the entry and assigns a new `id`.

Destroy removes only this entry. The provider checks the device, item and plugin setting IDs before deletion.

## Order and duration

Reference the item's `id` in `trmnl_playlist`. This example assumes the device has one other entry, hidden item `302`:

```hcl
resource "trmnl_playlist" "desk" {
  device_id = 42

  items = [
    { id = trmnl_playlist_item.weather.id, visible = true, duration = 1800 },
    { id = 302, visible = false },
  ]
}
```

When deleting an entry, remove its reference from `items` too. If the playlist update runs before deletion, the inventory check fails. Run a fresh plan once the entry is gone.

## Import

Use `device_id/item_id` for an existing plugin entry. Mirrors and mashups are excluded.

```sh
terraform import trmnl_playlist_item.weather 42/301
```
