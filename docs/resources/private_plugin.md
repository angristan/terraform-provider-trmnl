# trmnl_private_plugin

```hcl
resource "trmnl_private_plugin" "metrics" {
  name             = "Metrics"
  strategy         = "polling"
  polling_urls     = ["https://example.org/metrics.json"]
  refresh_interval = 60
  markup_full      = file("${path.module}/metrics.liquid")
}
```

Use `trmnl_private_plugin.metrics.id` as the plugin setting ID in a playlist item or mashup.

## Arguments

| Argument | Type | Description |
| --- | --- | --- |
| `name` | string | Required. Display name. |
| `strategy` | string | Required. `static`, `webhook`, `polling` or `plugin_merge`. Configure webhook senders separately. |
| `markup_full` | string | Required. Full-screen Liquid template. Other sizes and shared partials stay untouched. |
| `polling_urls` | list of strings | Required for `polling`. Omit for other strategies. One or more HTTPS URLs in feed order (`IDX_0`, `IDX_1`, …). GET only, without custom headers. |
| `refresh_interval` | number | Optional. Minutes between renders: 5, 10, 15, 30, 60, 120, 240, 360, 480, 720 or 1440. Your plan may impose a minimum. |

`markup_full` and `polling_urls` are sensitive. Both appear in state. Use [`trmnl_plugin_markup`](plugin_markup.md) for other sizes and shared partials.

When you change `markup_full` on an existing plugin, the plan fails if TRMNL marks the plugin as read-only or the provider cannot verify its status in the plugin settings list. To customize a read-only recipe, create a separate private plugin with `strategy = "plugin_merge"`.

With [`plugin_merge`](https://help.trmnl.com/en/articles/17434705-plugin-strategies), reference existing plugin data in Liquid by keyname and setting ID, for example `{{ private_plugin_101.data.total }}`. Omit `polling_urls`. The source plugin keeps its own settings and credentials.

## Import

```sh
terraform import trmnl_private_plugin.metrics 101
```

[Dynamic date expressions](https://help.trmnl.com/en/articles/12689499-dynamic-polling-urls) such as `https://example.org/{{ 'now' | date: '%Y%m%d' }}/data.csv` are supported in the path or query. TRMNL evaluates the date at polling time.

TRMNL masks some query values as `[set]`. Supply the original URLs when importing. On refresh, the provider keeps the previous values if the visible parts still match. Changes to masked values alone are undetectable.

## Creation and deletion

Creating the plugin and uploading its template take separate requests. If creation fails, check state and TRMNL for an existing plugin ID before retrying.

Destroy deletes the plugin. Remove it from playlists and mashups first. The provider requires an empty placement list from TRMNL's removal preview. Avoid concurrent edits between preview and deletion.
