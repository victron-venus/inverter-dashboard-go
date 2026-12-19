package homeassistant

import (
	"math"

	"github.com/victron-venus/inverter-dashboard-go/internal/config"
)

// FilteredEntityConfig aliases the config-package type so client code and
// tests can reference it without importing config directly.
type FilteredEntityConfig = config.FilteredEntityConfig

// filteredEmpty reports whether nothing is configured.
func filteredEmpty(f *FilteredEntityConfig) bool {
	return f == nil || (len(f.Covers) == 0 && len(f.MediaPlayers) == 0 &&
		len(f.Scenes) == 0 && len(f.Numbers) == 0 && len(f.Sensors) == 0 && f.Weather == "")
}

// filteredAll lists every entity id referenced by the config (deduped).
func filteredAll(f *FilteredEntityConfig) []string {
	seen := map[string]bool{}
	var out []string
	add := func(ids []string) {
		for _, id := range ids {
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	add(f.Covers)
	add(f.MediaPlayers)
	add(f.Scenes)
	add(f.Numbers)
	add(f.Sensors)
	if f.Weather != "" && !seen[f.Weather] {
		out = append(out, f.Weather)
	}
	return out
}

// attr helpers -----------------------------------------------------------

func friendlyName(doc EntityState) string {
	if doc.Attributes != nil {
		if name, ok := doc.Attributes["friendly_name"].(string); ok && name != "" {
			return name
		}
	}
	return doc.EntityID
}

func attrString(doc EntityState, key string) string {
	if doc.Attributes == nil {
		return ""
	}
	s, _ := doc.Attributes[key].(string)
	return s
}

func attrFloat(doc EntityState, key string) (float64, bool) {
	if doc.Attributes == nil {
		return 0, false
	}
	switch v := doc.Attributes[key].(type) {
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			return v, true
		}
	case int:
		return float64(v), true
	case string:
		return parseFiniteNumber(v)
	}
	return 0, false
}

// numberBounds keeps displayed controls and action authorization on the same
// finite range, rejecting malformed explicit bounds rather than defaulting them.
func numberBounds(doc EntityState) (float64, float64, bool) {
	minimum, minValid := attrFloat(doc, "min")
	maximum, maxValid := attrFloat(doc, "max")
	_, hasMin := doc.Attributes["min"]
	_, hasMax := doc.Attributes["max"]
	if (hasMin && !minValid) || (hasMax && !maxValid) {
		return 0, 0, false
	}
	if minimum == 0 && maximum == 0 {
		maximum = 100
	}
	return minimum, maximum, minimum <= maximum
}

// BuildFilteredDisplays maps fetched entity docs to the shared vue-lib
// HaFilteredData contract ({sensors[], numbers[], covers[],
// media_players[], scenes[], weather}) as a JSON-ready map. Missing docs
// leave their section empty; unavailable numbers are skipped.
func lookupDoc(docs map[string]*EntityState, id string) *EntityState {
	if id == "" {
		return nil
	}
	return docs[id]
}

func buildSensorDisplays(docs map[string]*EntityState, ids []string) []interface{} {
	out := []interface{}{}
	for _, id := range ids {
		doc := lookupDoc(docs, id)
		if doc == nil {
			continue
		}
		out = append(out, map[string]interface{}{
			"entity_id": doc.EntityID,
			"name":      friendlyName(*doc),
			"state":     doc.State,
			"unit":      attrString(*doc, "unit_of_measurement"),
		})
	}
	return out
}

func numberDisplay(doc *EntityState) (map[string]interface{}, bool) {
	value, ok := attrFloat(*doc, "state")
	if !ok {
		// EntityState.State carries the raw value; attributes don't.
		value, ok = parseFiniteNumber(doc.State)
	}
	if !ok || doc.State == "unavailable" || doc.State == "unknown" {
		return nil, false
	}
	minv, maxv, valid := numberBounds(*doc)
	if !valid {
		return nil, false
	}
	step, _ := attrFloat(*doc, "step")
	if step == 0 {
		step = 1
	}
	return map[string]interface{}{
		"entity_id": doc.EntityID,
		"name":      friendlyName(*doc),
		"value":     value,
		"min":       minv,
		"max":       maxv,
		"step":      step,
		"unit":      attrString(*doc, "unit_of_measurement"),
	}, true
}

func buildNumberDisplays(docs map[string]*EntityState, ids []string) []interface{} {
	out := []interface{}{}
	for _, id := range ids {
		doc := lookupDoc(docs, id)
		if doc == nil {
			continue
		}
		if display, ok := numberDisplay(doc); ok {
			out = append(out, display)
		}
	}
	return out
}

func buildCoverDisplays(docs map[string]*EntityState, ids []string) []interface{} {
	out := []interface{}{}
	for _, id := range ids {
		doc := lookupDoc(docs, id)
		if doc == nil {
			continue
		}
		pos, ok := attrFloat(*doc, "current_position")
		if !ok {
			if doc.State == "open" {
				pos = 100
			} else {
				pos = 0
			}
		}
		out = append(out, map[string]interface{}{
			"entity_id": doc.EntityID,
			"name":      friendlyName(*doc),
			"position":  int(pos),
		})
	}
	return out
}

func buildMediaPlayerDisplays(docs map[string]*EntityState, ids []string) []interface{} {
	out := []interface{}{}
	for _, id := range ids {
		doc := lookupDoc(docs, id)
		if doc == nil {
			continue
		}
		out = append(out, map[string]interface{}{
			"entity_id": doc.EntityID,
			"name":      friendlyName(*doc),
			"state":     doc.State,
		})
	}
	return out
}

func buildSceneDisplays(docs map[string]*EntityState, ids []string) []interface{} {
	out := []interface{}{}
	for _, id := range ids {
		doc := lookupDoc(docs, id)
		if doc == nil {
			continue
		}
		out = append(out, map[string]interface{}{
			"entity_id": doc.EntityID,
			"name":      friendlyName(*doc),
		})
	}
	return out
}

func buildWeatherDisplay(docs map[string]*EntityState, id string) interface{} {
	w := lookupDoc(docs, id)
	if w == nil {
		return nil
	}
	forecast := interface{}([]interface{}{})
	if w.Attributes != nil {
		if fc, ok := w.Attributes["forecast"]; ok {
			forecast = fc
		}
	}
	temp, _ := attrFloat(*w, "temperature")
	return map[string]interface{}{
		"entity_id":   w.EntityID,
		"name":        friendlyName(*w),
		"state":       w.State,
		"temperature": temp,
		"unit":        attrString(*w, "temperature_unit"),
		"forecast":    forecast,
	}
}

// BuildFilteredDisplays maps fetched entity docs to the shared vue-lib
// HaFilteredData contract ({sensors[], numbers[], covers[],
// media_players[], scenes[], weather}) as a JSON-ready map. Missing docs
// leave their section empty; unavailable numbers are skipped.
func BuildFilteredDisplays(docs map[string]*EntityState, cfg *FilteredEntityConfig) map[string]interface{} {
	out := map[string]interface{}{
		"sensors":       []interface{}{},
		"numbers":       []interface{}{},
		"covers":        []interface{}{},
		"media_players": []interface{}{},
		"scenes":        []interface{}{},
		"weather":       nil,
	}
	if cfg == nil {
		return out
	}
	out["sensors"] = buildSensorDisplays(docs, cfg.Sensors)
	out["numbers"] = buildNumberDisplays(docs, cfg.Numbers)
	out["covers"] = buildCoverDisplays(docs, cfg.Covers)
	out["media_players"] = buildMediaPlayerDisplays(docs, cfg.MediaPlayers)
	out["scenes"] = buildSceneDisplays(docs, cfg.Scenes)
	out["weather"] = buildWeatherDisplay(docs, cfg.Weather)
	return out
}
