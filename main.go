package main

import (
	"context"
	"flag"
	"fmt"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/victron-venus/inverter-dashboard-go/internal/auth"
	"github.com/victron-venus/inverter-dashboard-go/internal/config"
	"github.com/victron-venus/inverter-dashboard-go/internal/gateway"
	"github.com/victron-venus/inverter-dashboard-go/internal/homeassistant"
	"github.com/victron-venus/inverter-dashboard-go/internal/html"
	"github.com/victron-venus/inverter-dashboard-go/internal/logging"
	"github.com/victron-venus/inverter-dashboard-go/internal/metrics"
	"github.com/victron-venus/inverter-dashboard-go/internal/mqtt"
	"github.com/victron-venus/inverter-dashboard-go/internal/push"
	"github.com/victron-venus/inverter-dashboard-go/internal/settings"
	"github.com/victron-venus/inverter-dashboard-go/internal/state"
	"github.com/victron-venus/inverter-dashboard-go/internal/tracing"
	"github.com/victron-venus/inverter-dashboard-go/internal/version"
	"github.com/victron-venus/inverter-dashboard-go/internal/websocket"
	"go.opentelemetry.io/otel/trace"
	"log/slog"
)

const serviceName = "inverter-dashboard-go"

var (
	// Version is set during build
	Version string = "dev"
)

type cliFlags struct {
	mqttHost    *string
	mqttPort    *int
	webPort     *int
	sslCert     *string
	sslKey      *string
	showVersion *bool
}

func parseFlags() cliFlags {
	// Command line flags - match Python exactly
	return cliFlags{
		mqttHost:    flag.String("mqtt-host", "", "MQTT broker host"),
		mqttPort:    flag.Int("mqtt-port", 0, "MQTT broker port"),
		webPort:     flag.Int("port", 0, "Web server port"),
		sslCert:     flag.String("ssl-cert", "", "SSL certificate file"),
		sslKey:      flag.String("ssl-key", "", "SSL key file"),
		showVersion: flag.Bool("version", false, "Show version and exit"),
	}
}

// Docker HEALTHCHECK mode: the runtime image ships no wget/curl, so the
// container probes itself with this subcommand instead.
func healthcheckMode() bool {
	return len(os.Args) > 1 && os.Args[1] == "healthcheck"
}

func runHealthcheck() {
	port := os.Getenv("WEB_PORT")
	if port == "" {
		port = "8080"
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%s/health", port))
	if err != nil || resp.StatusCode != http.StatusOK {
		os.Exit(1)
	}
	_ = resp.Body.Close() // best-effort; status already checked
	os.Exit(0)
}

// initTracing initializes OpenTelemetry tracing and returns a shutdown func
// (nil when tracing failed to initialize) plus the tracer.
func initTracing() (func(), trace.Tracer) {
	traceCfg := tracing.DefaultConfig()
	traceCfg.ServiceVersion = version.GetCurrent()
	tp, tracer, err := tracing.InitTracer(traceCfg)
	if err != nil {
		slog.Error("Warning: failed to initialize tracing", "error", err)
		return nil, tracer
	}
	return func() { _ = tracing.Shutdown(context.Background(), tp) }, tracer
}

func applyFlagOverrides(cfg *config.Config, flags cliFlags) {
	if *flags.mqttHost != "" {
		cfg.MQTT.Host = *flags.mqttHost
	}
	if *flags.mqttPort > 0 {
		cfg.MQTT.Port = *flags.mqttPort
	}
	if *flags.webPort > 0 {
		cfg.Web.Port = *flags.webPort
	}
}

func protocolFor(sslCert, sslKey string) string {
	if sslCert != "" && sslKey != "" {
		return "https"
	}
	return "http"
}

func logStartup(logger *logging.Logger, cfg *config.Config, proto string) {
	logger.Info(logging.DefaultContext(), "Starting Inverter Dashboard",
		"version", version.GetCurrent(),
		"mqtt_host", cfg.MQTT.Host,
		"mqtt_port", cfg.MQTT.Port,
		"gateway_enabled", cfg.Gateway.Enabled,
		"web_proto", proto,
		"web_host", cfg.Web.Host,
		"web_port", cfg.Web.Port,
	)
	if cfg.DashboardSecret == "" {
		logger.Warn(logging.DefaultContext(), "DASHBOARD_SECRET is not set — dashboard is unprotected. "+
			"Set DASHBOARD_SECRET env var for production use.")
	}
}

func applyStoredOverrides(cfg *config.Config) {
	// Stored connection overrides win over env/config.yaml (restart to apply).
	ov := settings.Overrides()
	if len(ov) == 0 {
		return
	}
	if v, ok := ov["mqtt_host"].(string); ok {
		cfg.MQTT.Host = v
	}
	if v, ok := ov["mqtt_port"].(float64); ok {
		cfg.MQTT.Port = int(v)
	} else if v, ok := ov["mqtt_port"].(int); ok {
		cfg.MQTT.Port = v
	}
}

func createMQTTClient(cfg *config.Config, pushService *push.Service) *mqtt.Client {
	mqttClient := mqtt.NewClient(cfg.MQTT.Host, cfg.MQTT.Port)
	mqttClient.SetPushService(pushService)
	// Water topics (dbus-pump on the Cerbo); empty portal ID disables
	mqttClient.SetWaterConfig(cfg.Cerbo.PortalID, cfg.Cerbo.TankInstance, cfg.Cerbo.PumpInstance, cfg.Cerbo.ValveInstance)
	// EV data (vehicle + charger) from Cerbo MQTT; empty portal ID disables
	mqttClient.SetEVConfig(cfg.Cerbo.EVInstance, cfg.Cerbo.EVChargerInstance)
	if cfg.CameraTopic != "" {
		mqttClient.SetCameraTopic(cfg.CameraTopic)
	}
	return mqttClient
}

// createHAClient creates the optional Home Assistant client.
func createHAClient(cfg *config.Config, logger *logging.Logger) *homeassistant.Client {
	if cfg.HomeAssistant == nil || cfg.HomeAssistant.URL == "" {
		logger.Info(logging.DefaultContext().With("component", "homeassistant"), "HomeAssistant config NOT found (nil or empty URL)")
		return nil
	}
	logger.Info(logging.DefaultContext().With("component", "homeassistant"), "HomeAssistant config found, creating HA client")
	logger.Info(logging.DefaultContext().With("component", "homeassistant"), "HomeAssistant URL configured", "url", cfg.HomeAssistant.URL)
	logger.Info(logging.DefaultContext().With("component", "homeassistant"), "HA Entities configured",
		"boolean_entities", len(cfg.HomeAssistant.BooleanEntities),
		"switch_entities", len(cfg.HomeAssistant.SwitchEntities),
		"appliance_entities", len(cfg.HomeAssistant.ApplianceEntities),
	)

	haClient := homeassistant.NewClient(cfg.HomeAssistant)
	if ov := settings.Overrides(); haClient != nil && len(ov) > 0 {
		if err := haClient.OverrideCredentials(
			strVal(ov["ha_url"]),
			strVal(ov["ha_token"]),
		); err != nil {
			logger.Warn(logging.DefaultContext().With("component", "homeassistant"), "Ignoring invalid Home Assistant settings override", "error", err)
		}
	}
	logger.Info(logging.DefaultContext().With("component", "homeassistant"), "HA client created",
		"configured", haClient != nil && haClient.IsDirectMode(),
		"direct_mode", haClient.IsDirectMode(),
	)
	return haClient
}

// connectMQTT tries Cerbo MQTT up to 10 times and reports whether it connected.
func connectMQTT(mqttClient *mqtt.Client, igwConfigured, dualPath bool, logger *logging.Logger) bool {
	// Prefer Cerbo MQTT when host is set and the broker answers (desktop policy).
	mqttReachable := false
	for attempt := 1; attempt <= 10; attempt++ {
		if err := startMQTT(mqttClient); err != nil {
			logger.Warn(logging.DefaultContext().With("component", "mqtt"), "MQTT connection attempt failed",
				"attempt", attempt,
				"error", err,
			)
			if attempt < 10 {
				time.Sleep(5 * time.Second)
			}
			continue
		}
		mqttReachable = true
		break
	}
	if !mqttReachable && !igwConfigured {
		logger.Error(logging.DefaultContext().With("component", "mqtt"), "MQTT connection failed after 10 attempts")
		os.Exit(1)
	}
	if !mqttReachable && dualPath {
		logger.Warn(logging.DefaultContext().With("component", "mqtt"),
			"MQTT unreachable — failover to IGW (will probe MQTT periodically)")
	}
	return mqttReachable
}

func gatewayPollInterval(cfg *config.Config) time.Duration {
	interval := time.Duration(cfg.Gateway.PollIntervalSec) * time.Second
	if interval <= 0 {
		interval = 2 * time.Second
	}
	return interval
}

func gatewayMapOptions(cfg *config.Config) gateway.MapOptions {
	return gateway.MapOptions{
		WaterInstancesConfigured: true,
		TankInstance:             cfg.Cerbo.TankInstance,
		PumpInstance:             cfg.Cerbo.PumpInstance,
		ValveInstance:            cfg.Cerbo.ValveInstance,
		EVInstance:               cfg.Cerbo.EVInstance,
		EVChargerInstance:        cfg.Cerbo.EVChargerInstance,
		EVInstancesConfigured:    true,
	}
}

func gatewayCommandPublisher(gwClient *gateway.Client) func(string, interface{}) error {
	return func(action string, payload interface{}) error {
		name, ok := gateway.MapDashboardAction(action)
		if !ok {
			return fmt.Errorf("%w: %s", gateway.ErrCommandNotOnGateway, action)
		}
		body := payload
		if body == nil {
			body = map[string]any{}
		}
		return gwClient.PostCommand(context.Background(), name, body)
	}
}

// startGateway creates, wires, and starts the IGW client. The caller owns Stop.
func startGateway(cfg *config.Config, mqttClient *mqtt.Client, dualPath, mqttReachable bool, logger *logging.Logger) *gateway.Client {
	mqttClient.EnableGatewayMode()
	interval := gatewayPollInterval(cfg)
	gwClient, err := gateway.NewClient(gateway.Config{
		URL:                cfg.Gateway.URL,
		AccessClientID:     cfg.Gateway.AccessClientID,
		AccessClientSecret: cfg.Gateway.AccessClientSecret,
		APIToken:           cfg.Gateway.APIToken,
		PollInterval:       interval,
		MapOptions:         gatewayMapOptions(cfg),
	}, func(st *state.State) {
		mqttClient.ApplyState(st)
	}, mqttClient.SetGatewayConnected)
	if err != nil {
		logger.Error(logging.DefaultContext().With("component", "gateway"), "Failed to create IGW client", "error", err)
		os.Exit(1)
	}
	mqttClient.SetGatewayPublisher(gatewayCommandPublisher(gwClient))
	gwClient.Start()
	mode := "IGW-only"
	if dualPath {
		mode = "IGW failover (MQTT preferred when reachable)"
	}
	logger.Info(logging.DefaultContext().With("component", "gateway"),
		"Polling IGW /v1/snapshot",
		"mode", mode,
		"url", cfg.Gateway.URL,
		"poll_interval_sec", int(interval.Seconds()),
	)

	// Dual-path recovery: while on IGW after MQTT failure, probe Cerbo
	// periodically and switch back when the broker answers (desktop parity).
	if dualPath && !mqttReachable {
		go mqttRecoveryProbe(mqttClient, gwClient, logger)
	}
	return gwClient
}

// startHAPoller starts the Home Assistant poller when direct mode is active.
func startHAPoller(haClient *homeassistant.Client, logger *logging.Logger) {
	if haClient != nil {
		logger.Debug(logging.DefaultContext().With("component", "homeassistant"), "Checking if HA polling should start",
			"ha_client", haClient != nil,
			"direct_mode", haClient.IsDirectMode(),
		)
	}
	if haClient != nil && haClient.IsDirectMode() {
		logger.Info(logging.DefaultContext().With("component", "homeassistant"), "Starting HA poller goroutine")
		go haPoller(haClient, logger)
	} else {
		logger.Debug(logging.DefaultContext().With("component", "homeassistant"), "HA poller NOT started",
			"ha_client", haClient != nil,
			"direct_mode", haClient != nil && haClient.IsDirectMode(),
		)
	}
}

func main() {
	version.SetBuildVersion(Version)
	flags := parseFlags()
	flag.Parse()

	// Show version and exit
	if *flags.showVersion {
		fmt.Printf("Inverter Dashboard v%s\n", version.GetCurrent())
		os.Exit(0)
	}

	if healthcheckMode() {
		runHealthcheck()
	}

	// Initialize OpenTelemetry tracing
	shutdownTracing, tracer := initTracing()
	if shutdownTracing != nil {
		defer shutdownTracing()
	}

	// Initialize structured logger
	logger := logging.New(serviceName, version.GetCurrent(), slog.LevelInfo)

	// Load configuration - Python uses environment only
	cfg, err := config.Load("")
	if err != nil {
		logger.Error(logging.DefaultContext(), "Failed to load configuration", "error", err)
		os.Exit(1)
	}

	// Override with command line flags if provided
	applyFlagOverrides(cfg, flags)

	// Determine protocol
	proto := protocolFor(*flags.sslCert, *flags.sslKey)

	// Print startup info using structured logger
	logStartup(logger, cfg, proto)

	// Create MQTT client (also used as the shared state store for IGW mode).
	settings.Init(cfg.CameraTopic, cfg.MQTT.Host, cfg.MQTT.Port)
	applyStoredOverrides(cfg)

	mqttConfigured := cfg.MQTTConfigured()
	igwConfigured := cfg.GatewayConfigured()
	if !mqttConfigured && !igwConfigured {
		logger.Error(logging.DefaultContext(), "No telemetry source configured: set MQTT_HOST or enable gateway (GATEWAY_ENABLED + HTTPS URL + bearer token or complete Access credentials)")
		os.Exit(1)
	}

	pushService := push.NewService(push.Config{Enabled: cfg.WebPush.Enabled, DataDir: cfg.WebPush.DataDir, Subject: cfg.WebPush.Subject, Logger: logger.Logger})
	defer pushService.Close()
	pushService.Start()
	mqttClient := createMQTTClient(cfg, pushService)

	// Create Home Assistant client (optional)
	haClient := createHAClient(cfg, logger)

	var gwClient *gateway.Client
	dualPath := mqttConfigured && igwConfigured
	mqttReachable := false

	if mqttConfigured {
		mqttReachable = connectMQTT(mqttClient, igwConfigured, dualPath, logger)
		if mqttReachable {
			defer mqttClient.Disconnect()
		}
	}

	source := config.ChooseStartupSource(mqttConfigured, igwConfigured, mqttReachable)
	useIGW := source == config.DataSourceIGW
	logger.Info(logging.DefaultContext().With("component", "telemetry"),
		"Telemetry source selected",
		"source", string(source),
		"mqtt_configured", mqttConfigured,
		"igw_configured", igwConfigured,
		"mqtt_reachable", mqttReachable,
		"dual_path", dualPath,
	)

	if useIGW {
		gwClient = startGateway(cfg, mqttClient, dualPath, mqttReachable, logger)
		defer gwClient.Stop()
	}

	// Start HA polling if configured
	startHAPoller(haClient, logger)

	// Set state callback for WebSocket broadcasts and metrics updates
	mqttClient.SetMessageHandler(mqttMessageHandler(mqttClient, haClient))

	// Start command buffer metrics collector
	go collectCommandBufferMetrics(mqttClient)

	// Check for updates on startup
	go checkVersion(cfg.GitHub.RawURL, logger)

	// Create and configure HTTP server with tracing middleware
	server := createServer(mqttClient, haClient, cfg, logger, tracer, pushService)

	// Start server in a goroutine
	go startServer(server, cfg, *flags.sslCert, *flags.sslKey, logger)

	// Wait for shutdown signal
	waitForShutdown(server, mqttClient, haClient, logger)
}

func checkVersion(rawURL string, logger *logging.Logger) {
	if rawURL == "" {
		return
	}
	logger.Info(logging.DefaultContext().With("component", "version"), "Checking for updates...")
	latest, err := version.CheckLatest(rawURL)
	if err != nil {
		logger.Error(logging.DefaultContext().With("component", "version"), "Version check failed", "error", err)
		return
	}
	if latest != "" {
		version.SetLatestCached(latest)
		logger.Info(logging.DefaultContext().With("component", "version"), "Latest version found", "latest", latest)
	} else {
		logger.Info(logging.DefaultContext().With("component", "version"), "Already on latest version")
	}
}

// mqttRecoveryProbe periodically tries Cerbo MQTT while running on IGW after
// dual-path failover. On success it stops IGW polling and resumes MQTT as the
// exclusive live source (desktop connectionPolicy recovery probe).
func mqttRecoveryProbe(mqttClient *mqtt.Client, gwClient *gateway.Client, logger *logging.Logger) {
	ticker := time.NewTicker(config.MQTTRecoveryProbeInterval)
	defer ticker.Stop()
	for range ticker.C {
		logger.Info(logging.DefaultContext().With("component", "mqtt"),
			"Dual-path recovery probe: trying Cerbo MQTT")
		if err := startMQTT(mqttClient); err != nil {
			logger.Debug(logging.DefaultContext().With("component", "mqtt"),
				"MQTT recovery probe failed", "error", err)
			continue
		}
		logger.Info(logging.DefaultContext().With("component", "mqtt"),
			"MQTT recovered — switching off IGW failover")
		if gwClient != nil {
			gwClient.Stop()
		}
		mqttClient.SetGatewayPublisher(nil)
		mqttClient.DisableGatewayMode()
		return
	}
}

func startMQTT(client *mqtt.Client) error {
	// Connect to MQTT broker
	if err := client.Connect(); err != nil {
		return fmt.Errorf("failed to connect to MQTT: %w", err)
	}

	// Subscribe to topics
	if err := client.Subscribe(); err != nil {
		return fmt.Errorf("failed to subscribe to topics: %w", err)
	}

	slog.Info("MQTT client started and connected", "host", client.GetIP(), "port", client.GetPort())
	return nil
}

func haPoller(haClient *homeassistant.Client, logger *logging.Logger) {
	logger.Info(logging.DefaultContext().With("component", "homeassistant"), "Starting Home Assistant poller")
	defer logger.Info(logging.DefaultContext().With("component", "homeassistant"), "Home Assistant poller stopped")

	ticker := time.NewTicker(haClient.GetPollInterval())
	defer ticker.Stop()

	for range ticker.C {
		haPollTick(haClient, logger)
	}
}

// haPollTick performs a single Home Assistant poll iteration: fetching the
// latest overlay state, logging diagnostic details, and updating the client.
func haPollTick(haClient *homeassistant.Client, logger *logging.Logger) {
	logger.Debug(logging.DefaultContext().With("component", "homeassistant"), "Poll tick received, calling FetchStatesOnce()")
	overlay, err := haClient.FetchStatesOnce()
	if err != nil {
		logger.Error(logging.DefaultContext().With("component", "homeassistant"), "HA poll failed", "error", err)
		return
	}
	logger.Debug(logging.DefaultContext().With("component", "homeassistant"), "FetchStatesOnce() completed",
		"ha_direct_connected", overlay.HADirectConnected,
	)
	if !overlay.HADirectConnected {
		logger.Debug(logging.DefaultContext().With("component", "homeassistant"), "HADirectConnected=false, ReplaceOverlay NOT called")
		return
	}

	logger.Info(logging.DefaultContext().With("component", "homeassistant"), "Successfully fetched entities",
		"count", len(overlay.AdditionalFields),
	)
	logHAEntities(overlay, logger)
	haClient.ReplaceOverlay(overlay)
}

// logHAEntities logs diagnostic details about the boolean and additional
// entities contained in a Home Assistant overlay.
func logHAEntities(overlay homeassistant.Overlay, logger *logging.Logger) {
	if len(overlay.AdditionalFields) == 0 {
		return
	}

	logger.Debug(logging.DefaultContext().With("component", "homeassistant"), "Values", "fields", overlay.AdditionalFields)

	// Log all collected boolean entities with their current states
	logger.Info(logging.DefaultContext().With("component", "homeassistant"), "Boolean Entities",
		"configured", len(overlay.Booleans),
	)
	for name, state := range overlay.Booleans {
		status := "OFF"
		if state {
			status = "ON"
		}
		logger.Debug(logging.DefaultContext().With("component", "homeassistant"), "Boolean entity",
			"name", name,
			"status", status,
		)
	}

	// Log all entities from overlay.AdditionalFields
	logger.Info(logging.DefaultContext().With("component", "homeassistant"), "Additional Fields",
		"entities", len(overlay.AdditionalFields),
	)
	for entity, value := range overlay.AdditionalFields {
		logger.Debug(logging.DefaultContext().With("component", "homeassistant"), "Entity value",
			"entity", entity,
			"value", value,
		)
	}
}

func createServer(mqttClient *mqtt.Client, haClient *homeassistant.Client, cfg *config.Config, logger *logging.Logger, tracer trace.Tracer, notifications ...*push.Service) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.Recovery())

	// Add tracing middleware before the logging middleware so that trace/span
	// IDs are already present in the request context when requests are logged.
	if tracer != nil {
		router.Use(tracing.GinMiddleware(tracer, serviceName))
	}
	router.Use(logging.NewStructuredMiddleware(logger))

	// Bearer-token auth for the dashboard page, WebSocket and API routes.
	// No-op while DASHBOARD_SECRET is unset. /health and /metrics stay open
	// for Docker healthchecks and Prometheus scraping.
	router.Use(auth.Middleware(cfg.DashboardSecret))

	service := push.NewService(push.Config{})
	if len(notifications) > 0 && notifications[0] != nil {
		service = notifications[0]
	}
	push.RegisterRoutes(router, service)
	registerNotificationAssets(router, html.GetNotificationAsset)

	// Serve Vue UI static assets (JS/CSS) from go:embed (works in Docker single-binary)
	if assetsFS, err := html.VueAssetsFS(); err == nil {
		router.StaticFS("/assets", assetsFS)
		logger.Info(logging.DefaultContext().With("component", "http"), "Serving embedded Vue UI assets at /assets")
	} else {
		logger.Warn(logging.DefaultContext().With("component", "http"), "Vue UI assets not embedded", "error", err)
	}

	// Prometheus metrics endpoint
	router.GET("/metrics", gin.WrapH(promhttp.Handler()))
	logger.Info(logging.DefaultContext().With("component", "http"), "Prometheus metrics endpoint enabled at /metrics")

	// Routes
	router.GET("/", indexHandler())
	router.GET("/ws", websocketHandler(mqttClient, haClient))
	router.GET("/api/state", apiStateHandler(mqttClient, haClient))
	router.GET("/health", healthHandler(mqttClient))
	router.POST("/api/check-update", apiCheckUpdateHandler())
	router.POST("/api/update", apiUpdateHandler(cfg.SelfUpdateEnabled))
	router.GET("/api/settings", apiSettingsGetHandler())
	router.POST("/api/settings", apiSettingsPostHandler())

	return router
}

func registerNotificationAssets(router *gin.Engine, readAsset func(string) ([]byte, bool)) {
	for _, asset := range []struct{ name, mime string }{{"notifications-sw.js", "application/javascript; charset=utf-8"}, {"manifest.webmanifest", "application/manifest+json"}, {"notification-icon.svg", "image/svg+xml"}} {
		router.GET("/"+asset.name, func(c *gin.Context) {
			c.Header("Cache-Control", "no-cache")
			if asset.name == "notifications-sw.js" {
				c.Header("Service-Worker-Allowed", "/")
			}
			if data, ok := readAsset(asset.name); ok {
				c.Data(http.StatusOK, asset.mime, data)
			} else {
				c.Status(http.StatusNotFound)
			}
		})
	}

}

func startServer(server *gin.Engine, cfg *config.Config, sslCert string, sslKey string, logger *logging.Logger) {
	addr := fmt.Sprintf("%s:%d", cfg.Web.Host, cfg.Web.Port)
	if sslCert != "" && sslKey != "" {
		logger.Info(logging.DefaultContext().With("component", "http"), "Starting HTTPS web server", "addr", addr)
		httpsServer, err := newHTTPSServer(server.Handler(), addr, sslCert, sslKey)
		if err == nil {
			err = httpsServer.ListenAndServeTLS("", "")
		}
		if err != nil {
			logger.Error(logging.DefaultContext().With("component", "http"), "Failed to start HTTPS server", "error", err)
			os.Exit(1)
		}
	} else {
		logger.Info(logging.DefaultContext().With("component", "http"), "Starting HTTP web server", "addr", addr)
		if err := server.Run(addr); err != nil {
			logger.Error(logging.DefaultContext().With("component", "http"), "Failed to start server", "error", err)
			os.Exit(1)
		}
	}
}

func waitForShutdown(server *gin.Engine, mqttClient *mqtt.Client, haClient *homeassistant.Client, logger *logging.Logger) {
	// Create signal channel
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	// Wait for signal
	<-sigChan
	logger.Info(logging.DefaultContext().With("component", "main"), "Shutting down...")

	// Close WebSocket connections
	websocket.CloseAll()

	// Shutdown server with timeout
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Create a simple HTTP server for shutdown
	tempServer := &http.Server{
		Handler: server,
	}

	if err := tempServer.Shutdown(ctx); err != nil {
		logger.Error(logging.DefaultContext().With("component", "http"), "Server shutdown error", "error", err)
	}

	logger.Info(logging.DefaultContext().With("component", "main"), "Shutdown complete")
}

// HTTP Handlers

func indexHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Try Vue UI first, fall back to Go embedded dashboard
		if vueHTML, ok := html.GetVueUIHTML(); ok {
			c.Data(200, "text/html; charset=utf-8", vueHTML)
		} else {
			c.Data(200, "text/html; charset=utf-8", []byte(html.GetDashboardHTML()))
		}
	}
}

func websocketHAClient(client *homeassistant.Client) websocket.HAClient {
	if client == nil {
		return nil
	}
	return client
}

func mqttMessageHandler(mqttClient *mqtt.Client, haClient *homeassistant.Client) func() {
	optionalHA := websocketHAClient(haClient)
	return func() {
		var broadcastOverlay homeassistant.Overlay
		if haClient != nil {
			broadcastOverlay = haClient.GetOverlay()
		}
		_ = websocket.BroadcastState(mqttClient, optionalHA, broadcastOverlay) // best-effort: state already logged inside

		// Update Prometheus metrics from current state
		state := mqttClient.GetState()
		metrics.DefaultCollector.UpdateFromState(state)
		metrics.DefaultCollector.UpdateWebsocketClients()
	}
}

func websocketHandler(mqttClient *mqtt.Client, haClient *homeassistant.Client) gin.HandlerFunc {
	// Preserve a nil interface when Home Assistant is not configured.
	optionalHA := websocketHAClient(haClient)
	return func(c *gin.Context) {
		websocket.HandleWebSocket(c, mqttClient, optionalHA)
	}
}

func apiStateHandler(mqttClient *mqtt.Client, haClients ...*homeassistant.Client) gin.HandlerFunc {
	return func(c *gin.Context) {
		var haClient websocket.HAClient
		if len(haClients) > 0 && haClients[0] != nil {
			haClient = haClients[0]
		}
		payload := websocket.BuildPayload(mqttClient, haClient)
		payload["ok"] = true
		payload["has_mqtt_state"] = mqttClient.GetState() != nil
		payload["portal_id"] = mqttClient.PortalID()
		if st := mqttClient.GetState(); st != nil {
			payload["control_version"] = st.Version
		}
		c.JSON(http.StatusOK, payload)
	}
}

func apiCheckUpdateHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Get latest from GitHub
		githubURL := "https://raw.githubusercontent.com/victron-venus/inverter-dashboard-go/main"
		latest, err := version.CheckLatest(githubURL)
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}

		// Cache the latest version
		if latest != "" {
			version.SetLatestCached(latest)
		}

		current := version.GetCurrent()
		c.JSON(200, gin.H{
			"current": current,
			"latest":  latest,
		})
	}
}

// apiUpdateHandler downloads and swaps in the latest release binary, then
// exits so the container restart policy brings the new version up.
// Opt-in via SELF_UPDATE_ENABLED=true.
func apiUpdateHandler(enabled bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !enabled {
			c.JSON(403, gin.H{"error": "self-update is disabled (set SELF_UPDATE_ENABLED=true)"})
			return
		}
		githubURL := "https://raw.githubusercontent.com/victron-venus/inverter-dashboard-go/main"
		latest, err := version.CheckLatest(githubURL)
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		if latest != "" && latest == version.GetCurrent() {
			c.JSON(200, gin.H{"status": "up-to-date", "version": latest})
			return
		}
		if err := version.SelfUpdate(); err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, gin.H{"status": "updated", "version": latest})
		// Flush the response, then exit; restart: unless-stopped restarts us into the new binary.
		go func() {
			time.Sleep(500 * time.Millisecond)
			os.Exit(0)
		}()
	}
}

// apiSettingsGetHandler returns the current dashboard settings.
func apiSettingsGetHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(200, gin.H{"ok": true, "settings": settings.Masked()})
	}
}

// strVal extracts a string from an interface{} override value.
func strVal(v interface{}) string {
	s, _ := v.(string)
	return s
}

// apiSettingsPostHandler validates and persists a settings patch.
func apiSettingsPostHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !auth.SameOrigin(c.Request) {
			c.JSON(http.StatusForbidden, gin.H{"error": "same-origin request required"})
			return
		}
		media, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
		if err != nil || media != "application/json" {
			c.JSON(http.StatusUnsupportedMediaType, gin.H{"error": "application/json required"})
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)

		var patch map[string]interface{}
		if err := c.ShouldBindJSON(&patch); err != nil {
			c.JSON(400, gin.H{"error": "body must be a JSON object"})
			return
		}
		if err := settings.Apply(patch); err != nil {
			if settings.IsValidationError(err) {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			} else {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to persist settings"})
			}
			return
		}
		c.JSON(200, gin.H{"ok": true, "settings": settings.Masked()})
	}
}

// Health check
type healthResponse struct {
	Status           string    `json:"status"`
	Version          string    `json:"version"`
	Timestamp        time.Time `json:"timestamp"`
	Clients          int       `json:"websocket_clients"`
	DataSource       string    `json:"data_source"`
	MQTTConnected    bool      `json:"mqtt_connected"`
	GatewayConnected bool      `json:"gateway_connected"`
	NativeConnected  bool      `json:"native_connected"`
	LastStateAge     string    `json:"last_state_age,omitempty"`
}

func healthHandler(mqttClient *mqtt.Client) gin.HandlerFunc {
	return func(c *gin.Context) {
		transport := mqttClient.TransportStatus()
		connected, _ := transport["native_connected"].(bool)
		mqttConnected, _ := transport["mqtt_connected"].(bool)
		gatewayConnected, _ := transport["gateway_connected"].(bool)
		dataSource, _ := transport["data_source"].(string)
		lastState := mqttClient.LastStateTime()
		age := time.Since(lastState)

		status := "ok"
		if !connected || (!lastState.IsZero() && age > 30*time.Second) || lastState.IsZero() {
			status = "degraded"
		}

		c.JSON(200, healthResponse{
			Status:           status,
			Version:          version.GetCurrent(),
			Timestamp:        time.Now().UTC(),
			Clients:          websocket.GetConnectedCount(),
			DataSource:       dataSource,
			MQTTConnected:    mqttConnected,
			GatewayConnected: gatewayConnected,
			NativeConnected:  connected,
			LastStateAge:     age.Truncate(time.Second).String(),
		})
	}
}

// collectCommandBufferMetrics periodically updates Prometheus metrics for the MQTT command buffer
func collectCommandBufferMetrics(mqttClient *mqtt.Client) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		if mqttClient != nil {
			stats := mqttClient.GetCmdBufferStats()
			if stats != nil {
				metrics.DefaultCollector.UpdateMqttCmdBuffer(stats)
			}
		}
	}
}
