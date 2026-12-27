# trmnl_device_battery

```hcl
data "trmnl_device_battery" "desk" {
  device_id = 42
}

output "charge_percent" {
  value = data.trmnl_device_battery.desk.percent_charged
}
```

Set `device_id` (required) to a positive numeric ID from [`trmnl_devices`](devices.md).

The data source reads the last battery values reported to TRMNL:

- `percent_charged`: charge from 0 to 100 percent, including fractional values.
- `battery_voltage`: voltage in volts, or `null` when unavailable.
- `battery_full_capacity_mah`: full capacity in milliamp-hours, or `null` if the device has no battery gauge.

The provider excludes device credentials and pairing information.
