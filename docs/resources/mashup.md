# trmnl_mashup

Display several plugins in one playlist entry.

```hcl
resource "trmnl_mashup" "morning" {
  device_id = 42
  layout    = "1Lx1R"

  contents = {
    a = 101 # left
    b = 102 # right
  }
}
```

All three arguments are required. `device_id` is numeric. `layout` selects a fixed grid. `contents` maps at least one position to a numeric plugin setting ID. Omitted positions start empty.

| `layout` | Positions |
| --- | --- |
| `1Tx1B`, `1Lx1R` | `a`, `b` |
| `1Tx2B`, `2Tx1B`, `1Lx2R`, `2Lx1R` | `a`, `b`, `c` |
| `2x2` | `a`, `b`, `c`, `d` |

Use `id` for the mashup and `playlist_item_id` for playlist ordering. The provider sends `version` on update. If TRMNL reports a version conflict, run a new plan.

## Replacement and deletion

Adding or changing a plugin updates the mashup in place. TRMNL keeps omitted positions on update, so removing one requires replacement. Changing the device or layout also replaces the mashup. Keep position keys known at plan time to avoid unnecessary replacement.

Replacement assigns a new playlist item ID. You may need to reapply the playlist order and per-section text scales.

Destroy removes the matching playlist entry and leaves the plugins intact.

## Import

Use `device_id/mashup_id`. The device must have exactly one matching, non-mirrored entry.

```sh
terraform import trmnl_mashup.morning 42/73
```
