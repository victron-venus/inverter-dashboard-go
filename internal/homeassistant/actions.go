package homeassistant

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

func actionNumber(value interface{}) (float64, bool) {
	var n float64
	switch v := value.(type) {
	case float64:
		n = v
	case int:
		n = float64(v)
	default:
		return 0, false
	}
	return n, !math.IsNaN(n) && !math.IsInf(n, 0)
}

// resolveAction validates the action payload and returns the service call
// fields and service name. allowed reports whether the entity is authorized.
func (c *Client) resolveAction(action, domain, entity string, payload map[string]interface{}) (map[string]interface{}, string, bool, error) {
	fields := map[string]interface{}{}
	switch action {
	case "number_set":
		allowed := (domain == "number" || domain == "input_number") && slices.Contains(c.filteredEntities.Numbers, entity)
		value, ok := actionNumber(payload["value"])
		if !ok {
			return nil, "", false, fmt.Errorf("number value must be finite")
		}
		fields["value"] = value
		return fields, "set_value", allowed, nil
	case "set_cover_position":
		allowed := domain == "cover" && slices.Contains(c.filteredEntities.Covers, entity)
		value, ok := actionNumber(payload["position"])
		if !ok || value < 0 || value > 100 || math.Trunc(value) != value {
			return nil, "", false, fmt.Errorf("cover position must be an integer from 0 to 100")
		}
		fields["position"] = int(value)
		return fields, "set_cover_position", allowed, nil
	case "media_player":
		allowed := domain == "media_player" && slices.Contains(c.filteredEntities.MediaPlayers, entity)
		mpAction, _ := payload["mp_action"].(string)
		service := map[string]string{"play": "media_play", "pause": "media_pause", "stop": "media_stop"}[mpAction]
		return fields, service, allowed, nil
	case "scene_activate":
		allowed := domain == "scene" && slices.Contains(c.filteredEntities.Scenes, entity)
		return fields, "turn_on", allowed, nil
	}
	return fields, "", false, nil
}

// PerformAction operates only the rich entities explicitly configured for HA.
// It never falls back to inverter-control for rejected or failed requests.
func (c *Client) PerformAction(action, entity string, payload map[string]interface{}) error {
	if !c.IsDirectMode() || c.filteredEntities == nil {
		return fmt.Errorf("direct Home Assistant controls are not configured")
	}
	if entity == "" || IsControlFlag(entity) {
		return fmt.Errorf("home assistant entity required")
	}
	domain := strings.Split(entity, ".")[0]
	fields, service, allowed, err := c.resolveAction(action, domain, entity, payload)
	if err != nil {
		return err
	}
	if !allowed || service == "" {
		return fmt.Errorf("home assistant action is not allowed for this entity")
	}
	return c.callServiceData(domain, service, entity, fields)
}
