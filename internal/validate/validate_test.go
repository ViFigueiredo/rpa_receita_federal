package validate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidate_ThresholdPass(t *testing.T) {
	dir := t.TempDir()
	for _, ref := range []string{"2024-09", "2024-10"} {
		_ = os.MkdirAll(filepath.Join(dir, "silver", "ref="+ref), 0o755)
	}
	// prev 1000 empresas, curr 1020 (+2% dentro de 3%)
	CountFunc = func(d string) (map[string]int64, error) {
		if d == filepath.Join(dir, "silver", "ref=2024-09") {
			return map[string]int64{"empresas": 1000, "empresas_distinct": 1000}, nil
		}
		return map[string]int64{"empresas": 1020, "empresas_distinct": 1020}, nil
	}
	rep, err := Validate(dir, "2024-10", "2024-09")
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !rep.OK {
		t.Fatalf("esperava OK, checks=%v", rep.Checks)
	}
}

func TestValidate_ThresholdFail(t *testing.T) {
	dir := t.TempDir()
	for _, ref := range []string{"2024-09", "2024-10"} {
		_ = os.MkdirAll(filepath.Join(dir, "silver", "ref="+ref), 0o755)
	}
	CountFunc = func(d string) (map[string]int64, error) {
		if d == filepath.Join(dir, "silver", "ref=2024-09") {
			return map[string]int64{"empresas": 1000, "empresas_distinct": 1000}, nil
		}
		return map[string]int64{"empresas": 1100, "empresas_distinct": 1100}, nil // +10% excede 3%
	}
	rep, err := Validate(dir, "2024-10", "2024-09")
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if rep.OK {
		t.Fatal("esperava falha de threshold")
	}
	if CanPromote(rep, false) {
		t.Fatal("não deveria promover sem force")
	}
	if !CanPromote(rep, true) {
		t.Fatal("deveria promover com force")
	}
}

func TestValidate_UnicidadeFail(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "silver", "ref=2024-10"), 0o755)
	CountFunc = func(d string) (map[string]int64, error) {
		return map[string]int64{"empresas": 100, "empresas_distinct": 90}, nil
	}
	rep, err := Validate(dir, "2024-10", "")
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if rep.OK {
		t.Fatal("esperava falha de unicidade")
	}
}
