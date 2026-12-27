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
- `week_schedules` (required): a set of windows in the account time zone. Each window needs `week_days` (Sunday `0` through Saturday `6`) and `start_time` and `end_time` in `HH:MM` format. Use `[]` for all day on eligible dates.
- `date_range` (optional): limit all windows to the specified dates, including the first and last day. Set `start_on`, `end_on` or both as `YYYY-MM-DD` strings. Omit either bound to leave that side open. By default, `start_on` must be on or before `end_on` when both are set.
- `date_range.repeats_yearly` (optional, defaults to `false`): repeat the range each year. TRMNL ignores the years and requires both dates. A start later in the calendar year than the end wraps across New Year.
- `important` (optional, defaults to `false`): while any important item is active, TRMNL rotates only the active important items. Requires at least one weekly window or a date range.

For example, show an important notice all day from December 20 through January 5 each year:

```hcl
resource "trmnl_playlist_item_schedule" "holidays" {
  item_id        = trmnl_playlist_item.holidays.id
  week_schedules = []
  date_range = {
    start_on       = "2027-12-20"
    end_on         = "2027-01-05"
    repeats_yearly = true
  }
  important = true
}
```

The [playlist](playlist.md) controls visibility, order and duration. An eligible item waits for its turn in the rotation. See [TRMNL's schedule rules](https://help.trmnl.com/en/articles/17434699-playlists).

## Existing schedules

Import an existing schedule before replacing different windows or dates. The provider adopts an identical schedule without a write. If the schedule changes after planning, refresh the plan before replacing it.

```sh
terraform import trmnl_playlist_item_schedule.notice 301
```

To clear the dates and keep the weekly windows, remove `date_range` or set it to `null`. To restore unrestricted availability, also set `week_schedules = []` and `important = false`. Destroy leaves the current schedule on TRMNL.
