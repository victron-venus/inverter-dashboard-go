package gateway

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSnapshotRawJSONDateTimePrecision(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"1791226020", "2026-10-05T18:47:00Z"},
		{"1791226020.000000001", ""},
		{"1791226020.0", "2026-10-05T18:47:00Z"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/snapshot" {
					t.Error("unexpected snapshot request")
				}
				_, _ = io.WriteString(w, `{"system":{"0/Ac/Grid/L1/Power":100.25},"platform":{"0/Notifications/1/Description":"Internal failure","0/Notifications/1/Type":2,"0/Notifications/1/DateTime":`+tc.raw+`}}`)
			}))
			defer server.Close()
			client, err := NewClient(Config{URL: server.URL, APIToken: "test"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			client.http.Transport = server.Client().Transport
			snapshot, err := client.FetchSnapshot(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			st := SnapshotToState(snapshot, MapOptions{})
			if len(st.Notifications) != 1 || st.Notifications[0].Ts != tc.want {
				t.Fatalf("raw DateTime %s = %+v, want %q", tc.raw, st.Notifications, tc.want)
			}
			if st.Notifications[0].Level != "info" || st.G1 != 100.25 {
				t.Fatal("DateTime precision handling changed other numeric fields")
			}
		})
	}
}

func TestNewClientRejectsUnsafeURLs(t *testing.T) {
	for _, raw := range []string{
		"", "gateway.example", "//gateway.example", "http://gateway.example",
		"http://127.0.0.1:9150", "https:///path", "https://:443", "https:gateway.example",
		"https://gateway.example:0", "https://gateway.example:65536", "https://gateway.example:",
		"https://gateway.example:invalid", "https://user:do-not-log@gateway.example",
		"https://gateway.example?token=do-not-log", "https://gateway.example?",
		"https://gateway.example#do-not-log", "https://gateway.example#",
		"https://gateway.example\n/do-not-log", "https://gateway.example/%zz-do-not-log",
	} {
		t.Run(raw, func(t *testing.T) {
			_, err := NewClient(Config{URL: raw, APIToken: "token"}, nil, nil)
			if err == nil {
				t.Fatal("unsafe URL accepted")
			}
			if strings.Contains(err.Error(), "do-not-log") {
				t.Fatal("validation error exposed URL credentials")
			}
		})
	}
}

func TestGatewayAcceptsNormalizedHTTPSURL(t *testing.T) {
	c, err := NewClient(Config{URL: "HTTPS://gateway.example:9151/", APIToken: "token"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.cfg.URL != "https://gateway.example:9151" {
		t.Fatalf("unexpected normalized gateway URL: %q", c.cfg.URL)
	}
}

func TestNewClientRejectsIncompleteCredentials(t *testing.T) {
	for _, cfg := range []Config{
		{}, {AccessClientID: "id"}, {AccessClientSecret: "secret"},
		{APIToken: "token", AccessClientID: "id"},
		{APIToken: "token", AccessClientSecret: "secret"},
		{APIToken: " ", AccessClientID: " ", AccessClientSecret: " "},
	} {
		cfg.URL = "https://igw.example:9151"
		if _, err := NewClient(cfg, nil, nil); err == nil {
			t.Fatal("incomplete credentials accepted")
		}
	}
}

func TestHTTPSAuthenticationAndAPIContract(t *testing.T) {
	for _, auth := range []struct {
		name string
		cfg  Config
	}{
		{"native bearer", Config{APIToken: "token"}},
		{"cloudflare and bearer", Config{APIToken: "token", AccessClientID: "id.access", AccessClientSecret: "secret"}},
		{"cloudflare only", Config{AccessClientID: "id.access", AccessClientSecret: "secret"}},
	} {
		t.Run(auth.name, func(t *testing.T) {
			runHTTPSAuthContract(t, auth.cfg)
		})
	}
}

func runHTTPSAuthContract(t *testing.T, cfg Config) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		verifyAuthRequest(t, r, cfg)
		serveAuthAPI(t, w, r)
	}))
	defer server.Close()
	cfg.URL = "  " + server.URL + "/prefix///  "
	client, err := NewClient(cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Trust only the fixture certificate; retain production redirect policy.
	client.http.Transport = server.Client().Transport
	snapshot, err := client.FetchSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if string(snapshot.Battery["0/Soc"]) != "42" {
		t.Fatal("snapshot payload changed")
	}
	if err := client.PostCommand(context.Background(), "silence_alarm", nil); err != nil {
		t.Fatal(err)
	}
	if err := client.PostCommand(context.Background(), "setpoint", nil); !errors.Is(err, ErrCommandNotOnGateway) {
		t.Fatal("non-whitelisted command was accepted")
	}
	if requests.Load() != 2 {
		t.Fatalf("received %d requests, want snapshot and allowed command only", requests.Load())
	}
}

func verifyAuthRequest(t *testing.T, r *http.Request, cfg Config) {
	if r.TLS == nil {
		t.Error("request did not use TLS")
	}
	for name, want := range map[string]string{
		"CF-Access-Client-Id":     cfg.AccessClientID,
		"CF-Access-Client-Secret": cfg.AccessClientSecret,
	} {
		if r.Header.Get(name) != want || (want == "" && len(r.Header.Values(name)) != 0) {
			t.Errorf("unexpected presence/value of %s", name)
		}
	}
	wantBearer := ""
	if cfg.APIToken != "" {
		wantBearer = "Bearer " + cfg.APIToken
	}
	if r.Header.Get("Authorization") != wantBearer {
		t.Error("unexpected bearer authorization")
	}
	if r.Header.Get("User-Agent") != "inverter-dashboard-go/gateway" {
		t.Error("gateway User-Agent changed")
	}
}

func serveAuthAPI(t *testing.T, w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/prefix/v1/snapshot":
		if r.Method != http.MethodGet {
			t.Errorf("snapshot method = %s", r.Method)
		}
		_, _ = io.WriteString(w, `{"battery":{"0/Soc":42}}`)
	case "/prefix/v1/commands/silence_alarm":
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "{}" || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Error("command method, body, or content type changed")
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		t.Errorf("unexpected API path %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestAuthenticatedRequestsNeverFollowRedirects(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		for _, destination := range []string{"same origin", "other HTTPS origin", "HTTP downgrade"} {
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				t.Run(fmt.Sprintf("%d/%s/%s", status, destination, method), func(t *testing.T) {
					runRedirectCase(t, status, destination, method)
				})
			}
		}
	}
}

func redirectLocation(destination, targetURL, plainURL string) string {
	switch destination {
	case "other HTTPS origin":
		return targetURL + "/redirected"
	case "HTTP downgrade":
		return plainURL + "/redirected"
	default:
		return "/redirected"
	}
}

func checkRedirectRequestAuth(t *testing.T, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("CF-Access-Client-Id") != "id.access" || r.Header.Get("CF-Access-Client-Secret") != "secret" {
		t.Error("original request was not authenticated")
	}
}

func runRedirectCase(t *testing.T, status int, destination, method string) {
	var targetRequests, originRequests atomic.Int32
	targetHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetRequests.Add(1)
		_, _ = io.WriteString(w, "{}")
	})
	target := httptest.NewTLSServer(targetHandler)
	defer target.Close()
	plain := httptest.NewServer(targetHandler)
	defer plain.Close()
	location := redirectLocation(destination, target.URL, plain.URL)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			targetHandler.ServeHTTP(w, r)
			return
		}
		originRequests.Add(1)
		checkRedirectRequestAuth(t, r)
		w.Header().Set("Location", location)
		w.WriteHeader(status)
	}))
	defer origin.Close()
	client, err := NewClient(Config{URL: origin.URL, APIToken: "token", AccessClientID: "id.access", AccessClientSecret: "secret"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	client.http.Transport = origin.Client().Transport
	if method == http.MethodGet {
		_, err = client.FetchSnapshot(context.Background())
	} else {
		err = client.PostCommand(context.Background(), "silence_alarm", map[string]bool{"value": true})
	}
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", status)) {
		t.Fatalf("expected redirect status failure, got %v", err)
	}
	if targetRequests.Load() != 0 || originRequests.Load() != 1 {
		t.Fatalf("redirect followed: origin=%d target=%d", originRequests.Load(), targetRequests.Load())
	}
}

func TestTLSVerificationCannotBeSkipped(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "{}")
	}))
	defer server.Close()
	client, err := NewClient(Config{URL: server.URL, APIToken: "token"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.FetchSnapshot(context.Background())
	var unknownCA x509.UnknownAuthorityError
	if !errors.As(err, &unknownCA) {
		t.Fatalf("untrusted certificate accepted or wrong error: %v", err)
	}
	client.cfg.URL = strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	client.http.Transport = server.Client().Transport
	_, err = client.FetchSnapshot(context.Background())
	var hostname x509.HostnameError
	if !errors.As(err, &hostname) {
		t.Fatalf("wrong certificate hostname accepted or wrong error: %v", err)
	}
	if requests.Load() != 0 {
		t.Fatal("credentials reached an endpoint with an invalid certificate")
	}
}
