# trmnl_saved_playlists

List the account's saved playlists, newest first. This data source takes no arguments.

```hcl
data "trmnl_saved_playlists" "account" {}

output "saved_playlists" {
  value = data.trmnl_saved_playlists.account.items
}
```

`items` is a list of objects with these fields:

- `id` (number): saved playlist ID.
- `name` (string): saved playlist name.
- `item_count` (number): number of items in the saved copy.

TRMNL does not return the source device or playlist contents in this list. Use [`trmnl_saved_playlist`](../resources/saved_playlist.md) to take a new snapshot.
