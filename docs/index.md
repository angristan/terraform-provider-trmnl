# TRMNL provider

```hcl
terraform {
  required_providers {
    trmnl = {
      source = "angristan/trmnl"
    }
  }
}

provider "trmnl" {}
```

[Build and run locally](https://github.com/angristan/terraform-provider-trmnl#run-locally).

## Authentication

Set `TRMNL_API_KEY` to a [TRMNL account API key](https://trmnl.com/auth.md). The optional `api_key` argument (sensitive string) takes precedence. The provider sends requests to `https://trmnl.com/api`. Each configured provider instance spaces requests at least 550 ms apart. Separate instances and other clients share the account limit, so concurrent runs may still encounter HTTP 429. The provider does not retry failed writes.

| Capability | Required for |
| --- | --- |
| `read` | All resources and data sources |
| `devices` | Changing device settings |
| `content` | Creating or updating plugins, markup, transforms, mashups and playlists |
| `delete` | Removing plugins or playlist entries, including during replacement |

A restricted key can return a partial inventory. To manage playlist order, grant access to every entry on the device.

Terraform and OpenTofu can store Liquid templates, transform scripts and polling URLs in plaintext in state and saved plans, even when CLI output redacts them.
