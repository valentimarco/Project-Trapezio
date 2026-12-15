package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestLoad_Defaults(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q", c.HTTPAddr)
	}
	if c.PostHogHost != "https://eu.i.posthog.com" {
		t.Errorf("PostHogHost = %q", c.PostHogHost)
	}
	if !c.PostHogLLMCaptureContent {
		t.Error("PostHogLLMCaptureContent should default true")
	}
	if c.UploadMaxBytes != 2147483648 {
		t.Errorf("UploadMaxBytes = %d", c.UploadMaxBytes)
	}
	if want := []string{"http://localhost:3000"}; !reflect.DeepEqual(c.CORSOrigins, want) {
		t.Errorf("CORSOrigins = %v", c.CORSOrigins)
	}
	if c.DBMaxConns != 32 {
		t.Errorf("DBMaxConns = %d, want 32", c.DBMaxConns)
	}
	if c.MigrationsDir != "./migrations" {
		t.Errorf("MigrationsDir = %q, want ./migrations", c.MigrationsDir)
	}
	if c.BillingRunAfterImport {
		t.Error("BillingRunAfterImport should default false")
	}
}

func TestLoad_BillingRunAfterImportOverride(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("BILLING_RUN_AFTER_IMPORT", "true")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !c.BillingRunAfterImport {
		t.Error("BillingRunAfterImport should be true")
	}
}

func TestLoad_DBMaxConnsOverride(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("DB_MAX_CONNS", "64")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.DBMaxConns != 64 {
		t.Errorf("DBMaxConns = %d, want 64", c.DBMaxConns)
	}
}

func TestLoad_MissingDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("err = %v", err)
	}
}
