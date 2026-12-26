# trmnl_plugin_settings

```hcl
data "trmnl_plugin_settings" "account" {}

output "plugins" {
  value = data.trmnl_plugin_settings.account.items
}
```

`items` lists installed plugin instances. Use `id` for a playlist item or mashup. `plugin_id` identifies the shared catalog entry.

Each instance also has a `name`, `strategy` and `refresh_interval` (minutes). The last two can be `null`.
