# trmnl_plugin_markup

Manage Liquid templates on an existing private plugin. The plugin's polling settings, credentials and playlist entries stay untouched.

```hcl
resource "trmnl_plugin_markup" "metrics" {
  plugin_setting_id = 101
  templates = {
    full            = file("${path.module}/full.liquid")
    half_horizontal = file("${path.module}/half_horizontal.liquid")
    half_vertical   = file("${path.module}/half_vertical.liquid")
    quadrant        = file("${path.module}/quadrant.liquid")
    shared          = file("${path.module}/shared.liquid")
  }
}
```

`plugin_setting_id` is the numeric setting ID. `templates` is a sensitive map stored in state. Supply at least one of the keys above, each with nonblank source. `shared` holds the partials used across sizes.

When you first manage a plugin or add or change a template, the provider checks the plugin settings list during planning. The plan fails if TRMNL marks the plugin as read-only or the provider cannot verify its status. To customize a read-only recipe, create a separate [`trmnl_private_plugin`](private_plugin.md) with `strategy = "plugin_merge"` and use the recipe's data in your own templates.

The provider saves and verifies each changed template separately. If a later write fails, earlier changes stay live. Review the templates and run a fresh plan. A failed first apply can leave the entire resource pending. Retrying skips templates that already match.

Removing a key or destroying this resource leaves the source in TRMNL. Avoid managing the same template twice: [`trmnl_private_plugin`](private_plugin.md) already manages `full`.

## Import

```sh
terraform import trmnl_plugin_markup.metrics 101
```

Import reads all five slots. To adopt a subset, omit the other keys from `templates`. Applying that change drops them from state.
