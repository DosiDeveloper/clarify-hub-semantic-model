---
name: clarify-hub-semantic-engine
description: Guía del motor semántico Go de Clarify Hub (Go 1.27, CGO_ENABLED=0): TMDL, Metrx, resolvedor SQL con joins BFS, dialectos multi-DB, caché, CLI, LSP de Metrx y sidecar JSON-RPC 2.0 stdio (NDJSON). Úsala para cambiar el parser TMDL o Metrx, el resolvedor, dialectos, ejecutor, RPC, CLI, LSP, tests de Go o compilar el sidecar para desktop y web.
---

# Clarify Hub Semantic Engine

Motor semántico en Go que define entidades, métricas y relaciones en TMDL y ejecuta consultas SQL semánticas o Metrx sin escribir SQL. Se consume como librería (`pkg/engine`) o como sidecar (`cmd/semantic-sidecar`) por stdio. Clientes en repos hermanos: `clarify-hub-desktop` y `clarify-hub-web`.

## Comandos

```bash
go build ./...
go test ./...
go vet ./...

# CLI de desarrollo
go run ./cmd/engine-cli validate examples/recipes/models
go run ./cmd/engine-cli catalog --models examples/recipes/models --search gasto
go run ./cmd/engine-cli query --models examples/recipes/models \
  --entity compra --metric gasto_total --dimension producto --limit 10 --show-sql
go run ./cmd/engine-cli query --models examples/recipes/models \
  --metrx 'EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total]) ORDER BY [Gasto] DESC'
go run ./cmd/engine-cli repl --models examples/recipes/models   # REPL: Metrx + :load / :gen

# LSP de Metrx (stdio; logs a stderr)
go run ./cmd/metrx-lsp --models examples/recipes/models

# Sidecar
go build -o semantic-sidecar ./cmd/semantic-sidecar
echo '{"jsonrpc":"2.0","id":1,"method":"catalog.list"}' | ./semantic-sidecar
```

Para la app de escritorio (repos hermanos clonados lado a lado):

```powershell
go build -o ..\clarify-hub-desktop\binaries\semantic-sidecar-x86_64-pc-windows-msvc.exe ./cmd/semantic-sidecar
```

Requisitos: Go 1.27+ y `CGO_ENABLED=0` (sin `gcc`). Drivers 100 % Go (`modernc.org/sqlite`, `pgx/v5`, `go-sql-driver/mysql`); CLI con `cobra`.

## Mapa del código

| Ruta | Responsabilidad |
|---|---|
| `cmd/engine-cli/` | CLI: `validate`, `catalog`, `query`, `repl` (flags con alias en español; `repl.go` con REPL Metrx/TMDL). |
| `cmd/semantic-sidecar/` | Loop JSON-RPC 2.0 NDJSON por stdin/stdout. |
| `cmd/metrx-lsp/` | Binario LSP de Metrx por stdio (`--models`, `--connections`, `--stdio`, `--version`); si no hay modelo arranca en modo solo sintaxis. |
| `internal/lsp/` | Servidor LSP sin dependencias: framing `Content-Length`, ciclo JSON-RPC, diagnósticos (`ParseQuery` + `PreviewMetrx`), completion, hover, recarga (`metrx.reloadModel`, `.tmdl`, `didChangeWatchedFiles`). |
| `pkg/engine/` | API pública: `Config`, `Engine`, `New`, `Query`, `QueryMetrx`, `Preview`, `PreviewMetrx`, `Reload`, `ReloadTMDL`, `Catalog`, `Connections`, `TestConnection`, `CreateConnection`, `Dialects`, `Close`, `ValidateModels`. |
| `internal/model/` | Structs de dominio (`Entity`, `Field`, `Metric`, `Connection`, etc.). |
| `internal/tmdl/` | Lexer/parser TMDL → modelo. |
| `internal/catalog/` | Carga/validación TMDL, grafo de relaciones, vistas y búsqueda. |
| `internal/query/` | AST de la consulta semántica SQL y `Result`. |
| `internal/metrx/` | Lexer, parser y AST de Metrx (fase 1). |
| `internal/resolver/` | Consulta → SQL: métricas, joins BFS, fan-out, filtros y compilador Metrx → SQL. |
| `internal/planner/` | Claves y caché semántica con TTL. |
| `internal/dialect/` | Dialectos `duckdb` (sobre SQLite sin CGO), `sqlite`, `postgres`, `mysql`. |
| `internal/executor/` | Drivers `database/sql`, resolución de rutas y siembra desde CSV. |
| `internal/errs/` | Errores tipados con códigos estables (`MODEL_INVALID`, `INVALID_QUERY`, `ENTITY_NOT_FOUND`, `JOIN_IMPOSSIBLE`, `PARSE_ERROR`, `DB_ERROR`...). |
| `internal/rpc/` | `Server.Dispatch` y manejadores de los métodos JSON-RPC. |
| `examples/recipes/` | Modelo TMDL y datos de ejemplo usados por tests y por desktop. |

## Métodos RPC (`internal/rpc/server.go`)

`catalog.list`, `catalog.search`, `query.run`, `query.metrx`, `model.reload`, `connections.list`, `connections.test`, `connections.create`, `dialects.list`.

- Framing NDJSON: una petición o respuesta JSON por línea; soporta lotes y notificaciones.
- `catalog.search` acepta `{query}` o `{q}`; `query.metrx` acepta `{query}` o `{metrx}`; `model.reload` con `{tmdl}` llama a `ReloadTMDL` y sin él a `Reload`; `connections.test` acepta `{id}` o `{name}`.
- Errores de protocolo con códigos JSON-RPC (`-32700`, `-32600`, `-32601`, `-32602`, `-32603`) y errores de aplicación `-32000` con `{code, message, details}` del motor.
- Cualquier cambio en métodos, params o resultados debe mantenerse compatible con `clarify-hub-desktop` y `clarify-hub-web`.

## Invariantes y convenciones

- **TMDL**: carga recursiva de `.tmdl` (omite subdirectorios ocultos); `connections.tmdl` externo se aplica después de los modelos y sobrescribe conexiones con el mismo nombre. Conexión por defecto: `local` si existe; si no, la única configurada. Fuentes: `tabla`, `esquema.tabla`, `conexion.tabla` o `conexion.esquema.tabla`.
- **Credenciales**: nunca en TMDL; se leen de `passwordEnv`, luego `SEMANTIC_<CONEXION>_PASSWORD`, luego `SEMANTIC_PG_PASSWORD`/`SEMANTIC_POSTGRES_PASSWORD` o `SEMANTIC_MYSQL_PASSWORD`. `config/connections.tmdl` está ignorado por git.
- **Métricas Metrx**: una métrica `language: metrx` solo se usa desde Metrx; nunca por `Engine.Query`/`query.run`. Las métricas SQL (por defecto) sirven en ambos.
- **Recarga atómica**: si el TMDL nuevo es inválido, `Reload`/`ReloadTMDL` devuelven `ok: false` y conservan el catálogo anterior; al instalar un catálogo nuevo se limpia la caché. `ReloadTMDL` conserva las conexiones actuales.
- **Caché y timeout**: `Config.CacheTTL` 0 → 60 s por defecto, negativo desactiva; `QueryTimeout` <= 0 → 30 s.
- **SQL parametrizado**: mantén los argumentos separados del texto SQL (hay tests de parametrización).
- **Rutas**: relativas al cwd, a los directorios de los archivos de modelo y sus padres, y al directorio de `connections.tmdl`. `csvDir` siembra una tabla por `<nombre>.csv` solo si la tabla no existe.
- **Sin CGO**: no introduzcas dependencias que requieran `gcc`; el dialecto `duckdb` se ejecuta sobre SQLite en builds sin CGO.
- Comentarios, mensajes de error y documentación en español. Los códigos de error nuevos van en `internal/errs`.
- No subas `dist/`, `examples/data/*.duckdb`, `config/connections.tmdl` ni binarios.

## Tests

Tests colocados `*_test.go` por paquete. `pkg/engine` prueba el modelo de ejemplo de extremo a extremo (agregados, fan-out, multi-hop, granularidad temporal, parametrización, caché, recarga, conexiones, preview); `internal/rpc` cubre métodos, errores de protocolo, lotes/notificaciones y framing NDJSON; `internal/lsp` cubre framing, inicialización, diagnósticos de sintaxis/semántica, cambios incrementales, completion, hover, recarga y modo sin modelo; `internal/resolver`, `internal/metrx`, `internal/catalog`, `internal/tmdl`, `internal/dialect`, `internal/executor` y `cmd/engine-cli` tienen sus propias pruebas.

Verifica siempre con `go build ./...`, `go test ./...` y `go vet ./...` (con `CGO_ENABLED=0`).

## Documentación

- `README.md`: inicio rápido, API Go, CLI, LSP de Metrx y sidecar.
- `docs/TMDL.md`: sintaxis y reglas del subconjunto TMDL.
- `docs/METRX.md`: lenguaje Metrx fase 1, límites y errores.
- `ARQUITECTURA-MOTOR-SEMANTICO.md`: pipeline, componentes, IPC y roadmap.
