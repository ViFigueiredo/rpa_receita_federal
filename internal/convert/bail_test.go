package convert

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunDuckDBBail(t *testing.T) {
	tmp := t.TempDir()
	scriptPath := filepath.Join(tmp, "duckdb-mock.sh")

	// Mock script that writes all arguments to args.txt
	scriptContent := `#!/usr/bin/env bash
echo "$@" > "` + filepath.Join(tmp, "args.txt") + `"
exit 0
`
	if err := os.WriteFile(scriptPath, []byte(scriptContent), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DUCKDB_BIN", scriptPath)

	ctx := context.Background()
	err := runDuckDB(ctx, "SELECT 1;")
	if err != nil {
		t.Fatalf("unexpected error from mock duckdb: %v", err)
	}

	argsBytes, err := os.ReadFile(filepath.Join(tmp, "args.txt"))
	if err != nil {
		t.Fatalf("failed to read mock args.txt: %v", err)
	}

	argsStr := string(argsBytes)
	t.Logf("Mock duckdb received args: %s", argsStr)

	// Verify -bail appears before -c
	bailIdx := strings.Index(argsStr, "-bail")
	cIdx := strings.Index(argsStr, "-c")

	if bailIdx == -1 {
		t.Errorf("expected '-bail' in mock duckdb arguments, got: %s", argsStr)
	}
	if cIdx == -1 {
		t.Errorf("expected '-c' in mock duckdb arguments, got: %s", argsStr)
	}
	if bailIdx != -1 && cIdx != -1 && bailIdx >= cIdx {
		t.Errorf("expected '-bail' to appear before '-c', got args: %s", argsStr)
	}
}

func TestRunDuckDBIntegrationFailure(t *testing.T) {
	if _, err := exec.LookPath("duckdb"); err != nil {
		t.Skip("duckdb binary not found in PATH, skipping integration test")
	}

	t.Setenv("DUCKDB_BIN", "")
	ctx := context.Background()
	// This query should fail because /inexistente.csv does not exist
	err := runDuckDB(ctx, "SELECT * FROM read_csv('/inexistente_csv_file_123456789.csv');")
	if err == nil {
		t.Error("expected error when running invalid SQL query against duckdb, got nil")
	}
}
