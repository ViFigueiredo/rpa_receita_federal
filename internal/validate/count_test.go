package validate

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDefaultCountValidation(t *testing.T) {
	if _, err := exec.LookPath("duckdb"); err != nil {
		t.Skip("duckdb binary not found in PATH, skipping integration test")
	}

	tmp := t.TempDir()
	silverDir := filepath.Join(tmp, "silver", "ref=2026-01")
	if err := os.MkdirAll(silverDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Helper to run duckdb copy to parquet
	runSQL := func(sql string) {
		cmd := exec.Command("duckdb", "-c", sql)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("duckdb sql failed: %v\noutput: %s", err, string(out))
		}
	}

	// 1. empresas.parquet exists (3 rows, distinct cnpjs) but NO estabelecimentos folder -> defaultCount should return error
	empParquet := filepath.Join(silverDir, "empresas.parquet")
	runSQL("COPY (SELECT '12345678000101' AS cnpj_basico UNION ALL SELECT '22345678000102' UNION ALL SELECT '32345678000103') TO '" + empParquet + "' (FORMAT PARQUET);")

	_, err := defaultCount(silverDir)
	if err == nil {
		t.Error("expected error when estabelecimentos is missing, got nil")
	}

	// 2. empresas.parquet + estabelecimentos folder with empty/corrupt parquet file -> error
	estUFDir := filepath.Join(silverDir, "estabelecimentos", "uf=SP")
	if err := os.MkdirAll(estUFDir, 0755); err != nil {
		t.Fatal(err)
	}
	corruptParquet := filepath.Join(estUFDir, "data_0.parquet")
	if err := os.WriteFile(corruptParquet, []byte("corrupt-bytes"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err = defaultCount(silverDir)
	if err == nil {
		t.Error("expected error when estabelecimentos parquet is corrupt/empty, got nil")
	}

	// 3. Valid estabelecimentos parquets (uf=SP with 2 rows, uf=RJ with 1 row) -> success, counts correct
	if err := os.RemoveAll(filepath.Join(silverDir, "estabelecimentos")); err != nil {
		t.Fatal(err)
	}
	spDir := filepath.Join(silverDir, "estabelecimentos", "uf=SP")
	rjDir := filepath.Join(silverDir, "estabelecimentos", "uf=RJ")
	if err := os.MkdirAll(spDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(rjDir, 0755); err != nil {
		t.Fatal(err)
	}

	runSQL("COPY (SELECT '12345678000101' AS cnpj_basico UNION ALL SELECT '12345678000102') TO '" + filepath.Join(spDir, "data_0.parquet") + "' (FORMAT PARQUET);")
	runSQL("COPY (SELECT '22345678000101' AS cnpj_basico) TO '" + filepath.Join(rjDir, "data_0.parquet") + "' (FORMAT PARQUET);")

	counts, err := defaultCount(silverDir)
	if err != nil {
		t.Fatalf("expected successful defaultCount, got error: %v", err)
	}

	if counts["empresas"] != 3 {
		t.Errorf("expected 3 empresas, got %d", counts["empresas"])
	}
	if counts["empresas_distinct"] != 3 {
		t.Errorf("expected 3 empresas_distinct, got %d", counts["empresas_distinct"])
	}
	if counts["estabelecimentos"] != 3 {
		t.Errorf("expected 3 estabelecimentos, got %d", counts["estabelecimentos"])
	}
}
