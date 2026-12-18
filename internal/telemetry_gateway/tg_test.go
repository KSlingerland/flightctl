package telemetrygateway

import (
	"context"
	"strings"
	"testing"

	"github.com/flightctl/flightctl/internal/config"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/confmap"
	"sigs.k8s.io/yaml"
)

func TestIsHTTPEndpoint(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		want     bool
	}{
		{"bare host:port is gRPC", "collector.example.com:4317", false},
		{"localhost:port is gRPC", "localhost:4317", false},
		{"https URL", "https://abc123.live.dynatrace.com/api/v2/otlp", true},
		{"http URL", "http://localhost:4318/v1/metrics", true},
		{"HTTPS uppercase", "HTTPS://example.com/otlp", true},
		{"mixed case", "Https://example.com", true},
		{"empty string", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isHTTPEndpoint(tt.endpoint); got != tt.want {
				t.Errorf("isHTTPEndpoint(%q) = %v, want %v", tt.endpoint, got, tt.want)
			}
		})
	}
}

func forwardCfg(t *testing.T, yamlSnippet string) *config.Config {
	t.Helper()
	cfg := config.NewDefault()
	if err := yaml.Unmarshal([]byte(yamlSnippet), cfg); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	return cfg
}

func TestBuildOTelConfigMap_GRPCForward(t *testing.T) {
	cfg := forwardCfg(t, `
telemetrygateway:
  forward:
    endpoint: "collector.example.com:4317"
`)

	root, err := buildOTelConfigMap(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	exporters, ok := root["exporters"].(map[string]any)
	if !ok {
		t.Fatal("exporters not found in config")
	}
	if _, ok := exporters["otlp"]; !ok {
		t.Error("expected 'otlp' exporter for bare host:port endpoint")
	}
	if _, ok := exporters["otlphttp"]; ok {
		t.Error("unexpected 'otlphttp' exporter for bare host:port endpoint")
	}
}

func TestBuildOTelConfigMap_HTTPForward(t *testing.T) {
	cfg := forwardCfg(t, `
telemetrygateway:
  forward:
    endpoint: "https://abc123.live.dynatrace.com/api/v2/otlp"
    headers:
      Authorization: "Api-Token dt0c01.xxxx"
`)

	root, err := buildOTelConfigMap(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	exporters, ok := root["exporters"].(map[string]any)
	if !ok {
		t.Fatal("exporters not found in config")
	}
	if _, ok := exporters["otlp"]; ok {
		t.Error("unexpected 'otlp' exporter for HTTPS endpoint")
	}

	httpExp, ok := exporters["otlphttp"].(map[string]any)
	if !ok {
		t.Fatal("expected 'otlphttp' exporter for HTTPS endpoint")
	}
	if httpExp["endpoint"] != "https://abc123.live.dynatrace.com/api/v2/otlp" {
		t.Errorf("unexpected endpoint: %v", httpExp["endpoint"])
	}
	if _, ok := httpExp["metrics_endpoint"]; ok {
		t.Error("unexpected explicit metrics endpoint for backend base URL")
	}

	headers, ok := httpExp["headers"].(map[string]string)
	if !ok {
		t.Fatal("expected headers in otlphttp exporter config")
	}
	if headers["Authorization"] != "Api-Token dt0c01.xxxx" {
		t.Errorf("unexpected Authorization header: got %q", headers["Authorization"])
	}
}

func TestBuildOTelConfigMap_HTTPForwardWithTLS(t *testing.T) {
	cfg := forwardCfg(t, `
telemetrygateway:
  forward:
    endpoint: "https://collector.example.com/v1/metrics"
    tls:
      insecureSkipTlsVerify: true
      caFile: "/etc/ssl/ca.crt"
`)

	root, err := buildOTelConfigMap(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	exporters := root["exporters"].(map[string]any)
	httpExp := exporters["otlphttp"].(map[string]any)
	if httpExp["metrics_endpoint"] != "https://collector.example.com/v1/metrics" {
		t.Errorf("unexpected metrics endpoint: %v", httpExp["metrics_endpoint"])
	}
	tlsCfg, ok := httpExp["tls"].(map[string]any)
	if !ok {
		t.Fatal("expected tls config in otlphttp exporter")
	}
	if tlsCfg["insecure_skip_verify"] != true {
		t.Error("expected insecure_skip_verify=true")
	}
	if tlsCfg["ca_file"] != "/etc/ssl/ca.crt" {
		t.Errorf("unexpected ca_file: %v", tlsCfg["ca_file"])
	}
}

func TestBuildOTelConfigMap_GRPCWithHeadersRejected(t *testing.T) {
	cfg := forwardCfg(t, `
telemetrygateway:
  forward:
    endpoint: "collector.example.com:4317"
    headers:
      Authorization: "Api-Token test"
`)

	_, err := buildOTelConfigMap(cfg)
	if err == nil {
		t.Fatal("expected error when headers are set on a gRPC endpoint")
	}
	if !strings.Contains(err.Error(), "forward headers are only supported for http(s) endpoints") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestBuildOTelConfigMap_HTTPForwardEnvVarNotExpanded(t *testing.T) {
	cfg := forwardCfg(t, `
telemetrygateway:
  forward:
    endpoint: "https://abc123.live.dynatrace.com/api/v2/otlp"
    headers:
      Authorization: "Api-Token ${TEST_DT_TOKEN}"
`)

	root, err := buildOTelConfigMap(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	exporters := root["exporters"].(map[string]any)
	httpExp := exporters["otlphttp"].(map[string]any)
	headers := httpExp["headers"].(map[string]string)
	if headers["Authorization"] != "Api-Token ${TEST_DT_TOKEN}" {
		t.Errorf("header value should be left unresolved for Collector expansion, got %q", headers["Authorization"])
	}
}

func TestBuildOTelConfigMap_HTTPInPipelineExporters(t *testing.T) {
	cfg := forwardCfg(t, `
telemetrygateway:
  forward:
    endpoint: "https://ingest.example.com/v1/metrics"
`)

	root, err := buildOTelConfigMap(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	svc := root["service"].(map[string]any)
	pipelines := svc["pipelines"].(map[string]any)
	metrics := pipelines["metrics"].(map[string]any)
	exporterNames := metrics["exporters"].([]string)

	found := false
	for _, name := range exporterNames {
		if name == "otlphttp" {
			found = true
		}
		if name == "otlp" {
			t.Error("pipeline should use 'otlphttp', not 'otlp', for HTTPS endpoint")
		}
	}
	if !found {
		t.Error("expected 'otlphttp' in pipeline exporters")
	}
}

func TestBuildOTelConfigMap_Pipelines(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		// wantPipelines maps each expected pipeline to its exporters.
		wantPipelines map[string][]string
	}{
		{
			name: "When only Prometheus export is configured it should only build a metrics pipeline",
			yaml: `
telemetrygateway:
  export:
    prometheus: "0.0.0.0:9464"
`,
			wantPipelines: map[string][]string{
				"metrics": {"prometheus"},
			},
		},
		{
			name: "When a gRPC forward endpoint is configured it should build logs and traces pipelines",
			yaml: `
telemetrygateway:
  forward:
    endpoint: "collector.example.com:4317"
`,
			wantPipelines: map[string][]string{
				"metrics": {"otlp"},
				"logs":    {"otlp"},
				"traces":  {"otlp"},
			},
		},
		{
			name: "When an HTTP forward endpoint is configured it should build logs and traces pipelines",
			yaml: `
telemetrygateway:
  forward:
    endpoint: "https://ingest.example.com/api/v2/otlp"
`,
			wantPipelines: map[string][]string{
				"metrics": {"otlphttp"},
				"logs":    {"otlphttp"},
				"traces":  {"otlphttp"},
			},
		},
		{
			name: "When Prometheus export and forwarding are configured it should send logs and traces only to the forward exporter",
			yaml: `
telemetrygateway:
  export:
    prometheus: "0.0.0.0:9464"
  forward:
    endpoint: "collector.example.com:4317"
`,
			wantPipelines: map[string][]string{
				"metrics": {"prometheus", "otlp"},
				"logs":    {"otlp"},
				"traces":  {"otlp"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, err := buildOTelConfigMap(forwardCfg(t, tt.yaml))
			require.NoError(t, err)

			pipelines := root["service"].(map[string]any)["pipelines"].(map[string]any)
			require.Len(t, pipelines, len(tt.wantPipelines))
			for name, wantExporters := range tt.wantPipelines {
				pipeline, ok := pipelines[name].(map[string]any)
				require.True(t, ok, "expected %q pipeline", name)
				require.Equal(t, []string{"otlp/device"}, pipeline["receivers"])
				require.Equal(t, []string{"deviceattrs"}, pipeline["processors"])
				require.Equal(t, wantExporters, pipeline["exporters"])
			}
		})
	}
}

func TestBuildOTelConfigMap_HTTPForwardSignalEndpoints(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		// want maps exporter config keys to expected values; keys not listed must be absent.
		want map[string]string
	}{
		{
			name:     "When the endpoint is a base URL it should let the exporter append each signal path",
			endpoint: "https://ingest.example.com/api/v2/otlp",
			want: map[string]string{
				"endpoint": "https://ingest.example.com/api/v2/otlp",
			},
		},
		{
			name:     "When the endpoint targets the metrics path it should derive the logs and traces paths",
			endpoint: "https://ingest.example.com/otlp/v1/metrics",
			want: map[string]string{
				"metrics_endpoint": "https://ingest.example.com/otlp/v1/metrics",
				"logs_endpoint":    "https://ingest.example.com/otlp/v1/logs",
				"traces_endpoint":  "https://ingest.example.com/otlp/v1/traces",
			},
		},
		{
			name:     "When the metrics path has a trailing slash and a port it should derive the logs and traces paths",
			endpoint: "http://localhost:4318/v1/metrics/",
			want: map[string]string{
				"metrics_endpoint": "http://localhost:4318/v1/metrics/",
				"logs_endpoint":    "http://localhost:4318/v1/logs",
				"traces_endpoint":  "http://localhost:4318/v1/traces",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := forwardCfg(t, "telemetrygateway:\n  forward:\n    endpoint: \""+tt.endpoint+"\"\n")
			root, err := buildOTelConfigMap(cfg)
			require.NoError(t, err)

			httpExp := root["exporters"].(map[string]any)["otlphttp"].(map[string]any)
			for _, key := range []string{"endpoint", "metrics_endpoint", "logs_endpoint", "traces_endpoint"} {
				want, ok := tt.want[key]
				if !ok {
					require.NotContains(t, httpExp, key)
					continue
				}
				require.Equal(t, want, httpExp[key], key)
			}
		})
	}
}

func TestStrictEnvProvider(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		envVars map[string]string
		wantErr bool
	}{
		{
			"defined variable resolves",
			`value: "${env:MY_TOKEN}"`,
			map[string]string{"MY_TOKEN": "secret123"},
			false,
		},
		{
			"undefined variable fails",
			`value: "${env:UNDEFINED_VAR}"`,
			nil,
			true,
		},
		{
			"bare ${VAR} syntax resolves via DefaultScheme",
			`value: "${MY_TOKEN}"`,
			map[string]string{"MY_TOKEN": "secret123"},
			false,
		},
		{
			"bare ${VAR} syntax fails when undefined",
			`value: "${MISSING_VAR}"`,
			nil,
			true,
		},
		{
			"empty but defined variable is allowed",
			`value: "${env:EMPTY_VAR}"`,
			map[string]string{"EMPTY_VAR": ""},
			false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.envVars {
				t.Setenv(k, v)
			}
			t.Setenv("TEST_YAML", tt.yaml)

			resolver, err := confmap.NewResolver(confmap.ResolverSettings{
				URIs:              []string{"env:TEST_YAML"},
				ProviderFactories: []confmap.ProviderFactory{newStrictEnvProviderFactory()},
				DefaultScheme:     "env",
			})
			if err != nil {
				t.Fatalf("creating resolver: %v", err)
			}

			_, err = resolver.Resolve(context.Background())
			if tt.wantErr && err == nil {
				t.Error("expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestBuildOTelConfigMap_HTTPForwardUndefinedEnvVarPassesThrough(t *testing.T) {
	cfg := forwardCfg(t, `
telemetrygateway:
  forward:
    endpoint: "https://abc123.live.dynatrace.com/api/v2/otlp"
    headers:
      Authorization: "Api-Token ${NONEXISTENT_TOKEN}"
`)

	root, err := buildOTelConfigMap(cfg)
	if err != nil {
		t.Fatalf("buildOTelConfigMap should not validate env vars, got: %v", err)
	}

	exporters := root["exporters"].(map[string]any)
	httpExp := exporters["otlphttp"].(map[string]any)
	headers := httpExp["headers"].(map[string]string)
	if !strings.Contains(headers["Authorization"], "${NONEXISTENT_TOKEN}") {
		t.Errorf("header should contain unresolved reference, got %q", headers["Authorization"])
	}
}

func TestBuildOTelConfigMap_HTTPForwardWithFullTLS(t *testing.T) {
	cfg := forwardCfg(t, `
telemetrygateway:
  forward:
    endpoint: "https://collector.example.com/api/v2/otlp"
    tls:
      certFile: "/etc/ssl/client.crt"
      keyFile: "/etc/ssl/client.key"
      caFile: "/etc/ssl/ca.crt"
`)

	root, err := buildOTelConfigMap(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	exporters := root["exporters"].(map[string]any)
	httpExp := exporters["otlphttp"].(map[string]any)
	if httpExp["endpoint"] != "https://collector.example.com/api/v2/otlp" {
		t.Errorf("unexpected endpoint: %v", httpExp["endpoint"])
	}
	if _, ok := httpExp["metrics_endpoint"]; ok {
		t.Error("unexpected explicit metrics endpoint for backend base URL")
	}
	tlsCfg, ok := httpExp["tls"].(map[string]any)
	if !ok {
		t.Fatal("expected tls config in otlphttp exporter")
	}
	if tlsCfg["cert_file"] != "/etc/ssl/client.crt" {
		t.Errorf("unexpected cert_file: %v", tlsCfg["cert_file"])
	}
	if tlsCfg["key_file"] != "/etc/ssl/client.key" {
		t.Errorf("unexpected key_file: %v", tlsCfg["key_file"])
	}
	if tlsCfg["ca_file"] != "/etc/ssl/ca.crt" {
		t.Errorf("unexpected ca_file: %v", tlsCfg["ca_file"])
	}
}

func TestBuildOTelConfigMap_GRPCForwardWithTLS(t *testing.T) {
	cfg := forwardCfg(t, `
telemetrygateway:
  forward:
    endpoint: "collector.example.com:4317"
    tls:
      certFile: "/etc/ssl/client.crt"
      keyFile: "/etc/ssl/client.key"
      caFile: "/etc/ssl/ca.crt"
`)

	root, err := buildOTelConfigMap(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	exporters := root["exporters"].(map[string]any)
	grpcExp, ok := exporters["otlp"].(map[string]any)
	if !ok {
		t.Fatal("expected 'otlp' exporter for gRPC endpoint")
	}
	tlsCfg, ok := grpcExp["tls"].(map[string]any)
	if !ok {
		t.Fatal("expected tls config in otlp exporter")
	}
	if tlsCfg["cert_file"] != "/etc/ssl/client.crt" {
		t.Errorf("unexpected cert_file: %v", tlsCfg["cert_file"])
	}
	if tlsCfg["key_file"] != "/etc/ssl/client.key" {
		t.Errorf("unexpected key_file: %v", tlsCfg["key_file"])
	}
	if tlsCfg["ca_file"] != "/etc/ssl/ca.crt" {
		t.Errorf("unexpected ca_file: %v", tlsCfg["ca_file"])
	}
}

func TestBuildOTelConfigMap_NoExportersError(t *testing.T) {
	cfg := forwardCfg(t, `
telemetrygateway:
  export: null
`)

	_, err := buildOTelConfigMap(cfg)
	if err == nil {
		t.Fatal("expected error when no exporters configured")
	}
	if !strings.Contains(err.Error(), "no exporters configured") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestBuildOTelConfigMap_InvalidHTTPEndpointError(t *testing.T) {
	cfg := forwardCfg(t, `
telemetrygateway:
  forward:
    endpoint: "https://host/path?key=val"
`)

	_, err := buildOTelConfigMap(cfg)
	if err == nil {
		t.Fatal("expected error for HTTP endpoint with query string")
	}
	if !strings.Contains(err.Error(), "forward endpoint") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateHTTPEndpoint(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		wantErr  bool
	}{
		{"valid https URL", "https://host/api/v2/otlp", false},
		{"valid with trailing slash", "https://host/api/v2/otlp/", false},
		{"valid with port", "https://host:443/api/v2/otlp", false},
		{"missing host", "https://", true},
		{"missing host with path", "https:///path", true},
		{"has query string", "https://host/path?key=val", true},
		{"has fragment", "https://host/path#section", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateHTTPEndpoint(tt.endpoint)
			if tt.wantErr && err == nil {
				t.Errorf("expected error for %q", tt.endpoint)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("unexpected error for %q: %v", tt.endpoint, err)
			}
		})
	}
}
