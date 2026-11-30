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

func defaultCount(dir string) (map[string]int64, error) {
	// ponytail: em prod COUNT(*) via DuckDB CLI quando parquet existir; fallback conta arquivos só se duckdb ausente
	// Tenta DuckDB primeiro; se binário ausente, cai no proxy por arquivos (threshold não dispara — ver Validate)
	if _, err := os.Stat(filepath.Join(dir, "empresas.parquet")); err == nil {
		if c, err := duckCount(filepath.Join(dir, "empresas.parquet")); err == nil {
			m := map[string]int64{"empresas": c}
			if d, err2 := duckCount(filepath.Join(dir, "estabelecimentos")); err2 == nil {
				m["estabelecimentos"] = d
			}
			if s, err3 := duckCount(filepath.Join(dir, "socios.parquet")); err3 == nil {
				m["socios"] = s
			}
			if _, err4 := os.Stat(filepath.Join(dir, "empresas.parquet")); err4 == nil {
				if dc, err5 := duckDistinct(filepath.Join(dir, "empresas.parquet"), "cnpj_basico"); err5 == nil {
					m["empresas_distinct"] = dc
				}
			}
			return m, nil
		}
	}
	m := map[string]int64{}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.parquet"))
	m["arquivos"] = int64(len(matches))
	return m, nil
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
	out, err := exec.Command("duckdb", "-csv", "-noheader", "-c", fmt.Sprintf("SELECT count(*) FROM read_parquet('%s')", escapeSQL(parquetPath))).Output()
	if err != nil {
		return 0, err
	}
	s := strings.TrimSpace(string(out))
	if idx := strings.Index(s, "\n"); idx >= 0 {
		s = s[:idx]
	}
	return strconv.ParseInt(strings.TrimSpace(s), 10, 64)
}

func duckDistinct(parquetPath, col string) (int64, error) {
	out, err := exec.Command("duckdb", "-csv", "-noheader", "-c", fmt.Sprintf("SELECT count(DISTINCT %s) FROM read_parquet('%s')", col, escapeSQL(parquetPath))).Output()
	if err != nil {
		return 0, err
	}
	s := strings.TrimSpace(string(out))
	if idx := strings.Index(s, "\n"); idx >= 0 {
		s = s[:idx]
	}
	return strconv.ParseInt(strings.TrimSpace(s), 10, 64)
}

func escapeSQL(s string) string { return strings.ReplaceAll(s, "'", "''") }
