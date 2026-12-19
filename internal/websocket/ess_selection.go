package websocket

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/victron-venus/inverter-dashboard-go/internal/state"
)

// Reject extra fields in explicit ESS envelopes instead of silently dropping
// them while decoding. Other legacy actions keep their established decoding.
func isESSEnvelopeAction(action string) bool {
	return action == "set_ess_mode" || action == "set_setpoint_override" || action == "electricity_tariff"
}

// validateESSEnvelope rejects extra fields in explicit ESS envelopes.
func validateESSEnvelope(data []byte, action string, value *interface{}) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	key, count := "mode", 3
	if action == "set_setpoint_override" {
		key = "value"
		if raw, exists := fields[key]; exists {
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(value); err != nil {
				return err
			}
		}
	}
	if action == "electricity_tariff" {
		key = "plan"
		count = 4
		if fields["revision"] == nil {
			return fmt.Errorf("missing tariff revision")
		}
	}
	if len(fields) != count || fields[key] == nil || fields["request_id"] == nil {
		return fmt.Errorf("invalid ESS mode selection")
	}
	return nil
}

func (m *Message) UnmarshalJSON(data []byte) error {
	type wireMessage Message
	var decoded wireMessage
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if decoded.RequestID != "" && !state.ValidRequestID(decoded.RequestID) {
		return fmt.Errorf("invalid command request ID")
	}
	if isESSEnvelopeAction(decoded.Action) {
		if err := validateESSEnvelope(data, decoded.Action, &decoded.Value); err != nil {
			return err
		}
	}
	*m = Message(decoded)
	return nil
}
