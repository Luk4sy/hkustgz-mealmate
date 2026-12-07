package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestDeepSeekCatalogUsesLocalEnvironmentAndFixedEndpoint(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	t.Setenv("MEALMATE_MODEL", "deepseek-flash")
	t.Setenv("DEEPSEEK_API_KEY", "secret-fixture-only")
	published := filepath.Join(t.TempDir(), "published.sqlite")
	createBootstrapCatalog(t, published, "")
	path := filepath.Join(t.TempDir(), "runtime.sqlite")
	args := appendCatalogArgs([]string{"-catalog-agent", "-deepseek", "-db", path, "-listen", "127.0.0.1:0"},
		published, bootstrapSHA(t, published))
	calls := 0
	factory := func(name, baseURL string) model.Model {
		calls++
		if name != "deepseek-flash" || baseURL != "https://api.deepseek.com/v1" {
			t.Fatalf("unexpected provider configuration %s %s", name, baseURL)
		}
		return &catalogTestModel{requests: make(chan catalogModelRequest, 1)}
	}
	t.Run("missing-key", func(t *testing.T) {
		t.Setenv("DEEPSEEK_API_KEY", "")
		_, err := openDevelopmentService(t.Context(), args, factory)
		if err == nil || !strings.Contains(err.Error(), "DEEPSEEK_API_KEY") {
			t.Fatalf("expected missing-key rejection before Runtime: %v", err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) || calls != 0 {
			t.Fatalf("missing key had side effects: calls=%d err=%v", calls, err)
		}
	})
	t.Run("endpoint-override", func(t *testing.T) {
		_, err := openDevelopmentService(t.Context(), append(args, "-provider", "http://127.0.0.1:1/v1"), factory)
		if err == nil || calls != 0 {
			t.Fatalf("an endpoint override could reuse the DeepSeek credential: %v", err)
		}
	})
	t.Run("valid", func(t *testing.T) {
		service, err := openDevelopmentService(t.Context(), args, factory)
		if err != nil {
			t.Fatal(err)
		}
		defer service.close()
		if calls != 1 || service.catalogDB == nil || service.runtimeDB == nil {
			t.Fatalf("expected verified dining service, provider calls=%d", calls)
		}
	})
}
