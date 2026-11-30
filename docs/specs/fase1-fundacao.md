# Spec — Fase 1: Fundação (raw → silver + current)

> Arquitetura completa: `docs/SDD.md` (§2 etapas, §5 layout de dados, §6 DuckDB CLI, §7 validação).
> Plano vivo: `plans/001-fase1-fundacao/task_plan.md`. Este spec não duplica o SDD; registra escopo e critérios de aceite da fase.

## Escopo
Pipeline batch `discover → download → convert → validate → diff → promote`, CLI `cmd/cnpj-pipeline`, imagem Docker e agendamento.

## Fluxo de dados
```
WebDAV RFB (fallback HTML) ──discover──▶ state.json (ultimo_ref_processado)
        │ download (paralelo, resume, retry)
        ▼
raw/ref=AAAA-MM/*.zip  (imutável)
        │ convert (DuckDB CLI, latin-1 estrito, ';')
        ▼
tmp/ ──validate (contagens vs ref anterior, nulos%, unicidade)──▶ silver/ref=AAAA-MM/ (zstd)
        │ diff → _eventos_mudanca.parquet
        ▼
current → silver/ref=AAAA-MM   (symlink atômico; bloqueado se validação falhar e FORCE_PROMOTE=0)
```

## Contratos
- CLI: `discover | download | convert | validate | diff | promote <ref> | status | menu | run`.
- Env: ver `AGENTS.md §5`.
- Saída: Parquet tipado zstd; estabelecimentos `PARTITION_BY uf`.

## Critérios de aceite
1. `run` fim-a-fim com dados reais promove `current` — **parcial**: ref 2026-10 promovido (2026-10-19), mas só com empresas + estabelecimentos e validação falha (1 `cnpj_basico` duplicado).
1b. Silver completo: socios, simples e lookups convertidos; validação cobre empresas/estabelecimentos/socios + nulos%; `_stats.json` com estatísticas — pendente.
2. Segundo ref processado com validação comparativa (±3% / ±5%) — pendente (2026-11).
3. Reexecução idempotente (sem duplicar/corromper) — pendente de verificação explícita.
4. `docker build` verde e job agendado semanal — pendente.
5. `go vet`/`go test` limpos e baseline em `AGENTS.md §9` — feito.
