package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInjectRadibaseID_FreshFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vm.yaml")
	src := `apiVersion: rdbops.radibase.com/v1alpha1
kind: RadibaseInstance
metadata:
  name: prod-vm-001
spec:
  type: client_vm
  fields:
    hostname: prod-vm-001
    cloud_provider_id: radibase
`
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := InjectRadibaseID(path, "34643"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if !strings.Contains(string(got), "radibaseId: \"34643\"") && !strings.Contains(string(got), "radibaseId: 34643") {
		t.Fatalf("expected radibaseId in output, got:\n%s", got)
	}
	if !strings.Contains(string(got), "hostname: prod-vm-001") {
		t.Fatalf("hostname must survive writeback, got:\n%s", got)
	}

	id, err := ReadRadibaseID(path)
	if err != nil {
		t.Fatal(err)
	}
	if id != "34643" {
		t.Fatalf("ReadRadibaseID = %q, want 34643", id)
	}
}

func TestInjectRadibaseID_RefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vm.yaml")
	src := `apiVersion: rdbops.radibase.com/v1alpha1
kind: RadibaseInstance
metadata:
  name: prod-vm-001
spec:
  type: client_vm
  fields:
    hostname: prod-vm-001
status:
  radibaseId: "11111"
`
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	err := InjectRadibaseID(path, "22222")
	if err == nil {
		t.Fatalf("expected error when overwriting different ID, got nil")
	}
	if !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Fatalf("wrong error: %v", err)
	}
}

func TestInjectRadibaseID_IdempotentSameValue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vm.yaml")
	src := `apiVersion: rdbops.radibase.com/v1alpha1
kind: RadibaseInstance
metadata:
  name: prod-vm-001
spec:
  type: client_vm
status:
  radibaseId: "34643"
`
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	// Same value should be a no-op success.
	if err := InjectRadibaseID(path, "34643"); err != nil {
		t.Fatalf("idempotent set failed: %v", err)
	}
}

func TestInjectRadibaseID_RejectsEmptyID(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vm.yaml")
	if err := os.WriteFile(path, []byte("kind: x\nspec:\n  type: y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := InjectRadibaseID(path, ""); err == nil {
		t.Fatal("expected error for empty id")
	}
}
