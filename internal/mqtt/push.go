package mqtt

import (
	"strconv"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/victron-venus/inverter-dashboard-go/internal/push"
	"github.com/victron-venus/inverter-dashboard-go/internal/state"
)

// Push handling has its own lifecycle and is never gated on WebSocket clients.
func (c *Client) SetPushService(service *push.Service) {
	c.pushMu.Lock()
	c.pushService = service
	c.pushMu.Unlock()
}
func (c *Client) resetPush(source string, connected bool) {
	c.pushMu.Lock()
	defer c.pushMu.Unlock()
	c.pushGeneration++
	c.pushSource = source
	if c.pushService != nil {
		c.pushService.Reset(source, connected, time.Now())
	}
}
func (c *Client) pushGenerationNow() uint64 {
	c.pushMu.Lock()
	defer c.pushMu.Unlock()
	return c.pushGeneration
}
func (c *Client) observePush(source string, generation uint64, ob push.Observation) {
	c.pushMu.Lock()
	defer c.pushMu.Unlock()
	if c.pushService != nil && c.pushSource == source && c.pushGeneration == generation {
		c.pushService.Observe(ob, time.Now())
	}
}
func nativePushNotifications(notifications []state.Notification) []push.Native {
	result := make([]push.Native, 0, len(notifications))
	for _, n := range notifications {
		timestamp, _ := time.Parse(time.RFC3339Nano, n.Ts)
		if n.PushIncomplete {
			timestamp = time.Time{}
		}
		if n.Level == "alarm" {
			n.Level = "error"
		}
		result = append(result, push.Native{ID: n.ID, Source: n.Source, Level: n.Level, Title: n.Title, Body: n.Body, Timestamp: timestamp})
	}
	return result
}
func (c *Client) notificationPush(generation uint64, retained bool) {
	c.stateMu.RLock()
	notifications := append([]state.Notification(nil), c.state.Notifications...)
	c.stateMu.RUnlock()
	c.observePush("mqtt", generation, push.Observation{Notifications: nativePushNotifications(notifications), Retained: retained})
}

const acPowerPath = "Ac/Power"

// NativePushSamples reads only actual source leaves. For MQTT, changed identifies
// exactly the leaf received now; other cached leaves cannot refresh a baseline.
// Empty changed means one successful complete gateway snapshot.
func NativePushSamples(all map[string]map[string]interface{}, o CerboOptions, changed string) []state.PushSample {
	f := &pushSampleFilter{changed: changed, samples: []state.PushSample{}}
	f.addPumpValve(all, "pump", o.PumpInstance)
	f.addPumpValve(all, "valve", o.ValveInstance)
	f.addEvCharger(all, o)
	f.addSOC(all)
	if strings.HasSuffix(changed, "/Dc/Battery/Instance") {
		f.samples = append(f.samples, state.PushSample{Kind: "soc", ID: "battery/selection"})
	}
	// A disconnect cannot leave the previous selected-device baseline alive.
	f.addConnectedInvalidations()
	return f.samples
}

type pushSampleFilter struct {
	changed string
	samples []state.PushSample
}

func (f *pushSampleFilter) add(kind, id, leaf string, value interface{}, enabled bool, minimum, maximum float64) {
	if f.changed != "" && f.changed != id+"/"+leaf && f.changed != id+"/Connected" {
		return
	}
	sample := state.PushSample{Kind: kind, ID: id}
	// Connected metadata only invalidates; it is not a new measurement.
	if enabled && (f.changed == "" || f.changed == id+"/"+leaf) {
		sample.Value = pushSampleValue(kind, value, minimum, maximum)
	}
	f.samples = append(f.samples, sample)
}

func pushSampleValue(kind string, value interface{}, minimum, maximum float64) *float64 {
	n, ok := number(value)
	if !ok || n < minimum || n > maximum {
		return nil
	}
	if (kind == "pump" || kind == "valve") && n != 0 && n != 1 {
		return nil
	}
	return &n
}

func (f *pushSampleFilter) addPumpValve(all map[string]map[string]interface{}, kind string, instance int) {
	id := "pump/" + strconv.Itoa(instance)
	prefix := strconv.Itoa(instance) + "/"
	d := leaves{}
	for path, value := range all["pump"] {
		if strings.HasPrefix(path, prefix) {
			d[strings.TrimPrefix(path, prefix)] = value
		}
	}
	leaf := "State"
	if _, exists := d[leaf]; !exists {
		leaf = "Status"
	}
	f.add(kind, id, leaf, d[leaf], d.enabled(), 0, 1)
}

func (f *pushSampleFilter) addEvCharger(all map[string]map[string]interface{}, o CerboOptions) {
	chargers := devices(all, "evcharger")
	chargerID := evChargerID(chargers, o.EVChargerInstance)
	if chargerID == "" {
		return
	}
	d := chargers[chargerID]
	f.add("ev", "evcharger/"+chargerID, acPowerPath, d[acPowerPath], d != nil, 0, 1e9)
}

func evChargerID(chargers map[string]leaves, configured int) string {
	if configured >= 0 {
		return strconv.Itoa(configured)
	}
	for _, id := range sortedStringKeys(chargers) {
		if _, ok := chargers[id].num(acPowerPath); ok {
			return id
		}
	}
	return ""
}

// System SoC is authoritative when exposed. Otherwise use one native battery;
// changing selected identity starts a separate baseline automatically.
func (f *pushSampleFilter) addSOC(all map[string]map[string]interface{}) {
	systems := devices(all, "system")
	if f.addSystemSOC(systems) {
		return
	}
	batteries := devices(all, "battery")
	selected := selectedBatteryInstance(systems, batteries)
	if selected == "" && (strings.HasPrefix(f.changed, "battery/") || strings.HasPrefix(f.changed, "system/")) {
		f.samples = append(f.samples, state.PushSample{Kind: "soc", ID: "battery/unknown"})
	}
	if selected != "" {
		d := batteries[selected]
		f.add("soc", "battery/"+selected, "Soc", d["Soc"], d != nil, 0, 100)
	}
}

func (f *pushSampleFilter) addSystemSOC(systems map[string]leaves) bool {
	for _, id := range sortedStringKeys(systems) {
		if value, exists := systems[id]["Dc/Battery/Soc"]; exists {
			f.add("soc", "system/"+id, "Dc/Battery/Soc", value, true, 0, 100)
			return true
		}
	}
	return false
}

func selectedBatteryInstance(systems map[string]leaves, batteries map[string]leaves) string {
	selected := ""
	for _, id := range sortedStringKeys(systems) {
		if n, ok := systems[id].num("Dc/Battery/Instance"); ok && n >= 0 && n == float64(int(n)) {
			selected = strconv.Itoa(int(n))
			break
		}
	}
	if selected == "" && len(batteries) == 1 {
		for id := range batteries {
			selected = id
		}
	}
	return selected
}

func (f *pushSampleFilter) addConnectedInvalidations() {
	if !strings.HasSuffix(f.changed, "/Connected") {
		return
	}
	parts := strings.Split(f.changed, "/")
	if len(parts) != 3 {
		return
	}
	switch parts[0] {
	case "evcharger":
		f.samples = append(f.samples, state.PushSample{Kind: "ev", ID: parts[0] + "/" + parts[1]})
	case "battery", "system":
		f.samples = append(f.samples, state.PushSample{Kind: "soc", ID: parts[0] + "/" + parts[1]})
	}
}

func pushSamples(samples []state.PushSample) []push.Sample {
	result := make([]push.Sample, 0, len(samples))
	for _, sample := range samples {
		result = append(result, push.Sample{Kind: sample.Kind, ID: sample.ID, Value: sample.Value})
	}
	return result
}

func (c *Client) advanceMQTTSession() uint64 {
	// State callbacks hold the read side until their mutation finishes.
	// Retirement must not pass them while they are waiting for stateMu.
	c.gatewayMu.Lock()
	defer c.gatewayMu.Unlock()
	session := c.mqttSession.Add(1)
	c.resetNativeNotifications(!c.gatewayMode)
	return session
}

func (c *Client) resetMQTTPush(connected bool) {
	c.gatewayMu.Lock()
	defer c.gatewayMu.Unlock()
	if !c.gatewayMode {
		c.resetPush("mqtt", connected)
	}
}

// Paho can already have routed a callback when a session disconnects. Bind the
// subscription's session, not the epoch at the later time its callback runs.
// The separate transport token also allows the current recovery-probe session
// to become authoritative after gateway mode ends.
func (c *Client) bindPushCallback(session uint64, native bool) mqtt.MessageHandler {
	return func(_ mqtt.Client, msg mqtt.Message) {
		generation := c.pushGenerationNow()
		if c.mqttSession.Load() != session {
			return
		}
		if native {
			c.applyCerboMessage(msg, generation, session)
		} else {
			c.applyNotificationMessage(msg, generation, session)
		}
	}
}
