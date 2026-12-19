package config

import (
	"fmt"
	"log"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config holds application configuration matching Python exactly
type WebPushConfig struct {
	Enabled          bool
	DataDir, Subject string
}

type Config struct {
	WebPush           WebPushConfig
	MQTT              MQTTConfig
	Web               WebConfig
	GitHub            GitHubConfig
	Cerbo             CerboConfig
	Gateway           GatewayConfig
	DashboardSecret   string
	SelfUpdateEnabled bool
	CameraTopic       string
	HomeAssistant     *HomeAssistantConfig
}

// CerboConfig selects the dbus-pump water topics on the Cerbo MQTT broker.
// Empty PortalID enables passive native discovery; configure it to bootstrap a quiet broker.
type CerboConfig struct {
	PortalID      string
	TankInstance  int
	PumpInstance  int
	ValveInstance int
	// EV instance for vehicle topics; -1 discovers automatically, zero is valid.
	EVInstance int
	// EVCharger instance for wallbox topics; -1 discovers automatically.
	EVChargerInstance int
}

// MQTTConfig from environment with Python defaults
type MQTTConfig struct {
	Host string
	Port int
}

// GatewayConfig selects HTTPS inverter-gateway (bearer and optional Cloudflare Access).
// Used when MQTT is unset (IGW-only) or as failover when MQTT is configured
// but unreachable (dual-path; see ChooseStartupSource).
type GatewayConfig struct {
	Enabled            bool
	URL                string
	AccessClientID     string
	AccessClientSecret string
	APIToken           string
	PollIntervalSec    int
}

// WebConfig from environment with Python defaults
type WebConfig struct {
	Port int
	Host string
}

// GitHubConfig holds repository info
type GitHubConfig struct {
	Repository string
	RawURL     string
}

type EntityConfig struct {
	Key     string `yaml:"key"`
	Entity  string `yaml:"entity"`
	Label   string `yaml:"label"`
	Order   int    `yaml:"order"`
	Enabled *bool  `yaml:"enabled"`
}

type BooleanEntityConfig struct {
	Key    string `yaml:"key"`
	Entity string `yaml:"entity"`
	Order  int    `yaml:"order"`
}

// convertMapToBooleanEntitySlice converts a map[string]interface{} from YAML to []BooleanEntityConfig
func convertMapToBooleanEntitySlice(input map[string]interface{}) []BooleanEntityConfig {
	var result []BooleanEntityConfig
	for key, value := range input {
		var entity string
		var order int

		switch v := value.(type) {
		case string:
			entity = v
			order = 0
		case map[string]interface{}:
			if ent, ok := v["entity"].(string); ok {
				entity = ent
			}
			if ord, ok := v["order"].(int); ok {
				order = ord
			} else if ord, ok := v["order"].(float64); ok {
				order = int(ord)
			}
		}

		result = append(result, BooleanEntityConfig{
			Key:    key,
			Entity: entity,
			Order:  order,
		})
	}
	return result
}

// defaultLabel creates a default label from a state key by stripping "HOME_" prefix and converting underscores to spaces
func defaultLabel(key string) string {
	s := strings.ToUpper(key)
	s = strings.TrimPrefix(s, "HOME_")
	return strings.ReplaceAll(s, "_", " ")
}

// convertMapToEntitySlice converts a map[string]interface{} from YAML to []EntityConfig
func convertMapToEntitySlice(input map[string]interface{}) []EntityConfig {
	var result []EntityConfig
	keys := make([]string, 0, len(input))
	for key := range input {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := input[key]
		btn := EntityConfig{
			Key:   key,
			Order: 0,
		}

		switch v := value.(type) {
		case string:
			btn.Entity = v
			btn.Label = defaultLabel(key)

		case []interface{}:
			if len(v) > 0 {
				if entityID, ok := v[0].(string); ok {
					btn.Entity = entityID
				}
				if len(v) > 1 {
					if label, ok := v[1].(string); ok && label != "" {
						btn.Label = label
					}
				}
			}

		case []string:
			if len(v) > 0 {
				btn.Entity = v[0]
				if len(v) > 1 && v[1] != "" {
					btn.Label = v[1]
				}
			}

		case map[string]interface{}:
			if enabled, ok := v["enabled"].(bool); ok && !enabled {
				continue
			}
			if entityID, ok := v["entity"].(string); ok {
				btn.Entity = entityID
			}
			if label, ok := v["label"].(string); ok && label != "" {
				btn.Label = label
			} else if label, ok := v["short"].(string); ok && label != "" {
				btn.Label = label
			} else if label, ok := v["name"].(string); ok && label != "" {
				btn.Label = label
			}
			if order, ok := v["order"].(int); ok {
				btn.Order = order
			} else if order, ok := v["order"].(float64); ok {
				btn.Order = int(order)
			}
		}
		btn.Entity = strings.TrimSpace(btn.Entity)
		if btn.Entity == "" || strings.TrimSpace(key) == "" {
			continue
		}

		if btn.Label == "" {
			btn.Label = defaultLabel(key)
		}

		result = append(result, btn)
	}
	return result
}

// YAML mappings retain declaration order; a Go map would shuffle equal-ranked buttons.
func switchEntitiesFromYAML(node yaml.Node) ([]EntityConfig, error) {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		return switchEntitiesFromYAML(*node.Alias)
	}
	if node.Kind == 0 || (node.Kind == yaml.ScalarNode && node.Tag == "!!null") {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("switch_entities must be a mapping")
	}
	// Keep the usual YAML map validation, aliases and merge-key semantics.
	var values map[string]interface{}
	if err := node.Decode(&values); err != nil {
		return nil, fmt.Errorf("invalid switch entities: %w", err)
	}
	var result []EntityConfig
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if value, ok := values[key]; ok {
			result = append(result, convertMapToEntitySlice(map[string]interface{}{key: value})...)
			delete(values, key)
		}
	}
	result = append(result, convertMapToEntitySlice(values)...)
	return result, nil
}

// HomeAssistantConfig from config.yaml
type HomeAssistantConfig struct {
	URL               string
	Token             string
	DirectControls    bool
	PollInterval      float64
	BooleanEntities   []BooleanEntityConfig
	SwitchEntities    []EntityConfig
	ApplianceEntities map[string]string
	VueSensors        map[string]string
	SensorEntities    map[string]string
	FilteredEntities  *FilteredEntityConfig
}

// FilteredEntityConfig selects rich display entities (config.yaml
// homeassistant.filtered_entities), matching Python's HA_FILTERED_ENTITIES.
type FilteredEntityConfig struct {
	Covers       []string `yaml:"covers"`
	MediaPlayers []string `yaml:"media_players"`
	Scenes       []string `yaml:"scenes"`
	Numbers      []string `yaml:"numbers"`
	Sensors      []string `yaml:"sensors"`
	Weather      string   `yaml:"weather"`
}

// Load reads configuration matching Python config.py behavior exactly
func Load(configPath string) (*Config, error) {
	log.Printf("[CONFIG DEBUG] Load() called")
	// Parse Home Assistant secrets from python file if present

	gatewayEnabled := envBool("GATEWAY_ENABLED", false)
	// Legacy LAN default for the Cerbo MQTT broker.
	mqttHostDefault := "192.168.160.150" // NOSONAR(S1313)
	mqttPortDefault := 1883
	if gatewayEnabled {
		// When GATEWAY_ENABLED without explicit MQTT_HOST, default to IGW-only
		// (empty host). Explicit MQTT_HOST still prefers Cerbo MQTT.
		mqttHostDefault = ""
		mqttPortDefault = 0
	}

	cfg := &Config{
		WebPush: WebPushConfig{Enabled: envBool("WEB_PUSH_ENABLED", false), DataDir: getEnvDefault("WEB_PUSH_DATA_DIR", ""), Subject: getEnvDefault("WEB_PUSH_SUBJECT", "https://github.com/victron-venus/inverter-dashboard-go")},
		MQTT: MQTTConfig{
			Host: getEnvDefault("MQTT_HOST", mqttHostDefault),
			Port: getEnvIntDefault("MQTT_PORT", mqttPortDefault),
		},
		Gateway: GatewayConfig{
			Enabled:            gatewayEnabled,
			URL:                getEnvDefault("GATEWAY_URL", ""),
			AccessClientID:     getEnvDefault("GATEWAY_ACCESS_CLIENT_ID", ""),
			AccessClientSecret: getEnvDefault("GATEWAY_ACCESS_CLIENT_SECRET", ""),
			APIToken:           getEnvDefault("GATEWAY_API_TOKEN", ""),
			PollIntervalSec:    getEnvIntDefault("GATEWAY_POLL_INTERVAL_SECONDS", 2),
		},
		Web: WebConfig{
			Port: getEnvIntDefault("WEB_PORT", 8080),
			Host: "0.0.0.0",
		},
		GitHub: GitHubConfig{
			Repository: "victron-venus/inverter-dashboard-go",
			RawURL:     "https://raw.githubusercontent.com/victron-venus/inverter-dashboard-go/main",
		},
		Cerbo: CerboConfig{
			PortalID:          getEnvDefault("CERBO_PORTAL_ID", ""),
			TankInstance:      getEnvIntDefault("WATER_TANK_INSTANCE", 21),
			PumpInstance:      getEnvIntDefault("WATER_PUMP_INSTANCE", 1),
			ValveInstance:     getEnvIntDefault("WATER_VALVE_INSTANCE", 2),
			EVInstance:        getEnvIntDefault("EV_INSTANCE", -1),
			EVChargerInstance: getEnvIntDefault("EVCHARGER_INSTANCE", -1),
		},
		DashboardSecret:   getEnvDefault("DASHBOARD_SECRET", ""),
		SelfUpdateEnabled: getEnvDefault("SELF_UPDATE_ENABLED", "") == "true",
		CameraTopic:       getEnvDefault("CAMERA_TOPIC", ""),
	}

	// Load HomeAssistant configuration from config.yaml if present
	if err := loadConfigYAML(cfg); err != nil {
		log.Printf("[CONFIG] No config.yaml found or invalid: %v (continuing with MQTT-only mode)", err)
	} else if cfg.HomeAssistant != nil {
		log.Printf("[CONFIG] HomeAssistant configuration loaded successfully")
		logHomeAssistantConfig(cfg.HomeAssistant)
	}

	return cfg, nil
}

// yamlFilteredEntities mirrors the filtered_entities YAML block.
type yamlFilteredEntities struct {
	Covers       []string `yaml:"covers"`
	MediaPlayers []string `yaml:"media_players"`
	Scenes       []string `yaml:"scenes"`
	Numbers      []string `yaml:"numbers"`
	Sensors      []string `yaml:"sensors"`
	Weather      string   `yaml:"weather"`
}

// yamlHomeAssistant mirrors the homeassistant YAML block.
type yamlHomeAssistant struct {
	URL                 string                 `yaml:"url"`
	Token               string                 `yaml:"token"`
	DirectControls      *bool                  `yaml:"direct_controls"`
	PollIntervalSeconds float64                `yaml:"poll_interval_seconds"`
	BooleanEntities     map[string]interface{} `yaml:"boolean_entities"`
	SwitchEntities      yaml.Node              `yaml:"switch_entities"`
	ApplianceEntities   map[string]string      `yaml:"appliance_entities"`
	VueSensors          map[string]string      `yaml:"vue_sensors"`
	FilteredEntities    *yamlFilteredEntities  `yaml:"filtered_entities"`
}

// loadConfigYAML loads HomeAssistant configuration from config.yaml
func loadConfigYAML(cfg *Config) error {
	const yamlFile = "config.yaml"
	data, err := os.ReadFile(yamlFile)
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", yamlFile, err)
	}

	// Define a nested struct to match the YAML structure
	type yamlMQTT struct {
		Host *string `yaml:"host"`
		Port *int    `yaml:"port"`
	}
	type yamlGateway struct {
		Enabled            *bool  `yaml:"enabled"`
		URL                string `yaml:"url"`
		AccessClientID     string `yaml:"access_client_id"`
		AccessClientSecret string `yaml:"access_client_secret"`
		APIToken           string `yaml:"api_token"`
		PollIntervalSec    int    `yaml:"poll_interval_seconds"`
	}
	type yamlWeb struct {
		Host string `yaml:"host"`
		Port int    `yaml:"port"`
	}
	type yamlCerbo struct {
		PortalID          string `yaml:"portal_id"`
		TankInstance      *int   `yaml:"tank_instance"`
		PumpInstance      *int   `yaml:"pump_instance"`
		ValveInstance     *int   `yaml:"valve_instance"`
		EVInstance        *int   `yaml:"ev_instance"`
		EVChargerInstance *int   `yaml:"evcharger_instance"`
	}
	type yamlTop struct {
		MQTT          *yamlMQTT          `yaml:"mqtt"`
		Web           *yamlWeb           `yaml:"web"`
		Cerbo         *yamlCerbo         `yaml:"cerbo"`
		Gateway       *yamlGateway       `yaml:"gateway"`
		HomeAssistant *yamlHomeAssistant `yaml:"homeassistant"`
	}

	var top yamlTop
	if err := yaml.Unmarshal(data, &top); err != nil {
		return fmt.Errorf("failed to parse %s: %w", yamlFile, err)
	}

	// Apply MQTT config from YAML if present (empty host is meaningful for IGW-only).
	if top.MQTT != nil {
		if top.MQTT.Host != nil {
			cfg.MQTT.Host = *top.MQTT.Host
		}
		if top.MQTT.Port != nil {
			cfg.MQTT.Port = *top.MQTT.Port
		}
	}

	if top.Gateway != nil {
		// Explicit gateway environment values take precedence over mounted YAML.
		// In particular, empty Access values disable old Cloudflare credentials
		// when switching the deployment to the native bearer-only HTTPS endpoint.
		if _, set := os.LookupEnv("GATEWAY_ENABLED"); !set && top.Gateway.Enabled != nil {
			cfg.Gateway.Enabled = *top.Gateway.Enabled
		}
		if _, set := os.LookupEnv("GATEWAY_URL"); !set && top.Gateway.URL != "" {
			cfg.Gateway.URL = top.Gateway.URL
		}
		if _, set := os.LookupEnv("GATEWAY_ACCESS_CLIENT_ID"); !set && top.Gateway.AccessClientID != "" {
			cfg.Gateway.AccessClientID = top.Gateway.AccessClientID
		}
		if _, set := os.LookupEnv("GATEWAY_ACCESS_CLIENT_SECRET"); !set && top.Gateway.AccessClientSecret != "" {
			cfg.Gateway.AccessClientSecret = top.Gateway.AccessClientSecret
		}
		if _, set := os.LookupEnv("GATEWAY_API_TOKEN"); !set && top.Gateway.APIToken != "" {
			cfg.Gateway.APIToken = top.Gateway.APIToken
		}
		if _, set := os.LookupEnv("GATEWAY_POLL_INTERVAL_SECONDS"); !set && top.Gateway.PollIntervalSec > 0 {
			cfg.Gateway.PollIntervalSec = top.Gateway.PollIntervalSec
		}
	}

	if top.Cerbo != nil {
		if top.Cerbo.PortalID != "" {
			cfg.Cerbo.PortalID = top.Cerbo.PortalID
		}
		if top.Cerbo.TankInstance != nil {
			cfg.Cerbo.TankInstance = *top.Cerbo.TankInstance
		}
		if top.Cerbo.PumpInstance != nil {
			cfg.Cerbo.PumpInstance = *top.Cerbo.PumpInstance
		}
		if top.Cerbo.ValveInstance != nil {
			cfg.Cerbo.ValveInstance = *top.Cerbo.ValveInstance
		}
		if top.Cerbo.EVInstance != nil {
			cfg.Cerbo.EVInstance = *top.Cerbo.EVInstance
		}
		if top.Cerbo.EVChargerInstance != nil {
			cfg.Cerbo.EVChargerInstance = *top.Cerbo.EVChargerInstance
		}
	}

	if top.Web != nil {
		if top.Web.Host != "" {
			cfg.Web.Host = top.Web.Host
		}
		if top.Web.Port > 0 {
			cfg.Web.Port = top.Web.Port
		}
	}

	if top.HomeAssistant != nil {
		switchEntities, err := switchEntitiesFromYAML(top.HomeAssistant.SwitchEntities)
		if err != nil {
			return err
		}
		// Default DirectControls to true (Python behavior), unless explicitly set to false
		directControls := true
		if top.HomeAssistant.DirectControls != nil {
			directControls = *top.HomeAssistant.DirectControls
		}
		ha := &HomeAssistantConfig{
			URL:               top.HomeAssistant.URL,
			Token:             top.HomeAssistant.Token,
			DirectControls:    directControls,
			PollInterval:      pollOrDefault(top.HomeAssistant.PollIntervalSeconds),
			BooleanEntities:   convertMapToBooleanEntitySlice(top.HomeAssistant.BooleanEntities),
			SwitchEntities:    switchEntities,
			ApplianceEntities: top.HomeAssistant.ApplianceEntities,
			VueSensors:        top.HomeAssistant.VueSensors,
		}
		if fe := top.HomeAssistant.FilteredEntities; fe != nil {
			ha.FilteredEntities = &FilteredEntityConfig{
				Covers:       fe.Covers,
				MediaPlayers: fe.MediaPlayers,
				Scenes:       fe.Scenes,
				Numbers:      fe.Numbers,
				Sensors:      fe.Sensors,
				Weather:      fe.Weather,
			}
		}
		cfg.HomeAssistant = ha
	}

	return nil
}

// pollOrDefault requires a positive, representable duration. YAML also accepts
// NaN and infinity, and positive seconds can underflow or overflow nanoseconds.
// Reject them before conversion can panic or stall haPoller.
func pollOrDefault(v float64) float64 {
	nanoseconds := v * float64(time.Second)
	if math.IsNaN(nanoseconds) || nanoseconds < 1 || nanoseconds >= float64(math.MaxInt64) {
		return 12.0 // matches the Python dashboard default
	}
	return v
}

// logHomeAssistantConfig logs all HomeAssistant configuration values
func logHomeAssistantConfig(cfg *HomeAssistantConfig) {
	if cfg == nil {
		return
	}
	log.Println("=== HomeAssistant Configuration Values ===")
	log.Printf("URL: %s", cfg.URL)
	log.Printf("Token configured: %t", cfg.Token != "")
	log.Printf("Direct Controls: %v", cfg.DirectControls)
	log.Printf("Poll Interval: %.1f seconds", cfg.PollInterval)
	log.Printf("Boolean Entities: %d entries", len(cfg.BooleanEntities))
	for _, entity := range cfg.BooleanEntities {
		log.Printf(" - %s: %s", entity.Key, entity.Entity)
	}
	log.Printf("Switch Entities: %d entries", len(cfg.SwitchEntities))
	for _, entity := range cfg.SwitchEntities {
		log.Printf(" - %s: %v", entity.Key, entity)
	}
	log.Printf("Appliance Entities: %d entries", len(cfg.ApplianceEntities))
	for key, entity := range cfg.ApplianceEntities {
		log.Printf("  - %s: %s", key, entity)
	}
}

// MQTTConfigured reports whether Cerbo/LAN MQTT should be dialed.
func (c *Config) MQTTConfigured() bool {
	return c != nil && strings.TrimSpace(c.MQTT.Host) != ""
}

// GatewayConfigured reports whether HTTPS IGW can be used as a telemetry source.
func (c *Config) GatewayConfigured() bool {
	if c == nil || !c.Gateway.Enabled {
		return false
	}
	hasID := strings.TrimSpace(c.Gateway.AccessClientID) != ""
	hasSecret := strings.TrimSpace(c.Gateway.AccessClientSecret) != ""
	return strings.TrimSpace(c.Gateway.URL) != "" && hasID == hasSecret &&
		(strings.TrimSpace(c.Gateway.APIToken) != "" || hasID)
}

// envBool reads a boolean environment variable.
func envBool(key string, defaultValue bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return defaultValue
	}
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return defaultValue
	}
}

// getEnvDefault reads environment variable or returns default
func getEnvDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// getEnvIntDefault reads environment variable as int or returns default
func getEnvIntDefault(key string, defaultValue int) int {
	if value := os.Getenv(key); value != "" {
		if intValue, err := strconv.Atoi(value); err == nil {
			return intValue
		}
	}
	return defaultValue
}

// GetExampleConfigPath returns path to example config (for reference)
func GetExampleConfigPath() (string, error) {
	return "", nil // No config file in Python version
}
