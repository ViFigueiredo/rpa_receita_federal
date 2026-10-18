package diff

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildEventSQL(t *testing.T) {
	sql := BuildEventSQL("/a/prev.parquet", "/b/curr.parquet", "/b/_eventos.parquet")
	for _, s := range []string{"read_parquet", "FULL JOIN", "tipo_evento", "ZSTD", "prev.parquet", "curr.parquet"} {
		if !strings.Contains(sql, s) {
			t.Errorf("SQL deve conter %q\n%s", s, sql)
		}
	}
}

func TestDiff_Mock(t *testing.T) {
	t.Setenv("DUCKDB_BIN", "echo")
	dir := t.TempDir()
	prev := filepath.Join(dir, "silver", "ref=2024-09")
	curr := filepath.Join(dir, "silver", "ref=2024-10")
	_ = os.MkdirAll(prev, 0o755)
	_ = os.MkdirAll(curr, 0o755)
	_ = os.WriteFile(filepath.Join(prev, "empresas.parquet"), []byte("PAR1fakePAR1"), 0o644)
	_ = os.WriteFile(filepath.Join(curr, "empresas.parquet"), []byte("PAR1fakePAR1"), 0o644)

	if err := Diff(prev, curr); err != nil {
		t.Fatalf("Diff mock: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(curr, "_eventos_mudanca.parquet"))
	if err != nil {
		t.Fatalf("eventos ausente: %v", err)
	}
	if string(b[:4]) != "PAR1" {
		t.Fatalf("header inválido: %q", b[:4])
	}
}
