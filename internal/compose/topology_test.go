package compose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
)

func TestParseComposeStackAndTopology(t *testing.T) {
	yamlContent := `
version: '3.8'

x-common-env: &common_env
  TZ: Europe/Madrid
  LOG_LEVEL: info

services:
  traefik:
    image: traefik:v2.10
    ports:
      - target: 80
        published: 80
    networks:
      - web

  api:
    build: ./api
    ports:
      - "8080:8080"
    depends_on:
      postgres:
        condition: service_healthy
      redis:
        condition: service_started
    environment: *common_env
    networks:
      - web
      - internal

  postgres:
    image: postgres:16-alpine
    volumes:
      - type: volume
        source: db_data
        target: /var/lib/postgresql/data
    environment:
      POSTGRES_DB: app
      POSTGRES_USER: admin
    networks:
      - internal
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U admin"]
      interval: 10s
      timeout: 5s
      retries: 5

  redis:
    image: redis:7-alpine
    networks:
      - internal

networks:
  web:
  internal:

volumes:
  db_data:
`

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "docker-compose.yml")
	if err := os.WriteFile(filePath, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test compose file: %v", err)
	}

	proj, err := ParseComposeFile(filePath)
	if err != nil {
		t.Fatalf("ParseComposeFile failed: %v", err)
	}
	stack := proj.Stack
	if stack == nil || len(stack.Services) != 4 {
		t.Fatalf("expected 4 services, got %+v", stack)
	}
	if len(stack.Networks) != 2 || len(stack.Volumes) != 1 {
		t.Errorf("unexpected networks/volumes: %d / %d", len(stack.Networks), len(stack.Volumes))
	}

	apiSvc := stack.Services["api"]
	if apiSvc.Image != "(build)" {
		t.Errorf("expected build-only service image '(build)', got %q", apiSvc.Image)
	}
	if len(apiSvc.DependsOn) != 2 || apiSvc.DependsOn[0] != "postgres" || apiSvc.DependsOn[1] != "redis" {
		t.Errorf("expected sorted map depends_on [postgres redis], got %v", apiSvc.DependsOn)
	}
	if apiSvc.Environment["TZ"] != "Europe/Madrid" {
		t.Errorf("expected YAML alias env TZ=Europe/Madrid, got %v", apiSvc.Environment)
	}

	if len(stack.Services["traefik"].Ports) != 1 || stack.Services["traefik"].Ports[0] != "80:80" {
		t.Errorf("expected long-syntax port '80:80', got %v", stack.Services["traefik"].Ports)
	}

	pgSvc := stack.Services["postgres"]
	if pgSvc.Healthcheck == nil || !strings.Contains(pgSvc.Healthcheck.Test, "pg_isready") {
		t.Errorf("unexpected postgres healthcheck: %+v", pgSvc.Healthcheck)
	}
	if len(pgSvc.Volumes) != 1 || pgSvc.Volumes[0] != "db_data:/var/lib/postgresql/data" {
		t.Errorf("expected long-syntax volume, got %v", pgSvc.Volumes)
	}

	graph := proj.Graph
	r1 := RenderTopologyASCII(stack, graph, 100)
	r2 := RenderTopologyASCII(stack, graph, 100)
	if r1 != r2 {
		t.Errorf("expected deterministic topology rendering across calls")
	}
	if !strings.Contains(r1, "1 volumen") {
		t.Errorf("expected singular '1 volumen', got:\n%s", r1)
	}

	// Verify exact cell-width alignment of every service box line
	for _, svc := range stack.Services {
		box := formatServiceBox(svc, 32)
		for idx, line := range box {
			w := runewidth.StringWidth(line)
			if w != 32 {
				t.Errorf("service %s box line %d has runewidth %d (want 32): %q", svc.Name, idx, w, line)
			}
		}
	}

	// Verify ScanDirectory detects compose file and non-compose yaml
	if err := os.WriteFile(filepath.Join(tmpDir, "notes.yaml"), []byte("foo: bar\n"), 0644); err != nil {
		t.Fatal(err)
	}
	entries, err := ScanDirectory(tmpDir)
	if err != nil {
		t.Fatalf("ScanDirectory failed: %v", err)
	}
	var foundCompose, foundOther bool
	for _, e := range entries {
		if e.Name == "docker-compose.yml" && e.IsCompose && e.ServiceCount == 4 {
			foundCompose = true
		}
		if e.Name == "notes.yaml" && !e.IsCompose {
			foundOther = true
		}
	}
	if !foundCompose || !foundOther {
		t.Errorf("unexpected ScanDirectory entries: %+v", entries)
	}
}

func TestFormatServiceBoxUTF8Truncation(t *testing.T) {
	svc := ServiceInfo{
		Name:  "servicio-con-nombre-muy-largo-árbol-producción",
		Image: "registry.example.com/org/imagen-extensa:v1.2.3",
		Ports: []string{"8080:8080", "8443:8443", "9090:9090"},
	}
	box := formatServiceBox(svc, 32)
	for i, line := range box {
		w := runewidth.StringWidth(line)
		if w != 32 {
			t.Errorf("box line %d width=%d want 32: %q", i, w, line)
		}
	}
}
