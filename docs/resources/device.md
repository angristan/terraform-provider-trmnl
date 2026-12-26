# trmnl_device

Configure a paired device. The first apply reads the device and updates only the settings you specify.

```hcl
resource "trmnl_device" "desk" {
  device_id        = 42
  refresh_interval = 900 # 15 minutes

  sleep_mode_enabled = true
  sleep_start_time   = 1320 # 22:00
  sleep_end_time     = 420  # 07:00
}
```

`device_id` (number) is required. Changing it targets another device and leaves the previous one untouched. `model` is the read-only model key, for example `og_png`.

## Optional settings

| Argument | Type | Value |
| --- | --- | --- |
| `name` | string | Device name |
| `refresh_interval` | number | Seconds between check-ins (300–86400) |
| `sleep_mode_enabled` | bool | Enable the sleep schedule |
| `sleep_screen_enabled` | bool | Show the sleep screen |
| `sleep_start_time`, `sleep_end_time` | number | Minutes after midnight (0–1439) |
| `low_battery_notification_enabled` | bool | Send low battery alerts |
| `offline_notification_enabled` | bool | Email when the device stops checking in |
| `ota_enabled` | bool | Allow over-the-air firmware updates |
| `auto_advance` | bool | Set to `false` to hold the current screen until a button press or restart |

The provider rejects settings the device API omits. Changing `auto_advance` also requires the device to list it in `management.writable_fields`.

Removing an argument or setting it to `null` leaves its current value on the device. Destroy leaves the device paired with all settings intact.

## Import

```sh
terraform import trmnl_device.desk 42
```
