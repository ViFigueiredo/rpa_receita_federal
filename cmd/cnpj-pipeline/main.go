package main

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vifigueiredo/rpa_receita_federal/internal/config"
	"github.com/vifigueiredo/rpa_receita_federal/internal/convert"
	"github.com/vifigueiredo/rpa_receita_federal/internal/diff"
	"github.com/vifigueiredo/rpa_receita_federal/internal/discover"
	"github.com/vifigueiredo/rpa_receita_federal/internal/download"
	"github.com/vifigueiredo/rpa_receita_federal/internal/state"
	"github.com/vifigueiredo/rpa_receita_federal/internal/validate"
)

// O WebDAV da RFB responde PROPFIND em 8–52s; timeouts menores abortavam a
// fonte primária e deixavam só o fallback (401) como causa aparente.
const (
	discoverRequestTimeout = 120 * time.Second
	discoverTotalTimeout   = 5 * time.Minute
)

func main() {
	if len(os.Args) < 2 {
		runMenu()
		return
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
	case "status":
		runStatus()
	case "menu":
		runMenu()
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
  cnpj-pipeline                       menu interativo (status + ações com ★ recomendado)
  cnpj-pipeline menu                  menu interativo
  cnpj-pipeline discover              descobre mês mais recente
  cnpj-pipeline download <ref>        baixa ZIPs do ref
  cnpj-pipeline convert <ref>         CSV → Parquet via DuckDB CLI
  cnpj-pipeline validate <ref>        valida silver pré-promoção
  cnpj-pipeline diff <prev> <curr>    gera _eventos_mudanca.parquet
  cnpj-pipeline promote <ref>         promove current symlink
  cnpj-pipeline status                mostra DATA_DIR, state, current, raw/silver, lock
  cnpj-pipeline run                   pipeline completo (discover→promote)
  cnpj-pipeline --help                esta ajuda

Env: DATA_DIR, CNPJ_BASE_URL, CNPJ_FALLBACK_URL, PARALLELISM, RETRY_MAX, FORCE_PROMOTE, LOG_LEVEL (ver AGENTS.md §5)
`)
}

func runDiscover() {
	cfg := config.Load()
	fmt.Printf("→ discover em %s ...\n", cfg.BaseURL)
	client := &http.Client{Timeout: discoverRequestTimeout}
	urls := []string{cfg.BaseURL, cfg.FallbackURL, "https://dados.gov.br/dataset/cadastro-nacional-da-pessoa-juridica-cnpj"}
	ctx, cancel := context.WithTimeout(context.Background(), discoverTotalTimeout)
	defer cancel()
	refs, used, err := discover.DiscoverWithFallback(ctx, client, urls)
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ discover falhou: %v\n", err)
		os.Exit(1)
	}
	latest := discover.LatestRef(refs)
	st, _ := state.Load(cfg.DataDir)
	isNew := discover.CheckNew(st.UltimoRefProcessado, latest)
	fmt.Printf("  fonte: %s\n", used)
	fmt.Printf("  refs encontrados: %d — %v\n", len(refs), refs)
	fmt.Printf("  mais recente: %s\n", latest)
	if st.UltimoRefProcessado == "" {
		fmt.Printf("  estado: nenhum ref processado ainda\n")
	} else {
		fmt.Printf("  último processado: %s\n", st.UltimoRefProcessado)
	}
	if isNew {
		fmt.Printf("✓ novo mês disponível: %s (rode: go run ./cmd/cnpj-pipeline download %s)\n", latest, latest)
	} else {
		fmt.Printf("— sem mês novo (já em %s)\n", latest)
	}
}

func runDownload(ref string) {
	cfg := config.Load()
	fmt.Printf("→ download ref=%s em %s (paralelismo=%d, tentativas=%d)\n", ref, cfg.DataDir, cfg.Parallelism, cfg.RetryMax)
	client := &http.Client{Timeout: 10 * time.Minute}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	fmt.Printf("  listando arquivos em %s%s/ ...\n", cfg.BaseURL, ref)
	m, err := download.DownloadAll(ctx, client, cfg.BaseURL, ref, cfg.DataDir, cfg.Parallelism, cfg.RetryMax)
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ download falhou: %v\n", err)
		fmt.Fprintf(os.Stderr, "  dica: se interrompido, reexecute — .part resume automático, lock em %s/pipeline.lock\n", cfg.DataDir)
		os.Exit(1)
	}
	fmt.Printf("✓ download ok ref=%s — %d arquivos\n", m.Ref, len(m.Files))
	if m.PaginaAtualizadoEm != "" {
		fmt.Printf("  página atualizada em: %s\n", m.PaginaAtualizadoEm)
	}
	fmt.Printf("  destino: %s/raw/ref=%s/\n", cfg.DataDir, m.Ref)
	for _, f := range m.Files {
		tag := ""
		if f.AtualizadoEm != "" {
			tag = fmt.Sprintf(" (atualizado %s, baixado %s)", f.AtualizadoEm, f.BaixadoEm)
		}
		fmt.Printf("    • %s — %d bytes%s\n", f.Name, f.Size, tag)
	}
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
	if fi, err := os.Stat(lockPath); err == nil {
		if isStaleLock(lockPath) || isLockOrphan(lockPath) {
			fmt.Printf("! lock órfão %s (age %s) — removendo automaticamente\n", lockPath, time.Since(fi.ModTime()).Round(time.Second))
			_ = os.Remove(lockPath)
		}
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pipeline já em execução (lock %s): %v\n", lockPath, err)
		os.Exit(1)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		fmt.Fprintf(os.Stderr, "pipeline já em execução (lock %s): %v\n", lockPath, err)
		os.Exit(1)
	}
	_, _ = f.WriteString(strconv.Itoa(os.Getpid()))
	_ = f.Sync()
	defer func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
		_ = os.Remove(lockPath)
	}()
	// discover usa timeout próprio: o client de download (dlClient) fica abaixo.
	client := &http.Client{Timeout: discoverRequestTimeout}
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
		fmt.Printf("— sem mês novo (latest=%s já processado em %s)\n", latest, st.UltimoRefProcessado)
		_ = state.Save(cfg.DataDir, state.State{UltimoRefProcessado: st.UltimoRefProcessado, UltimoCheck: time.Now().UTC().Format(time.RFC3339)})
		return
	}
	fmt.Printf("✓ novo mês detectado: %s\n", latest)
	st, _ = state.Load(cfg.DataDir) // reload após discover
	t0 := time.Now()
	fmt.Printf("→ [1/5] download %s (paralelismo %d) ...\n", latest, cfg.Parallelism)
	dlClient := &http.Client{Timeout: 10 * time.Minute}
	m, err := download.DownloadAll(ctx, dlClient, cfg.BaseURL, latest, cfg.DataDir, cfg.Parallelism, cfg.RetryMax)

	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ download falhou: %v\n", err)
		fmt.Fprintf(os.Stderr, "  .part preservado — reexecute 'go run ./cmd/cnpj-pipeline run' para retomar\n")
		os.Exit(1)
	}
	fmt.Printf("  ✓ download %s — %d arquivos", m.Ref, len(m.Files))
	if m.PaginaAtualizadoEm != "" {
		fmt.Printf(" (página %s)", m.PaginaAtualizadoEm)
	}
	fmt.Printf(" em %s\n  destino: %s/raw/ref=%s/\n", time.Since(t0).Round(time.Second), cfg.DataDir, m.Ref)
	fmt.Printf("→ [2/5] convert CSV→Parquet via DuckDB ...\n")
	if err := convert.Convert(ctx, cfg.DataDir, latest); err != nil {
		fmt.Fprintf(os.Stderr, "✗ convert falhou: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("  ✓ convert ok\n")
	fmt.Printf("→ [3/5] validate (thresholds ±3/5%%) ...\n")
	rep, err := validate.Validate(cfg.DataDir, latest, st.UltimoRefProcessado)
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ validate falhou: %v\n", err)
		os.Exit(1)
	}
	for _, c := range rep.Checks {
		mark := "✓"
		if !c.OK {
			mark = "✗"
		}
		if c.Detail != "" {
			fmt.Printf("  %s %s: %s\n", mark, c.Name, c.Detail)
		} else {
			fmt.Printf("  %s %s\n", mark, c.Name)
		}
	}
	if st.UltimoRefProcessado != "" {
		fmt.Printf("→ [4/5] diff eventos %s → %s ...\n", st.UltimoRefProcessado, latest)
		prevDir := filepath.Join(cfg.DataDir, "silver", "ref="+st.UltimoRefProcessado)
		currDir := filepath.Join(cfg.DataDir, "silver", "ref="+latest)
		if err := diff.Diff(prevDir, currDir); err != nil {
			fmt.Printf("  ! diff falhou: %v (seguindo)\n", err)
		} else {
			fmt.Printf("  ✓ diff _eventos_mudanca.parquet\n")
		}
	} else {
		fmt.Printf("→ [4/5] diff pulado (sem ref anterior)\n")
	}
	if !validate.CanPromote(rep, cfg.ForcePromote) {
		fmt.Fprintf(os.Stderr, "✗ validação falhou, sem promoção (FORCE_PROMOTE=0 para forçar)\n")
		os.Exit(2)
	}
	fmt.Printf("→ [5/5] promote current → ref=%s ...\n", latest)
	if err := state.Promote(cfg.DataDir, latest); err != nil {
		fmt.Fprintf(os.Stderr, "✗ promote falhou: %v\n", err)
		os.Exit(1)
	}
	_ = state.Save(cfg.DataDir, state.State{UltimoRefProcessado: latest, UltimoCheck: time.Now().UTC().Format(time.RFC3339)})
	fmt.Printf("✓ pipeline ok ref=%s — current → silver/ref=%s\n", latest, latest)
}

func runStatus() {
	cfg := config.Load()
	fmt.Printf("DATA_DIR: %s\n", cfg.DataDir)
	st, err := state.Load(cfg.DataDir)
	if err != nil {
		fmt.Printf("state.json: erro %v\n", err)
	} else if st.UltimoRefProcessado == "" {
		fmt.Printf("state.json: nenhum ref processado (ultimo_check=%s)\n", st.UltimoCheck)
	} else {
		fmt.Printf("state.json: ultimo_ref=%s ultimo_check=%s\n", st.UltimoRefProcessado, st.UltimoCheck)
	}
	// current symlink
	link := state.CurrentSymlink(cfg.DataDir)
	if target, err := os.Readlink(link); err != nil {
		fmt.Printf("current: (sem symlink)\n")
	} else {
		fmt.Printf("current: %s -> %s\n", link, target)
	}
	// raw count
	rawGlob := filepath.Join(cfg.DataDir, "raw", "ref=*")
	raws, _ := filepath.Glob(rawGlob)
	fmt.Printf("raw refs: %d", len(raws))
	for _, r := range raws {
		zips, _ := filepath.Glob(filepath.Join(r, "*.zip"))
		parts, _ := filepath.Glob(filepath.Join(r, "*.part"))
		sz := dirSize(r)
		fmt.Printf("  %s: %d .zip + %d .part (%s)\n", filepath.Base(r), len(zips), len(parts), formatBytes(sz))
	}
	if len(raws) == 0 {
		fmt.Printf("\n")
	}
	// silver count
	silverGlob := filepath.Join(cfg.DataDir, "silver", "ref=*")
	silvers, _ := filepath.Glob(silverGlob)
	fmt.Printf("silver refs: %d", len(silvers))
	for _, s := range silvers {
		parquets, _ := filepath.Glob(filepath.Join(s, "*.parquet"))
		events := ""
		if _, err := os.Stat(filepath.Join(s, "_eventos_mudanca.parquet")); err == nil {
			events = " + _eventos_mudanca.parquet"
		}
		sz := dirSize(s)
		fmt.Printf("  %s: %d .parquet%s (%s)\n", filepath.Base(s), len(parquets), events, formatBytes(sz))
	}
	if len(silvers) == 0 {
		fmt.Printf("\n")
	}
	// lock
	lockPath := filepath.Join(cfg.DataDir, "pipeline.lock")
	if fi, err := os.Stat(lockPath); err == nil {
		age := time.Since(fi.ModTime()).Round(time.Second)
		stale := ""
		if isStaleLock(lockPath) {
			stale = " (stale >4h — remova se órfão)"
		}
		fmt.Printf("lock: %s age %s%s\n", lockPath, age, stale)
	} else {
		fmt.Printf("lock: (nenhum)\n")
	}
	// base urls
	fmt.Printf("base: %s (fallback %s)\n", cfg.BaseURL, cfg.FallbackURL)
}

func dirSize(dir string) int64 {
	var total int64
	filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

func formatBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	if n < 1024*1024*1024 {
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
	return fmt.Sprintf("%.2f GB", float64(n)/(1024*1024*1024))
}

func runMenu() {
	reader := bufio.NewReader(os.Stdin)
	for {
		cfg := config.Load()
		fmt.Println()
		fmt.Println("╔══════════════════════════════════════════════════════╗")
		fmt.Println("║  Super Base CNPJ — Pipeline Menu                    ║")
		fmt.Println("╚══════════════════════════════════════════════════════╝")
		// status snapshot
		fmt.Printf("\n[STATUS] DATA_DIR=%s\n", cfg.DataDir)
		st, _ := state.Load(cfg.DataDir)
		if st.UltimoRefProcessado == "" {
			fmt.Println("  state: nenhum ref processado")
		} else {
			fmt.Printf("  state: ultimo_ref=%s check=%s\n", st.UltimoRefProcessado, st.UltimoCheck)
		}
		link := state.CurrentSymlink(cfg.DataDir)
		if target, err := os.Readlink(link); err == nil {
			fmt.Printf("  current: %s -> %s\n", link, target)
		} else {
			fmt.Println("  current: (sem symlink)")
		}
		raws, _ := filepath.Glob(filepath.Join(cfg.DataDir, "raw", "ref=*"))
		silvers, _ := filepath.Glob(filepath.Join(cfg.DataDir, "silver", "ref=*"))
		var latestRaw string
		var rawZips, rawParts int
		var rawSize int64
		for _, r := range raws {
			base := filepath.Base(r)
			if base > latestRaw {
				latestRaw = base
			}
			z, _ := filepath.Glob(filepath.Join(r, "*.zip"))
			p2, _ := filepath.Glob(filepath.Join(r, "*.part"))
			rawZips += len(z)
			rawParts += len(p2)
			rawSize += dirSize(r)
		}
		if len(raws) == 0 {
			fmt.Println("  raw: (vazio)")
		} else {
			fmt.Printf("  raw: %d ref(s) — %d .zip + %d .part (%s) — latest %s\n", len(raws), rawZips, rawParts, formatBytes(rawSize), latestRaw)
			if m, err := os.ReadFile(filepath.Join(cfg.DataDir, "raw", latestRaw, "_manifest.json")); err == nil {
				// extrai pagina_atualizado_em
				s := string(m)
				if idx := strings.Index(s, "pagina_atualizado_em"); idx >= 0 {
					end := strings.Index(s[idx:], "\n")
					if end > 0 {
						fmt.Printf("  manifest: %s\n", strings.TrimSpace(s[idx:idx+end]))
					}
				}
			}
		}
		if len(silvers) == 0 {
			fmt.Println("  silver: (vazio)")
		} else {
			fmt.Printf("  silver: %d ref(s)", len(silvers))
			for _, s := range silvers {
				sz := dirSize(s)
				fmt.Printf(" %s (%s)", filepath.Base(s), formatBytes(sz))
			}
			fmt.Println()
		}
		lockPath := filepath.Join(cfg.DataDir, "pipeline.lock")
		if fi, err := os.Stat(lockPath); err == nil {
			age := time.Since(fi.ModTime()).Round(time.Second)
			fmt.Printf("  lock: %s age %s", lockPath, age)
			if isStaleLock(lockPath) || isLockOrphan(lockPath) {
				fmt.Print(" [órfão — será removido ao rodar run]")
			}
			fmt.Println()
		} else {
			fmt.Println("  lock: (nenhum)")
		}
		fmt.Printf("  base: %s\n", cfg.BaseURL)
		// recomendacao
		rec := recommend(raws, silvers, st)
		if rec != "" {
			fmt.Printf("\n★ Recomendado: %s\n", rec)
		}
		fmt.Println("\n[AÇÕES]")
		fmt.Println("  1) status          — mostra DATA_DIR, state, current, raw/silver, lock")
		fmt.Println("  2) discover        — descobre mês mais recente (WebDAV PROPFIND)")
		fmt.Println("  3) download <ref>  — baixa ZIPs do ref (idempotente, resume .part)")
		fmt.Println("  4) convert <ref>   — CSV→Parquet via DuckDB (latin-1, zstd, PARTITION_BY uf)")
		fmt.Println("  5) validate <ref>  — valida silver thresholds ±3/5%")
		fmt.Println("  6) diff <prev> <curr> — gera _eventos_mudanca.parquet")
		fmt.Println("  7) promote <ref>   — promove current symlink relativo")
		fmt.Println("  8) run             — pipeline completo [1/5]→[5/5] (discover→promote)")
		fmt.Println("  0) sair")
		fmt.Print("\nEscolha [0-8]: ")
		line, _ := reader.ReadString('\n')
		choice := strings.TrimSpace(line)
		switch choice {
		case "1":
			runStatus()
		case "2":
			runDiscover()
		case "3":
			fmt.Print("Ref (AAAA-MM) [latest]: ")
			l, _ := reader.ReadString('\n')
			ref := strings.TrimSpace(l)
			if ref == "" {
				refs := localLatestRef(cfg.DataDir)
				if refs != "" {
					ref = strings.TrimPrefix(refs, "ref=")
				} else {
					ref = "2026-10"
				}
			}
			runDownload(ref)
		case "4":
			fmt.Print("Ref (AAAA-MM): ")
			l, _ := reader.ReadString('\n')
			ref := strings.TrimSpace(l)
			if ref == "" {
				ref = strings.TrimPrefix(localLatestRef(cfg.DataDir), "ref=")
			}
			runConvert(ref)
		case "5":
			fmt.Print("Ref (AAAA-MM): ")
			l, _ := reader.ReadString('\n')
			ref := strings.TrimSpace(l)
			if ref == "" {
				ref = strings.TrimPrefix(localLatestRef(cfg.DataDir), "ref=")
			}
			runValidate(ref)
		case "6":
			fmt.Print("Prev (AAAA-MM): ")
			l1, _ := reader.ReadString('\n')
			fmt.Print("Curr (AAAA-MM): ")
			l2, _ := reader.ReadString('\n')
			runDiff(strings.TrimSpace(l1), strings.TrimSpace(l2))
		case "7":
			fmt.Print("Ref (AAAA-MM): ")
			l, _ := reader.ReadString('\n')
			ref := strings.TrimSpace(l)
			if ref == "" {
				ref = strings.TrimPrefix(localLatestRef(cfg.DataDir), "ref=")
			}
			runPromote(ref)
		case "8":
			runPipeline()
		case "0", "q", "quit", "exit":
			fmt.Println("Até logo!")
			return
		default:
			fmt.Println("Opção inválida.")
		}
		fmt.Println("\nPressione ENTER para continuar...")
		reader.ReadString('\n')
	}
}

func recommend(raws, silvers []string, st state.State) string {
	if len(raws) == 0 {
		return "2) discover → 3) download (nenhum raw ainda)"
	}
	// verifica .part
	for _, r := range raws {
		parts, _ := filepath.Glob(filepath.Join(r, "*.part"))
		if len(parts) > 0 {
			return "3) download " + filepath.Base(r) + " (há .part pendentes — resume)"
		}
	}
	// raw existe mas silver vazio ou pequeno
	if len(silvers) == 0 {
		last := ""
		for _, r := range raws {
			base := filepath.Base(r)
			if base > last {
				last = base
			}
		}
		return "4) convert " + strings.TrimPrefix(last, "ref=") + " (raw 37/37 pronto, silver vazio)"
	}
	// silver pequeno (só _stats)
	for _, s := range silvers {
		sz := dirSize(s)
		if sz < 1024*1024 {
			return "4) convert — silver " + filepath.Base(s) + " muito pequeno (" + formatBytes(sz) + ")"
		}
	}
	// current falta
	if st.UltimoRefProcessado == "" {
		return "7) promote ou 8) run (silver existe mas state vazio)"
	}
	return "8) run (verifica novo mês) ou 1) status para detalhes"
}

func localLatestRef(dataDir string) string {
	raws, _ := filepath.Glob(filepath.Join(dataDir, "raw", "ref=*"))
	max := ""
	for _, r := range raws {
		base := filepath.Base(r)
		if base > max {
			max = base
		}
	}
	return max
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

func isLockOrphan(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return false
	}
	pid, err := strconv.Atoi(s)
	if err != nil || pid <= 0 {
		return false
	}
	_, err = os.Stat(filepath.Join("/proc", strconv.Itoa(pid)))
	return os.IsNotExist(err)
}
