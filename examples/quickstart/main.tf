terraform {
  required_providers {
    trmnl = {
      source = "angristan/trmnl"
    }
  }
}

provider "trmnl" {}

data "trmnl_devices" "account" {}
data "trmnl_plugin_settings" "account" {}

output "devices" {
  value = data.trmnl_devices.account.items
}

output "plugin_settings" {
  value = data.trmnl_plugin_settings.account.items
}
