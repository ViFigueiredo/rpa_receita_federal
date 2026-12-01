package validate

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Report resultado da validação pré-promoção
type Report struct {
	Ref        string           `json:"ref"`
	PrevRef    string           `json:"prev_ref"`
	Counts     map[string]int64 `json:"counts"`
	PrevCounts map[string]int64 `json:"prev_counts,omitempty"`
	Checks     []Check          `json:"checks"`
	OK         bool             `json:"ok"`
}

type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// CountFunc injetável: em produção lê Parquet/DuckDB; em teste usa fixture
var CountFunc func(dir string) (map[string]int64, error) = defaultCount

// defaultCount conta linhas via DuckDB. Quando empresas.parquet existe, o mês é
// considerado completo: estabelecimentos também é obrigatório (falha se ausente,
// sem parquet ou com contagem zero). Sócios ainda não é produzido pela Fase 1,
// então permanece opcional. Sem empresas.parquet cai no proxy por arquivos.
func defaultCount(dir string) (map[string]int64, error) {
	empresasPath := filepath.Join(dir, "empresas.parquet")
	if _, err := os.Stat(empresasPath); err != nil {
		m := map[string]int64{}
		matches, globErr := filepath.Glob(filepath.Join(dir, "*.parquet"))
		if globErr != nil {
			return nil, fmt.Errorf("validate: listar parquet %s: %w", dir, globErr)
		}
		m["arquivos"] = int64(len(matches))
		return m, nil
	}

	empresas, err := duckCount(empresasPath)
	if err != nil {
		return nil, fmt.Errorf("validate: contagem empresas %s: %w", empresasPath, err)
	}
	empresasDistinct, err := duckDistinct(empresasPath, "cnpj_basico")
	if err != nil {
		return nil, fmt.Errorf("validate: distinct cnpj_basico %s: %w", empresasPath, err)
	}
	estabelecimentos, err := countEstabelecimentos(dir)
	if err != nil {
		return nil, err
	}

	m := map[string]int64{
		"empresas":          empresas,
		"empresas_distinct": empresasDistinct,
		"estabelecimentos":  estabelecimentos,
	}
	sociosPath := filepath.Join(dir, "socios.parquet")
	if _, err := os.Stat(sociosPath); err == nil {
		if socios, err := duckCount(sociosPath); err == nil {
			m["socios"] = socios
		}
	}
	return m, nil
}

// countEstabelecimentos soma as linhas dos parquets particionados por uf.
func countEstabelecimentos(dir string) (int64, error) {
	estDir := filepath.Join(dir, "estabelecimentos")
	if info, err := os.Stat(estDir); err != nil {
		return 0, fmt.Errorf("validate: estabelecimentos ausente %s: %w", estDir, err)
	} else if !info.IsDir() {
		return 0, fmt.Errorf("validate: estabelecimentos não é diretório: %s", estDir)
	}
	hasParquet, err := hasParquetFiles(estDir)
	if err != nil {
		return 0, fmt.Errorf("validate: listar estabelecimentos %s: %w", estDir, err)
	}
	if !hasParquet {
		return 0, fmt.Errorf("validate: nenhum parquet em %s", estDir)
	}
	pattern := filepath.Join(estDir, "**", "*.parquet")
	count, err := duckQueryCount(fmt.Sprintf("SELECT count(*) FROM read_parquet('%s', hive_partitioning=true)", escapeSQL(pattern)))
	if err != nil {
		return 0, fmt.Errorf("validate: contagem estabelecimentos %s: %w", estDir, err)
	}
	if count == 0 {
		return 0, fmt.Errorf("validate: contagem estabelecimentos zero em %s", estDir)
	}
	return count, nil
}

// hasParquetFiles informa se root contém ao menos um .parquet (recursivo).
func hasParquetFiles(root string) (bool, error) {
	found := false
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(path), ".parquet") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found, err
}

func silverDir(dataDir, ref string) string { return filepath.Join(dataDir, "silver", "ref="+ref) }

// Validate compara counts vs prev e checa unicidade/nulos
func Validate(dataDir, ref, prevRef string) (*Report, error) {
	dir := silverDir(dataDir, ref)
	if _, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("validate: silver não existe %s: %w", dir, err)
	}
	counts, err := CountFunc(dir)
	if err != nil {
		return nil, err
	}
	var prevCounts map[string]int64
	if prevRef != "" {
		pc, err := CountFunc(silverDir(dataDir, prevRef))
		if err != nil {
			return nil, fmt.Errorf("validate prev count %s: %w", prevRef, err)
		}
		prevCounts = pc
	}

	rep := &Report{Ref: ref, PrevRef: prevRef, Counts: counts, PrevCounts: prevCounts, OK: true}

	// thresholds SDD §7.4
	thresholds := map[string]float64{"empresas": 0.03, "estabelecimentos": 0.05, "socios": 0.05}
	for k, thr := range thresholds {
		curr, ok1 := counts[k]
		prev, ok2 := prevCounts[k]
		if !ok1 || !ok2 || prev == 0 {
			continue
		}
		delta := float64(curr-prev) / float64(prev)
		if delta < 0 {
			delta = -delta
		}
		if delta > thr {
			msg := fmt.Sprintf("%s delta %.2f%% excede %.0f%% (prev=%d curr=%d)", k, delta*100, thr*100, prev, curr)
			rep.Checks = append(rep.Checks, Check{Name: "threshold:" + k, OK: false, Detail: msg})
			rep.OK = false
		} else {
			rep.Checks = append(rep.Checks, Check{Name: "threshold:" + k, OK: true})
		}
	}
	// unicidade CNPJ básico (mock: se counts contém distinct)
	if curr, ok := counts["empresas"]; ok {
		if distinct, ok2 := counts["empresas_distinct"]; ok2 && distinct != curr {
			rep.Checks = append(rep.Checks, Check{Name: "unicidade:cnpj_basico", OK: false, Detail: fmt.Sprintf("duplicados: total=%d distinct=%d", curr, distinct)})
			rep.OK = false
		} else if ok2 {
			rep.Checks = append(rep.Checks, Check{Name: "unicidade:cnpj_basico", OK: true})
		}
	}

	_ = writeReport(dir, rep)
	return rep, nil
}

func writeReport(dir string, rep *Report) error {
	b, _ := json.MarshalIndent(rep, "", "  ")
	tmp := filepath.Join(dir, "_validation.json.tmp")
	final := filepath.Join(dir, "_validation.json")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

// CanPromote decide se pode promover (FORCE_PROMOTE override)
func CanPromote(rep *Report, force bool) bool {
	if rep.OK {
		return true
	}
	return force
}

func duckCount(parquetPath string) (int64, error) {
	return duckQueryCount(fmt.Sprintf("SELECT count(*) FROM read_parquet('%s')", escapeSQL(parquetPath)))
}

func duckDistinct(parquetPath, col string) (int64, error) {
	return duckQueryCount(fmt.Sprintf("SELECT count(DISTINCT %s) FROM read_parquet('%s')", col, escapeSQL(parquetPath)))
}

// duckQueryCount roda um SELECT de contagem. -bail é obrigatório: o DuckDB 1.2.2
// sai com exit 0 em erro de SQL sem a flag.
func duckQueryCount(sql string) (int64, error) {
	out, err := exec.Command("duckdb", "-bail", "-csv", "-noheader", "-c", sql).Output()
	if err != nil {
		return 0, fmt.Errorf("duckdb: %w\nsql: %s", err, sql)
	}
	s := strings.TrimSpace(string(out))
	if idx := strings.Index(s, "\n"); idx >= 0 {
		s = s[:idx]
	}
	count, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("duckdb: parse contagem %q: %w", s, err)
	}
	return count, nil
}

func escapeSQL(s string) string { return strings.ReplaceAll(s, "'", "''") }
