# EchonetGO Home Assistant Add-on

[![Open your Home Assistant instance and show the add add-on repository dialog with a specific repository URL pre-filled.](https://my.home-assistant.io/badges/supervisor_add_addon_repository.svg)](https://my.home-assistant.io/redirect/supervisor_add_addon_repository/?repository_url=https%3A%2F%2Fgithub.com%2Finexcession%2FEchonetGO)

Polls ECHONET Lite devices and publishes `sensor`, `climate`, `light`, `switch`, `select`, and `number` entities to Home Assistant via MQTT auto-discovery. Supports bidirectional control. No custom integration required.

## Installation

1. Click the **Add Repository** badge above, or add `https://github.com/inexcession/EchonetGO` under **Settings → Add-ons → Add-on store → ⋮ → Repositories**.
2. Install the **EchonetGO** add-on.
3. Create your device list at `/addon_configs/<slug>/devices.yaml` on your Home Assistant host (see [DOCS.md](DOCS.md) and `etc/devices.example.yaml`).
4. Enter your MQTT broker URL and credentials in the add-on's **Configuration** tab.
5. Start the add-on.

Devices appear under **Settings → Devices & Services → MQTT**, grouped under the "EchonetGO" bridge device.

## Documentation

- [DOCS.md](DOCS.md) — Add-on options, MQTT setup, `addon_config:ro` paths, and troubleshooting.
- [Project README](https://github.com/inexcession/EchonetGO#readme) — Full configuration reference, device classes, architecture, and spec format.
