package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDevOnly(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", "long-enough-local-dev-token")
	dst := filepath.Join(t.TempDir(), "dev.db")
	for _, args := range [][]string{{"-db", dst}, {"-dev-calculator", "-db", dst, "-listen", "0.0.0.0:9999"}, {"-dev-calculator", "-db", dst, "-provider", "https://example.org/v1"}} {
		if err := serve(context.Background(), args); err == nil {
			t.Fatal("unsafe development mode accepted")
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatal("created database before validating dev mode")
		}
	}
}
