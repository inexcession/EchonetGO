# EchonetGO Add-on Documentation

For architecture details, device classes, and standalone usage, see the main project [README](https://github.com/inexcession/EchonetGO#readme).

## Setup

This add-on uses Home Assistant's isolated **`addon_config:ro`** mount. Your add-on configuration folder on the Home Assistant host is `/addon_configs/<slug>/` (for example `/addon_configs/<repo_hash>_echonetgo/` or `/addon_configs/<repo_hash>_echonetgo_beta/`), which appears inside the container as `/config/` (read-only).

1. Create `/addon_configs/<slug>/devices.yaml` on your Home Assistant host (using [`etc/devices.example.yaml`](https://github.com/inexcession/EchonetGO/blob/main/etc/devices.example.yaml) as a template).
2. Open **Settings → Add-ons → EchonetGO (Beta) → Configuration** in the Home Assistant UI.
3. Set `mqtt_broker` (and `mqtt_username` / `mqtt_password` if your broker requires authentication).
4. Start the add-on.

## Add-on options

All 12 options are configured in the Home Assistant Add-on **Configuration** tab:

| Option | Description | Default |
|--------|-------------|---------|
| `devices_path` | Path inside the container to your devices YAML/JSON file | `/config/devices.yaml` |
| `log_level` | Log verbosity: `debug`, `info`, `warning`, `error` | `info` |
| `mqtt_broker` | MQTT broker URL (e.g. `tcp://core-mosquitto:1883` or `tcp://192.0.2.10:1883`) | `""` |
| `mqtt_username` | MQTT username (leave empty for anonymous access) | `""` |
| `mqtt_password` | MQTT password | `""` |
| `listen_addr` | Address and port for `/health`, `/ready`, and `/metrics` | `0.0.0.0:9191` |
| `scrape_timeout_sec` | ECHONET Lite UDP request timeout in seconds (`1`–`120`) | `15` |
| `strict_source_port_3610` | Require local UDP source port `3610` (`true`/`false`) | `true` |
| `metrics_enabled` | Expose Prometheus metrics on `/metrics` (`true`/`false`) | `false` |
| `notifications_enabled` | Listen for multicast `INF`/`INFC` notifications (`true`/`false`) | `true` |
| `force_polling` | Always poll all EPCs even when pushed via `STATMAP` (`true`/`false`) | `false` |
| `multicast_interfaces` | Comma-separated interface names (e.g. `eth0,end0.10`) or IPv4 addresses; empty auto-detects all suitable interfaces | `""` |

## MQTT

MQTT configuration is handled exclusively via the **Add-on Configuration UI** in Home Assistant (no Supervisor API permissions are required):

1. Go to **Settings → Add-ons → EchonetGO (Beta) → Configuration**.
2. Fill in your broker details:
   - `mqtt_broker`: e.g. `tcp://core-mosquitto:1883` or `tcp://192.0.2.10:1883`
   - `mqtt_username`: Your MQTT user
   - `mqtt_password`: Your MQTT password

If the Mosquitto broker restarts or is temporarily unreachable when EchonetGO starts, EchonetGO retries in the background and automatically resets/re-publishes Home Assistant discovery once connected. An MQTT Last Will (`echonetgo/bridge/availability` -> `offline`) marks the bridge offline if the container drops unexpectedly.

## Network

This add-on runs with **host networking** (`host_network: true`). This is required because the ECHONET Lite protocol relies on UDP multicast group `224.0.23.0:3610` for device notifications and discovery. Docker's bridged networking does not forward multicast traffic from the host's physical interfaces into containers. By default, the HTTP API listens on `0.0.0.0:9191`.

### Multicast notifications

EchonetGO automatically joins the ECHONET Lite multicast group (`224.0.23.0`) on all suitable IPv4 interfaces to receive device-initiated property notifications (`INF`/`INFC`). On multi-VLAN hosts, set `multicast_interfaces` in the Add-on UI to a comma-separated list of interface names or IPv4 addresses (for example `eth0,end0.10` or `192.0.2.1`).

Bound interfaces are logged at `INFO` level on startup. To disable multicast notifications entirely, toggle `notifications_enabled` off in the Add-on UI.

## Health endpoints

The service exposes HTTP endpoints on `listen_addr`:

- **`GET /health`** — **Liveness.** Returns `200` with `{"status":"ok"}` whenever the process is running (also used by the container `HEALTHCHECK`).
- **`GET /ready`** — **Readiness.** Returns `200` with `{"status":"ready","components":{...}}` after the poller and (if MQTT is enabled) the commander have finished startup, or `503` `{"status":"not_ready",...}` beforehand.
- **`GET /metrics`** — **Prometheus metrics.** Available when `metrics_enabled` is enabled.

## Troubleshooting

- **Devices not responding** — Check that the device IP is reachable from the HA host. ECHONET Lite uses UDP port `3610`. Some devices (like Mitsubishi MAC-900IF) require `strict_source_port_3610: true`.
- **MQTT not connecting** — Verify `mqtt_broker`, `mqtt_username`, and `mqtt_password` in the Add-on Configuration UI and inspect add-on logs.
- **Devices file not found** — Confirm your `devices.yaml` is located in `/addon_configs/<slug>/devices.yaml` on the host (which maps to `/config/devices.yaml` in the container), not the old `/config/echonetgo/` path.
- **Stale entities after spec changes** — If you remove metrics from a spec, old HA entities persist as retained MQTT messages until cleared. Publish an empty retained payload to `homeassistant/sensor/{entity_id}/config` or remove the device in HA MQTT integration settings.
- **Unknown manufacturer/model** — Some devices don't respond to identity EPCs. Add `manufacturer` and `model` fields in `devices.yaml` as fallbacks.
- **Self-healing capabilities** — If a device was powered off or unreachable at startup, its writable property map (`0x9E`), notification map (`0x9D`), and identity are automatically self-healed in the background once the device comes online.

## Customizing Device Behavior

Device support in EchonetGO is defined by YAML specification files. By default, the add-on uses built-in specifications shipped in `/usr/share/echonetgo/specs`.

To customize how your device appears (e.g., adding friendly fan speeds) or test support for a new device:

1. Create `/addon_configs/<slug>/specs/` on your Home Assistant host (seen at `/config/specs` inside the container).
2. **Copy the base specs:** Because `/config/specs` replaces the built-in specs directory when present, download the [entire `etc/specs` directory from GitHub](https://github.com/inexcession/EchonetGO/tree/main/etc/specs) and place the `.yaml` files into `/addon_configs/<slug>/specs/`.
3. Modify or add your custom `.yaml` files in that folder.
4. Restart the add-on.

### Friendly Fan Speeds

By default, air conditioners show fan speeds as `level_1`, `level_2`, etc. You can override this for your specific manufacturer:

1. **Identify your device's Manufacturer ID:** Check the EchonetGO startup logs for `mfg="..." [000006]`. The 6-digit hex code is the manufacturer ID.
2. **Discover your levels:** Watch Home Assistant state while changing fan speed with your physical remote to see which `level_X` maps to each speed.
3. **Create an override file:** Copy the entire generic `home_ac.yaml` into a new file named `home_ac_{mfg}.yaml` (e.g. `home_ac_000006.yaml`) in your `specs/` directory (**do not** create a partial snippet, because manufacturer overrides replace the base class spec completely).
4. **Update the mapping:** In that copied file, map the levels in `enum` and set the UI order in `climate.fan_modes`, for example:

```yaml
metrics:
  - epc: 0xA0
    name: air_flow_rate
    enum:
      0x41: auto
      0x31: quiet
      0x32: low
      0x33: medium
      0x34: high
climate:
  fan_mode_epc: 0xA0
  fan_modes: ["auto", "quiet", "low", "medium", "high"]
```

### Contributing to the Database

If you map friendly names or new EPCs for your hardware, please open a Pull Request on the [EchonetGO repository](https://github.com/inexcession/EchonetGO) so everyone benefits!
