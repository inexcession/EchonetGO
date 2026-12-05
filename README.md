# EchonetGO

[![Open your Home Assistant instance and show the add add-on repository dialog with a specific repository URL pre-filled.](https://my.home-assistant.io/badges/supervisor_add_addon_repository.svg)](https://my.home-assistant.io/redirect/supervisor_add_addon_repository/?repository_url=https%3A%2F%2Fgithub.com%2Finexcession%2FEchonetGO)

A lightweight Go bridge connecting **ECHONET Lite** smart home devices (Japanese air conditioners, EcoCute water heaters, solar inverters, home batteries, smart distribution panels, and more) to **Home Assistant via MQTT auto-discovery**.

It exposes `sensor`, `climate`, `light`, `switch`, `select`, and `number` entities with bidirectional control, Energy Dashboard metadata, and real-time multicast updates—no custom integration required. Device definitions live entirely in YAML (`etc/specs/`), so hardware quirks and new devices can be configured without touching Go code.

---

## Before you start (Prerequisites)

EchonetGO talks directly to your appliances over UDP on your local network. Before installing, make sure you have:

1. **An MQTT broker** running and connected to Home Assistant (for example the official **Mosquitto broker** add-on + the **MQTT** integration configured under **Settings → Devices & Services**).
2. **A way to edit files on your Home Assistant host** (such as the **Samba share**, **SSH & Web Terminal**, or **Studio Code Server** add-on) to create `devices.yaml`.
3. **Static / DHCP-reserved IPv4 addresses** for each ECHONET Lite device. *(IPv6 is not supported.)*
4. **Local network reachability:** UDP port `3610` (unicast) and `224.0.23.0:3610` (multicast) reachable between Home Assistant and your devices. Multi-VLAN setups are supported via `multicast_interfaces`.

---

## Home Assistant installation

> [!NOTE]
> **Choosing a channel (Stable vs. Beta):**
> This repository currently publishes **EchonetGO (Beta)** (`1.0.0-rc.1`, slug `echonetgo_beta`, using `/addon_configs/<slug>/devices.yaml`) alongside **EchonetGO** (Stable `0.9.51`, slug `echonetgo`, using legacy `/config/echonetgo/`).
> - For new v1.0 setups, install **EchonetGO (Beta)** and follow [addon_echonetgo_beta/DOCS.md](addon_echonetgo_beta/DOCS.md).
> - Both channels share the same MQTT client ID and host UDP port `3610` — **run only one channel at a time**.

### Step 1: Add the repository and install the app

1. Click the **Add Repository** badge at the top of this README (or go to **Settings → Apps → App Store → ⋮ → Repositories** and add `https://github.com/inexcession/EchonetGO`).
2. Install **EchonetGO (Beta)** (or **EchonetGO** once `1.0.0` is promoted). Do **not** start it yet.

### Step 2: Find your device IPs and `class` names

Check your router's DHCP table for each appliance's IPv4 address, then match the appliance to its `class` name (the filename in [`etc/specs/`](etc/specs) without `.yaml`):

| Appliance | `class` | EOJ | Notes |
|---|---|---|---|
| Air conditioner | `home_ac` | `0x0130` | Mitsubishi MAC-900IF auto-loads `home_ac_000006.yaml` |
| EcoCute / electric water heater | `electric_water_heater` | `0x026b` | Also see `hybrid_water_heater` (`0x02a6`), `hot_water_generator` (`0x0272`) |
| Home storage battery | `storage_battery` | `0x027d` | e.g. EP Cube battery |
| Solar inverter | `home_solar` | `0x0279` | e.g. EP Cube inverter, Panasonic solar |
| Power distribution board / HEMS | `power_dist_board` | `0x0287` | e.g. Panasonic Smart Cosmo |
| EV charger / V2H | `ev_charger_discharger` | `0x027e` | Also see `electric_vehicle_charger` (`0x02a1`) |
| Floor heating | `floor_heater` | `0x027b` | |
| Bathroom heater/dryer | `bathroom_dryer` | `0x0273` | |
| Lighting | `general_lighting` | `0x0290` | Also `single_function_lighting` (`0x0291`), `lighting_system` (`0x02a3`) |
| Smart electric meter | `low_voltage_smart_electric_energy_meter` | `0x0288` | Wi-SUN B-route / HAN meters |
| Gas / Water meter | `gas_meter` / `water_flow_meter` | `0x0282` / `0x0281` | |
| Washer & dryer / Refrigerator | `washer_dryer` / `refrigerator` | `0x03d3` / `0x03b7` | |

See [`etc/specs/`](etc/specs) for all 53 base device classes.

**Not sure what your device exposes or whether it responds?** Run the bundled probe script from any machine with Python 3 on the same LAN:

```bash
python3 tools/echonet_probe.py 192.0.2.10 --mode both --timeout 3
```

The probe checks both source-port modes (ephemeral and `3610`) and queries the node profile's instance list (`0xD6`), printing the exact 6-digit EOJ hex codes (e.g. `0x013001` → `home_ac`) at that IP. *(If `ephemeral` times out while `bind3610` succeeds, leave `strict_source_port_3610: true`.)*

### Step 3: Create `devices.yaml`

In Home Assistant, isolated app configs live on the host under `/addon_configs/<repo_hash>_<slug>/` (which Home Assistant mounts read-only at `/config/` inside the container).

1. Open `/addon_configs/` via Samba, SSH, or Studio Code Server and locate the folder ending in `_echonetgo_beta` (or `_echonetgo`). Start and stop the app once if the folder hasn't been created yet.
2. Create `devices.yaml` inside that folder (see [`etc/devices.example.yaml`](etc/devices.example.yaml)):

```yaml
devices:
  - name: living_ac                  # unique ID ([a-zA-Z0-9_-]; used in MQTT topics & HA entity IDs)
    ip: 192.0.2.20                   # static IPv4 address
    class: home_ac                   # spec filename from etc/specs/ without .yaml

  - name: ecocute
    ip: 192.0.2.30
    class: electric_water_heater
    model: "EQX37WFV"                # optional fallback if device omits EPC 0x8C

  - name: epcube_battery             # multi-EOJ gateways share the same IP across entries
    ip: 192.0.2.10
    class: storage_battery
    scrape_interval: 2m              # optional per-device default polling override
```

Supported fields per device:

| Field | Required | Description |
|---|---|---|
| `name` | Yes | Unique HA-safe identifier using `[a-zA-Z0-9_-]` (must contain at least one letter or digit) |
| `ip` | Yes | Device IPv4 address |
| `class` | Yes | Base spec filename from `etc/specs/` without `.yaml` (or explicit vendor spec name) |
| `manufacturer` | No | Fallback manufacturer name if the device omits EPC `0x8A` |
| `model` | No | Fallback model/product code if the device omits EPC `0x8C` |
| `scrape_interval` | No | Go duration (e.g. `30s`, `2m`) overriding spec default metric intervals for this device |
| `labels` | No | Map of extra Prometheus metric labels (cannot use reserved keys like `device`, `ip`, `class`, `state`, `uid`, or `__*`) |

### Step 4: Configure MQTT and start

1. Open **Settings → Apps → EchonetGO (Beta) → Configuration**.
2. Set **`mqtt_broker`** (for Mosquitto on the same HA host: `tcp://core-mosquitto:1883`) and your **`mqtt_username`** / **`mqtt_password`**.
3. Save and click **Start**.
4. Watch the **Log** tab for:
   - `using EOJ 0x...` for each device
   - `published discovery for <name> (... sensors, ...)`
5. Open **Settings → Devices & Services → MQTT** — your devices will appear automatically, grouped under the **EchonetGO** bridge device.

### Step 5: Common network gotchas

- **Multi-VLAN / multiple NICs:** Set **`multicast_interfaces`** in the app UI to a comma-separated list of host interface names (`eth0,end0.10`) or IPv4 addresses so `INF`/`INFC` push notifications are received from the right VLANs.
- **Mitsubishi / Daikin adapters not replying:** Keep **`strict_source_port_3610: true`** (default); many Japanese adapters drop UDP packets whose source port isn't `3610`.
- **Full option reference & troubleshooting:** See [addon_echonetgo_beta/DOCS.md](addon_echonetgo_beta/DOCS.md) (for `1.0.0-rc.1`) or [addon_echonetgo/DOCS.md](addon_echonetgo/DOCS.md) (for `0.9.51`).

---

## Tested hardware

| Device | Manufacturer | Class | Notes |
|---|---|---|---|
| EP Cube (battery + inverter) | Eternalplanet Energy (`0x000131`) | `storage_battery`, `home_solar` | Uses standard `storage_battery.yaml` and `home_solar.yaml` on a shared IP. Does not report product code (`0x8C`). |
| MAC-900IF AC adapter | Mitsubishi Electric (`0x000006`) | `home_ac` | Auto-loads vendor spec `home_ac_000006.yaml`. Requires `strict_source_port_3610: true`. |
| Ecocute wireless adapter | Daikin Industries (`0x000008`) | `electric_water_heater` | Reports manufacturer (`0x8A`), omits product code (`0x8C`); set `model:` fallback if desired. |
| Smart Cosmo MKN7350S1 | Panasonic (`0x00000B`) | `power_dist_board`, `home_solar`, `water_flow_meter`, `gas_meter` | Multi-EOJ device on a single IP. Power reported in deciwatts (`scale: 0.1`). |

---

## Customizing & contributing device specs

If your hardware exposes generic `level_X` enum values or manufacturer-specific EPCs:

1. **Discover:** Watch Home Assistant entity states or EchonetGO logs while using your physical remote to map which `level_X` values correspond to each setting.
2. **Override locally:** Copy the **entire** [`etc/specs/`](etc/specs) directory to `/addon_configs/<slug>/specs/` (add-on) or point `ECHONET_SPECS_DIR` to your custom directory (standalone). Manufacturer overrides named `{class}_{6-hex-mfg}.yaml` (e.g. `home_ac_000006.yaml`) load automatically when EPC `0x8A` matches. See [Customizing Device Behavior](addon_echonetgo_beta/DOCS.md#customizing-device-behavior) for the full walk-through.
3. **Contribute:** Open a Pull Request with your updated or vendor-override YAML so other owners get plug-and-play support.

---

## Standalone & Docker usage

You can run EchonetGO directly as a binary (Go 1.26.5+) without Home Assistant:

```bash
cp etc/devices.example.yaml etc/devices.yaml
# Edit etc/devices.yaml with your device IPs and classes
make build
MQTT_BROKER="tcp://192.0.2.10:1883" ./bin/echonetgo
```

By default, the standalone binary reads `etc/devices.yaml`, loads specs from `etc/specs/`, and listens on `:9191`.

### HTTP endpoints

- `GET /` — brief HTML status page
- `GET /health` — liveness (`200 {"status":"ok"}`)
- `GET /ready` — readiness (`200 {"status":"ready",...}` once poller and commander initialization finish, else `503`)
- `GET /metrics` — Prometheus/VictoriaMetrics text format (when `ECHONET_METRICS_ENABLED=true`)

### Environment variables

| Variable | Description | Default |
|---|---|---|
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

---

## Architecture & developer reference

- **ECHONET Lite polling & control:** UDP `Get`, `SetC` (with `Set_Res`/`SetC_SNA` validation and 1s/4s/7s verification reads), and `SetI` on port `3610`, with `GETMAP` (`0x9F`) filtering, adaptive payload chunking, and per-host concurrency serialization.
- **Multicast notifications & smart poll skipping:** Listens on `224.0.23.0:3610` for `INF`/`INFC` pushes (acknowledging `INFC`), skips polling for recently pushed `STATMAP` (`0x9D`) EPCs, and self-heals capability maps in the background if devices start offline.
- **MQTT & Energy Dashboard:** Publishes HA discovery metadata (`device_class`, `state_class`, `unit_of_measurement`, enum mappings), sets an MQTT Last Will (`{prefix}/bridge/availability` → `offline`), and resets/re-publishes discovery on broker reconnect.
- **Detached metrics:** `/metrics` reads directly from the poller cache without blocking on device UDP I/O.

### Repository layout

| Path | Purpose |
|---|---|
| `cmd/echonetgo/main.go` | Entrypoint: config load, specs load, poller start, MQTT publisher init, HTTP server with graceful shutdown |
| `internal/config/` | Environment-variable configuration and `devices.yaml`/`devices.json` loader + validation |
| `internal/specs/` | Device class specs (EOJ, metrics, HA metadata, `climate`/`light` blocks), `superclass.go` (`0x80`–`0x8F`), and YAML loader |
| `internal/echonet/` | ECHONET Lite client (`client.go`), UDP transport/multicast (`transport.go`), frame codec (`protocol.go`), `INF`/`INFC` listener (`notification.go`), EDT codec (`encoder.go`), manufacturer table (`manufacturers.go`) |
| `internal/poller/` | State cache (`cache.go`), per-host/per-interval scheduler (`scheduler.go`), capability reconciler (`reconciler.go`) |
| `internal/mqtt/` | MQTT publisher & reconnect/LWT (`publisher.go`), HA auto-discovery (`discovery.go`), command router (`commander.go`) |
| `internal/metrics/` | Detached Prometheus collector reading from the poller cache |
| `internal/api/` | HTTP mux: `/health`, `/ready`, `/metrics`, `/` |
| `internal/logging/` | Leveled logger (`ECHONET_LOG_LEVEL`) |
| `etc/devices.example.yaml` | Example device inventory |
| `etc/specs/*.yaml` | Device class specifications (`{class}.yaml` and `{class}_{manufacturer_hex}.yaml`) |
| `addon_echonetgo/` | Stable Home Assistant add-on package |
| `addon_echonetgo_beta/` | Beta / release-candidate Home Assistant add-on package |
| `tools/` | `echonet_probe.py` (active UDP/EOJ tester) and `echonet_listen.py` (passive `INF`/`INFC` multicast sniffer) |

### Build and test

```bash
make check   # fmt-check, tidy-check, vet, golangci-lint, go test -v -race ./...
make build   # builds ./bin/echonetgo
```

### Attribution

- **[echonetlite_homeassistant](https://github.com/scottyphillips/echonetlite_homeassistant)** & **[pychonet](https://github.com/scottyphillips/pychonet)** — Original Home Assistant integration and Python library; provided entity mapping patterns and protocol behaviors.
- **[echonet-exporter](https://github.com/styygeli/echonet-exporter)** — Foundation for detached Prometheus scraping, UDP chunking, and the YAML spec layout.
- **ECHONET Lite** — The official [ECHONET Consortium](https://echonet.jp/) standard.
