# Task Plan: Fase 1 — Fundação Super Base CNPJ

## Goal
Pipeline Fase 1 operando fim-a-fim (descoberta → download → conversão → validação → diff → Docker/cron) validado com dados reais da RFB, idempotente e promovendo `current` só após validação.

## Next Step
Completar convert (socios/simples/lookups) e validação (Phase 3/4); investigar duplicado de cnpj_basico; processar ref 2026-11 (segundo mês → valida comparação de contagens) e verificar idempotência; depois Phase 6 (docker build + agendamento semanal).

## Current Phase
Phase 3–4 (Phases 1–2 entregues, 3–5 parciais; ref 2026-10 promovido em 2026-10-19 com validação falha (1 cnpj_basico duplicado em empresas))

## Phases
### Phase 1: Descoberta & Estado
- [x] `internal/config` (env defaults)
- [x] `internal/state` (load/save atomico state.json, symlink current)
- [x] `internal/discover` (lista HTTP, extrai YYYY-MM, compara vs state, ordem primária→fallbacks)
- [x] `cmd/cnpj-pipeline` subcomando `discover`
- [x] Validar contra URLs reais; teste `httptest` para HTML parsing
- **Status:** complete

### Phase 2: Downloader
- [x] Downloader paralelo 4-6, Range resume, backoff, checksum, idempotente
- [x] Validar com 1 ZIP real (Cnaes/Motivos pequeno primeiro)
- **Status:** complete

### Phase 3: Conversão CSV→Parquet
- [x] `internal/convert` via DuckDB CLI (columns explícito, 00000000→NULL, vírgula→ponto)
- [x] Estabelecimentos PARTITION_BY UF
- [x] Validar com CSV real de 1 fonte
- [ ] Converter socios, simples e lookups (cnaes, motivos, municipios, naturezas, paises, qualificacoes) — hoje só empresas + estabelecimentos
- **Status:** in_progress

### Phase 4: Silver + Validação
- [x] Layout silver completo (tipos, zstd, fonte/ref_mes/coletado_em)
- [ ] Validação pré-promoção completa — hoje só contagem+unicidade de empresas; faltam estabelecimentos/socios e nulos%
- [ ] `_stats.json` com estatísticas (hoje grava os SQLs executados)
- **Status:** in_progress

### Phase 5: Diff & Promoção
- [x] _eventos_mudanca.parquet (ANTI/FULL JOIN) — testado em unidade; nunca rodado com 2 refs reais
- [x] promote (ln -sfn current)
- **Status:** complete

### Phase 6: Docker & Cron
- [x] Dockerfile multi-stage (CGO_ENABLED=0, duckdb bin) — build ainda não verificado
- [ ] Job semanal (checagem; pipeline quando mês novo)
- **Status:** in_progress

### Phase 7: Entrega Fase 1
- [x] go vet/test limpos, baseline §9 AGENTS.md atualizado
- [ ] Revisão SDD/AGENTS se divergir
- **Status:** pending

## Key Questions
1. URL primária real lista YYYY-MM ou exige parse HTML Nextcloud? → resolvido: WebDAV `arquivos.receitafederal.gov.br/public.php/webdav/` (primária), HTML como fallback
2. DuckDB binário versão fixa? → fixado v1.2.2 no Dockerfile

## Decisions Made
| Decision | Rationale |
|----------|-----------|
| DuckDB CLI via exec, sem CGO | Build reproduzível, falha isolada, imagem menor (SDD §6) |
| DATA_DIR=/data/cnpj, ref=AAAA-MM/, current symlink | Snapshot imutável + promoção atômica (SDD §5) |
| Thresholds empresas ±3% / estab,socios ±5% | SDD §7.4; override FORCE_PROMOTE=1 |

## Errors Encountered
| Error | Attempt | Resolution |
|-------|---------|------------|
|       |         |            |

## Notes
- Fonte única regras: AGENTS.md. Arquitetura: docs/SDD.md. Este plan é o roadmap vivo — atualizar status ao avançar.
- Fora escopo Fase 1: gold, fontes externas, API, scoring, Postgres/ClickHouse/Redis.
