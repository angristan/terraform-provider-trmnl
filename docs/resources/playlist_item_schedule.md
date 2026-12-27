# trmnl_playlist_item_schedule

Choose when one playlist entry can appear. Use the playlist item ID for a plugin, mirror or mashup. Each entry has its own schedule, even when two entries show the same plugin.

```hcl
resource "trmnl_playlist_item_schedule" "notice" {
  item_id = trmnl_playlist_item.notice.id
  week_schedules = [
    { week_days = [1, 2, 3, 4, 5], start_time = "09:00", end_time = "12:00" },
    { week_days = [6], start_time = "13:00", end_time = "14:00" },
  ]
}
```

- `item_id` (required): a positive playlist item ID. Changing it replaces the resource.
- `week_schedules` (required): a set of windows in the account time zone. Each window needs `week_days` (Sunday `0` through Saturday `6`) and `start_time` and `end_time` in `HH:MM` format.
- `important` (optional, defaults to `false`): while any important item is active, TRMNL rotates only the active important items. This applies to every window on the entry.

The [playlist](playlist.md) controls visibility, order and duration. An eligible item waits for its turn in the rotation. See [TRMNL's schedule rules](https://help.trmnl.com/en/articles/17434699-playlists).

## Existing schedules

Import a different existing weekly schedule before replacing it. The provider refuses to manage items with a date range. An identical schedule can be adopted without a write.

```sh
terraform import trmnl_playlist_item_schedule.notice 301
```

To restore all-day availability, apply `week_schedules = []` with `important = false`. Destroy leaves the current schedule on TRMNL.
