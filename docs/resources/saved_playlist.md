# trmnl_saved_playlist

Save a named copy of a device's playlist at creation time. TRMNL includes item settings, schedules, appearance and mashups. The device keeps playing its current playlist. Later edits to the device do not trigger another save.

```hcl
resource "trmnl_saved_playlist" "desk" {
  device_id = 42
  name      = "Desk before layout change"

  lifecycle {
    create_before_destroy = true
  }
}
```

- `device_id` (number, required): positive ID of the source device.
- `name` (string, required): unused name in this account, 1–80 characters after trimming surrounding whitespace.
- `id` (number, computed): saved playlist ID.
- `item_count` (number, computed): number of items in the saved copy.

To capture the playlist before editing it, apply the snapshot first and make the edits in a separate apply. Changing either argument requires replacement. Choose a fresh name even when changing devices. `create_before_destroy` keeps the old snapshot in state if the new save fails.

## Safeguards and limits

TRMNL replaces an existing saved playlist by name. The provider checks the [account inventory](../data-sources/saved_playlists.md) before saving and rejects matches regardless of case or surrounding whitespace. The API offers no atomic create-only operation. Avoid concurrent saves from other processes or the TRMNL dashboard. If a save fails, check the inventory before retrying.

Destroy forgets the resource and keeps the saved playlist in TRMNL. The account limit is 50 saved playlists. The provider never deletes, restores or switches playlists.

Refresh checks the saved ID and name and updates `item_count`. The API does not expose the saved contents, so edits that preserve the count can go undetected. A missing ID or changed name stops refresh to avoid capturing the device's current playlist unexpectedly. Verify the account and inventory. To stop tracking a missing copy, remove its configuration and state entry. To take a new snapshot, use a fresh name.

## Import

Import is unavailable because TRMNL does not report the source device for a saved playlist.
