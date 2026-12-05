#!/command/with-contenv sh
# EchonetGO add-on entrypoint. Reads add-on UI options from /data/options.json.
set -e

DEVICES_PATH="/config/devices.yaml"
LOG_LEVEL="info"

opt() {
  jq -r --arg k "$1" 'if .[$k] != null then .[$k] | tostring else empty end' /data/options.json 2>/dev/null
}

if [ -f /data/options.json ]; then
  v=$(opt devices_path) && [ -n "$v" ] && DEVICES_PATH="$v"
  v=$(opt log_level) && [ -n "$v" ] && LOG_LEVEL="$v"

  # MQTT options from UI
  v=$(opt mqtt_broker) && [ -n "$v" ] && export MQTT_BROKER="$v"
  v=$(opt mqtt_username) && [ -n "$v" ] && export MQTT_USER="$v"
  v=$(opt mqtt_password) && [ -n "$v" ] && export MQTT_PASS="$v"

  # Core settings
  v=$(opt listen_addr) && [ -n "$v" ] && export ECHONET_LISTEN_ADDR="$v"
  v=$(opt scrape_timeout_sec) && [ -n "$v" ] && export ECHONET_SCRAPE_TIMEOUT_SEC="$v"
  v=$(opt strict_source_port_3610) && [ -n "$v" ] && export ECHONET_STRICT_SOURCE_PORT_3610="$v"
  v=$(opt metrics_enabled) && [ -n "$v" ] && export ECHONET_METRICS_ENABLED="$v"
  v=$(opt notifications_enabled) && [ -n "$v" ] && export ECHONET_NOTIFICATIONS_ENABLED="$v"
  v=$(opt force_polling) && [ -n "$v" ] && export ECHONET_FORCE_POLLING="$v"
  v=$(opt multicast_interfaces) && [ -n "$v" ] && export ECHONET_MULTICAST_INTERFACES="$v"
fi

export ECHONET_LOG_LEVEL="${LOG_LEVEL:-info}"
[ -n "${DEVICES_PATH}" ] && export ECHONET_DEVICES_PATH="${DEVICES_PATH}"

# Use user-provided specs if the directory exists, else fallback to bundled defaults.
if [ -d "/config/specs" ]; then
  export ECHONET_SPECS_DIR="/config/specs"
else
  export ECHONET_SPECS_DIR="/usr/share/echonetgo/specs"
fi

exec /usr/bin/echonetgo
