package convert

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildEmpresasSQL(t *testing.T) {
	sql := BuildEmpresasSQL("/tmp/*.CSV", "/tmp/out.parquet", "2024-10")
	mustContain := []string{"read_csv", "delim=';'", "ISO-8859-1", "COMPRESSION ZSTD", "PARQUET", "replace(capital_social", "2024-10", "ZSTD", "columns="}
	for _, s := range mustContain {
		if !strings.Contains(sql, s) {
			t.Errorf("SQL deve conter %q\nsql=%s", s, sql)
		}
	}
	if strings.Contains(sql, "auto_detect=true") {
		t.Error("não deve usar auto_detect=true")
	}
}

func TestBuildEstabelecimentosSQL(t *testing.T) {
	sql := BuildEstabelecimentosSQL("/tmp/Estab*.CSV", "/tmp/out", "2024-10")
	mustContain := []string{"PARTITION_BY (uf)", "cnpj_completo", "00000000", "replace(cep", "ZSTD", "strptime"}
	for _, s := range mustContain {
		if !strings.Contains(sql, s) {
			t.Errorf("SQL deve conter %q\nsql=%s", s, sql)
		}
	}
}

func TestConvert_MockDuckDB(t *testing.T) {
	t.Setenv("DUCKDB_BIN", "echo")
	dir := t.TempDir()
	ref := "2024-10"
	rawDir := filepath.Join(dir, "raw", "ref="+ref)
	_ = os.MkdirAll(rawDir, 0o755)
	// cria CSV fake ISO-8859-1 simples
	csv := "12345678;Empresa Teste;123;123;1000,50;1;\n"
	_ = os.WriteFile(filepath.Join(rawDir, "Empresas0.csv"), []byte(csv), 0o644)

	if err := Convert(context.Background(), dir, ref); err != nil {
		t.Fatalf("Convert mock: %v", err)
	}
	silverDir := filepath.Join(dir, "silver", "ref="+ref)
	if _, err := os.Stat(filepath.Join(silverDir, "_stats.json")); err != nil {
		t.Fatalf("_stats.json ausente: %v", err)
	}
	parquet := filepath.Join(silverDir, "empresas.parquet")
	b, err := os.ReadFile(parquet)
	if err != nil {
		t.Fatalf("parquet ausente: %v", err)
	}
	if len(b) < 4 || string(b[:4]) != "PAR1" {
		t.Fatalf("parquet header inválido: %q", b[:4])
	}
	// idempotente: segunda chamada skip
	if err := Convert(context.Background(), dir, ref); err != nil {
		t.Fatalf("second Convert: %v", err)
	}
}
