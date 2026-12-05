# EchonetGO

[![Open your Home Assistant instance and show the add add-on repository dialog with a specific repository URL pre-filled.](https://my.home-assistant.io/badges/supervisor_add_addon_repository.svg)](https://my.home-assistant.io/redirect/supervisor_add_addon_repository/?repository_url=https%3A%2F%2Fgithub.com%2Finexcession%2FEchonetGO)

A Go service that connects ECHONET Lite smart home devices to Home Assistant via MQTT. It polls devices over UDP, caches their state locally, and uses Home Assistant's MQTT auto-discovery to expose them as `sensor`, `climate`, `light`, `switch`, `select`, and `number` entities.

Device structures and metrics are defined entirely in YAML so you can add or modify device support without writing any Go code.

Originally inspired by [echonetlite_homeassistant](https://github.com/scottyphillips/echonetlite_homeassistant), this is a from-scratch Go reimplementation designed to run as a reliable Home Assistant add-on or standalone service.

## Features

- **ECHONET Lite polling:** UDP-based `Get`/`Get_Res` with `GETMAP` (0x9F) filtering, adaptive payload chunking, and per-host concurrency serialization.
- **Real-time notifications:** Receives device-initiated `INF`/`INFC` property updates (ESV 0x73/0x74) via multicast, reflecting state changes instantly without waiting for the next poll. `INFC` frames are automatically acknowledged.
- **Smart poll optimization:** Reads each device's `STATMAP` (EPC 0x9D) at init to learn which properties the device pushes. Polling is automatically skipped for recently-pushed EPCs, reducing redundant UDP traffic while maintaining a verification fallback.
- **Multi-interface multicast:** Joins the ECHONET Lite multicast group (`224.0.23.0`) on all suitable IPv4 interfaces by default, or on a configured list of interface names or IPv4 addresses. Supports multi-VLAN setups.
- **Bidirectional control:** Supports `SET` commands (`SetC` and `SetI`) across `climate`, `light`, `switch`, `select`, and `number` entities. Writable properties are auto-detected via `SETMAP` (EPC 0x9E).
- **Self-healing capability discovery:** Automatically queries and refreshes device identity and capability maps (`SETMAP` 0x9E and `STATMAP` 0x9D) periodically and on demand, self-healing seamlessly if devices are slow or offline at startup.
- **Protocol-level validation:** `SET` commands are explicitly validated against device responses (`Set_Res` vs `SetC_SNA`).
- **Multi-stage state verification:** After a `SetC` command acknowledgment, EchonetGO verifies that device registers reflect the requested value (polling at 1s, 4s, and 7s). If a device silently ignores a command, the UI syncs back to the actual device state.
- **MQTT auto-discovery & LWT:** Publishes configured Home Assistant entities with `device_class`, `state_class`, `unit_of_measurement`, and enum mapping, configures an MQTT Last Will (`{prefix}/bridge/availability` -> `offline`), and automatically re-publishes discovery on broker reconnect.
- **Energy Dashboard support:** Includes required HA metadata for power, energy, water, and gas sensors.
- **Vendor-specific specs:** Automatically detects and loads manufacturer-specific specs (e.g. Mitsubishi `home_ac_000006.yaml`) when EPC 0x8A matches.
- **YAML-driven:** All device classes, EPCs, mapping rules, and HA metadata are defined in `etc/specs/*.yaml`.
- **Prometheus metrics:** Opt-in `/metrics` endpoint exports device, Go runtime, and process metrics without blocking device I/O.
- **Home Assistant add-on:** Ships as a multi-arch (`amd64`/`aarch64`) HA add-on with `addon_config:ro` isolation and UI-driven configuration.

## Attribution

Thanks to the following projects for inspiration and references:

- **[echonetlite_homeassistant](https://github.com/scottyphillips/echonetlite_homeassistant)** & **[pychonet](https://github.com/scottyphillips/pychonet)** — The original HA integration and Python library. Provided entity mapping patterns and protocol behaviors.
- **[echonet-exporter](https://github.com/styygeli/echonet-exporter)** — Provided the foundation for detached Prometheus scraping, UDP chunking, and the YAML spec layout.
- **ECHONET Lite** — The official [ECHONET Consortium](https://echonet.jp/) standard.

## Quick start (Standalone)

```bash
cp etc/devices.example.yaml etc/devices.yaml
# Edit etc/devices.yaml with your device IPs and classes
make build
MQTT_BROKER="tcp://192.0.2.10:1883" ./bin/echonetgo
```

By default the standalone binary reads `etc/devices.yaml` (or `ECHONET_DEVICES_PATH` / `ECHONET_DEVICES`), loads device specs from `etc/specs/` (or `ECHONET_SPECS_DIR`), and serves HTTP on `:9191`.

HTTP endpoints:

- `GET /` — brief HTML status page
- `GET /health` — liveness (`200 {"status":"ok"}`)
- `GET /ready` — readiness (`200 {"status":"ready",...}` once poller and commander initialization finish, else `503`)
- `GET /metrics` — Prometheus/VictoriaMetrics text format (when `ECHONET_METRICS_ENABLED=true`)

## File layout

| Path | Purpose |
|------|---------|
| `cmd/echonetgo/main.go` | Entrypoint: config load, specs load, poller start, MQTT publisher init, HTTP server with graceful shutdown |
| `internal/config/` | Environment-variable configuration and `devices.yaml`/`devices.json` loader + validation |
| `internal/specs/` | Device class specs (EOJ, metrics, HA metadata, `climate`/`light` blocks) and `etc/specs/*.yaml` loader |
| `internal/echonet/` | ECHONET Lite client (`client.go`), UDP transport/multicast (`transport.go`), frame codec (`protocol.go`), `INF`/`INFC` listener (`notification.go`), EDT encoder/decoder (`encoder.go`), manufacturer table (`manufacturers.go`) |
| `internal/poller/` | State cache (`cache.go`), per-host/per-interval scheduler (`scheduler.go`), capability reconciler (`reconciler.go`) |
| `internal/mqtt/` | MQTT publisher & reconnect/LWT (`publisher.go`), HA auto-discovery (`discovery.go`), command router (`commander.go`) |
| `internal/metrics/` | Detached Prometheus collector reading from the poller cache |
| `internal/api/` | HTTP mux: `/health`, `/ready`, `/metrics`, `/` |
| `internal/logging/` | Leveled logger (`ECHONET_LOG_LEVEL`) |
| `etc/devices.example.yaml` | Example device list — copy to `etc/devices.yaml` (standalone) or `/addon_configs/<slug>/devices.yaml` (HA add-on) |
| `etc/specs/*.yaml` | One file per device class (e.g. `home_ac`, `storage_battery`, `power_dist_board`); vendor overrides named `{class}_{manufacturer_hex}.yaml` |
| `addon_echonetgo/` | Stable Home Assistant add-on: `config.yaml`, `Dockerfile`, `apparmor.txt`, `translations/en.yaml`, `rootfs/run.sh`, docs |
| `addon_echonetgo_beta/` | EchonetGO (Beta) Home Assistant add-on package and release candidate documentation |
| `tools/` | Standalone Python scripts: `echonet_probe.py` (active device testing), `echonet_listen.py` (passive multicast listener) |

## Architecture

- **Configuration:** Configured via environment variables (standalone) or the Home Assistant Add-on UI (`/data/options.json` mapped to env vars by `run.sh`), paired with a device inventory file (`devices.yaml`/`devices.json`).
- **Specs:** Device definitions live in `etc/specs/`. Each YAML specifies the EOJ, intervals, and metric details (EPC, size, scale, type, HA metadata). Vendor-specific specs like `home_ac_000006.yaml` load automatically when EPC `0x8A` matches. Common EPCs (`0x80`–`0x8F`) are merged from `internal/specs/superclass.go`.
- **ECHONET Client:** Handles UDP `Get`, `SetC`, and `SetI` on port 3610 with connection pooling, `GETMAP` filtering, adaptive payload splitting, and optional ephemeral-port fallback. Joins `224.0.23.0` on configured or auto-detected IPv4 interfaces.
- **Notification Handler:** Listens for unsolicited `INF`/`INFC` frames on the multicast channel, matches them to configured devices, updates the cache, and acknowledges `INFC` frames.
- **Poller:** Initializes devices in parallel per host IP, schedules scrapes based on interval (honoring per-device `scrape_interval` overrides), caches state, and triggers MQTT updates. Skips polling for EPCs recently updated via `INF`.
- **MQTT:** The publisher sends HA auto-discovery configs and state updates, sets an LWT on `{prefix}/bridge/availability`, and resets/replays discovery on reconnect. EchonetGO performs targeted discovery only for explicitly configured devices whose properties have been polled and verified against a spec.
- **Metrics:** A detached Prometheus collector transforms the local cache state into `/metrics` without blocking on device I/O.
- **API:** Provides `/health`, `/ready`, and opt-in `/metrics`.

## Contributing New Device Specs

If your hardware exposes generic `level_X` values or additional EPCs:

1. **Discover:** Watch your Home Assistant state or EchonetGO logs while using your physical remote to identify which `level_X` strings correspond to your remote's settings.
2. **Override:** Place customized specs in `/addon_configs/<slug>/specs/` (add-on) or set `ECHONET_SPECS_DIR` (standalone). See [Add-on Documentation](addon_echonetgo/DOCS.md#customizing-device-behavior) for details.
3. **Contribute:** Open a Pull Request with your spec or vendor override!

## Tested devices

| Device | Manufacturer | Class | Notes |
|--------|-------------|-------|-------|
| EP Cube (battery + inverter) | Eternalplanet Energy (`0x000131`) | `storage_battery`, `home_solar` | Uses standard storage battery and home solar specs. Does not report product code (`0x8C`). |
| MAC-900IF AC adapter | Mitsubishi Electric (`0x000006`) | `home_ac` | Vendor-specific spec `home_ac_000006.yaml`. Non-standard `cumulative_operating_time` format. |
| Ecocute wireless adapter | Daikin Industries (`0x000008`) | `electric_water_heater` | Does not report manufacturer/model EPCs; use config fallback fields. |
| Smart Cosmo MKN7350S1 | Panasonic (`0x00000B`) | `power_dist_board`, `home_solar`, `water_flow_meter`, `gas_meter` | Multi-EOJ device on single IP. Power in deciwatts (`scale: 0.1`). |

## Configuration

### Device inventory (`devices.yaml`)

Each entry under `devices:` supports:

```yaml
devices:
  - name: epcube_battery             # unique HA-safe name ([a-zA-Z0-9_-]; used in MQTT topics and entity IDs)
    ip: 192.0.2.10                   # device IPv4/IPv6 address
    class: storage_battery           # spec filename from etc/specs/ (without .yaml)
    manufacturer: "Eternalplanet"    # optional fallback if device doesn't report EPC 0x8A
    model: "EP Cube"                 # optional fallback if device doesn't report EPC 0x8C
    scrape_interval: 2m              # optional per-device default override for spec metrics
    labels:                          # optional extra Prometheus labels
      location: utility_room
```

### Environment variables (Standalone / Docker)

| Variable | Description | Default |
|----------|-------------|---------|
| `ECHONET_DEVICES_PATH` | Path to devices YAML/JSON file | `etc/devices.yaml` |
| `ECHONET_DEVICES` | Inline JSON array of device objects (overrides file) | (empty) |
| `ECHONET_SPECS_DIR` | Directory of device class YAMLs | `etc/specs` |
| `ECHONET_LISTEN_ADDR` | HTTP listen address (`/health`, `/ready`, `/metrics`) | `:9191` |
| `ECHONET_SCRAPE_TIMEOUT_SEC` | UDP request timeout in seconds | `15` |
| `ECHONET_STRICT_SOURCE_PORT_3610` | Require local UDP source port `3610` (`true`/`false`) | `true` |
| `ECHONET_METRICS_ENABLED` | Enable `/metrics` Prometheus endpoint (`true`/`false`) | `false` |
| `ECHONET_NOTIFICATIONS_ENABLED` | Listen for multicast `INF`/`INFC` notifications (`true`/`false`) | `true` |
| `ECHONET_FORCE_POLLING` | Always poll all EPCs regardless of `STATMAP` pushes | `false` |
| `ECHONET_MULTICAST_INTERFACES` | Comma-separated interface names (e.g. `eth0,end0.10`) or IPv4 addresses | auto-detect all suitable IPv4 interfaces |
| `ECHONET_LOG_LEVEL` | Log verbosity: `debug`, `info`, `warning`, `error` | `info` |
| `MQTT_BROKER` | MQTT broker URL (e.g. `tcp://192.0.2.10:1883`); empty disables MQTT | (empty) |
| `MQTT_HOST` / `MQTT_SERVER` | Alternative broker host (used with `MQTT_PORT`, default `1883`) if `MQTT_BROKER` is unset | (empty) |
| `MQTT_PORT` | Broker port when using `MQTT_HOST`/`MQTT_SERVER` | `1883` |
| `MQTT_USER` / `MQTT_USERNAME` | MQTT username | (empty) |
| `MQTT_PASS` / `MQTT_PASSWORD` | MQTT password | (empty) |
| `MQTT_TOPIC_PREFIX` | Base topic prefix for state/availability/commands | `echonetgo` |
| `MQTT_DISCOVERY_PREFIX` | Home Assistant MQTT discovery prefix | `homeassistant` |

## Home Assistant add-on

The repository offers **EchonetGO** (Stable, `addon_echonetgo/`) and **EchonetGO (Beta)** (release candidates, `addon_echonetgo_beta/`). Both use the same MQTT client ID and host ports. Run one channel at a time.

### Installation

1. Click the **Add Repository** badge at the top of this README (or add `https://github.com/inexcession/EchonetGO` under **Settings → Add-ons → Add-on store → ⋮ → Repositories**).
2. Install your preferred channel.
3. For a new installation from this repository, create your device list at `/addon_configs/<slug>/devices.yaml` on your Home Assistant host (see `etc/devices.example.yaml`). Inside the container, this directory is mounted read-only at `/config` (`addon_config:ro`), so `devices_path` defaults to `/config/devices.yaml`.
4. Open the add-on's **Configuration** tab in Home Assistant and enter `mqtt_broker` (for example `tcp://core-mosquitto:1883`) and credentials (`mqtt_username`, `mqtt_password`).
5. Start the add-on.

Devices appear automatically under **Settings → Devices & Services → MQTT**, grouped under the "EchonetGO" bridge device. See [addon_echonetgo/DOCS.md](addon_echonetgo/DOCS.md) for all 12 add-on options and troubleshooting.

## Local network probe

When troubleshooting LAN/VLAN reachability or device responsiveness, run a direct probe from your local machine:

```bash
python3 tools/echonet_probe.py 192.0.2.10 --mode both --timeout 3
```

The probe sends standard ECHONET `Get` requests to the node profile and home AC EOJs, testing both source-port modes (ephemeral and 3610). Exits with non-zero status if all probes time out.

## Build and test

```bash
make check
make build
```
