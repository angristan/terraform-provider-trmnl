# trmnl_devices

```hcl
data "trmnl_devices" "account" {}

output "devices" {
  value = data.trmnl_devices.account.items
}
```

`items` lists each accessible device's numeric `id`, `name` and `model`. Use `id` as `device_id`. The provider excludes pairing data and access tokens.
