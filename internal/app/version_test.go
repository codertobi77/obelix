package app

import (
	"os"
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/config"
)

func TestVersionMatchesSingleSource(t *testing.T) {
	data, err := os.ReadFile("../../VERSION")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(data)); got != Version {
		t.Fatalf("VERSION file = %q, app.Version = %q", got, Version)
	}
	if got := config.Default().App.Version; got != Version {
		t.Fatalf("config default version = %q, app.Version = %q", got, Version)
	}
	defaults, err := os.ReadFile("../../configs/default.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(defaults), "version: "+Version) {
		t.Fatalf("configs/default.yaml does not announce version %s", Version)
	}
}
