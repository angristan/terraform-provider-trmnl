# trmnl_plugin_settings

```hcl
data "trmnl_plugin_settings" "account" {}

output "stopped_plugin_ids" {
  value = [
    for plugin in data.trmnl_plugin_settings.account.items : plugin.id
    if plugin.state == "erroring"
  ]
}
```

`items` lists installed plugin instances. Use `id` for a playlist item or mashup. `plugin_id` identifies the shared catalog entry.

Each instance also has a `name`, `strategy` and `refresh_interval` (minutes). The last two can be `null`.

Two fields describe refresh health:

- `state`: `healthy`, `degraded` or `erroring`. TRMNL stops refreshing an `erroring` plugin. Missing or unrecognized states appear as `null`.
- `error_retry_count`: failed refreshes since the last success, or `null` if unavailable.

The provider reads these fields from the same plugin list request. It excludes raw error messages, which can contain private request details. Names containing a URL, bearer token or the account key appear as `[redacted]`. Keep secrets out of plugin names.
