package mqtt

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/inexcession/echonetgo/internal/config"
	"github.com/inexcession/echonetgo/internal/echonet"
	"github.com/inexcession/echonetgo/internal/specs"
)

// minExpireAfterSeconds is the floor for expire_after; per-entity values are
// derived from the scrape interval by expireAfterFor.
const minExpireAfterSeconds = 300

// expireAfterFor sizes the HA expire_after window (seconds) at 2.5 poll cycles
// of interval d, floored at minExpireAfterSeconds so fast pollers don't flap.
func expireAfterFor(d time.Duration) int {
	secs := int(math.Ceil(d.Seconds() * 2.5))
	if secs < minExpireAfterSeconds {
		return minExpireAfterSeconds
	}
	return secs
}

// haDiscoveryPayload is the JSON structure for HA MQTT sensor auto-discovery.
type haDiscoveryPayload struct {
	Name                      string   `json:"name"`
	UniqueID                  string   `json:"unique_id"`
	StateTopic                string   `json:"state_topic"`
	ValueTemplate             string   `json:"value_template"`
	DeviceClass               string   `json:"device_class,omitempty"`
	StateClass                string   `json:"state_class,omitempty"`
	UnitOfMeasurement         string   `json:"unit_of_measurement,omitempty"`
	Options                   []string `json:"options,omitempty"`
	AvailabilityTopic         string   `json:"availability_topic"`
	ExpireAfter               int      `json:"expire_after,omitempty"`
	ForceUpdate               bool     `json:"force_update"`
	SuggestedDisplayPrecision *int     `json:"suggested_display_precision,omitempty"`
	Device                    haDevice `json:"device"`
}

// haClimateDiscoveryPayload is the JSON structure for HA MQTT climate auto-discovery.
type haClimateDiscoveryPayload struct {
	Name                    *string  `json:"name"`
	UniqueID                string   `json:"unique_id"`
	ModeCommandTopic        string   `json:"mode_command_topic"`
	ModeStateTopic          string   `json:"mode_state_topic"`
	TemperatureCommandTopic string   `json:"temperature_command_topic"`
	TemperatureStateTopic   string   `json:"temperature_state_topic"`
	CurrentTemperatureTopic string   `json:"current_temperature_topic"`
	PowerCommandTopic       string   `json:"power_command_topic"`
	FanModeCommandTopic     string   `json:"fan_mode_command_topic,omitempty"`
	FanModeStateTopic       string   `json:"fan_mode_state_topic,omitempty"`
	MinTemp                 float64  `json:"min_temp"`
	MaxTemp                 float64  `json:"max_temp"`
	TempStep                float64  `json:"temp_step"`
	Precision               float64  `json:"precision"`
	AvailabilityTopic       string   `json:"availability_topic"`
	ExpireAfter             int      `json:"expire_after"`
	Device                  haDevice `json:"device"`
	Modes                   []string `json:"modes"`
	FanModes                []string `json:"fan_modes,omitempty"`
}

// haLightDiscoveryPayload is the JSON structure for HA MQTT light auto-discovery.
type haLightDiscoveryPayload struct {
	Name                   *string  `json:"name"`
	UniqueID               string   `json:"unique_id"`
	CommandTopic           string   `json:"command_topic"`
	StateTopic             string   `json:"state_topic"`
	BrightnessCommandTopic string   `json:"brightness_command_topic,omitempty"`
	BrightnessStateTopic   string   `json:"brightness_state_topic,omitempty"`
	BrightnessScale        int      `json:"brightness_scale,omitempty"`
	EffectCommandTopic     string   `json:"effect_command_topic,omitempty"`
	EffectStateTopic       string   `json:"effect_state_topic,omitempty"`
	EffectList             []string `json:"effect_list,omitempty"`
	AvailabilityTopic      string   `json:"availability_topic"`
	ExpireAfter            int      `json:"expire_after"`
	Device                 haDevice `json:"device"`
}

type haDevice struct {
	Identifiers  []string `json:"identifiers"`
	Name         string   `json:"name"`
	Manufacturer string   `json:"manufacturer,omitempty"`
	Model        string   `json:"model,omitempty"`
	SWVersion    string   `json:"sw_version,omitempty"`
	ViaDevice    string   `json:"via_device,omitempty"`
}

func (p *Publisher) ensureDiscovery(dev config.Device, info echonet.DeviceInfo, metricSpecs []specs.MetricSpec, writable map[byte]struct{}, climateSpec *specs.ClimateSpec, lightSpec *specs.LightSpec, metrics map[string]echonet.MetricValue) {
	if info.Manufacturer == "" && info.UID == "" {
		p.mu.Lock()
		p.infoSkips[dev.Name]++
		n := p.infoSkips[dev.Name]
		p.mu.Unlock()
		if n == 5 {
			mqttLog.Warnf("device %s: no manufacturer or UID after %d polls; device may not implement mandatory ECHONET Lite identity properties (0x8A/0x83)", dev.Name, n)
		}
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.published == nil {
		p.published = make(map[string]string)
	}
	if p.publishedWritable == nil {
		p.publishedWritable = make(map[string]map[string]struct{})
	}

	key := dev.Name
	writableCount := -1
	if writable != nil {
		writableCount = len(writable)
	}
	infoKey := fmt.Sprintf("%s|%s|w:%d", info.Manufacturer, info.ProductCode, writableCount)
	availTopic := fmt.Sprintf("%s/%s/availability", p.topicPrefix, dev.Name)
	device := p.buildHADevice(dev, info)

	if prev, ok := p.published[key]; ok && prev == infoKey {
		p.ensureWritableDiscovery(dev, device, availTopic, metricSpecs, writable, climateSpec, lightSpec, metrics)
		return
	}

	p.wipeDeviceDiscovery(dev, metricSpecs)
	publishedSet := make(map[string]struct{})
	p.publishedWritable[key] = publishedSet

	stateTopic := fmt.Sprintf("%s/%s/state", p.topicPrefix, dev.Name)
	allOK := true

	for _, ms := range metricSpecs {
		objectID := dev.Name + "_" + ms.Name
		configTopic := fmt.Sprintf("%s/sensor/%s/config", p.discoveryPrefix, objectID)

		payload := buildSensorPayload(ms, objectID, stateTopic, availTopic, device)

		data, err := json.Marshal(payload)
		if err != nil {
			mqttLog.Warnf("marshal discovery for %s/%s: %v", dev.Name, ms.Name, err)
			allOK = false
			continue
		}
		token := p.client.Publish(configTopic, qos, true, data)
		if !token.WaitTimeout(publishTimeout) {
			mqttLog.Warnf("publish discovery timeout for %s/%s", dev.Name, ms.Name)
			allOK = false
		} else if err := token.Error(); err != nil {
			mqttLog.Warnf("publish discovery for %s/%s: %v", dev.Name, ms.Name, err)
			allOK = false
		}
	}
	if writable != nil {
		if _, failed := p.publishWritableDiscoveryResult(dev, device, availTopic, metricSpecs, writable, climateSpec, lightSpec, metrics, publishedSet); failed > 0 {
			allOK = false
		}
	}
	if climateSpec != nil && !p.publishClimateDiscovery(dev, device, availTopic, climateSpec, metricSpecs) {
		allOK = false
	}
	if lightSpec != nil && !p.publishLightDiscovery(dev, device, availTopic, lightSpec, metricSpecs) {
		allOK = false
	}
	if !allOK {
		mqttLog.Warnf("discovery for %s had publish failures; will retry on next update", dev.Name)
		return
	}
	p.published[key] = infoKey
	mqttLog.Infof("published discovery for %s (%d sensors, mfg=%q [%s] model=%q)", dev.Name, len(metricSpecs), info.Manufacturer, info.ManufacturerCode, info.ProductCode)
}

func (p *Publisher) buildHADevice(dev config.Device, info echonet.DeviceInfo) haDevice {
	device := haDevice{
		Identifiers:  []string{"echonetgo_" + dev.Name},
		Name:         friendlyName(dev.Name),
		Manufacturer: info.Manufacturer,
		Model:        info.ProductCode,
		SWVersion:    p.swVersion,
		ViaDevice:    "echonetgo",
	}
	if info.UID != "" {
		device.Identifiers = append(device.Identifiers, info.UID+"_"+dev.Name)
	}
	return device
}

func (p *Publisher) ensureWritableDiscovery(dev config.Device, device haDevice, availTopic string, metricSpecs []specs.MetricSpec, writable map[byte]struct{}, climateSpec *specs.ClimateSpec, lightSpec *specs.LightSpec, metrics map[string]echonet.MetricValue) {
	if writable == nil {
		return
	}
	publishedSet := p.publishedWritable[dev.Name]
	if publishedSet == nil {
		publishedSet = make(map[string]struct{})
		p.publishedWritable[dev.Name] = publishedSet
	}
	if n := p.publishWritableDiscovery(dev, device, availTopic, metricSpecs, writable, climateSpec, lightSpec, metrics, publishedSet); n > 0 {
		mqttLog.Infof("published %d additional writable discovery entities for %s", n, dev.Name)
	}
}

// buildSensorPayload builds the HA auto-discovery payload for a single metric sensor.
func buildSensorPayload(ms specs.MetricSpec, objectID, stateTopic, availTopic string, device haDevice) haDiscoveryPayload {
	payload := haDiscoveryPayload{
		Name:              friendlyName(ms.Name),
		UniqueID:          "echonetgo_" + objectID,
		StateTopic:        stateTopic,
		ValueTemplate:     fmt.Sprintf("{{ value_json.%s | default(None) }}", ms.Name),
		AvailabilityTopic: availTopic,
		ExpireAfter:       expireAfterFor(ms.ScrapeInterval),
		Device:            device,
		ForceUpdate:       true,
	}

	if ms.HADeviceClass != "" && ms.HADeviceClass != "enum" {
		payload.DeviceClass = ms.HADeviceClass
	}
	if ms.HAStateClass != "" {
		payload.StateClass = ms.HAStateClass
	}
	if ms.HAUnit != "" {
		payload.UnitOfMeasurement = ms.HAUnit
	}

	if ms.HADeviceClass == "enum" && len(ms.Enum) > 0 {
		payload.DeviceClass = "enum"
		payload.StateClass = ""
		payload.UnitOfMeasurement = ""
		options := make([]string, 0, len(ms.Enum))
		for _, label := range ms.Enum {
			options = append(options, label)
		}
		sort.Strings(options)
		payload.Options = options
		payload.ValueTemplate = fmt.Sprintf("{{ value_json.%s_str | default(value_json.%s | default(None)) }}", ms.Name, ms.Name)
	}

	if ms.HADeviceClass == "power" || ms.HADeviceClass == "energy" {
		payload.SuggestedDisplayPrecision = intPtr(1)
	}
	if ms.HADeviceClass == "temperature" {
		payload.SuggestedDisplayPrecision = intPtr(1)
	}
	return payload
}

func (p *Publisher) publishClimateDiscovery(dev config.Device, device haDevice, availTopic string, cl *specs.ClimateSpec, metricSpecs []specs.MetricSpec) bool {
	base := fmt.Sprintf("%s/%s/climate", p.topicPrefix, dev.Name)
	modeState := base + "/mode/state"
	modeCmd := base + "/mode/set"
	tempState := base + "/temperature/state"
	tempCmd := base + "/temperature/set"
	currentTemp := base + "/current_temperature"
	powerCmd := base + "/power/set"

	payload := haClimateDiscoveryPayload{
		Name:                    nil,
		UniqueID:                "echonetgo_" + dev.Name + "_climate",
		ModeCommandTopic:        modeCmd,
		ModeStateTopic:          modeState,
		TemperatureCommandTopic: tempCmd,
		TemperatureStateTopic:   tempState,
		CurrentTemperatureTopic: currentTemp,
		PowerCommandTopic:       powerCmd,
		MinTemp:                 cl.MinTemp,
		MaxTemp:                 cl.MaxTemp,
		TempStep:                cl.TempStep,
		Precision:               1.0,
		AvailabilityTopic:       availTopic,
		ExpireAfter:             expireAfterFor(slowestMetricInterval(metricSpecs, 0x80, cl.ModeEPC, cl.TemperatureEPC, cl.CurrentTemperatureEPC, cl.FanModeEPC)),
		Device:                  device,
		Modes:                   climateModesList(cl.Modes),
	}
	if cl.FanModeEPC != 0 {
		payload.FanModeCommandTopic = base + "/fan_mode/set"
		payload.FanModeStateTopic = base + "/fan_mode/state"
		payload.FanModes = fanModesFromSpec(metricSpecs, cl)
		if len(payload.FanModes) == 0 {
			payload.FanModes = []string{"auto", "low", "medium", "high"}
		}
	}
	data, err := json.Marshal(payload)
	if err != nil {
		mqttLog.Warnf("marshal climate discovery for %s: %v", dev.Name, err)
		return false
	}
	configTopic := fmt.Sprintf("%s/climate/%s_climate/config", p.discoveryPrefix, dev.Name)
	token := p.client.Publish(configTopic, qos, true, data)
	if !token.WaitTimeout(publishTimeout) {
		mqttLog.Warnf("publish climate discovery timeout for %s", dev.Name)
		return false
	}
	if err := token.Error(); err != nil {
		mqttLog.Warnf("publish climate discovery for %s: %v", dev.Name, err)
		return false
	}
	mqttLog.Infof("published climate discovery for %s", dev.Name)
	return true
}

func (p *Publisher) publishWritableDiscovery(dev config.Device, device haDevice, availTopic string, metricSpecs []specs.MetricSpec, writable map[byte]struct{}, climateSpec *specs.ClimateSpec, lightSpec *specs.LightSpec, metrics map[string]echonet.MetricValue, alreadyPublished map[string]struct{}) int {
	publishedCount, _ := p.publishWritableDiscoveryResult(dev, device, availTopic, metricSpecs, writable, climateSpec, lightSpec, metrics, alreadyPublished)
	return publishedCount
}

func (p *Publisher) publishWritableDiscoveryResult(dev config.Device, device haDevice, availTopic string, metricSpecs []specs.MetricSpec, writable map[byte]struct{}, climateSpec *specs.ClimateSpec, lightSpec *specs.LightSpec, metrics map[string]echonet.MetricValue, alreadyPublished map[string]struct{}) (int, int) {
	publishedCount := 0
	failedCount := 0
	for _, ms := range metricSpecs {
		if alreadyPublished != nil {
			if _, ok := alreadyPublished[ms.Name]; ok {
				continue
			}
		}
		if !isWritableDiscoveryMetric(ms, metrics, writable, climateSpec, lightSpec) {
			continue
		}
		entityType := specs.WritableEntityType(ms)
		if entityType == "" {
			continue
		}
		objectID := dev.Name + "_" + ms.Name
		base := fmt.Sprintf("%s/%s/%s/%s", p.topicPrefix, dev.Name, entityType, ms.Name)
		payload := baseWritablePayload(ms, objectID, base+"/set", base+"/state", availTopic, device)
		var ok bool
		switch entityType {
		case "switch":
			ok = p.publishSwitchDiscovery(dev.Name, ms.Name, objectID, payload)
		case "select":
			ok = p.publishSelectDiscovery(dev.Name, ms, objectID, payload)
		case "number":
			ok = p.publishNumberDiscovery(dev.Name, ms, objectID, payload)
		}
		if ok {
			if alreadyPublished != nil {
				alreadyPublished[ms.Name] = struct{}{}
			}
			publishedCount++
		} else {
			failedCount++
		}
	}
	return publishedCount, failedCount
}

func isWritableDiscoveryMetric(ms specs.MetricSpec, metrics map[string]echonet.MetricValue, writable map[byte]struct{}, climateSpec *specs.ClimateSpec, lightSpec *specs.LightSpec) bool {
	if _, ok := metrics[ms.Name]; !ok {
		return false
	}
	if _, ok := writable[ms.EPC]; !ok {
		return false
	}
	return !climateSpec.HandlesEPC(ms.EPC) && !lightSpec.HandlesEPC(ms.EPC)
}

func baseWritablePayload(ms specs.MetricSpec, objectID, commandTopic, stateTopic, availTopic string, device haDevice) map[string]any {
	return map[string]any{
		"name":               friendlyName(ms.Name),
		"unique_id":          "echonetgo_" + objectID,
		"command_topic":      commandTopic,
		"state_topic":        stateTopic,
		"availability_topic": availTopic,
		"expire_after":       expireAfterFor(ms.ScrapeInterval),
		"device":             device,
	}
}

func (p *Publisher) publishSwitchDiscovery(devName, metricName, objectID string, payload map[string]any) bool {
	return p.publishWritableEntityDiscovery("switch", devName, metricName, objectID, payload)
}

func (p *Publisher) publishSelectDiscovery(devName string, ms specs.MetricSpec, objectID string, payload map[string]any) bool {
	options := selectOptionsOrdered(ms)
	if options == nil {
		options = make([]string, 0, len(ms.ReverseEnum))
		for label := range ms.ReverseEnum {
			options = append(options, label)
		}
		sort.Strings(options)
	}
	payload["options"] = options
	return p.publishWritableEntityDiscovery("select", devName, ms.Name, objectID, payload)
}

func (p *Publisher) publishNumberDiscovery(devName string, ms specs.MetricSpec, objectID string, payload map[string]any) bool {
	minVal := 0.0
	if ms.NumberMin != nil {
		minVal = *ms.NumberMin
	}
	maxVal := 255.0
	if ms.Size == 2 {
		maxVal = 65535
	}
	if ms.NumberMax != nil {
		maxVal = *ms.NumberMax
	}
	step := 1.0
	if ms.Scale != 0 && ms.Scale != 1 {
		step = ms.Scale
	}
	payload["min"] = minVal
	payload["max"] = maxVal
	payload["step"] = step
	if ms.HAUnit != "" {
		payload["unit_of_measurement"] = ms.HAUnit
	}
	return p.publishWritableEntityDiscovery("number", devName, ms.Name, objectID, payload)
}

func (p *Publisher) publishWritableEntityDiscovery(entityType, devName, metricName, objectID string, payload map[string]any) bool {
	data, err := json.Marshal(payload)
	if err != nil {
		mqttLog.Warnf("marshal %s discovery for %s/%s: %v", entityType, devName, metricName, err)
		return false
	}
	topic := fmt.Sprintf("%s/%s/%s/config", p.discoveryPrefix, entityType, objectID)
	token := p.client.Publish(topic, qos, true, data)
	if token.WaitTimeout(publishTimeout) && token.Error() == nil {
		mqttLog.Debugf("published %s discovery for %s/%s", entityType, devName, metricName)
		return true
	}
	return false
}

func (p *Publisher) wipeDeviceDiscovery(dev config.Device, metricSpecs []specs.MetricSpec) {
	for _, ms := range metricSpecs {
		objectID := dev.Name + "_" + ms.Name
		for _, entityType := range []string{"sensor", "switch", "select", "number"} {
			topic := fmt.Sprintf("%s/%s/%s/config", p.discoveryPrefix, entityType, objectID)
			p.client.Publish(topic, qos, true, []byte{})
		}
	}
	climateTopic := fmt.Sprintf("%s/climate/%s_climate/config", p.discoveryPrefix, dev.Name)
	p.client.Publish(climateTopic, qos, true, []byte{})
	lightTopic := fmt.Sprintf("%s/light/%s_light/config", p.discoveryPrefix, dev.Name)
	p.client.Publish(lightTopic, qos, true, []byte{})
	mqttLog.Infof("wiped stale discovery for %s (%d metrics)", dev.Name, len(metricSpecs))
}

// publishBridgeDevice registers the EchonetGO bridge as a named device in HA
// so that child devices (via_device) have a proper parent.
func (p *Publisher) publishBridgeDevice() {
	device := haDevice{
		Identifiers:  []string{"echonetgo"},
		Name:         "EchonetGO",
		Manufacturer: "github.com/inexcession/EchonetGO",
		Model:        "ECHONET Lite Gateway",
		SWVersion:    p.swVersion,
	}
	availTopic := fmt.Sprintf("%s/bridge/availability", p.topicPrefix)
	stateTopic := fmt.Sprintf("%s/bridge/state", p.topicPrefix)

	payload := haDiscoveryPayload{
		Name:              "Status",
		UniqueID:          "echonetgo_bridge_status",
		StateTopic:        stateTopic,
		ValueTemplate:     "{{ value_json.status }}",
		AvailabilityTopic: availTopic,
		Device:            device,
		ForceUpdate:       true,
	}

	data, err := json.Marshal(payload)
	if err != nil {
		mqttLog.Warnf("marshal bridge discovery: %v", err)
		return
	}
	token := p.client.Publish(fmt.Sprintf("%s/sensor/echonetgo_bridge_status/config", p.discoveryPrefix), qos, true, data)
	if !token.WaitTimeout(publishTimeout) {
		mqttLog.Warnf("publish bridge discovery timeout")
		return
	}

	p.client.Publish(availTopic, qos, true, "online")
	stateData, _ := json.Marshal(map[string]string{"status": "online"})
	p.client.Publish(stateTopic, qos, true, stateData)

	mqttLog.Infof("published bridge device discovery")
}

var titleCaser = cases.Title(language.English)

func friendlyName(name string) string {
	return strings.ReplaceAll(titleCaser.String(strings.ReplaceAll(name, "_", " ")), "  ", " ")
}

func intPtr(v int) *int { return &v }

// orderedLabelsWithExtras returns labels matching preferredOrder first,
// followed by any remaining keys sorted alphabetically for deterministic output.
func orderedLabelsWithExtras(preferredOrder []string, labels map[string]int) []string {
	inOrder := make(map[string]struct{}, len(preferredOrder))
	out := make([]string, 0, len(labels))
	for _, label := range preferredOrder {
		inOrder[label] = struct{}{}
		if _, ok := labels[label]; ok {
			out = append(out, label)
		}
	}
	var extras []string
	for label := range labels {
		if _, ok := inOrder[label]; !ok {
			extras = append(extras, label)
		}
	}
	sort.Strings(extras)
	return append(out, extras...)
}

// selectOptionsOrdered returns options in a defined order for metrics that need it (e.g. 0xA4
// on MAC-900IF: blade position ceiling→floor). Returns nil to use default alphabetical order.
func selectOptionsOrdered(ms specs.MetricSpec) []string {
	if ms.Name != "air_flow_direction_horizontal" {
		return nil
	}
	return orderedLabelsWithExtras([]string{"uppermost", "upper_mid", "middle", "lower_mid", "lowermost"}, ms.ReverseEnum)
}

func fanModesFromSpec(metricSpecs []specs.MetricSpec, cl *specs.ClimateSpec) []string {
	if cl == nil || cl.FanModeEPC == 0 {
		return nil
	}
	if len(cl.FanModes) > 0 {
		return cl.FanModes
	}
	epc := cl.FanModeEPC
	for _, m := range metricSpecs {
		if m.EPC != epc {
			continue
		}
		if len(m.ReverseEnum) == 0 {
			return nil
		}
		order := []string{"auto", "level_1", "level_2", "level_3", "level_4", "level_5", "level_6", "level_7", "level_8"}
		return orderedLabelsWithExtras(order, m.ReverseEnum)
	}
	return nil
}

func climateModesList(modes map[string]*int) []string {
	order := []string{"off", "auto", "cool", "heat", "dry", "fan_only"}
	inOrder := make(map[string]struct{}, len(order))
	out := make([]string, 0, len(modes))
	for _, m := range order {
		inOrder[m] = struct{}{}
		if _, ok := modes[m]; ok {
			out = append(out, m)
		}
	}
	var extras []string
	for m := range modes {
		if _, ok := inOrder[m]; !ok {
			extras = append(extras, m)
		}
	}
	sort.Strings(extras)
	return append(out, extras...)
}

// slowestMetricInterval returns the largest ScrapeInterval among the metrics
// matching epcs (skipping 0/unmatched), used to size expire_after for multi-EPC
// entities like climate and light. Returns 0 if none match.
func slowestMetricInterval(metricSpecs []specs.MetricSpec, epcs ...byte) time.Duration {
	var slowest time.Duration
	for _, epc := range epcs {
		if epc == 0 {
			continue
		}
		for _, m := range metricSpecs {
			if m.EPC == epc && m.ScrapeInterval > slowest {
				slowest = m.ScrapeInterval
			}
		}
	}
	return slowest
}

func (p *Publisher) publishLightDiscovery(dev config.Device, device haDevice, availTopic string, lt *specs.LightSpec, metricSpecs []specs.MetricSpec) bool {
	base := fmt.Sprintf("%s/%s/light", p.topicPrefix, dev.Name)
	powerCmd := base + "/power/set"
	powerState := base + "/power/state"

	payload := haLightDiscoveryPayload{
		Name:              nil,
		UniqueID:          "echonetgo_" + dev.Name + "_light",
		CommandTopic:      powerCmd,
		StateTopic:        powerState,
		AvailabilityTopic: availTopic,
		ExpireAfter:       expireAfterFor(slowestMetricInterval(metricSpecs, 0x80, lt.BrightnessEPC, lt.ColorSettingEPC, lt.SceneEPC)),
		Device:            device,
	}
	if lt.BrightnessEPC != 0 {
		payload.BrightnessCommandTopic = base + "/brightness/set"
		payload.BrightnessStateTopic = base + "/brightness/state"
		payload.BrightnessScale = 100
	}
	if lt.ColorSettingEPC != 0 && len(lt.ColorSettings) > 0 {
		payload.EffectCommandTopic = base + "/effect/set"
		payload.EffectStateTopic = base + "/effect/state"
		effects := make([]string, 0, len(lt.ColorSettings))
		for label := range lt.ColorSettings {
			effects = append(effects, label)
		}
		sort.Strings(effects)
		payload.EffectList = effects
	} else if lt.SceneEPC != 0 && lt.MaxScenes > 0 {
		payload.EffectCommandTopic = base + "/effect/set"
		payload.EffectStateTopic = base + "/effect/state"
		effects := make([]string, 0, lt.MaxScenes)
		for i := 1; i <= lt.MaxScenes; i++ {
			effects = append(effects, fmt.Sprintf("scene_%d", i))
		}
		payload.EffectList = effects
	}
	data, err := json.Marshal(payload)
	if err != nil {
		mqttLog.Warnf("marshal light discovery for %s: %v", dev.Name, err)
		return false
	}
	configTopic := fmt.Sprintf("%s/light/%s_light/config", p.discoveryPrefix, dev.Name)
	token := p.client.Publish(configTopic, qos, true, data)
	if !token.WaitTimeout(publishTimeout) {
		mqttLog.Warnf("publish light discovery timeout for %s", dev.Name)
		return false
	}
	if err := token.Error(); err != nil {
		mqttLog.Warnf("publish light discovery for %s: %v", dev.Name, err)
		return false
	}
	mqttLog.Infof("published light discovery for %s", dev.Name)
	return true
}
