# trmnl_plugin_transform

Manage the Node.js transform on an existing private plugin. Configure the plugin for Serverless in TRMNL first. This resource leaves Liquid templates, data sources and refresh settings alone.

```hcl
resource "trmnl_plugin_transform" "example" {
  plugin_setting_id = 101
  source            = file("${path.module}/transform.js")
}
```

Both arguments are required:

- `plugin_setting_id` is the positive numeric plugin setting ID. Changing it replaces the resource and leaves the original script in place.
- `source` is nonblank JavaScript. Terraform and OpenTofu redact it in normal CLI output, but state and saved plans can contain the full source. Protect those files and keep secrets out of the script.

The provider accepts the Serverless runtime when TRMNL reports the language as `node`, `javascript` or `null`. Writes specify `node`. The provider checks the runtime and compares the saved source with `source` after each write. It does not execute the script.

## Import

If the plugin already has a different script, import it before applying changes:

```sh
terraform import trmnl_plugin_transform.example 101
```

Run a fresh plan and review the local file before applying. If the script already matches, the provider adopts it without writing.

The provider checks for edits before updating. If the script changed since the plan, run a new plan. Avoid editing in TRMNL during apply: the check and write are separate requests.

Destroy leaves the script in TRMNL. If TRMNL returns `null` or an empty string for the script, refresh removes the resource from state. The next plan proposes to recreate it if the resource is still configured.
