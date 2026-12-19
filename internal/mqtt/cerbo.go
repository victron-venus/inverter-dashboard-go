package mqtt

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/victron-venus/inverter-dashboard-go/internal/push"
	"github.com/victron-venus/inverter-dashboard-go/internal/state"
	"github.com/victron-venus/inverter-dashboard-go/internal/version"
)

const keepaliveInterval = 20 * time.Second

const (
	dcVoltagePath   = "Dc/0/Voltage"
	dcCurrentPath   = "Dc/0/Current"
	powerPathSuffix = "/Power"
)

var inverterStates = map[int]string{0: "Off", 1: "Low Power", 2: "Fault", 3: "Bulk", 4: "Absorption", 5: "Float", 6: "Storage", 7: "Equalize", 8: "Passthru", 9: "Inverting", 10: "Power assist", 11: "Power supply", 252: "External control"}

// CerboOptions selects explicitly configured device instances; zero is a valid instance.
type CerboOptions struct{ TankInstance, PumpInstance, ValveInstance, EVInstance, EVChargerInstance int }

var directFields = []string{"grid_l1_available", "grid_l2_available", "grid_l3_available", "g1", "g2", "g3", "gt", "t1", "t2", "t3", "tt", "bv", "bc", "bp", "battery_soc", "battery_voltage", "battery_current", "battery_power", "setpoint", "inverter_state", "solar_total", "mppt_total", "pv_total", "pv_inverter_total", "batteries", "mppt_chargers", "mppt_individual", "pv_inverters", "loads", "load_names", "ev_power", "car_charging_power", "ev_charging_kw", "ev_charging_power", "car_soc", "ev_present", "evcharger_present", "discovered_water_ev", "ess_mode", "water_level", "water_valve", "pump_switch", "water_valve_mode", "pump_mode", "water_pump_mode"}

func emptyAvailability() map[string]bool {
	m := map[string]bool{}
	for _, k := range directFields {
		m[k] = false
	}
	return m
}

// VoltageSOC matches the desktop dashboard's configured 40–54.4 V pack estimate.
// Individual battery rows retain their device-reported SOC.
func VoltageSOC(v float64) float64 {
	return math.Round(math.Max(0, math.Min(100, (v-40)/(54.4-40)*100)))
}
func stateFromCurrent(v float64) string {
	if v > 0.5 {
		return "Charging"
	}
	if v < -0.5 {
		return "Discharging"
	}
	return "Idle"
}
func parseCerboPayload(payload []byte) (interface{}, bool) {
	var body map[string]interface{}
	if json.Unmarshal(payload, &body) != nil {
		return nil, false
	}
	value, ok := body["value"]
	return value, ok
}
func number(v interface{}) (float64, bool) {
	var n float64
	switch v := v.(type) {
	case float64:
		n = v
	case float32:
		n = float64(v)
	case int:
		n = float64(v)
	case int64:
		n = float64(v)
	default:
		return 0, false
	}
	return n, !math.IsNaN(n) && !math.IsInf(n, 0)
}
func sortedStringKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, ea := strconv.Atoi(keys[i])
		b, eb := strconv.Atoi(keys[j])
		if ea == nil && eb == nil {
			return a < b
		}
		return keys[i] < keys[j]
	})
	return keys
}

type leaves map[string]interface{}

func (d leaves) num(paths ...string) (float64, bool) {
	for _, p := range paths {
		if n, ok := number(d[p]); ok {
			return n, true
		}
	}
	return 0, false
}
func (d leaves) str(paths ...string) string {
	for _, p := range paths {
		if s, ok := d[p].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}
func (d leaves) sum(paths ...string) (float64, bool) {
	total := 0.0
	valid := false
	for _, p := range paths {
		if n, ok := d.num(p); ok {
			total += n
			valid = true
		}
	}
	return total, valid
}
func (d leaves) acPower() (float64, bool) {
	if n, ok := d.num("Ac/Power"); ok {
		return n, true
	}
	return d.sum("Ac/L1/Power", "Ac/L2/Power", "Ac/L3/Power")
}
func (d leaves) dcPower() (float64, bool) {
	if n, ok := d.num("Dc/0/Power"); ok {
		return n, true
	}
	v, hv := d.num(dcVoltagePath)
	i, hi := d.num(dcCurrentPath)
	return v * i, hv && hi
}
func (d leaves) enabled() bool {
	if _, exists := d["Connected"]; !exists {
		return true
	}
	n, ok := d.num("Connected")
	return ok && n == 1
}
func devices(all map[string]map[string]interface{}, kind string) map[string]leaves {
	out := map[string]leaves{}
	for path, value := range all[kind] {
		id, p, ok := strings.Cut(path, "/")
		if !ok {
			continue
		}
		if _, err := strconv.Atoi(id); err != nil {
			continue
		}
		if out[id] == nil {
			out[id] = leaves{}
		}
		out[id][p] = value
	}
	for id, d := range out {
		if !d.enabled() {
			delete(out, id)
		}
	}
	return out
}
func deviceName(d leaves, fallback string) string {
	if s := d.str("CustomName", "ProductName"); s != "" {
		return s
	}
	return fallback
}
func firstNum(ds map[string]leaves, paths ...string) (float64, bool) {
	for _, id := range sortedStringKeys(ds) {
		if n, ok := ds[id].num(paths...); ok {
			return n, true
		}
	}
	return 0, false
}

// firstLeaf preserves an explicitly unknown authoritative measurement.
func firstLeaf(ds map[string]leaves, path string) (float64, bool, bool) {
	for _, id := range sortedStringKeys(ds) {
		if raw, exists := ds[id][path]; exists {
			n, valid := number(raw)
			return n, valid, true
		}
	}
	return 0, false, false
}

// cerboOverlay is the canonical reducer for LAN messages and gateway snapshots.
// Metadata alone never claims an unrelated scalar measurement.
func cerboOverlay(all map[string]map[string]interface{}, o CerboOptions) map[string]interface{} {
	out := map[string]interface{}{}
	sys, grid, vebus := devices(all, "system"), devices(all, "grid"), devices(all, "vebus")
	for phase := 1; phase <= 3; phase++ {
		overlayGridPhase(out, sys, grid, vebus, phase)
	}
	overlayPhaseTotals(out, grid)
	overlayVebus(out, vebus)

	bats := devices(all, "battery")
	overlayBatteries(out, bats)
	battery, shunt := selectBattery(sys, bats)
	overlayBatteryMetrics(out, sys, battery, shunt)

	mpptTotal, hasMPPT, pvTotal, hasPV := overlayChargers(out, all)
	overlaySolarTotals(out, sys, mpptTotal, hasMPPT, pvTotal, hasPV)
	overlayLoads(out, all)
	overlayTankPump(out, all, o)
	applyEVOverlay(all, o, out)
	applyESSOverlay(all, out)
	return out
}

func putIf(out map[string]interface{}, key string, n float64, ok bool) {
	if ok {
		out[key] = n
	}
}

func overlayGridPhase(out map[string]interface{}, sys, grid, vebus map[string]leaves, phase int) {
	p := fmt.Sprintf("L%d", phase)
	n, ok, seen := firstLeaf(sys, "Ac/Grid/"+p+powerPathSuffix)
	if !seen {
		n, ok, seen = firstLeaf(grid, "Ac/"+p+powerPathSuffix)
	}
	if !seen {
		n, ok = activeInputPower(sys, vebus, p)
	}
	if seen || ok {
		out[fmt.Sprintf("grid_l%d_available", phase)] = ok
	}
	putIf(out, fmt.Sprintf("g%d", phase), n, ok)
	n, ok = consumptionPower(sys, p)
	putIf(out, fmt.Sprintf("t%d", phase), n, ok)
}

func activeInputPower(sys, vebus map[string]leaves, p string) (float64, bool) {
	// Active input is grid only when systemcalc identifies it as mains/shore.
	input, known := firstNum(sys, "Ac/ActiveIn/Source")
	if !known || (input != 1 && input != 3) {
		return 0, false
	}
	for _, id := range sortedStringKeys(vebus) {
		d := vebus[id]
		if connected, known := d.num("Ac/ActiveIn/Connected"); known && connected == 0 {
			continue
		}
		if n, ok := d.num("Ac/ActiveIn/"+p+"/P", "Ac/ActiveIn/"+p+powerPathSuffix); ok {
			return n, true
		}
	}
	return 0, false
}

func consumptionPower(sys map[string]leaves, p string) (float64, bool) {
	if n, ok := firstNum(sys, "Ac/Consumption/"+p+powerPathSuffix); ok {
		return n, true
	}
	// Some systemcalc versions publish input/output consumption separately.
	a, ha := firstNum(sys, "Ac/ConsumptionOnInput/"+p+powerPathSuffix)
	b, hb := firstNum(sys, "Ac/ConsumptionOnOutput/"+p+powerPathSuffix)
	return a + b, ha || hb
}

func overlayPhaseTotals(out map[string]interface{}, grid map[string]leaves) {
	for _, group := range []struct{ prefix, total string }{{"g", "gt"}, {"t", "tt"}} {
		total, have := 0.0, false
		for phase := 1; phase <= 3; phase++ {
			if n, ok := out[fmt.Sprintf("%s%d", group.prefix, phase)].(float64); ok {
				total += n
				have = true
			}
		}
		if !have && group.total == "gt" && out["grid_l1_available"] == nil && out["grid_l2_available"] == nil && out["grid_l3_available"] == nil {
			total, have = firstNum(grid, "Ac/Power")
		}
		putIf(out, group.total, total, have)
	}
}

func overlayVebus(out map[string]interface{}, vebus map[string]leaves) {
	n, ok := firstNum(vebus, "Hub4/L1/AcPowerSetpoint")
	putIf(out, "setpoint", n, ok)
	if code, ok := firstNum(vebus, "State"); ok {
		name, known := inverterStates[int(code)]
		if !known {
			name = fmt.Sprintf("? (%d)", int(code))
		}
		out["inverter_state"] = name
	}
}

func overlayBatteries(out map[string]interface{}, bats map[string]leaves) {
	batteryList := []state.Battery{}
	for _, id := range sortedStringKeys(bats) {
		d := bats[id]
		b := state.Battery{Instance: id, Name: deviceName(d, "Battery "+id), Serial: d.str("Serial"), TelemetryAvailable: map[string]bool{}}
		b.Voltage, b.TelemetryAvailable["voltage"] = d.num(dcVoltagePath)
		b.Current, b.TelemetryAvailable["current"] = d.num(dcCurrentPath)
		b.Power, b.TelemetryAvailable["power"] = d.dcPower()
		b.SOC, b.TelemetryAvailable["soc"] = d.num("Soc")
		if b.TelemetryAvailable["current"] {
			b.State = stateFromCurrent(b.Current)
		}
		if seconds, ok := d.num("TimeToGo"); ok && seconds > 0 && seconds < 14*86400 && b.State != "Idle" {
			b.TimeToGo = fmt.Sprintf("%dh %02dm", int(seconds)/3600, int(seconds)%3600/60)
		}
		for _, v := range []struct {
			path string
			dest **float64
		}{{"Dc/0/Temperature", &b.Temperature}, {"System/MinCellVoltage", &b.MinCellVoltage}, {"System/MaxCellVoltage", &b.MaxCellVoltage}} {
			if n, ok := d.num(v.path); ok {
				*v.dest = &n
			}
		}
		b.MinVoltageCellID = d.str("System/MinVoltageCellId")
		b.MaxVoltageCellID = d.str("System/MaxVoltageCellId")
		batteryList = append(batteryList, b)
	}
	if len(bats) > 0 {
		out["batteries"] = batteryList
	}
}

// selectBattery prefers the real SmartShunt for bank metrics, matching
// inverter-desktop. Never sum overlapping battery strings or virtual bank services.
func selectBattery(sys map[string]leaves, bats map[string]leaves) (leaves, leaves) {
	selected := ""
	if n, ok := firstNum(sys, "Dc/Battery/Instance"); ok {
		selected = strconv.Itoa(int(n))
	}
	if selected == "" && len(bats) == 1 {
		for id := range bats {
			selected = id
		}
	}
	var shunt leaves
	for _, id := range sortedStringKeys(bats) {
		d := bats[id]
		if strings.Contains(strings.ToLower(deviceName(d, "")), "shunt") {
			if shunt == nil {
				shunt = d
			}
			if _, valid := d.num(dcVoltagePath); valid {
				shunt = d
				break
			}
		}
	}
	return bats[selected], shunt
}

func overlayBatteryMetrics(out map[string]interface{}, sys map[string]leaves, battery, shunt leaves) {
	for _, f := range []struct{ key, alias, system, path string }{{"battery_voltage", "bv", "Voltage", dcVoltagePath}, {"battery_current", "bc", "Current", dcCurrentPath}, {"battery_power", "bp", "Power", "Dc/0/Power"}} {
		n, ok := batteryMetric(sys, battery, shunt, f.key, f.system, f.path)
		putIf(out, f.key, n, ok)
		putIf(out, f.alias, n, ok)
		if f.key == "battery_voltage" {
			setBatterySOC(out, sys, shunt)
		}
	}
}

func batteryMetric(sys map[string]leaves, battery, shunt leaves, key, system, path string) (float64, bool) {
	n, ok := shunt.num(path)
	if key == "battery_power" {
		n, ok = shunt.dcPower()
	}
	if !ok {
		n, ok = firstNum(sys, "Dc/Battery/"+system)
	}
	if !ok {
		if key == "battery_power" {
			return battery.dcPower()
		}
		return battery.num(path)
	}
	return n, ok
}

func setBatterySOC(out map[string]interface{}, sys map[string]leaves, shunt leaves) {
	voltage, known := shunt.num(dcVoltagePath)
	if !known {
		voltage, known = firstNum(sys, "Dc/Battery/Voltage")
	}
	if known {
		out["battery_soc"] = VoltageSOC(voltage)
	}
}

func overlayChargers(out map[string]interface{}, all map[string]map[string]interface{}) (mpptTotal float64, hasMPPT bool, pvTotal float64, hasPV bool) {
	mppts, pvs := devices(all, "solarcharger"), devices(all, "pvinverter")
	mpptTotal, hasMPPT = overlayChargerGroup(out, "mppt", mppts)
	pvTotal, hasPV = overlayChargerGroup(out, "pv", pvs)
	return mpptTotal, hasMPPT, pvTotal, hasPV
}

func overlayChargerGroup(out map[string]interface{}, kind string, ds map[string]leaves) (float64, bool) {
	list := []state.Charger{}
	powers := []float64{}
	total, have := 0.0, false
	for _, id := range sortedStringKeys(ds) {
		ch, ok := buildCharger(kind, id, ds[id])
		list = append(list, ch)
		if ok {
			powers = append(powers, ch.Power)
			total += ch.Power
			have = true
		}
	}
	if len(ds) > 0 {
		if kind == "mppt" {
			out["mppt_chargers"] = list
			out["mppt_individual"] = powers
		} else {
			out["pv_inverters"] = list
		}
	}
	return total, have
}

func buildCharger(kind, id string, d leaves) (state.Charger, bool) {
	ch := state.Charger{Instance: id, Name: deviceName(d, map[string]string{"mppt": "Solar charger ", "pv": "PV inverter "}[kind]+id), Serial: d.str("Serial"), TelemetryAvailable: map[string]bool{}}
	var ok bool
	if kind == "mppt" {
		ch.Power, ok = d.num("Yield/Power")
		if !ok {
			ch.Power, ok = d.dcPower()
		}
		ch.PVVoltage, ch.TelemetryAvailable["pv_voltage"] = d.num("Pv/V")
		ch.Current, ch.TelemetryAvailable["current"] = d.num(dcCurrentPath)
	} else {
		ch.Power, ok = d.acPower()
		ch.PVVoltage, ch.TelemetryAvailable["pv_voltage"] = d.num("Ac/L1/Voltage")
		ch.Current, ch.TelemetryAvailable["current"] = d.num("Ac/L1/Current")
	}
	ch.TelemetryAvailable["power"] = ok
	return ch, ok
}

func overlaySolarTotals(out map[string]interface{}, sys map[string]leaves, mpptTotal float64, hasMPPT bool, pvTotal float64, hasPV bool) {
	// System totals cover the complete installation, even while only a subset
	// of individual devices has published its first samples.
	if n, ok := firstNum(sys, "Dc/Pv/Power"); ok {
		mpptTotal, hasMPPT = n, true
	}
	systemPV, hasSystemPV := 0.0, false
	for _, location := range []string{"PvOnGrid", "PvOnOutput", "PvOnGenset"} {
		for phase := 1; phase <= 3; phase++ {
			if n, ok := firstNum(sys, fmt.Sprintf("Ac/%s/L%d%s", location, phase, powerPathSuffix)); ok {
				systemPV += n
				hasSystemPV = true
			}
		}
	}
	if hasSystemPV {
		pvTotal, hasPV = systemPV, true
	}
	putIf(out, "mppt_total", mpptTotal, hasMPPT)
	putIf(out, "pv_total", mpptTotal, hasMPPT)
	putIf(out, "pv_inverter_total", pvTotal, hasPV)
	if hasMPPT || hasPV {
		out["solar_total"] = mpptTotal + pvTotal
	}
}

func overlayLoads(out map[string]interface{}, all map[string]map[string]interface{}) {
	loads, loadNames := map[string]float64{}, map[string]string{}
	ac := devices(all, "acload")
	for _, id := range sortedStringKeys(ac) {
		d := ac[id]
		if p, ok := d.acPower(); ok {
			loads[id] = p
			loadNames[id] = deviceName(d, "AC Load "+id)
		}
	}
	if len(ac) > 0 {
		out["loads"] = loads
		out["load_names"] = loadNames
	}
}

func overlayTankPump(out map[string]interface{}, all map[string]map[string]interface{}, o CerboOptions) {
	for _, f := range []struct {
		kind      string
		inst      int
		path, key string
		scale     float64
	}{{"tank", o.TankInstance, "Level", "water_level", 1}, {"pump", o.PumpInstance, "State", "pump_switch", 1}, {"pump", o.ValveInstance, "State", "water_valve", 1}, {"pump", o.PumpInstance, "Mode", "pump_mode", 1}, {"pump", o.ValveInstance, "Mode", "water_valve_mode", 1}} {
		d := devices(all, f.kind)[strconv.Itoa(f.inst)]
		if n, ok := d.num(f.path); ok {
			applyTankPumpValue(out, f.key, n, f.scale)
		}
	}
	if mode, ok := out["pump_mode"]; ok {
		out["water_pump_mode"] = mode
	}
}

func applyTankPumpValue(out map[string]interface{}, key string, n, scale float64) {
	switch key {
	case "pump_switch", "water_valve":
		if n == 0 || n == 1 {
			out[key] = n == 1
		}
	case "pump_mode", "water_valve_mode":
		if n >= 0 && n <= 2 && n == math.Trunc(n) {
			out[key] = int(n)
		}
	default:
		out[key] = n * scale
	}
}

func (c *Client) options() CerboOptions {
	return CerboOptions{c.tankInstance, c.pumpInstance, c.valveInstance, c.evInstance, c.evchargerInstance}
}
func (c *Client) initCerboMaps() {
	if c.cerboLeaves == nil {
		c.cerboLeaves = map[string]map[string]interface{}{}
	}
	if c.cerboOwned == nil {
		c.cerboOwned = map[string]bool{}
	}
	if c.state.TelemetryAvailable == nil {
		c.state.TelemetryAvailable = emptyAvailability()
	}
}
func clearStateField(st *state.State, key string) {
	v := reflect.ValueOf(st).Elem()
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		if strings.Split(t.Field(i).Tag.Get("json"), ",")[0] == key {
			field := v.Field(i)
			switch field.Kind() {
			case reflect.Map:
				field.Set(reflect.MakeMap(field.Type()))
			case reflect.Slice:
				field.Set(reflect.MakeSlice(field.Type(), 0, 0))
			default:
				field.SetZero()
			}
			return
		}
	}
}
func (c *Client) applyCerboOverlays() {
	c.initCerboMaps()
	out := cerboOverlay(c.cerboLeaves, c.options())
	for path := range c.cerboLeaves["settings"] {
		if strings.HasSuffix(path, "/Settings/CGwacs/Hub4Mode") {
			c.cerboOwned["ess_mode"] = true
		}
	}
	c.state.NativeESSObserved = c.cerboOwned["ess_mode"]
	for key := range c.cerboOwned {
		if _, ok := out[key]; !ok {
			clearStateField(c.state, key)
			c.state.TelemetryAvailable[key] = false
		}
	}
	for key := range out {
		// JSON unmarshalling merges existing maps; direct collections are complete
		// snapshots, so clear them first to remove renamed or deleted devices.
		clearStateField(c.state, key)
		c.cerboOwned[key] = true
		c.state.TelemetryAvailable[key] = true
	}
	raw, _ := json.Marshal(out)
	_ = json.Unmarshal(raw, c.state)
	if c.controllerESSMode != nil && c.controllerESSMode.SelectionSupported {
		c.state.ESSMode = *c.controllerESSMode
	}
}
func (c *Client) mergeDaemonState(data map[string]interface{}) {
	c.initCerboMaps()
	clean := map[string]interface{}{}
	for key, value := range data {
		if c.cerboOwned[key] || key == "telemetry_available" || isNativeSectionField(key) {
			continue
		}
		// One malformed optional field must not suppress valid controller flags.
		raw, err := json.Marshal(map[string]interface{}{key: value})
		if err != nil {
			continue
		}
		if err = json.Unmarshal(raw, c.state); err != nil {
			log.Printf("Invalid inverter/state field: %v", err)
			continue
		}
		clean[key] = value
	}
	for _, key := range directFields {
		if v, ok := clean[key]; ok && v != nil {
			c.state.TelemetryAvailable[key] = true
		}
	}
	if !c.cerboOwned["ess_mode"] {
		c.state.TelemetryAvailable["ess_mode"] = false
	}
	ApplyControllerSnapshot(c.state, data)
	c.state.DashboardVersion = version.GetCurrent()
	c.applyCerboOverlays()
}

func isNativeSectionField(key string) bool {
	switch key {
	case "g1", "g2", "g3", "gt", "t1", "t2", "t3", "tt", "setpoint_override", "setpoint_override_observed_at", "setpoint_override_controls_available", "electricity_tariff_observed_at", "electricity_tariff_controls_available", "grid_l1_available", "grid_l2_available", "grid_l3_available", "grid_backup_observed_at", "loads", "load_names", "water_level", "pump_switch", "water_valve", "pump_mode", "water_pump_mode", "water_valve_mode", "battery_soc", "gateway_capabilities", "telemetry", "car_soc", "ev_power", "car_charging_power", "ev_charging_kw", "ev_charging_power",
		"ev_present", "evcharger_present", "discovered_water_ev", "ess_mode_observed_at", "ess_mode_controls_available":
		return true
	}
	return false
}

// CerboSnapshotToState maps a complete gateway snapshot with the exact LAN
// reducer. The service maps use keys such as "0/Ac/Grid/L1/Power".
func CerboSnapshotToState(all map[string]map[string]interface{}, o CerboOptions) *state.State {
	c := &Client{state: &state.State{}, cerboLeaves: all, tankInstance: o.TankInstance, pumpInstance: o.PumpInstance, valveInstance: o.ValveInstance, evInstance: o.EVInstance, evchargerInstance: o.EVChargerInstance}
	c.applyCerboOverlays()
	return c.state
}

func supportedKind(kind string) bool {
	switch kind {
	case "system", "grid", "battery", "solarcharger", "pvinverter", "vebus", "acload", "tank", "pump", "ev", "evcharger", "settings":
		return true
	}
	return false
}

// handleCerboDevice requires stateMu and does not perform network I/O.
func (c *Client) handleCerboDevice(topic string, payload []byte) bool {
	parts := strings.Split(topic, "/")
	if len(parts) < 4 || parts[0] != "N" || !supportedKind(parts[2]) {
		return false
	}
	if c.portalID != "" && parts[1] != c.portalID {
		return false
	}
	if _, err := strconv.Atoi(parts[3]); err != nil {
		return false
	}
	c.initCerboMaps()
	kind, instance := parts[2], parts[3]
	if len(payload) == 0 { // dbus-flashmq emits empty payloads when a service disappears.
		c.removeCerboInstance(kind, instance)
		return true
	}
	if len(parts) < 5 {
		return false
	}
	value, ok := parseCerboPayload(payload)
	if !ok {
		return false
	}
	path := strings.Join(parts[4:], "/")
	value, ok = normalizeCerboValue(path, value)
	if !ok {
		return false
	}
	c.storeCerboLeaf(kind, instance, path, value)
	return true
}

func (c *Client) removeCerboInstance(kind, instance string) {
	for path := range c.cerboLeaves[kind] {
		if strings.HasPrefix(path, instance+"/") {
			delete(c.cerboLeaves[kind], path)
		}
	}
	c.applyCerboOverlays()
}

// normalizeCerboValue validates a decoded leaf value and returns the value to
// store, or false when the path cannot accept it.
func normalizeCerboValue(path string, value interface{}) (interface{}, bool) {
	if path == "Connected" && value != nil {
		if n, ok := number(value); !ok || (n != 0 && n != 1) {
			value = nil
		}
	}
	// Numeric paths accept JSON numbers only. Metadata accepts strings; a null
	// explicitly invalidates either. Booleans/numeric strings are not readings.
	if value == nil {
		return nil, true
	}
	switch value.(type) {
	case string:
		if !strings.HasSuffix(path, "Name") && path != "Serial" && !strings.HasSuffix(path, "CellId") && path != "Dc/Battery/BatteryService" {
			return nil, false
		}
	default:
		if _, ok := number(value); !ok {
			return nil, false
		}
	}
	return value, true
}

func (c *Client) storeCerboLeaf(kind, instance, path string, value interface{}) {
	if c.cerboLeaves[kind] == nil {
		c.cerboLeaves[kind] = map[string]interface{}{}
	}
	if value == nil {
		// An initial null is still a direct report of unavailability. Discover
		// its dependent output fields with a temporary numeric sample, then
		// discard that sample before reducing; stale daemon data cannot win.
		c.cerboLeaves[kind][instance+"/"+path] = 0.0
		for key := range cerboOverlay(c.cerboLeaves, c.options()) {
			c.cerboOwned[key] = true
		}
	}
	c.cerboLeaves[kind][instance+"/"+path] = value
	c.nativeLastSeen = time.Now()
	c.applyCerboOverlays()
}

func (c *Client) handleACLoad(topic string, payload []byte) bool {
	return c.handleCerboDevice(topic, payload)
}

func validPortal(portal string) bool {
	if portal == "" {
		return false
	}
	for _, ch := range portal {
		if (ch < 'a' || ch > 'z') && (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') && ch != '-' && ch != '_' {
			return false
		}
	}
	return true
}
func (c *Client) acceptPortal(portal string, generation, session uint64) bool {
	if !validPortal(portal) {
		return false
	}
	c.gatewayMu.RLock()
	defer c.gatewayMu.RUnlock()
	if c.gatewayMode || generation != c.pushGenerationNow() || session != c.mqttSession.Load() {
		return false
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.portalID != "" {
		return c.portalID == portal
	}
	c.portalID = portal
	return true
}
func (c *Client) onCerboLiveMessage(_ mqtt.Client, msg mqtt.Message) {
	c.applyCerboMessage(msg, c.pushGenerationNow(), c.mqttSession.Load())
}
func (c *Client) applyCerboMessage(msg mqtt.Message, generation, session uint64) {
	if generation != c.pushGenerationNow() {
		return
	}
	parts := strings.Split(msg.Topic(), "/")
	if len(parts) < 3 || parts[0] != "N" {
		return
	}
	previous, valid := c.validateCerboMessagePayload(parts, msg.Payload())
	if !valid {
		return
	}
	if !c.acceptPortal(parts[1], generation, session) {
		return
	}
	if previous == "" {
		log.Printf("Discovered Cerbo portal %s from native MQTT", parts[1])
		go c.refreshPortal(parts[1], session)
	}
	if len(parts) == 3 {
		return
	} // heartbeat/keepalive discovery has no measurement leaf.
	if parts[2] == "platform" && strings.Contains(msg.Topic(), "/Notifications/") {
		c.applyPlatformNotification(msg, generation, session)
		return
	}
	if strings.Contains(msg.Topic(), "/Alarms/") {
		c.applyCerboAlarm(msg, generation, session)
		return
	}
	c.applyCerboDeviceMessage(msg, parts, generation, session)
}

// validateCerboMessagePayload allows selected-mode tombstones to revoke command
// receipts, but requires a real value before discovering an unknown portal.
func (c *Client) validateCerboMessagePayload(parts []string, payload []byte) (string, bool) {
	value, valid := parseCerboPayload(payload)
	previous := c.PortalID()
	selectedMode := previous != "" && parts[1] == previous && len(parts) == 5 && parts[2] == "pump" && parts[4] == "Mode"
	if !valid && len(payload) != 0 && !selectedMode {
		return previous, false
	}
	if previous != "" {
		return previous, true
	}
	if !valid || value == nil {
		return previous, false
	}
	switch value := value.(type) {
	case bool:
		return previous, false
	case string:
		return previous, strings.TrimSpace(value) != ""
	default:
		return previous, true
	}
}

func (c *Client) applyCerboAlarm(msg mqtt.Message, generation, session uint64) {
	c.gatewayMu.RLock()
	defer c.gatewayMu.RUnlock()
	if c.gatewayMode || generation != c.pushGenerationNow() || session != c.mqttSession.Load() {
		return
	}
	c.onAlarmMessage(nil, msg)
}

func (c *Client) applyCerboDeviceMessage(msg mqtt.Message, parts []string, generation, session uint64) {
	c.gatewayMu.RLock()
	if c.gatewayMode || generation != c.pushGenerationNow() || session != c.mqttSession.Load() {
		c.gatewayMu.RUnlock()
		return
	}
	c.stateMu.Lock()
	changed := c.handleCerboDevice(msg.Topic(), msg.Payload())
	c.updateWaterModeObservation(parts, changed, msg.Retained())
	changedPath := strings.Join(parts[2:], "/")
	if len(msg.Payload()) == 0 && len(parts) == 4 {
		changedPath += "/Connected"
	}
	samples := NativePushSamples(c.cerboLeaves, CerboOptions{PumpInstance: c.pumpInstance, ValveInstance: c.valveInstance, EVChargerInstance: c.evchargerInstance}, changedPath)
	// Rejected numeric strings/bools are not fresh copies of the cached reading.
	if !changed {
		for i := range samples {
			samples[i].Value = nil
		}
	}
	c.stateMu.Unlock()
	c.observePush("mqtt", generation, push.Observation{Samples: pushSamples(samples), Retained: msg.Retained()})
	c.gatewayMu.RUnlock()
	if changed {
		c.lastStateMu.Lock()
		c.lastStateTime = time.Now()
		c.lastStateMu.Unlock()
		c.triggerHandler()
	}
}

// updateWaterModeObservation requires stateMu and the active source guard.
func (c *Client) updateWaterModeObservation(parts []string, changed, retained bool) {
	if len(parts) != 5 || parts[2] != "pump" || parts[4] != "Mode" {
		return
	}
	for key, instance := range map[string]int{"pump_mode": c.pumpInstance, "water_valve_mode": c.valveInstance} {
		if parts[3] != strconv.Itoa(instance) {
			continue
		}
		if c.waterModeObserved == nil {
			c.waterModeObserved = map[string]time.Time{}
		}
		delete(c.waterModeObserved, key)
		if changed && !retained && c.state.TelemetryAvailable[key] {
			c.waterModeObserved[key] = time.Now()
		}
	}
}

func (c *Client) onPortalMessage(_ mqtt.Client, msg mqtt.Message) {
	c.applyPortalMessage(msg, c.pushGenerationNow(), c.mqttSession.Load())
}
func (c *Client) bindPortalCallback(session uint64) mqtt.MessageHandler {
	return func(_ mqtt.Client, msg mqtt.Message) {
		c.applyPortalMessage(msg, c.pushGenerationNow(), session)
	}
}
func (c *Client) applyPortalMessage(msg mqtt.Message, generation, session uint64) {
	portal := strings.TrimSpace(string(msg.Payload()))
	var quoted string
	if json.Unmarshal(msg.Payload(), &quoted) == nil {
		portal = quoted
	}
	previous := c.PortalID()
	if previous != "" || !c.acceptPortal(portal, generation, session) {
		return
	}
	go c.refreshPortal(portal, session)
}
func (c *Client) refreshPortal(portal string, session uint64) {
	if c.mqttSession.Load() != session || c.client == nil || !c.client.IsConnectionOpen() {
		return
	}
	c.subscribeMu.Lock()
	defer c.subscribeMu.Unlock()
	if c.mqttSession.Load() != session {
		return
	}
	c.keepaliveMu.Lock()
	c.keepaliveNeedsRefresh = true
	c.keepaliveMu.Unlock()
	if err := c.subscribeNativeTopics(portal, session); err != nil {
		log.Printf("Cerbo subscribe: %v", err)
		return
	}
	c.publishKeepalive(false)
}
func nativeFilters(portal string) []string {
	out := []string{}
	for _, kind := range []string{"system", "grid", "battery", "solarcharger", "pvinverter", "vebus", "acload", "tank", "pump", "ev", "evcharger", "platform"} {
		out = append(out, fmt.Sprintf("N/%s/%s/+/#", portal, kind))
	}
	out = append(out, fmt.Sprintf("N/%s/settings/+/Settings/CGwacs/Hub4Mode", portal), fmt.Sprintf("N/%s/settings/+/Settings/CGwacs/BatteryLife/State", portal))
	out = append(out, fmt.Sprintf("N/%s/+/Alarms/#", portal), fmt.Sprintf("N/%s/heartbeat", portal), fmt.Sprintf("N/%s/keepalive", portal))
	return out
}
func (c *Client) subscribeNativeTopics(portal string, session uint64) error {
	for _, filter := range nativeFilters(portal) {
		if token := c.client.Subscribe(filter, 0, c.bindPushCallback(session, true)); token.Wait() && token.Error() != nil {
			return fmt.Errorf("subscribe %s: %w", filter, token.Error())
		}
	}
	return nil
}
func (c *Client) publishKeepalive(suppress bool) {
	portal := c.PortalID()
	if portal == "" || c.client == nil || !c.client.IsConnectionOpen() {
		return
	}
	c.keepaliveMu.Lock()
	full := !suppress || c.keepaliveNeedsRefresh
	c.keepaliveMu.Unlock()
	body := ""
	if !full {
		body = `{"keepalive-options":["suppress-republish"]}`
	}
	if token := c.client.Publish("R/"+portal+"/keepalive", 0, false, body); token.Wait() && token.Error() != nil {
		log.Printf("Cerbo keepalive: %v", token.Error())
		c.keepaliveMu.Lock()
		if full {
			c.keepaliveNeedsRefresh = true
		}
		c.keepaliveMu.Unlock()
		return
	}
	if full {
		c.keepaliveMu.Lock()
		c.keepaliveNeedsRefresh = false
		c.keepaliveMu.Unlock()
	}
}
func (c *Client) startKeepalive() {
	c.stopKeepalive()
	stop := make(chan struct{})
	c.keepaliveMu.Lock()
	c.keepaliveStop = stop
	c.keepaliveNeedsRefresh = true
	c.keepaliveMu.Unlock()
	c.publishKeepalive(false)
	go func() {
		ticker := time.NewTicker(keepaliveInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				c.refreshControllerFreshness(time.Now())
				c.publishKeepalive(true)
				c.refreshWaterModes()
			}
		}
	}()
}
func (c *Client) stopKeepalive() {
	c.keepaliveMu.Lock()
	defer c.keepaliveMu.Unlock()
	if c.keepaliveStop != nil {
		close(c.keepaliveStop)
		c.keepaliveStop = nil
	}
}
func (c *Client) PortalID() string { c.stateMu.RLock(); defer c.stateMu.RUnlock(); return c.portalID }

// invalidateCerbo makes a connection loss visible immediately, including legacy
// physical readings that arrived before direct telemetry, and controller flags.
func (c *Client) invalidateCerbo() {
	c.resetMQTTPush(false)
	c.stateMu.Lock()
	c.initCerboMaps()
	c.cerboLeaves = nil
	c.nativeLastSeen = time.Time{}
	ApplyControllerSnapshot(c.state, nil)
	for _, key := range directFields {
		clearStateField(c.state, key)
		c.state.TelemetryAvailable[key] = false
	}
	c.stateMu.Unlock()
	c.lastStateMu.Lock()
	c.lastStateTime = time.Time{}
	c.lastStateMu.Unlock()
	c.triggerHandler()
}
