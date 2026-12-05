package metrics

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/inexcession/echonetgo/internal/config"
	"github.com/inexcession/echonetgo/internal/echonet"
	"github.com/inexcession/echonetgo/internal/poller"
	"github.com/inexcession/echonetgo/internal/specs"
	"github.com/prometheus/client_golang/prometheus"
)

const namespace = "echonet"

type enumValueMeta struct {
	rawInt     int
	stateLabel string
}

type enumMeta struct {
	desc   *prometheus.Desc
	values []enumValueMeta
}

// Collector implements prometheus.Collector, serving cached metrics from the
// detached poller. Collect emits const metrics from a cache snapshot and never
// does network I/O.
type Collector struct {
	baseClasses    map[string]string
	cfg            *config.Config
	cache          *poller.Cache
	extraLabelKeys []string

	scrapeSuccess       *prometheus.Desc
	scrapeDuration      *prometheus.Desc
	lastScrapeTimestamp *prometheus.Desc
	deviceInfo          *prometheus.Desc
	metricDescs         map[string]map[string]*prometheus.Desc
	enumDescs           map[string]map[string]*prometheus.Desc
	enumMetricDescs     map[string]map[string]enumMeta
}

// NewCollector builds descriptors from device specs and returns a collector
// that reads from the given cache. Register on a dedicated prometheus.Registry.
func NewCollector(cfg *config.Config, cache *poller.Cache, deviceSpecs map[string]*specs.DeviceSpec) *Collector {
	extraLabelKeys := collectExtraLabelKeys(cfg.Devices)
	allLabelNames := append([]string{"device", "ip", "class"}, extraLabelKeys...)
	infoLabelNames := append(append([]string{}, allLabelNames...), "manufacturer", "product_code", "uid")

	c := &Collector{
		baseClasses:    make(map[string]string),
		cfg:            cfg,
		cache:          cache,
		extraLabelKeys: extraLabelKeys,
		scrapeSuccess: prometheus.NewDesc(
			prometheus.BuildFQName(namespace, "", "scrape_success"),
			"1 if the last scrape of this device succeeded, 0 otherwise.",
			allLabelNames,
			nil,
		),
		scrapeDuration: prometheus.NewDesc(
			prometheus.BuildFQName(namespace, "", "scrape_duration_seconds"),
			"Duration of the last scrape for this device in seconds.",
			allLabelNames,
			nil,
		),
		lastScrapeTimestamp: prometheus.NewDesc(
			prometheus.BuildFQName(namespace, "", "last_scrape_timestamp_seconds"),
			"Unix timestamp of the last successful scrape for this device.",
			allLabelNames,
			nil,
		),
		deviceInfo: prometheus.NewDesc(
			prometheus.BuildFQName(namespace, "", "device_info"),
			"Static device identity labels from generic ECHONET properties.",
			infoLabelNames,
			nil,
		),
		metricDescs:     make(map[string]map[string]*prometheus.Desc),
		enumDescs:       make(map[string]map[string]*prometheus.Desc),
		enumMetricDescs: make(map[string]map[string]enumMeta),
	}

	// Process base classes before vendor overrides so canonical descriptors use
	// the base class's help text and subsystem, and vendor-only metrics attach
	// to the same base class descriptor map.
	specKeys := make([]string, 0, len(deviceSpecs))
	for k := range deviceSpecs {
		specKeys = append(specKeys, k)
	}
	sort.Slice(specKeys, func(i, j int) bool {
		bi := baseClassForSpecKey(specKeys[i], deviceSpecs)
		bj := baseClassForSpecKey(specKeys[j], deviceSpecs)
		iv := bi != specKeys[i]
		jv := bj != specKeys[j]
		if iv != jv {
			return !iv
		}
		return specKeys[i] < specKeys[j]
	})

	for _, specKey := range specKeys {
		spec := deviceSpecs[specKey]
		if spec == nil {
			continue
		}
		baseClass := baseClassForSpecKey(specKey, deviceSpecs)
		c.baseClasses[specKey] = baseClass
		subsystem := subsystemForClass(baseClass)
		if c.metricDescs[baseClass] == nil {
			c.metricDescs[baseClass] = make(map[string]*prometheus.Desc)
		}
		if c.enumDescs[baseClass] == nil {
			c.enumDescs[baseClass] = make(map[string]*prometheus.Desc)
		}
		if c.enumMetricDescs[specKey] == nil {
			c.enumMetricDescs[specKey] = make(map[string]enumMeta)
		}
		for _, m := range spec.Metrics {
			if _, exists := c.metricDescs[baseClass][m.Name]; !exists {
				c.metricDescs[baseClass][m.Name] = prometheus.NewDesc(
					prometheus.BuildFQName(namespace, subsystem, m.Name),
					m.Help,
					allLabelNames,
					nil,
				)
			}
			if len(m.Enum) > 0 {
				enumDesc, exists := c.enumDescs[baseClass][m.Name]
				if !exists {
					meta := buildEnumMeta(subsystem, m, allLabelNames)
					c.enumDescs[baseClass][m.Name] = meta.desc
					c.enumMetricDescs[specKey][m.Name] = meta
				} else {
					c.enumMetricDescs[specKey][m.Name] = buildEnumMetaWithDesc(enumDesc, m)
				}
			}
		}
	}

	return c
}

func baseClassForSpecKey(specKey string, deviceSpecs map[string]*specs.DeviceSpec) string {
	idx := strings.LastIndexByte(specKey, '_')
	if idx <= 0 || len(specKey)-idx-1 != 6 {
		return specKey
	}
	for _, r := range specKey[idx+1:] {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return specKey
		}
	}
	base := specKey[:idx]
	if _, ok := deviceSpecs[base]; ok {
		return base
	}
	return specKey
}

// Describe implements prometheus.Collector. No cache access; all descriptors
// are built once at construction time.
func (c *Collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.scrapeSuccess
	ch <- c.scrapeDuration
	ch <- c.lastScrapeTimestamp
	ch <- c.deviceInfo
	for _, descs := range c.metricDescs {
		for _, d := range descs {
			ch <- d
		}
	}
	for _, descs := range c.enumDescs {
		for _, d := range descs {
			ch <- d
		}
	}
}

// Collect implements prometheus.Collector. Safe for concurrent calls: collector
// state is read-only after construction and the cache is internally synchronized.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	for _, dev := range c.cfg.Devices {
		c.collectDevice(ch, dev)
	}
}

func (c *Collector) collectDevice(ch chan<- prometheus.Metric, dev config.Device) {
	success, durationSec, lastScrape, metrics := c.cache.Get(dev)
	info := c.cache.GetInfo(dev)
	labels := c.labelValues(dev)

	successVal := 0.0
	if success {
		successVal = 1
	}
	ch <- prometheus.MustNewConstMetric(c.scrapeSuccess, prometheus.GaugeValue, successVal, labels...)
	ch <- prometheus.MustNewConstMetric(c.scrapeDuration, prometheus.GaugeValue, durationSec, labels...)

	infoLabels := append(append([]string{}, labels...), info.Manufacturer, info.ProductCode, info.UID)
	ch <- prometheus.MustNewConstMetric(c.deviceInfo, prometheus.GaugeValue, 1, infoLabels...)

	if success && !lastScrape.IsZero() {
		ch <- prometheus.MustNewConstMetric(c.lastScrapeTimestamp, prometheus.GaugeValue, float64(lastScrape.Unix()), labels...)
	}

	enumSpecKey := dev.Class
	baseClass := c.baseClasses[dev.Class]
	if dev.Class == baseClass && info.ManufacturerCode != "" {
		vendorKey := dev.Class + "_" + info.ManufacturerCode
		if _, ok := c.enumMetricDescs[vendorKey]; ok {
			enumSpecKey = vendorKey
		}
	}
	c.collectDeviceMetrics(ch, baseClass, enumSpecKey, labels, metrics)
}

func (c *Collector) collectDeviceMetrics(ch chan<- prometheus.Metric, class, enumSpecKey string, labels []string, metrics map[string]echonet.MetricValue) {
	classDescs, ok := c.metricDescs[class]
	if !ok {
		return
	}
	classEnumDescs := c.enumMetricDescs[enumSpecKey]
	baseEnumDescs := c.enumMetricDescs[class]

	for name, mv := range metrics {
		desc, ok := classDescs[name]
		if !ok {
			continue
		}
		vt := prometheus.GaugeValue
		if mv.Type == "counter" {
			vt = prometheus.CounterValue
		}
		ch <- prometheus.MustNewConstMetric(desc, vt, mv.Value, labels...)

		meta, hasEnum := classEnumDescs[name]
		if !hasEnum && enumSpecKey != class {
			meta, hasEnum = baseEnumDescs[name]
		}
		if !hasEnum {
			continue
		}
		raw := int(math.Round(mv.Value))

		enumLabels := make([]string, len(labels)+1)
		copy(enumLabels, labels)
		for _, valMeta := range meta.values {
			v := 0.0
			if raw == valMeta.rawInt {
				v = 1
			}
			enumLabels[len(labels)] = valMeta.stateLabel
			ch <- prometheus.MustNewConstMetric(meta.desc, prometheus.GaugeValue, v, enumLabels...)
		}
	}
}

func (c *Collector) labelValues(dev config.Device) []string {
	values := make([]string, 0, 3+len(c.extraLabelKeys))
	values = append(values, dev.Name, dev.IP, dev.Class)
	for _, k := range c.extraLabelKeys {
		values = append(values, dev.Labels[k])
	}
	return values
}

func collectExtraLabelKeys(devices []config.Device) []string {
	set := make(map[string]struct{})
	for _, dev := range devices {
		for k := range dev.Labels {
			if k == "" {
				continue
			}
			set[k] = struct{}{}
		}
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func subsystemForClass(class string) string {
	switch class {
	case "storage_battery":
		return "battery"
	case "home_solar":
		return "solar"
	case "home_ac":
		return "ac"
	default:
		return class
	}
}

func sanitizeEnumLabel(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevUnderscore := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevUnderscore = false
			continue
		}
		if !prevUnderscore {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "value"
	}
	return out
}

func buildEnumMeta(subsystem string, m specs.MetricSpec, labels []string) enumMeta {
	descLabels := append(append([]string{}, labels...), "state")

	// Use _info suffix for the labeled state metrics to avoid collisions with
	// the raw numeric gauge (which might already have _state or other suffixes).
	metricName := m.Name + "_info"

	help := m.Help
	if help == "" {
		help = fmt.Sprintf("Current state of %s.", m.Name)
	}
	help = fmt.Sprintf("%s (1 if active, else 0)", strings.TrimSuffix(help, "."))

	desc := prometheus.NewDesc(
		prometheus.BuildFQName(namespace, subsystem, metricName),
		help,
		descLabels,
		nil,
	)

	return buildEnumMetaWithDesc(desc, m)
}

func buildEnumMetaWithDesc(desc *prometheus.Desc, m specs.MetricSpec) enumMeta {

	keys := make([]int, 0, len(m.Enum))
	for value := range m.Enum {
		keys = append(keys, value)
	}
	sort.Ints(keys)

	var values []enumValueMeta
	usedLabels := make(map[string]struct{}, len(m.Enum))

	for _, value := range keys {
		label := m.Enum[value]
		stateLabel := sanitizeEnumLabel(label)
		if _, exists := usedLabels[stateLabel]; exists {
			stateLabel = fmt.Sprintf("%s_0x%x", stateLabel, value)
		}
		usedLabels[stateLabel] = struct{}{}
		values = append(values, enumValueMeta{
			rawInt:     value,
			stateLabel: stateLabel,
		})
	}

	return enumMeta{
		desc:   desc,
		values: values,
	}
}
