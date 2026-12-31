# semantic-engine

> Motor semántico de datos en **Go**: define entidades, métricas y relaciones en **TMDL** y consulta sin escribir SQL. Diseñado para embeberse como **librería** o exponerse vía **sidecar JSON-RPC por stdio**.

Proyecto privado de Clarify Hub. Los clientes viven en repositorios hermanos: **[clarify-hub-desktop](https://github.com/DosiDeveloper/clarify-hub-desktop)** (UI nativa en Rust con **GPUI Kit** que lanza este motor como proceso hijo y le habla por **JSON-RPC 2.0 sobre stdio**) y **[clarify-hub-web](https://github.com/DosiDeveloper/clarify-hub-web)** (explorador en React + TypeScript). El motor no necesita servidor HTTP ni puertos abiertos.

---

## Qué hace

- **Modelo semántico en TMDL**: entidades (tablas), campos, relaciones, métricas y segmentos en archivos `.tmdl` con declaraciones indentadas, `///` para documentación y bloques `` ``` `` para expresiones multilínea.
- **Metrx (fase 1)**: lenguaje de fórmulas y consultas `EVALUATE ...` con `SUMMARIZECOLUMNS`, `SUMMARIZE`, `FILTER`, `TOPN`, `CALCULATE`, `ALL`, `VAR`, `DEFINE MEASURE`, `ORDER BY`… que convive con las métricas SQL y se compila a SQL parametrizado. Sin inteligencia de tiempo.
- **Resolvedor**: convierte una consulta lógica (`gasto_total por producto`) en SQL con joins automáticos (BFS sobre el grafo de relaciones), detección de fan-out y filtros validados contra el catálogo.
- **Multi-DB**: DuckDB/SQLite local, Postgres y MySQL con dialectos intercambiables y drivers 100 % Go (sin CGO ni `gcc`).
- **Caché semántica**: TTL configurable por consulta/entidad y limpieza al recargar el modelo.
- **Formas de consumo**:
  - Librería Go (`pkg/engine`): `engine.New(cfg)` + `Query` / `QueryMetrx`.
  - Sidecar (`cmd/semantic-sidecar`): binario con JSON-RPC 2.0 por stdin/stdout (NDJSON).
  - LSP de Metrx (`cmd/metrx-lsp`): autocompletado, hover y diagnósticos de sintaxis/semántica para editores.

## Documentación

| Documento | Contenido |
|-----------|-----------|
| **[docs/TMDL.md](docs/TMDL.md)** | Subconjunto TMDL soportado: sintaxis, declaraciones, propiedades, conexiones, validación y recarga. |
| **[docs/METRX.md](docs/METRX.md)** | Lenguaje Metrx de fase 1: léxico, expresiones, consultas, funciones, límites y errores. |
| **[ARQUITECTURA-MOTOR-SEMANTICO.md](ARQUITECTURA-MOTOR-SEMANTICO.md)** | Visión de arquitectura, componentes, protocolo IPC y roadmap del motor. |
| **[README de clarify-hub-desktop](https://github.com/DosiDeveloper/clarify-hub-desktop)** | App de escritorio GPUI, comandos de compilación y editor TMDL. |
| **[README de clarify-hub-web](https://github.com/DosiDeveloper/clarify-hub-web)** | Explorador web React + TypeScript, modos mock/HTTP y contrato `ClarifyApi`. |

## Requisitos

- **Go 1.27** o superior (`go.mod` declara `go 1.27.0`).
- `CGO_ENABLED=0`: no hace falta `gcc`. SQLite se usa vía `modernc.org/sqlite` puro en Go; Postgres vía `pgx/v5`; MySQL vía `go-sql-driver/mysql`.

```bash
go build ./...
go test ./...
go vet ./...
```

---

## Estructura del proyecto

```text
semantic-engine/
├── cmd/
│   ├── engine-cli/              # CLI de desarrollo (cobra): validate, catalog, query, repl
│   ├── metrx-lsp/               # language server LSP (stdio) para Metrx
│   └── semantic-sidecar/        # sidecar JSON-RPC 2.0 por stdio (NDJSON)
├── pkg/
│   └── engine/                  # API pública: Config, Engine, Query, ReloadTMDL, ValidateModels…
├── internal/
│   ├── errs/                    # errores tipados con códigos estables
│   ├── model/                   # structs del dominio (Entity, Field, Metric, …)
│   ├── tmdl/                    # lexer/parser TMDL → modelo
│   ├── catalog/                 # carga/validación TMDL, grafo de relaciones, vistas de catálogo
│   ├── query/                   # AST de consulta semántica SQL y Result
│   ├── metrx/                   # lexer, parser y AST de Metrx (fase 1)
│   ├── lsp/                     # servidor LSP de Metrx: framing, protocolo, diagnóstico, completion y hover
│   ├── resolver/                # consulta → SQL: métricas, joins BFS, fan-out y compilador Metrx→SQL
│   ├── planner/                 # claves y caché semántica con TTL
│   ├── dialect/                 # dialectos: duckdb, postgres, mysql, sqlite
│   ├── executor/                # drivers database/sql, resolución de rutas y siembra de CSV
│   └── rpc/                     # manejadores JSON-RPC del sidecar
├── examples/
│   └── recipes/                 # modelo de ejemplo
│       ├── models/              # model.tmdl, connections.tmdl, relationships.tmdl, tables/*.tmdl
│       └── data/                # CSV de ejemplo: compras, productos, recetas, ingredientes…
├── config/
│   └── connections.example.tmdl # plantilla de conexiones
├── docs/
│   ├── TMDL.md
│   └── METRX.md
├── go.mod
├── go.sum
└── README.md
```

---

## Modelo TMDL

El modelo se carga desde un **directorio** (todos los `.tmdl` recursivos, en orden, omitiendo subdirectorios ocultos) o desde un **archivo `.tmdl`**. La sintaxis y todas las propiedades están en **[docs/TMDL.md](docs/TMDL.md)**.

### Conexiones y rutas

- Las conexiones pueden declararse **inline** en cualquier archivo del modelo (o dentro de un bloque `model`) o en un archivo externo `connections.tmdl` (`ConnectionsPath` / `--connections` / `CLARIFY_CONNECTIONS`).
- El archivo externo se aplica después de los modelos y sobrescribe conexiones con el mismo nombre.
- La conexión por defecto es `local` si existe; si no, la única conexión configurada. Las fuentes (`source`) pueden ser `tabla`, `esquema.tabla`, `conexion.tabla` o `conexion.esquema.tabla` (forma recomendada).
- Las credenciales nunca se escriben en TMDL: se leen de `passwordEnv`, luego `SEMANTIC_<CONEXION>_PASSWORD` y luego `SEMANTIC_PG_PASSWORD`/`SEMANTIC_POSTGRES_PASSWORD` (Postgres) o `SEMANTIC_MYSQL_PASSWORD` (MySQL).
- En conexiones locales, `csvDir` siembra una tabla por cada `<nombre>.csv` del directorio (solo si la tabla no existe). Las rutas relativas se resuelven desde el directorio de trabajo, los directorios de los archivos de modelo y sus padres, y el directorio del archivo de conexiones.

### Modelo de ejemplo (`examples/recipes/models/`)

Entidades `compra`, `producto`, `receta`, `ingrediente` y `receta_ingrediente`, conexión `local` con `csvDir: "../data"` y métricas SQL y Metrx (`ticket_metrx`, `unidades_por_compra_metrx`, `gasto_pan_metrx`, `precio_maximo_metrx`).

---

## Uso como librería

```go
import (
	"context"

	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

cfg := engine.Config{
	ModelsPath:      "./examples/recipes/models",
	ConnectionsPath: "./config/connections.tmdl", // opcional si hay conexiones inline
	// CacheTTL: 60*time.Second (0 = 60s por defecto; negativo desactiva la caché)
	// QueryTimeout: 30*time.Second (0 = 30s)
}
e, err := engine.New(cfg)
if err != nil { /* ... */ }
defer e.Close()

// Consulta semántica SQL
res, err := e.Query(ctx, engine.Query{
	Entity:     "compra",
	Metrics:    []string{"gasto_total", "ticket_promedio"},
	Dimensions: []string{"producto"},
	Filters:    []engine.Filter{{Field: "fecha", Op: ">=", Value: "2026-01-01"}},
	Limit:      10,
})

// Vista previa sin ejecutar
preview, err := e.Preview(ctx, q)

// Metrx (fase 1): Result con Language = "metrx" y el SQL compilado
metrxRes, err := e.QueryMetrx(ctx, `EVALUATE SUMMARIZECOLUMNS(
  producto[nombre], "Gasto", [gasto_total]
) ORDER BY [Gasto] DESC`)
previewMetrx, err := e.PreviewMetrx(ctx, `EVALUATE FILTER(compra, producto[nombre] = "Pan")`)

// Recarga en caliente: si falla, el catálogo anterior se conserva
res1 := e.Reload()                  // relee ModelsPath/ConnectionsPath desde disco
res2 := e.ReloadTMDL(contenidoTMDL) // valida y aplica un documento TMDL (conserva conexiones actuales)

// Catálogo, conexiones y validación
entidades := e.Catalog().Entities()
vista := e.Catalog().View()   // también Search(q) y FindField(term)
conexiones := e.Connections(ctx)
err = e.TestConnection(ctx, "local")
dialectos := e.Dialects()
n, err := engine.ValidateModels("./examples/recipes/models", "")
```

- `engine.Query` (alias de `internal/query.Query`): `Entity`, `Dimensions`, `Metrics`, `Filters`, `Segments`, `OrderBy`, `Limit`, `Offset`, `Connection`.
- `engine.Filter`: `Field`, `Op`, `Value` (`is_null`/`is_not_null` no necesitan valor).
- `engine.OrderBy`: `Field`, `Desc`.
- `Result`: `Columns`, `Rows`, `SQL`, `Language` (`"metrx"` solo en Metrx), `Cached`, `ElapsedMS` (`elapsed_ms`), `DurationMS` (`durationMs`).
- `PlanPreview`: `SQL`, `Args`, `Columns`, `Connection`, `Language`.
- `ReloadResult`: `{ok, entities?, error?, errors?}`; un TMDL inválido devuelve `ok: false` y conserva el catálogo.
- Errores: `*engine.Error` con `{code, message, details}`; `engine.FormatError(err)` produce un texto legible. Códigos en `internal/errs` (`MODEL_INVALID`, `INVALID_QUERY`, `ENTITY_NOT_FOUND`, `FIELD_NOT_FOUND`, `METRIC_NOT_FOUND`, `JOIN_IMPOSSIBLE`, `PARSE_ERROR`, `CONNECTION_NOT_FOUND`, `DB_ERROR`, …).

### Metrx en el modelo

```tmdl
table compra
	source: local.main.compras
	column total
		dataType: double

	measure ticket_metrx = DIVIDE(SUM(compra[total]), COUNTROWS(compra))
		language: metrx
	measure gasto_pan_metrx = CALCULATE(SUM(compra[total]), producto[nombre] = "Pan")
		language: metrx
```

Una medida `language: sql` (por defecto) se puede usar desde consultas SQL y desde Metrx (`[medida]`); una medida `language: metrx` solo se usa desde Metrx y no puede pedirse por `Engine.Query`/`query.run`. Véase **[docs/METRX.md](docs/METRX.md)**.

---

## CLI (`engine-cli`)

Flags globales (persistentes):

| Flag | Descripción |
|------|-------------|
| `--models`, `-m` | Directorio o archivo `.tmdl` de modelos. Por defecto: `CLARIFY_MODELS`, o el primer directorio existente entre `models` y `examples/recipes/models`, o `models`. |
| `--connections`, `-c` | Archivo `connections.tmdl` (opcional). Por defecto: `CLARIFY_CONNECTIONS`, o `config/connections.tmdl`, o `examples/recipes/connections.tmdl`, o ninguno. |

Comandos:

```bash
# Validar modelo y conexiones (acepta ruta posicional; si no, usa --models)
go run ./cmd/engine-cli validate examples/recipes/models

# Listar o buscar en el catálogo; --json devuelve CatalogView
go run ./cmd/engine-cli catalog --models examples/recipes/models --search gasto
go run ./cmd/engine-cli catalog --json

# Consulta semántica SQL
go run ./cmd/engine-cli query --models examples/recipes/models \
  --entity compra --metric gasto_total --metric ticket_promedio --dimension producto \
  --filter "fecha>=2026-01-01" --order "gasto_total:desc" --limit 10 --show-sql

# Vista previa del SQL sin ejecutar (PlanPreview en --json)
go run ./cmd/engine-cli query --models examples/recipes/models \
  --entidad compra --metrica gasto_total --por producto --sql

# Consulta Metrx (--sql muestra el SQL compilado; --show-sql lo imprime al ejecutar)
go run ./cmd/engine-cli query --models examples/recipes/models \
  --metrx 'EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total]) ORDER BY [Gasto] DESC' --show-sql
```

Flags de `query`:

| Flag (alias español) | Descripción |
|----------------------|-------------|
| `--entity`, `-e` (`--entidad`) | Entidad base (obligatoria en consulta SQL; no se usa con `--metrx`). |
| `--metric`, `-M` (`--metrica`) | Métrica a calcular (repetible). |
| `--dimension`, `-D` (`--por`) | Dimensión o campo (repetible; admite `producto.categoria` y `fecha:month`). |
| `--filter`, `-f` (`--filtro`) | Filtro repetible con formato `campo op valor` (operadores simbólicos `=`, `!=`, `<>`, `>=`, `<=`, `>`, `<`, o palabras `contains`, `not_contains`, `starts_with`, `ends_with`, `like`, `not_like`, `in`, `not_in`, `between`, `is_null`, `is_not_null`; `in`/`not_in`/`between` separan valores por coma). |
| `--segment`, `-s` | Segmento predefinido de la entidad (repetible). |
| `--order` (`--orden`) | Orden repetible `campo[:desc]` o `campo desc/asc` (también `descendente`/`ascendente`). |
| `--limit`, `--offset` | Límite y desplazamiento de filas. |
| `--connection` | Conexión a usar (opcional; por defecto la resuelta por la fuente). |
| `--json` | Devuelve el `Result`/`PlanPreview`/vista de catálogo completo en JSON. |
| `--sql` | Solo vista previa: imprime el SQL resuelto sin ejecutarlo (argumentos por stderr; con `--json`, `PlanPreview` JSON). |
| `--show-sql` | Imprime el SQL ejecutado en `stderr` tras mostrar el resultado. |
| `--metrx` | Consulta Metrx (`EVALUATE ...`); ignora los flags de consulta SQL. |

Sin `--json`, el resultado se imprime como tabla y por `stderr` se muestra `(N filas · M ms · caché: sí|no)`. Los errores tipados se formatean con código y lista de detalles.

### REPL (`repl`)

`engine-cli repl` abre una sesión interactiva para cargar modelos TMDL con sus fuentes/conexiones y generar o ejecutar consultas Metrx:

```bash
go run ./cmd/engine-cli repl --models examples/recipes/models
```

```text
semantic> :gen compra | gasto_total, ticket_metrx
semantic> EVALUATE FILTER(compra, compra[total] >= 60)
semantic> :sql EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total])
semantic> :load examples/recipes/models
semantic> :quit
```

Cualquier línea que no empiece por `:` o `.` se ejecuta como consulta Metrx (`EVALUATE ...`). Para consultas multilínea, termina las líneas intermedias con `\` o deja paréntesis/llaves sin cerrar. Al iniciar intenta cargar `--models`/`--connections`; si falla, muestra un aviso y permite cargar otro modelo con `:load`.

| Comando | Descripción |
|---------|-------------|
| `:load <modelo> [conexiones]` | Carga un directorio o archivo `.tmdl` con sus fuentes y conexiones (si se omite `[conexiones]` y el modelo es un archivo, detecta `connections.tmdl` hermano). Las conexiones locales con `csvDir` siembran sus CSV al abrirse. |
| `:reload` | Relee el modelo actual desde disco (atómico: si falla conserva el catálogo). |
| `:tmdl <archivo>` | Aplica un documento TMDL en caliente con `ReloadTMDL` (conserva las conexiones actuales salvo que el documento las redefina). |
| `:catalog [texto]` | Lista o busca entidades, métricas y dimensiones. |
| `:conns` / `:test <conexión>` | Lista conexiones y su estado; prueba una conexión (abre la BD y siembra CSV). |
| `:gen <entidad> [dims] [\| métricas]` | Genera una consulta Metrx desde el catálogo y la ejecuta. Sin dimensiones usa la relación/defecto de la entidad; sin métricas usa todas las de la entidad. Admite `producto[nombre]`, `producto.nombre`, `producto` y métricas `nombre`, `[nombre]` o `entidad.nombre`. |
| `:sql [metrx]` / `:run [metrx]` | Compila a SQL sin ejecutar (`PreviewMetrx`) o ejecuta (`QueryMetrx`); sin argumento usan la última consulta generada/ejecutada. |
| `:status` | Muestra modelo, conexiones y entidades cargadas. |
| `:help` / `:quit` | Ayuda y salida (también `:exit`, `:salir`; EOF sale). |

Ejemplos de `:gen`:

```text
:gen compra                                   # producto[nombre] + todas las métricas de compra
:gen compra producto[categoria] | ticket_metrx
:gen producto | precio_promedio, precio_maximo_metrx
```

La carga de un modelo inválido o inexistente muestra el error y conserva el modelo anterior. `:load` acepta rutas con espacios entre comillas.

---

## LSP de Metrx (`cmd/metrx-lsp`)

`metrx-lsp` es el **Language Server Protocol** del lenguaje de consultas Metrx. Habla JSON-RPC 2.0 con framing `Content-Length` por `stdin`/`stdout`; los logs van a `stderr`. No necesita dependencias externas ni Node.

```bash
go build -o metrx-lsp ./cmd/metrx-lsp
./metrx-lsp --models examples/recipes/models
```

| Flag | Descripción |
|------|-------------|
| `--models` | Directorio o archivo `.tmdl` de modelos. Si se omite usa `CLARIFY_MODELS`; si tampoco existe, busca `models` y `examples/recipes/models` (y variantes bajo `clarify-hub-semantic-engine/` o `semantic-engine/`) desde el directorio actual y el del ejecutable, subiendo por sus ancestros. |
| `--connections` | Archivo `connections.tmdl`. Si se omite usa `CLARIFY_CONNECTIONS` y luego busca `config/connections.tmdl` o `examples/recipes/connections.tmdl` con el mismo criterio. Si no hay archivo, valen las conexiones inline del modelo. |
| `--stdio` | Aceptado por compatibilidad con editores; el transporte siempre es stdio. |
| `--version` | Muestra la versión y sale. |

Si no se encuentra modelo o falla su carga, el servidor arranca igualmente en **modo solo sintaxis**: diagnostica errores de `internal/metrx`, sugiere palabras clave y funciones, y avisa por `stderr` cómo pasar `--models`. No ejecuta consultas ni abre bases de datos: la validación semántica usa `Engine.PreviewMetrx` (compila a SQL sin ejecutar).

### Capacidades

| Capacidad | Comportamiento |
|-----------|----------------|
| `textDocumentSync` | Sincronización incremental (`change: 2`) con `openClose` y `save`; también acepta cambios de documento completo. `positionEncoding` es `utf-8`. |
| `textDocument/publishDiagnostics` | Se publican al abrir, cambiar, guardar y cerrar (al cerrar se limpian). Sin modelo solo hay errores de sintaxis (`PARSE_ERROR`); con modelo se añaden los errores semánticos del motor (`FIELD_NOT_FOUND`, `METRIC_NOT_FOUND`, `ENTITY_NOT_FOUND`, `INVALID_QUERY`, `JOIN_IMPOSSIBLE`…). El rango señala la línea/columna del error de sintaxis o la referencia culpable (`entidad[campo]`, `[medida]`, nombre citado en el mensaje) y, si no se localiza, el primer token. Un documento vacío no genera diagnósticos. |
| `textDocument/completion` | Según el contexto léxico: dentro de `entidad[` sugiere los **campos** de esa entidad; dentro de `[` sugiere **medidas** del catálogo, medidas locales de `DEFINE MEASURE` y alias de salida de `SUMMARIZE`/`SUMMARIZECOLUMNS`; en el resto sugiere palabras clave, funciones, entidades y medidas (estas se insertan como `[medida]`). No sugiere nada dentro de cadenas ni comentarios. |
| `textDocument/hover` | Documentación Markdown de entidades, campos (`producto[nombre]`), medidas (fórmula y lenguaje SQL/Metrx), medidas locales, alias de salida, funciones (firma y descripción) y palabras clave. |
| `workspace/executeCommand` | `metrx.reloadModel` relee el modelo desde disco y devuelve `{ok, entities?, error?, errors?}`; después recalcula los diagnósticos de todos los documentos abiertos. |
| Recarga automática | Guardar un `.tmdl` o recibir `workspace/didChangeWatchedFiles` recarga el modelo (atómico: si falla conserva el catálogo) y republica diagnósticos. |

### Configuración en editores

Cualquier cliente LSP que sepa lanzar un servidor por stdio sirve. Ejemplo con el cliente integrado de Neovim:

```lua
vim.lsp.start({
  name = "metrx-lsp",
  cmd = {
    "metrx-lsp",
    "--models", vim.fn.expand("~/proyecto/models"),
  },
  root_dir = vim.fn.getcwd(),
})
```

Asocia los archivos `.metrx` (o el `filetype` que uses para tus consultas) a ese cliente. En VS Code puedes usar una extensión genérica de clientes LSP o una extensión propia que lance `metrx-lsp --models <ruta>`; el servidor no requiere opciones de inicialización.

---

## Sidecar JSON-RPC (`cmd/semantic-sidecar`)

Compilación y ejecución:

```bash
go build -o semantic-sidecar ./cmd/semantic-sidecar
echo '{"jsonrpc":"2.0","id":1,"method":"catalog.list"}' | ./semantic-sidecar
```

Para la app de escritorio (repo hermano `clarify-hub-desktop`, clonado en el mismo directorio padre), el binario se coloca en `clarify-hub-desktop/binaries/semantic-sidecar-x86_64-pc-windows-msvc.exe` (desde la raíz del motor: `go build -o ..\clarify-hub-desktop\binaries\semantic-sidecar-x86_64-pc-windows-msvc.exe ./cmd/semantic-sidecar`). Ese binario no se versiona (el `.gitignore` del escritorio ignora `binaries/*` salvo `.gitkeep`). El escritorio lo busca en `CLARIFY_SIDECAR`, junto al ejecutable de la app, en su carpeta `binaries/` o en la caché local de descargas; si no lo encuentra, lo descarga desde GitHub Releases.

### Release alpha y descarga desde el escritorio

Las releases de GitHub del repo publican el sidecar para Windows x64 con estos assets:

- `semantic-sidecar-x86_64-pc-windows-msvc.exe`: binario compilado con `CGO_ENABLED=0` (sin `gcc`).
- `semantic-sidecar-x86_64-pc-windows-msvc.exe.sha256`: hash SHA-256 en formato `sha256sum` (`<hex>  <archivo>`).

Compilación local del asset de release:

```powershell
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
New-Item -ItemType Directory -Force dist | Out-Null
go build -trimpath -ldflags="-s -w" -o dist\semantic-sidecar-x86_64-pc-windows-msvc.exe .\cmd\semantic-sidecar
(Get-FileHash dist\semantic-sidecar-x86_64-pc-windows-msvc.exe -Algorithm SHA256).Hash.ToLower() + "  semantic-sidecar-x86_64-pc-windows-msvc.exe" | Set-Content -Encoding ASCII dist\semantic-sidecar-x86_64-pc-windows-msvc.exe.sha256
```

Al arrancar, `clarify-hub-desktop` (`src/rpc/install.rs`) resuelve el sidecar en este orden:

1. `CLARIFY_SIDECAR` (ruta explícita; no descarga).
2. `semantic-sidecar.exe` junto al ejecutable de la app.
3. Binarios de desarrollo en `binaries/` del crate.
4. Caché local `%LOCALAPPDATA%\ClarifyHub\bin\semantic-sidecar.exe` (o `CLARIFY_SIDECAR_CACHE` si se define).
5. Si no existe ninguno, consulta `https://api.github.com/repos/DosiDeveloper/clarify-hub-semantic-model/releases`, elige la release más reciente no borrador que contenga ambos assets (incluye prereleases como `v0.1.0-alpha`), descarga el `.sha256` y el `.exe`, verifica el hash SHA-256, escribe el binario de forma atómica en la caché y lo ejecuta como proceso hijo.

La release alpha actual es **[`v0.1.0-alpha`](https://github.com/DosiDeveloper/clarify-hub-semantic-model/releases/tag/v0.1.0-alpha)**.

### Flags y descubrimiento

| Flag | Default / variable de entorno |
|------|-------------------------------|
| `--models` | `CLARIFY_MODELS`; si no, busca desde el directorio actual y sus ancestros, y desde el directorio del ejecutable y sus ancestros: `models`, `examples/recipes/models`, `clarify-hub-semantic-engine/models`, `clarify-hub-semantic-engine/examples/recipes/models`, `semantic-engine/...` (el primer directorio debe contener algún `.tmdl`). |
| `--connections` | `CLARIFY_CONNECTIONS`; si no, busca `config/connections.tmdl`, `examples/recipes/connections.tmdl` y sus variantes bajo `clarify-hub-semantic-engine/` o `semantic-engine/`. Si no encuentra archivo, no usa conexiones externas (las inline del modelo siguen valiendo). |
| `--cache-ttl` | `60s`; un valor negativo desactiva la caché. |
| `--query-timeout` | `30s` por consulta. |

Si no se encuentra ningún modelo, el sidecar crea un directorio temporal con `model.tmdl` (`model empty`) y arranca con catálogo vacío; la UI puede enviar el modelo después con `model.reload` (`{"tmdl": "..."}`). Los logs van a `stderr`; las respuestas y peticiones JSON-RPC van por `stdout`/`stdin` como **NDJSON** (un mensaje JSON por línea). Se admiten notificaciones (sin `id`, no responden) y lotes JSON (array).

### Métodos

| Método | Parámetros | Resultado |
|--------|------------|-----------|
| `catalog.list` | — | `CatalogView`: `{"entities":[{"name","label","description","source","metrics":[{"name","label","formula","language","description"}],"dimensions":[{"name","label","field"}]}]}`. |
| `catalog.search` | `{"query": "..."}` o `{"q": "..."}` | `CatalogView` filtrado por nombre/etiqueta/descripción de entidad, métrica o dimensión (sin texto devuelve todo). |
| `query.run` | `Query` JSON, o `{"query": {...}}` | `Result`: `{columns, rows, sql, cached, elapsed_ms, durationMs}` (`language` solo en Metrx). |
| `query.metrx` | `{"query": "EVALUATE ..."}` o `{"metrx": "EVALUATE ..."}` | `Result` con `language: "metrx"`, `sql` compilado, `columns`, `rows`, `cached`, `elapsed_ms`, `durationMs`. |
| `model.reload` | Opcional `{"tmdl": "..."}` | `ReloadResult` `{ok, entities?, error?, errors?}`. Sin `tmdl` (o sin parámetros) relee desde disco; con `tmdl` valida el documento como `<editor>` y conserva las conexiones actuales salvo que se redefinan. Un TMDL inválido devuelve `ok: false` **como resultado normal**, no como error JSON-RPC, y conserva el catálogo anterior. |
| `connections.list` | — | `{"connections":[{"id","name","kind","status"}]}` (estado `ok`/`error`/`sin probar`). |
| `connections.test` | `{"id": "..."}` o `{"name": "..."}` | `{"ok": true}` o error tipado; guarda el estado de la conexión. |
| `connections.create` | `CreateConnectionInput`: `{"name","kind","path?","host?","port?","dbname?","user?","passwordEnv?","sslMode?","csvDir?","seed?"}` | `ConnectionInfo` `{id,name,kind,status}`. Extensión local en tiempo de ejecución (no persiste en TMDL); `kind` admite `duckdb`, `sqlite`, `postgres`, `postgresql`, `mysql`, `mariadb`; completa valores por defecto (`path: ":memory:"` en locales; `host: "localhost"`, `dbname = name`, `user: "app"` en remotas). |
| `dialects.list` | — | `{"dialects":["duckdb","postgres","mysql","sqlite"]}`. |

### Errores

Formato de error JSON-RPC: `{"code": <int>, "message": "...", "details": {"code": "<CÓDIGO>", "details": ...}}`.

| Código JSON-RPC | Cuándo |
|-----------------|--------|
| `-32700` | JSON inválido. |
| `-32600` | Petición inválida (p. ej. falta `method`, lote vacío). |
| `-32601` | `METHOD_NOT_FOUND`: método no soportado. |
| `-32602` | Parámetros inválidos (`INVALID_REQUEST`, `INVALID_QUERY`, `INVALID_CONFIG`, `PARSE_ERROR`). |
| `-32603` | `INTERNAL`. |
| `-32000` | Resto de errores de aplicación (`MODEL_INVALID`, `ENTITY_NOT_FOUND`, `FIELD_NOT_FOUND`, `METRIC_NOT_FOUND`, `DIMENSION_NOT_FOUND`, `SEGMENT_NOT_FOUND`, `JOIN_IMPOSSIBLE`, `INVALID_FILTER`, `CONNECTION_NOT_FOUND`, `CONNECTION_EXISTS`, `DB_TIMEOUT`, `DB_ERROR`). |

Los errores de sintaxis de Metrx responden `-32602` con `details.code = "PARSE_ERROR"` y `details.details = {"line", "column", "offset"}`.

Ejemplos:

```json
{"jsonrpc":"2.0","id":1,"method":"catalog.search","params":{"query":"gasto"}}
{"jsonrpc":"2.0","id":2,"method":"query.run","params":{"entity":"compra","metrics":["gasto_total"],"dimensions":["producto"],"filters":[{"field":"fecha","op":">=","value":"2026-01-01"}]}}
{"jsonrpc":"2.0","id":3,"method":"query.metrx","params":{"query":"EVALUATE SUMMARIZECOLUMNS(producto[nombre], \"Gasto\", [gasto_total]) ORDER BY [Gasto] DESC"}}
{"jsonrpc":"2.0","id":4,"method":"model.reload","params":{"tmdl":"model editor\nconnection local\n\ttype: duckdb\n\tpath: :memory:"}}
```

---

## Ejemplos rápidos

```bash
# Catálogo de ejemplo
go run ./cmd/engine-cli catalog --models examples/recipes/models

# SQL semántico con filtro y join automático
go run ./cmd/engine-cli query --models examples/recipes/models \
  --entity compra --metric gasto_total --dimension producto \
  --filter "fecha>=2026-01-01" --order "gasto_total:desc"

# Metrx: gasto y ticket por producto
go run ./cmd/engine-cli query --models examples/recipes/models \
  --metrx 'EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total], "Ticket", [ticket_metrx]) ORDER BY [Gasto] DESC'

# Metrx: detalle filtrado
go run ./cmd/engine-cli query --models examples/recipes/models \
  --metrx 'EVALUATE FILTER(compra, compra[total] >= 60)'
```

Resultados de referencia con los CSV de ejemplo (cubiertos por `pkg/engine/metrx_test.go`): la consulta Metrx de gasto y ticket por producto sin filtro de fecha devuelve 5 filas, con `Pan` en `Gasto = 170.5` y `Ticket = 42.625`; la consulta SQL de ejemplo con `--filter "fecha>=2026-01-01"` devuelve `Pan` con `145.5` como mayor gasto. Más ejemplos en **[docs/METRX.md](docs/METRX.md)**.

---

## Consumo desde otro repo privado (GOPRIVATE)

```bash
export GOPRIVATE=github.com/dosideveloper/*
export GONOSUMDB=github.com/dosideveloper/*
# Autenticación: SSH key o PAT con scope repo
go get github.com/dosideveloper/semantic-engine@latest
```

---

## Desarrollo

```bash
go build ./...
go test ./...
go vet ./...
```

Los clientes viven en repositorios hermanos:

- **Escritorio** (`clarify-hub-desktop`): se verifica y compila con `.\scripts\build.ps1 check`, `.\scripts\build.ps1 test` y `.\scripts\build.ps1 build`. El sidecar debe recompilarse tras cambios en el motor para que el roundtrip real del escritorio use el binario actualizado.
- **Web** (`clarify-hub-web`): `npm install`, `npm run build` y `npm run test:smoke` (smoke E2E en jsdom contra el mock; el modo HTTP requiere un puente HTTP→JSON-RPC externo).

---

Made in Venezuela 🇻🇪
