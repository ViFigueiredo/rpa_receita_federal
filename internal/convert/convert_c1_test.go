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

func TestConvertC1AndStats(t *testing.T) {
	if _, err := exec.LookPath("duckdb"); err != nil {
		t.Skip("duckdb binary not found in PATH, skipping integration test")
	}

	t.Setenv("DUCKDB_BIN", "")

	dataDir := t.TempDir()
	ref := "2099-01"
	rawDir := filepath.Join(dataDir, "raw", "ref="+ref)
	if err := os.MkdirAll(rawDir, 0755); err != nil {
		t.Fatal(err)
	}

	var estBuf bytes.Buffer
	// Line 1: 30 columns separated by 29 semicolons.
	// Columns:
	// 1: 12345678 (cnpj_basico)
	// 2: 0001 (cnpj_ordem)
	// 3: 99 (cnpj_dv)
	// 4: 1 (identificador_matriz_filial)
	// 5: FANTASIA (nome_fantasia)
	// 6: 2 (situacao_cadastral)
	// 7: 20260101 (data_situacao_cadastral)
	// 8: 0 (motivo_situacao_cadastral)
	// 9:  (nome_cidade_exterior)
	// 10: 105 (pais)
	// 11: 20260101 (data_inicio_atividade)
	// 12: 6201501 (cnae_fiscal_principal)
	// 13:  (cnae_fiscal_secundaria)
	// 14: RUA (tipo_logradouro)
	// 15: São Paulo (logradouro, with 0xe3 'ã')
	// 16: 123 (numero)
	// 17:  (complemento)
	// 18: CENTRO (bairro)
	// 19: 01001000 (cep)
	// 20: SP (uf)
	// 21: 7107 (municipio)
	// 22: 11 (ddd1)
	// 23: 99999999 (telefone1)
	// 24:  (ddd2)
	// 25:  (telefone2)
	// 26:  (ddd_fax)
	// 27:  (fax)
	// 28: email@test.com (correio_eletronico, preceded by 0x8F C1 byte)
	// 29:  (situacao_especial)
	// 30:  (data_situacao_especial)

	cols1 := []string{
		"12345678", "0001", "99", "1", "FANTASIA", "2", "20260101", "0", "", "105",
		"20260101", "6201501", "", "RUA", "PLACEHOLDER_LOGRADOURO", "123", "", "CENTRO", "01001000", "SP",
		"7107", "11", "99999999", "", "", "", "", "PLACEHOLDER_EMAIL", "", "",
	}
	if len(cols1) != 30 {
		t.Fatalf("expected 30 columns for cols1, got %d", len(cols1))
	}

	var line1Builder bytes.Buffer
	for i, c := range cols1 {
		if i > 0 {
			line1Builder.WriteByte(';')
		}
		if c == "PLACEHOLDER_LOGRADOURO" {
			line1Builder.WriteString("S")
			line1Builder.WriteByte(0xe3)
			line1Builder.WriteString("o Paulo")
		} else if c == "PLACEHOLDER_EMAIL" {
			line1Builder.WriteByte(0x8f)
			line1Builder.WriteString("email@test.com")
		} else {
			line1Builder.WriteString(c)
		}
	}
	line1Builder.WriteString("\n")

	if n := bytes.Count(line1Builder.Bytes(), []byte(";")); n != 29 {
		t.Fatalf("line1 must have exactly 29 semicolons, got %d", n)
	}
	estBuf.Write(line1Builder.Bytes())

	line2 := "12345678;0002;99;2;FANTASIA2;2;20260101;0;;105;20260101;6201501;;RUA;Rio de Janeiro;456;;COPACABANA;22020001;RJ;6001;21;88888888;;;;;normal@test.com;;\n"
	if n := bytes.Count([]byte(line2), []byte(";")); n != 29 {
		t.Fatalf("line2 must have exactly 29 semicolons, got %d", n)
	}
	estBuf.WriteString(line2)

	estZipPath := filepath.Join(rawDir, "Estabelecimentos0.zip")
	if err := createZipWithFile(estZipPath, "K3241.K03200Y0.D99999.ESTABELE", estBuf.Bytes()); err != nil {
		t.Fatal(err)
	}

	empContent := "12345678;Empresa Teste SA;1234;50;1000,00;01;\n" +
		"87654321;Empresa Teste 2 LTDA;1235;50;2000,00;01;\n"

	empZipPath := filepath.Join(rawDir, "Empresas0.zip")
	if err := createZipWithFile(empZipPath, "K3241.K03200Y0.D99999.EMPRECSV", []byte(empContent)); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	err := Convert(ctx, dataDir, ref)
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}

	silverDir := filepath.Join(dataDir, "silver", "ref="+ref)

	// (a) duckdb query to count rows across partitioned parquet files
	countQuery := "SELECT count(*) AS cnt FROM read_parquet('" + silverDir + "/estabelecimentos/**/*.parquet', hive_partitioning=true);"
	cmd := exec.Command("duckdb", "-json", "-c", countQuery)
	outBytes, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("duckdb count query failed: %v\noutput: %s", err, string(outBytes))
	}

	var countResult []map[string]interface{}
	if err := json.Unmarshal(outBytes, &countResult); err != nil {
		t.Fatalf("failed to parse duckdb count json: %v\noutput: %s", err, string(outBytes))
	}
	if len(countResult) == 0 {
		t.Fatal("empty count result from duckdb")
	}
	cntVal := countResult[0]["cnt"]
	if floatVal, ok := cntVal.(float64); !ok || floatVal != 2 {
		t.Errorf("expected count 2, got %v", cntVal)
	}

	// (b) query confirming logradouro with 'São' and correio_eletronico are correct using -json
	selQuery := "SELECT logradouro, correio_eletronico FROM read_parquet('" + silverDir + "/estabelecimentos/**/*.parquet', hive_partitioning=true) WHERE uf = 'SP';"
	cmdSel := exec.Command("duckdb", "-json", "-c", selQuery)
	selBytes, err := cmdSel.CombinedOutput()
	if err != nil {
		t.Fatalf("duckdb select query failed: %v\noutput: %s", err, string(selBytes))
	}

	var selResult []map[string]interface{}
	if err := json.Unmarshal(selBytes, &selResult); err != nil {
		t.Fatalf("failed to parse duckdb select json: %v\noutput: %s", err, string(selBytes))
	}
	if len(selResult) == 0 {
		t.Fatal("no records found for SP")
	}

	logradouro := selResult[0]["logradouro"]
	if logradouro != "São Paulo" {
		t.Errorf("expected 'São Paulo', got %q", logradouro)
	}

	email := selResult[0]["correio_eletronico"]
	if email != "email@test.com" {
		t.Errorf("expected 'email@test.com' (with 0x8F stripped), got %q", email)
	}

	// (c) parse _stats.json with encoding/json and assert c1_removidos == 1
	statsPath := filepath.Join(silverDir, "_stats.json")
	statsBytes, err := os.ReadFile(statsPath)
	if err != nil {
		t.Fatalf("failed to read _stats.json: %v", err)
	}

	var stats map[string]interface{}
	if err := json.Unmarshal(statsBytes, &stats); err != nil {
		t.Fatalf("failed to parse _stats.json as JSON: %v\ncontent: %s", err, string(statsBytes))
	}

	val, ok := stats["c1_removidos"]
	if !ok {
		t.Fatalf("_stats.json missing key 'c1_removidos', got: %v", stats)
	}

	removidosFloat, ok := val.(float64)
	if !ok || removidosFloat != 1 {
		t.Errorf("expected c1_removidos to be 1, got %v (type %T)", val, val)
	}
}

func createZipWithFile(zipPath, filename string, content []byte) error {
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
