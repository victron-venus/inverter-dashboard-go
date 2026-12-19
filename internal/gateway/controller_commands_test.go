package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestOverrideSingleDispatchRequiresExactAckUnderOneDeadline(t *testing.T) {
	for _, reason := range []string{"set", "stop", "wrongvalue", "wrongid", "error", "unsupported", "stopped", "slowpreflight", "slowack"} {
		t.Run(reason, func(t *testing.T) {
			runOverrideCase(t, reason)
		})
	}
}

func runOverrideCase(t *testing.T, reason string) {
	state := &overrideState{}
	var value any = 42
	if reason == "stop" {
		value = nil
	}
	request := overrideRequest{reason: reason, value: value}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handleOverrideRequest(t, w, r, request, state)
	}))
	defer srv.Close()
	var err error
	state.client, err = NewClient(Config{URL: srv.URL, APIToken: "fixture"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := state.client
	client.http.Transport = srv.Client().Transport
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = client.PostCommand(ctx, "setpoint_override", map[string]interface{}{"value": value, "request_id": "request"})
	want := reason == "set" || reason == "stop"
	if (err == nil) != want {
		t.Fatalf("error=%v", err)
	}
	if state.posts.Load() > 1 {
		t.Fatal("command retried")
	}
	if (reason == "unsupported" || reason == "stopped" || reason == "slowpreflight") && state.posts.Load() != 0 {
		t.Fatal("preflight failure dispatched")
	}
	if time.Since(start) > 700*time.Millisecond {
		t.Fatal("deadline restarted during acknowledgement")
	}
}

type overrideRequest struct {
	reason string
	value  any
}

type overrideState struct {
	posts  atomic.Int32
	gets   atomic.Int32
	client *Client
}

func handleOverrideRequest(t *testing.T, w http.ResponseWriter, r *http.Request, request overrideRequest, state *overrideState) {
	if r.Method == http.MethodPost {
		handleOverridePost(t, w, r, &state.posts)
		return
	}
	handleOverrideSnapshot(t, w, r, request, state)
}

func handleOverridePost(t *testing.T, w http.ResponseWriter, r *http.Request, posts *atomic.Int32) {
	posts.Add(1)
	var m map[string]interface{}
	_ = json.NewDecoder(r.Body).Decode(&m)
	if m["request_id"] != "request" || r.URL.Path != "/v1/commands/setpoint_override" {
		t.Error("correlation/path changed")
	}
	w.WriteHeader(204)
}

func handleOverrideSnapshot(t *testing.T, w http.ResponseWriter, r *http.Request, request overrideRequest, state *overrideState) {
	n := state.gets.Add(1)
	if request.reason == "slowpreflight" || request.reason == "slowack" && n > 1 {
		waitForRequestOrTimeout(r)
		return
	}
	status := overrideStatus(request.reason, request.value, n)
	if request.reason == "stopped" {
		state.client.Stop()
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"capabilities": map[string]bool{"setpoint_override": request.reason != "unsupported"}, "inverter": map[string]interface{}{"setpoint_override": status, "dry_run": true}})
}

func waitForRequestOrTimeout(r *http.Request) {
	select {
	case <-r.Context().Done():
		return
	case <-time.After(time.Second):
	}
}

func overrideStatus(reason string, value any, n int32) map[string]interface{} {
	status := map[string]interface{}{"value": nil, "request_id": nil, "last_error": nil}
	if n > 1 {
		status["value"] = value
		status["request_id"] = "request"
		switch reason {
		case "wrongvalue":
			status["value"] = 43
		case "wrongid":
			status["request_id"] = "other"
		case "error":
			status["last_error"] = "controller refused"
		}
	}
	return status
}

func TestGatewayPreservesGridEnvelopeOriginalMeasurementTime(t *testing.T) {
	var snap Snapshot
	raw := `{"capabilities":{},"inverter":{"daily_stats":{"grid_energy":{"complete":false,"source":"native","generated_at":100}},"grid_backup":{"enabled":true,"available":true,"measurement_time":123},"grid_backup_observed_at":99999999999},"system":{"0/Ac/Grid/L1/Power":0,"0/Ac/Grid/L2/Power":null},"grid":{"30/Ac/L2/Power":500}}`
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		st := SnapshotToState(&snap, MapOptions{})
		if st.GridBackupObservedAt == nil || *st.GridBackupObservedAt != 123 || st.GridL2Available == nil || *st.GridL2Available || st.GT != 0 {
			t.Fatal("provenance or null phase lost")
		}
		var energy map[string]interface{}
		if json.Unmarshal(st.DailyStats.GridEnergy, &energy) != nil || energy["complete"] != false {
			t.Fatal("daily grid envelope lost")
		}
	}
}

func TestRetiredGatewayNeverSendsAlarmAlias(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(204) }))
	defer srv.Close()
	for _, name := range []string{"silence_alarm", "acknowledge_all_notifications"} {
		c, err := NewClient(Config{URL: srv.URL, APIToken: "fixture"}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		c.http.Transport = srv.Client().Transport
		c.Stop()
		if c.PostCommand(context.Background(), name, map[string]interface{}{}) == nil {
			t.Fatal("retired source accepted alarm command")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("retired source sent a physical alarm acknowledgement")
	}
}
