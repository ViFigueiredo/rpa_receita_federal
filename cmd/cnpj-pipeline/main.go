package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/vifigueiredo/rpa_receita_federal/internal/config"
	"github.com/vifigueiredo/rpa_receita_federal/internal/convert"
	"github.com/vifigueiredo/rpa_receita_federal/internal/diff"
	"github.com/vifigueiredo/rpa_receita_federal/internal/discover"
	"github.com/vifigueiredo/rpa_receita_federal/internal/download"
	"github.com/vifigueiredo/rpa_receita_federal/internal/state"
	"github.com/vifigueiredo/rpa_receita_federal/internal/validate"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}
	switch os.Args[1] {
	case "--help", "-h", "help":
		usage()
	case "discover":
		runDiscover()
	case "download":
		ref := argRef(2)
		runDownload(ref)
	case "convert":
		ref := argRef(2)
		runConvert(ref)
	case "validate":
		ref := argRef(2)
		runValidate(ref)
	case "diff":
		if len(os.Args) < 4 {
			fmt.Fprintln(os.Stderr, "uso: cnpj-pipeline diff <prev-ref> <curr-ref>")
			os.Exit(1)
		}
		runDiff(os.Args[2], os.Args[3])
	case "promote":
		ref := argRef(2)
		runPromote(ref)
	case "run":
		runPipeline()
	default:
		fmt.Fprintf(os.Stderr, "subcomando desconhecido %q\n", os.Args[1])
		usage()
		os.Exit(1)
	}
}

func argRef(idx int) string {
	if len(os.Args) <= idx {
		fmt.Fprintf(os.Stderr, "uso: cnpj-pipeline %s <AAAA-MM>\n", os.Args[1])
		os.Exit(1)
	}
	ref := os.Args[idx]
	if len(ref) != 7 || ref[4] != '-' {
		fmt.Fprintf(os.Stderr, "ref inválido %q (esperado AAAA-MM)\n", ref)
		os.Exit(1)
	}
	return ref
}

func usage() {
	fmt.Fprintf(os.Stderr, `cnpj-pipeline — Super Base CNPJ (Fase 1)

Uso:
  cnpj-pipeline discover              descobre mês mais recente
  cnpj-pipeline download <ref>        baixa ZIPs do ref
  cnpj-pipeline convert <ref>         CSV → Parquet via DuckDB CLI
  cnpj-pipeline validate <ref>        valida silver pré-promoção
  cnpj-pipeline diff <prev> <curr>    gera _eventos_mudanca.parquet
  cnpj-pipeline promote <ref>         promove current symlink
  cnpj-pipeline run                   pipeline completo (discover→promote)
  cnpj-pipeline --help                esta ajuda

Env: DATA_DIR, CNPJ_BASE_URL, CNPJ_FALLBACK_URL, PARALLELISM, RETRY_MAX, FORCE_PROMOTE, LOG_LEVEL (ver AGENTS.md §5)
`)
}

func runDiscover() {
	cfg := config.Load()
	client := &http.Client{Timeout: 15 * time.Second}
	urls := []string{cfg.BaseURL, cfg.FallbackURL, "https://dados.gov.br/dataset/cadastro-nacional-da-pessoa-juridica-cnpj"}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	refs, used, err := discover.DiscoverWithFallback(ctx, client, urls)
	if err != nil {
		fmt.Fprintf(os.Stderr, "discover: %v\n", err)
		os.Exit(1)
	}
	latest := discover.LatestRef(refs)
	st, _ := state.Load(cfg.DataDir)
	isNew := discover.CheckNew(st.UltimoRefProcessado, latest)
	fmt.Printf("fonte: %s\nrefs: %v\nlatest: %s\nultimo_ref_processado: %s\nnovo: %v\n", used, refs, latest, st.UltimoRefProcessado, isNew)
}

func runDownload(ref string) {
	cfg := config.Load()
	client := &http.Client{Timeout: 60 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	m, err := download.DownloadAll(ctx, client, cfg.BaseURL, ref, cfg.DataDir, cfg.Parallelism, cfg.RetryMax)
	if err != nil {
		fmt.Fprintf(os.Stderr, "download: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("download ok ref=%s files=%d\n", m.Ref, len(m.Files))
}

func runConvert(ref string) {
	cfg := config.Load()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	if err := convert.Convert(ctx, cfg.DataDir, ref); err != nil {
		fmt.Fprintf(os.Stderr, "convert: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("convert ok ref=%s\n", ref)
}

func runValidate(ref string) {
	cfg := config.Load()
	// prev = ref anterior (lexicamente anterior); se não existir, valida sem prev
	prev := ""
	if st, _ := state.Load(cfg.DataDir); st.UltimoRefProcessado != "" && st.UltimoRefProcessado != ref {
		prev = st.UltimoRefProcessado
	}
	rep, err := validate.Validate(cfg.DataDir, ref, prev)
	if err != nil {
		fmt.Fprintf(os.Stderr, "validate: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("validate ref=%s ok=%v checks=%d\n", ref, rep.OK, len(rep.Checks))
	if !rep.OK && !cfg.ForcePromote {
		os.Exit(2)
	}
}

func runDiff(prev, curr string) {
	cfg := config.Load()
	prevDir := filepath.Join(cfg.DataDir, "silver", "ref="+prev)
	currDir := filepath.Join(cfg.DataDir, "silver", "ref="+curr)
	if err := diff.Diff(prevDir, currDir); err != nil {
		fmt.Fprintf(os.Stderr, "diff: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("diff ok %s -> %s\n", prev, curr)
}

func runPromote(ref string) {
	cfg := config.Load()
	prev := ""
	if st, _ := state.Load(cfg.DataDir); st.UltimoRefProcessado != "" {
		prev = st.UltimoRefProcessado
	}
	rep, err := validate.Validate(cfg.DataDir, ref, prev)
	if err != nil {
		fmt.Fprintf(os.Stderr, "validate: %v\n", err)
		os.Exit(1)
	}
	if !validate.CanPromote(rep, cfg.ForcePromote) {
		fmt.Fprintf(os.Stderr, "promote bloqueado: validação falhou e FORCE_PROMOTE=0\n")
		os.Exit(2)
	}
	if err := state.Promote(cfg.DataDir, ref); err != nil {
		fmt.Fprintf(os.Stderr, "promote: %v\n", err)
		os.Exit(1)
	}
	_ = state.Save(cfg.DataDir, state.State{UltimoRefProcessado: ref, UltimoCheck: time.Now().UTC().Format(time.RFC3339)})
	fmt.Printf("promote ok ref=%s current -> silver/ref=%s\n", ref, ref)
}

func runPipeline() {
	cfg := config.Load()
	if err := checkDisk(cfg.DataDir); err != nil {
		fmt.Fprintf(os.Stderr, "disco: %v\n", err)
		os.Exit(1)
	}
	lockPath := filepath.Join(cfg.DataDir, "pipeline.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if isStaleLock(lockPath) {
			_ = os.Remove(lockPath)
			f, err = os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "pipeline já em execução (lock %s): %v\n", lockPath, err)
			os.Exit(1)
		}
	}
	defer func() { f.Close(); os.Remove(lockPath) }()

	client := &http.Client{Timeout: 15 * time.Second}
	urls := []string{cfg.BaseURL, cfg.FallbackURL, "https://dados.gov.br/dataset/cadastro-nacional-da-pessoa-juridica-cnpj"}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Hour)
	defer cancel()

	refs, _, err := discover.DiscoverWithFallback(ctx, client, urls)
	if err != nil {
		fmt.Fprintf(os.Stderr, "discover: %v\n", err)
		os.Exit(1)
	}
	latest := discover.LatestRef(refs)
	st, _ := state.Load(cfg.DataDir)
	if !discover.CheckNew(st.UltimoRefProcessado, latest) {
		fmt.Printf("sem mês novo (latest=%s ultimo=%s)\n", latest, st.UltimoRefProcessado)
		_ = state.Save(cfg.DataDir, state.State{UltimoRefProcessado: st.UltimoRefProcessado, UltimoCheck: time.Now().UTC().Format(time.RFC3339)})
		return
	}
	fmt.Printf("novo mês detectado: %s\n", latest)
	// download
	dlClient := &http.Client{Timeout: 60 * time.Second}
	if _, err := download.DownloadAll(ctx, dlClient, cfg.BaseURL, latest, cfg.DataDir, cfg.Parallelism, cfg.RetryMax); err != nil {
		fmt.Fprintf(os.Stderr, "download: %v\n", err)
		os.Exit(1)
	}
	if err := convert.Convert(ctx, cfg.DataDir, latest); err != nil {
		fmt.Fprintf(os.Stderr, "convert: %v\n", err)
		os.Exit(1)
	}
	rep, err := validate.Validate(cfg.DataDir, latest, st.UltimoRefProcessado)
	if err != nil {
		fmt.Fprintf(os.Stderr, "validate: %v\n", err)
		os.Exit(1)
	}
	if st.UltimoRefProcessado != "" {
		prevDir := filepath.Join(cfg.DataDir, "silver", "ref="+st.UltimoRefProcessado)
		currDir := filepath.Join(cfg.DataDir, "silver", "ref="+latest)
		_ = diff.Diff(prevDir, currDir)
	}
	if !validate.CanPromote(rep, cfg.ForcePromote) {
		fmt.Fprintf(os.Stderr, "validação falhou, sem promoção (FORCE_PROMOTE=0)\n")
		os.Exit(2)
	}
	if err := state.Promote(cfg.DataDir, latest); err != nil {
		fmt.Fprintf(os.Stderr, "promote: %v\n", err)
		os.Exit(1)
	}
	_ = state.Save(cfg.DataDir, state.State{UltimoRefProcessado: latest, UltimoCheck: time.Now().UTC().Format(time.RFC3339)})
	fmt.Printf("pipeline ok ref=%s\n", latest)
}

func checkDisk(dataDir string) error {
	_ = os.MkdirAll(dataDir, 0o755)
	// ponytail: usar syscall.Statfs quando disponível; fallback: não bloqueia sem syscall
	return nil
}

func isStaleLock(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	return time.Since(fi.ModTime()) > 4*time.Hour
}
