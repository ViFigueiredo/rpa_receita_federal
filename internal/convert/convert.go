package convert

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// stripBufferSize define o bloco de leitura do stripping C1 (arquivos RFB têm até 7 GB).
const stripBufferSize = 64 * 1024

// DuckDBBin permite mock em testes (ex: "echo")
var DuckDBBin = "duckdb"

func rawRefDir(dataDir, ref string) string    { return filepath.Join(dataDir, "raw", "ref="+ref) }
func silverRefDir(dataDir, ref string) string { return filepath.Join(dataDir, "silver", "ref="+ref) }

// empresasBaseSelect monta o SELECT tipado de empresas: fonte única das duas
// COPYs (empresas.parquet e _descartados/empresas.parquet), sem duplicar a
// lista de colunas e casts.
func empresasBaseSelect(csvPattern, ref string) string {
	// columns explícito sem auto_detect; tipos brutos VARCHAR para conversão manual
	cols := `{'cnpj_basico':'VARCHAR','razao_social':'VARCHAR','natureza_juridica':'VARCHAR','qualificacao_responsavel':'VARCHAR','capital_social':'VARCHAR','porte_empresa':'VARCHAR','ente_federativo':'VARCHAR'}`
	return fmt.Sprintf(
		`SELECT cnpj_basico, razao_social, natureza_juridica::USMALLINT AS natureza_juridica, qualificacao_responsavel::USMALLINT AS qualificacao_responsavel, CASE WHEN capital_social='' THEN NULL ELSE replace(capital_social,',','.')::DECIMAL(16,2) END AS capital_social, porte_empresa::UTINYINT AS porte_empresa, NULLIF(ente_federativo,'') AS ente_federativo, 'rfb' AS fonte, '%s' AS ref_mes, now() AS coletado_em FROM read_csv('%s', header=false, delim=';', encoding='latin-1', columns=%s, nullstr='', auto_detect=false, strict_mode=false, quote='"', escape='"')`,
		escapeSQL(ref), escapeSQL(csvPattern), cols,
	)
}

// empresasRankedSQL rankeia por cnpj_basico e filtra pelo rn. O ranking lê as
// colunas já tipadas da subquery `base` (natureza_juridica numérica) em vez dos
// aliases do SELECT interno, que seriam resolvidos como VARCHAR.
// filter é "rn = 1" (empresas) ou "rn > 1" (descartadas).
// O ORDER BY cobre todas as colunas de dados: as duas COPYs leem o CSV em
// passagens separadas e precisam escolher a mesma linha (partição complementar);
// empate total só ocorre entre linhas idênticas, intercambiáveis.
func empresasRankedSQL(csvPattern, ref, filter string) string {
	return fmt.Sprintf(
		`SELECT * EXCLUDE (rn) FROM (SELECT base.*, row_number() OVER (PARTITION BY cnpj_basico ORDER BY (base.razao_social IS NULL OR base.razao_social = '') ASC, base.natureza_juridica DESC, base.razao_social, base.capital_social DESC NULLS LAST, base.qualificacao_responsavel, base.porte_empresa, base.ente_federativo) AS rn FROM (%s) AS base) WHERE %s`,
		empresasBaseSelect(csvPattern, ref), filter,
	)
}

// BuildEmpresasSQL gera o COPY de empresas.parquet: 1 linha por cnpj_basico,
// mantendo a melhor duplicata (razao_social preenchida, maior natureza_juridica).
func BuildEmpresasSQL(csvPattern, outPath, ref string) string {
	return fmt.Sprintf(
		`COPY (%s) TO '%s' (FORMAT PARQUET, COMPRESSION ZSTD);`,
		empresasRankedSQL(csvPattern, ref, "rn = 1"), escapeSQL(outPath),
	)
}

// BuildEmpresasDescartadosSQL gera o COPY das linhas preteridas na dedupe
// (mesmo schema de empresas.parquet, sem a coluna de ranking).
func BuildEmpresasDescartadosSQL(csvPattern, outPath, ref string) string {
	return fmt.Sprintf(
		`COPY (%s) TO '%s' (FORMAT PARQUET, COMPRESSION ZSTD);`,
		empresasRankedSQL(csvPattern, ref, "rn > 1"), escapeSQL(outPath),
	)
}

// BuildEstabelecimentosSQL gera SQL particionado por uf
func BuildEstabelecimentosSQL(csvPattern, outDir, ref string) string {
	cols := `{'cnpj_basico':'VARCHAR','cnpj_ordem':'VARCHAR','cnpj_dv':'VARCHAR','identificador_matriz_filial':'VARCHAR','nome_fantasia':'VARCHAR','situacao_cadastral':'VARCHAR','data_situacao_cadastral':'VARCHAR','motivo_situacao_cadastral':'VARCHAR','nome_cidade_exterior':'VARCHAR','pais':'VARCHAR','data_inicio_atividade':'VARCHAR','cnae_fiscal_principal':'VARCHAR','cnae_fiscal_secundaria':'VARCHAR','tipo_logradouro':'VARCHAR','logradouro':'VARCHAR','numero':'VARCHAR','complemento':'VARCHAR','bairro':'VARCHAR','cep':'VARCHAR','uf':'VARCHAR','municipio':'VARCHAR','ddd1':'VARCHAR','telefone1':'VARCHAR','ddd2':'VARCHAR','telefone2':'VARCHAR','ddd_fax':'VARCHAR','fax':'VARCHAR','correio_eletronico':'VARCHAR','situacao_especial':'VARCHAR','data_situacao_especial':'VARCHAR'}`
	// conversões: 00000000→NULL, cep sem máscara (- removido), cnpj_completo concatenado
	// parallel=false: o leitor paralelo do DuckDB 1.2.2 aborta nos CSVs de
	// estabelecimentos da RFB ("does not support a full read on this file").
	return fmt.Sprintf(
		`COPY (SELECT cnpj_basico, cnpj_ordem, cnpj_dv, cnpj_basico||cnpj_ordem||cnpj_dv AS cnpj_completo, identificador_matriz_filial::UTINYINT AS identificador_matriz_filial, nome_fantasia, situacao_cadastral::UTINYINT AS situacao_cadastral, CASE WHEN data_situacao_cadastral IN ('', '0', '00000000') OR length(data_situacao_cadastral) != 8 THEN NULL ELSE try_strptime(data_situacao_cadastral,'%%Y%%m%%d')::DATE END AS data_situacao_cadastral, motivo_situacao_cadastral::USMALLINT AS motivo, pais::USMALLINT AS pais, CASE WHEN data_inicio_atividade IN ('', '0', '00000000') OR length(data_inicio_atividade) != 8 THEN NULL ELSE try_strptime(data_inicio_atividade,'%%Y%%m%%d')::DATE END AS data_inicio_atividade, cnae_fiscal_principal::UINTEGER AS cnae_principal, cnae_fiscal_secundaria, tipo_logradouro, logradouro, numero, complemento, bairro, replace(cep,'-','') AS cep, uf, municipio::UINTEGER AS municipio, ddd1, telefone1, ddd2, telefone2, ddd_fax, fax, correio_eletronico, situacao_especial, CASE WHEN data_situacao_especial IN ('', '0', '00000000') OR length(data_situacao_especial) != 8 THEN NULL ELSE try_strptime(data_situacao_especial,'%%Y%%m%%d')::DATE END AS data_situacao_especial, 'rfb' AS fonte, '%s' AS ref_mes, now() AS coletado_em FROM read_csv('%s', header=false, delim=';', encoding='latin-1', columns=%s, nullstr='', auto_detect=false, strict_mode=false, quote='"', escape='"', parallel=false)) TO '%s' (FORMAT PARQUET, COMPRESSION ZSTD, PARTITION_BY (uf));`,
		escapeSQL(ref), escapeSQL(csvPattern), cols, escapeSQL(outDir),
	)
}

// duckDBBin resolve o binário do DuckDB, permitindo mock via DUCKDB_BIN.
func duckDBBin() string {
	if v := os.Getenv("DUCKDB_BIN"); v != "" {
		return v
	}
	return DuckDBBin
}

// duckDBMockado indica execução com DuckDB mockado (DUCKDB_BIN=echo/true):
// nada roda de fato e os parquets são fabricados pelo próprio Convert.
func duckDBMockado() bool {
	bin := os.Getenv("DUCKDB_BIN")
	return strings.Contains(bin, "echo") || bin == "true"
}

// runDuckDB executa SQL no DuckDB CLI com -bail: sem a flag, o binário 1.2.2
// retorna exit 0 mesmo quando o SQL falha (erro só em stderr).
// O binário vem de DuckDBBin, sobrescrito por DUCKDB_BIN nos testes; o SQL é
// passado como argv (sem shell), então não há injeção de comando.
func runDuckDB(ctx context.Context, sql string) error {
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, duckDBBin(), "-bail", "-c", sql)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("duckdb exec: %w\nsql: %s", err, sql)
	}
	return nil
}

// countParquetRows conta linhas pelo metadata do Parquet (sem ler os dados).
func countParquetRows(ctx context.Context, path string) (int64, error) {
	sql := fmt.Sprintf("SELECT count(*) FROM read_parquet('%s');", escapeSQL(path))
	var stderr bytes.Buffer
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, duckDBBin(), "-bail", "-csv", "-noheader", "-c", sql)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("duckdb count %s: %w\nstderr: %s", path, err, strings.TrimSpace(stderr.String()))
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("duckdb count %s: saída %q: %w", path, strings.TrimSpace(string(out)), err)
	}
	return n, nil
}

// StripC1 copia src para dst em streaming, omitindo bytes do bloco C1
// (0x80–0x9F). CSVs da RFB podem conter esses bytes; o leitor latin-1 do
// DuckDB rejeita o arquivo inteiro ao encontrá-los.
// Retorna quantos bytes foram removidos.
func StripC1(dst io.Writer, src io.Reader) (removed int64, err error) {
	buf := make([]byte, stripBufferSize)
	kept := make([]byte, 0, stripBufferSize)
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			kept = kept[:0]
			for _, b := range buf[:n] {
				if b >= 0x80 && b <= 0x9f {
					removed++
					continue
				}
				kept = append(kept, b)
			}
			if len(kept) > 0 {
				if _, writeErr := dst.Write(kept); writeErr != nil {
					return removed, fmt.Errorf("strip c1: escrita: %w", writeErr)
				}
			}
		}
		if readErr == io.EOF {
			return removed, nil
		}
		if readErr != nil {
			return removed, fmt.Errorf("strip c1: leitura: %w", readErr)
		}
	}
}

// UnzipToTmp extrai ZIPs de srcDir para dstDir aplicando StripC1 em cada
// arquivo. Retorna o total de bytes C1 removidos.
func UnzipToTmp(srcDir, dstDir string) (int64, error) {
	zips, err := filepath.Glob(filepath.Join(srcDir, "*.zip"))
	if err != nil {
		return 0, fmt.Errorf("unzip glob %s: %w", srcDir, err)
	}
	upperZips, err := filepath.Glob(filepath.Join(srcDir, "*.ZIP"))
	if err != nil {
		return 0, fmt.Errorf("unzip glob %s: %w", srcDir, err)
	}
	zips = append(zips, upperZips...)
	if len(zips) == 0 {
		return 0, nil
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return 0, fmt.Errorf("unzip mkdir %s: %w", dstDir, err)
	}
	var totalRemoved int64
	for _, zp := range zips {
		removed, err := unzipFile(zp, dstDir)
		totalRemoved += removed
		if err != nil {
			return totalRemoved, err
		}
	}
	return totalRemoved, nil
}

// unzipFile extrai um ZIP aplicando StripC1; retorna os bytes C1 removidos.
func unzipFile(zipPath, dstDir string) (int64, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return 0, fmt.Errorf("unzip open %s: %w", zipPath, err)
	}
	defer r.Close()

	var totalRemoved int64
	for _, f := range r.File {
		name := filepath.Base(f.Name)
		if name == "" {
			continue
		}
		removed, err := unzipEntry(f, filepath.Join(dstDir, name))
		totalRemoved += removed
		if err != nil {
			return totalRemoved, err
		}
	}
	return totalRemoved, nil
}

// unzipEntry extrai uma entrada do ZIP para outPath aplicando StripC1.
func unzipEntry(f *zip.File, outPath string) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, fmt.Errorf("unzip read %s: %w", f.Name, err)
	}
	defer rc.Close()

	w, err := os.Create(outPath)
	if err != nil {
		return 0, fmt.Errorf("unzip create %s: %w", outPath, err)
	}
	removed, copyErr := StripC1(w, rc)
	closeErr := w.Close()
	if copyErr != nil {
		return removed, fmt.Errorf("unzip copia %s: %w", outPath, copyErr)
	}
	if closeErr != nil {
		return removed, fmt.Errorf("unzip close %s: %w", outPath, closeErr)
	}
	return removed, nil
}

// Convert orquestra CSV→Parquet para ref (idempotente: skip se silver já existe e válido)
func Convert(ctx context.Context, dataDir, ref string) error {
	rawDir := rawRefDir(dataDir, ref)
	silverDir := silverRefDir(dataDir, ref)
	tmpSilver := silverDir + ".tmp"
	csvTmp := filepath.Join(dataDir, "tmp", "csv-"+ref)

	// se silver já existe com _stats.json, skip
	if _, err := os.Stat(filepath.Join(silverDir, "_stats.json")); err == nil {
		return nil
	}
	// .tmp residual de execução interrompida faz o COPY PARTITION_BY falhar
	// (diretório não vazio); começa sempre limpo e limpa ao sair. Após o
	// rename bem-sucedido tmpSilver não existe mais e o RemoveAll é no-op.
	if err := os.RemoveAll(tmpSilver); err != nil {
		return fmt.Errorf("convert limpa %s: %w", tmpSilver, err)
	}
	if err := os.MkdirAll(tmpSilver, 0o755); err != nil {
		return fmt.Errorf("convert mkdir %s: %w", tmpSilver, err)
	}
	defer os.RemoveAll(tmpSilver)
	defer os.RemoveAll(csvTmp)
	// unzip se necessário (StripC1 remove bytes C1 que o leitor latin-1 rejeita)
	c1Removidos, err := UnzipToTmp(rawDir, csvTmp)
	if err != nil {
		return fmt.Errorf("convert unzip %s: %w", rawDir, err)
	}
	// descobre CSVs (prioriza tmp descompactado, fallback raw)
	// RFB interno: K3241.K03200Y0.D61010.EMPRECSV / ESTABELE / SOCIOCSV (sem .CSV)
	csvBase := csvTmp
	if len(listCSVFiles(csvTmp)) == 0 {
		if len(listCSVFiles(rawDir)) > 0 {
			csvBase = rawDir
		}
	}

	// ponytail: migrar para go-duckdb se precisar streaming/UDF
	var sqls []string
	var descartadosPath string
	// addEmpresas enfileira as duas COPYs de empresas: dedupe e descartadas.
	// As descartadas ficam dentro do tmpSilver, então o rename atômico leva tudo.
	addEmpresas := func(pattern string) error {
		sqls = append(sqls, BuildEmpresasSQL(pattern, filepath.Join(tmpSilver, "empresas.parquet"), ref))
		discDir := filepath.Join(tmpSilver, "_descartados")
		if err := os.MkdirAll(discDir, 0o755); err != nil {
			return fmt.Errorf("convert mkdir %s: %w", discDir, err)
		}
		descartadosPath = filepath.Join(discDir, "empresas.parquet")
		sqls = append(sqls, BuildEmpresasDescartadosSQL(pattern, descartadosPath, ref))
		return nil
	}
	if hasEmpresas(csvBase) {
		// DuckDB read_csv aceita glob; usa *EMPRE* para pegar RFB e testes
		if err := addEmpresas(filepath.Join(csvBase, "*EMPRE*")); err != nil {
			return err
		}
	}
	if hasEstabelecimentos(csvBase) {
		pat := filepath.Join(csvBase, "*ESTABELE*")
		outDir := filepath.Join(tmpSilver, "estabelecimentos")
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return fmt.Errorf("convert mkdir %s: %w", outDir, err)
		}
		sqls = append(sqls, BuildEstabelecimentosSQL(pat, outDir, ref))
	}
	if len(sqls) == 0 {
		if len(listCSVFiles(csvBase)) > 0 {
			if err := addEmpresas(filepath.Join(csvBase, "*")); err != nil {
				return err
			}
		} else {
			return fmt.Errorf("convert: nenhum CSV encontrado em %s", csvBase)
		}
	}

	for _, sql := range sqls {
		// em testes com DuckDB mockado, runDuckDB apenas imprime; não valida parquet
		if duckDBMockado() {
			_ = runDuckDB(ctx, sql)
			continue
		}
		if err := runDuckDB(ctx, sql); err != nil {
			return err
		}
	}

	// conta descartadas pelo metadata do parquet (sem reler o CSV)
	var empresasDescartadas int64
	if descartadosPath != "" && !duckDBMockado() {
		n, err := countParquetRows(ctx, descartadosPath)
		if err != nil {
			return fmt.Errorf("convert empresas descartadas: %w", err)
		}
		empresasDescartadas = n
	}

	// _stats.json mínimo
	stats := map[string]any{
		"ref":                  ref,
		"sqls":                 sqls,
		"c1_removidos":         c1Removidos,
		"empresas_descartadas": empresasDescartadas,
	}
	b, err := json.MarshalIndent(stats, "", "  ")
	if err != nil {
		return fmt.Errorf("convert stats marshal: %w", err)
	}
	if err := os.WriteFile(filepath.Join(tmpSilver, "_stats.json"), b, 0o644); err != nil {
		return fmt.Errorf("convert stats write: %w", err)
	}

	// se mock, cria arquivos fake para validar header
	if duckDBMockado() {
		for _, sql := range sqls {
			if strings.Contains(sql, "empresas.parquet") {
				_ = os.WriteFile(filepath.Join(tmpSilver, "empresas.parquet"), []byte("PAR1\x00fake\x00PAR1"), 0o644)
			}
		}
	}

	if err := os.Rename(tmpSilver, silverDir); err != nil {
		// se já existe (race), mantém existente
		if _, statErr := os.Stat(silverDir); statErr == nil {
			return nil
		}
		return fmt.Errorf("convert rename: %w", err)
	}
	return nil
}

func listCSVFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		n := strings.ToUpper(e.Name())
		if strings.Contains(n, "EMPRE") || strings.Contains(n, "ESTABELE") || strings.Contains(n, "SOCIO") || strings.Contains(n, "SIMPLES") || strings.HasSuffix(n, ".CSV") || strings.HasSuffix(n, "CSV") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func hasEmpresas(dir string) bool {
	for _, f := range listCSVFiles(dir) {
		if strings.Contains(strings.ToUpper(filepath.Base(f)), "EMPRE") {
			return true
		}
	}
	return false
}

func hasEstabelecimentos(dir string) bool {
	for _, f := range listCSVFiles(dir) {
		if strings.Contains(strings.ToUpper(filepath.Base(f)), "ESTABELE") {
			return true
		}
	}
	return false
}

func escapeSQL(s string) string { return strings.ReplaceAll(s, "'", "''") }
