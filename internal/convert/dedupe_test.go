package convert

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestConvertEmpresasDeduplication(t *testing.T) {
	if _, err := exec.LookPath("duckdb"); err != nil {
		t.Skip("duckdb binary not found in PATH, skipping integration test")
	}

	t.Setenv("DUCKDB_BIN", "")

	// Case 1: Duplicated cnpj_basico with one valid row and one trash row
	t.Run("WithDuplicates", func(t *testing.T) {
		dataDir := t.TempDir()
		ref := "2099-02"
		rawDir := filepath.Join(dataDir, "raw", "ref="+ref)
		if err := os.MkdirAll(rawDir, 0755); err != nil {
			t.Fatal(err)
		}

		// Empresas content with duplicates for 11111111
		empContent := `"11111111";"EMPRESA VALIDA LTDA";"2062";"49";"1000,00";"01";""` + "\n" +
			`"11111111";"";"0";"0";"0,00";"";""` + "\n" +
			`"22222222";"OUTRA SA";"2054";"10";"5000,00";"05";""` + "\n"

		empZipPath := filepath.Join(rawDir, "Empresas0.zip")
		if err := createZipWithFileDedupe(empZipPath, "K3241.K03200Y0.D99999.EMPRECSV", []byte(empContent)); err != nil {
			t.Fatal(err)
		}

		// Estabelecimentos (needed so conversion/validation succeeds)
		cols1 := []string{
			"11111111", "0001", "99", "1", "FANTASIA", "2", "20260101", "0", "", "105",
			"20260101", "6201501", "", "RUA", "São Paulo", "123", "", "CENTRO", "01001000", "SP",
			"7107", "11", "99999999", "", "", "", "", "email@test.com", "", "",
		}
		var estBuilder bytes.Buffer
		for i, c := range cols1 {
			if i > 0 {
				estBuilder.WriteByte(';')
			}
			estBuilder.WriteString(c)
		}
		estBuilder.WriteString("\n")

		estZipPath := filepath.Join(rawDir, "Estabelecimentos0.zip")
		if err := createZipWithFileDedupe(estZipPath, "K3241.K03200Y0.D99999.ESTABELE", estBuilder.Bytes()); err != nil {
			t.Fatal(err)
		}

		ctx := context.Background()
		err := Convert(ctx, dataDir, ref)
		if err != nil {
			t.Fatalf("Convert failed: %v", err)
		}

		silverDir := filepath.Join(dataDir, "silver", "ref="+ref)

		// 1. Check empresas.parquet has 2 rows (distinct cnpj_basico) and correct razao_social for 11111111
		empQuery := "SELECT cnpj_basico, razao_social FROM read_parquet('" + silverDir + "/empresas.parquet') ORDER BY cnpj_basico;"
		cmdEmp := exec.Command("duckdb", "-json", "-bail", "-c", empQuery)
		outEmp, err := cmdEmp.CombinedOutput()
		if err != nil {
			t.Fatalf("duckdb empresas query failed: %v\noutput: %s", err, string(outEmp))
		}

		var empRows []map[string]interface{}
		if err := json.Unmarshal(outEmp, &empRows); err != nil {
			t.Fatalf("failed to parse empresas json: %v\noutput: %s", err, string(outEmp))
		}

		if len(empRows) != 2 {
			t.Errorf("expected 2 empresas rows, got %d (%v)", len(empRows), empRows)
		}
		if len(empRows) > 0 && empRows[0]["razao_social"] != "EMPRESA VALIDA LTDA" {
			t.Errorf("expected 'EMPRESA VALIDA LTDA', got %q", empRows[0]["razao_social"])
		}

		// 2. Check _descartados/empresas.parquet has 1 row with cnpj_basico 11111111
		discPath := filepath.Join(silverDir, "_descartados", "empresas.parquet")
		if _, err := os.Stat(discPath); os.IsNotExist(err) {
			t.Fatalf("expected _descartados/empresas.parquet to exist at %s", discPath)
		}

		discQuery := "SELECT cnpj_basico, razao_social FROM read_parquet('" + discPath + "');"
		cmdDisc := exec.Command("duckdb", "-json", "-bail", "-c", discQuery)
		outDisc, err := cmdDisc.CombinedOutput()
		if err != nil {
			t.Fatalf("duckdb descartados query failed: %v\noutput: %s", err, string(outDisc))
		}

		var discRows []map[string]interface{}
		if err := json.Unmarshal(outDisc, &discRows); err != nil {
			t.Fatalf("failed to parse descartados json: %v\noutput: %s", err, string(outDisc))
		}

		if len(discRows) != 1 {
			t.Errorf("expected 1 discarded row, got %d", len(discRows))
		}
		if len(discRows) > 0 && discRows[0]["cnpj_basico"] != "11111111" {
			t.Errorf("expected discarded cnpj_basico '11111111', got %q", discRows[0]["cnpj_basico"])
		}

		// 3. Check _stats.json has empresas_descartadas == 1
		statsPath := filepath.Join(silverDir, "_stats.json")
		statsBytes, err := os.ReadFile(statsPath)
		if err != nil {
			t.Fatalf("failed to read _stats.json: %v", err)
		}

		var stats map[string]interface{}
		if err := json.Unmarshal(statsBytes, &stats); err != nil {
			t.Fatalf("failed to parse _stats.json: %v", err)
		}

		val, ok := stats["empresas_descartadas"]
		if !ok {
			t.Fatalf("_stats.json missing key 'empresas_descartadas', got: %v", stats)
		}
		if floatVal, ok := val.(float64); !ok || floatVal != 1 {
			t.Errorf("expected empresas_descartadas to be 1, got %v", val)
		}
	})

	// Case 2: No duplicates -> empresas_descartadas == 0 and _descartados/empresas.parquet exists with 0 rows
	t.Run("NoDuplicates", func(t *testing.T) {
		dataDir := t.TempDir()
		ref := "2099-03"
		rawDir := filepath.Join(dataDir, "raw", "ref="+ref)
		if err := os.MkdirAll(rawDir, 0755); err != nil {
			t.Fatal(err)
		}

		empContent := `"11111111";"EMPRESA 1";"2062";"49";"1000,00";"01";""` + "\n" +
			`"22222222";"EMPRESA 2";"2054";"10";"5000,00";"05";""` + "\n"

		empZipPath := filepath.Join(rawDir, "Empresas0.zip")
		if err := createZipWithFileDedupe(empZipPath, "K3241.K03200Y0.D99999.EMPRECSV", []byte(empContent)); err != nil {
			t.Fatal(err)
		}

		cols1 := []string{
			"11111111", "0001", "99", "1", "FANTASIA", "2", "20260101", "0", "", "105",
			"20260101", "6201501", "", "RUA", "São Paulo", "123", "", "CENTRO", "01001000", "SP",
			"7107", "11", "99999999", "", "", "", "", "email@test.com", "", "",
		}
		var estBuilder bytes.Buffer
		for i, c := range cols1 {
			if i > 0 {
				estBuilder.WriteByte(';')
			}
			estBuilder.WriteString(c)
		}
		estBuilder.WriteString("\n")

		estZipPath := filepath.Join(rawDir, "Estabelecimentos0.zip")
		if err := createZipWithFileDedupe(estZipPath, "K3241.K03200Y0.D99999.ESTABELE", estBuilder.Bytes()); err != nil {
			t.Fatal(err)
		}

		ctx := context.Background()
		err := Convert(ctx, dataDir, ref)
		if err != nil {
			t.Fatalf("Convert failed: %v", err)
		}

		silverDir := filepath.Join(dataDir, "silver", "ref="+ref)

		discPath := filepath.Join(silverDir, "_descartados", "empresas.parquet")
		if _, err := os.Stat(discPath); os.IsNotExist(err) {
			t.Fatalf("expected _descartados/empresas.parquet to exist even when 0 discarded rows, got not exist")
		}

		discQuery := "SELECT count(*) AS cnt FROM read_parquet('" + discPath + "');"
		cmdDisc := exec.Command("duckdb", "-json", "-bail", "-c", discQuery)
		outDisc, err := cmdDisc.CombinedOutput()
		if err != nil {
			t.Fatalf("duckdb descartados count failed: %v\noutput: %s", err, string(outDisc))
		}

		var discCount []map[string]interface{}
		if err := json.Unmarshal(outDisc, &discCount); err != nil {
			t.Fatalf("failed to parse descartados count json: %v", err)
		}
		if len(discCount) > 0 {
			if cnt, ok := discCount[0]["cnt"].(float64); !ok || cnt != 0 {
				t.Errorf("expected 0 discarded rows, got %v", discCount[0]["cnt"])
			}
		}

		statsPath := filepath.Join(silverDir, "_stats.json")
		statsBytes, err := os.ReadFile(statsPath)
		if err != nil {
			t.Fatalf("failed to read _stats.json: %v", err)
		}

		var stats map[string]interface{}
		if err := json.Unmarshal(statsBytes, &stats); err != nil {
			t.Fatalf("failed to parse _stats.json: %v", err)
		}

		val, ok := stats["empresas_descartadas"]
		if !ok {
			t.Fatalf("_stats.json missing key 'empresas_descartadas', got: %v", stats)
		}
		if floatVal, ok := val.(float64); !ok || floatVal != 0 {
			t.Errorf("expected empresas_descartadas to be 0, got %v", val)
		}
	})
}

func createZipWithFileDedupe(zipPath, filename string, content []byte) error {
	f, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	defer zw.Close()

	w, err := zw.Create(filename)
	if err != nil {
		return err
	}
	_, err = w.Write(content)
	return err
}
