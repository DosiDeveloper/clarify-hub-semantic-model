# Arquitectura: Motor Semántico de Datos (backend Go)

**Documento principal del motor.** Los clientes viven en repositorios hermanos: **Clarify Hub Desktop** (**[clarify-hub-desktop](https://github.com/DosiDeveloper/clarify-hub-desktop)**), UI nativa en Rust sobre **GPUI Kit** y cliente JSON-RPC del sidecar, y **Clarify Hub Web** (**[clarify-hub-web](https://github.com/DosiDeveloper/clarify-hub-web)**), explorador React + TypeScript con el mismo contrato.

**Stack**: Go (motor) · sidecar Go con JSON-RPC 2.0 por stdio (NDJSON) · TMDL como formato de modelo · **Metrx** (fase 1) como lenguaje de fórmulas/consultas · SQLite local embebido (`duckdb`/`sqlite`) + Postgres/MySQL remotos.

**Objetivo**: Motor semántico construido desde cero, embebible como librería Go y consumible por cualquier cliente (la app de escritorio lo lanza como proceso hijo) sin servidor HTTP ni puertos abiertos.

Documentos relacionados:

- **[docs/TMDL.md](docs/TMDL.md)**: subconjunto TMDL soportado (declaraciones, propiedades, conexiones, validación y recarga).
- **[docs/METRX.md](docs/METRX.md)**: lenguaje Metrx de fase 1 (léxico, expresiones, tablas, funciones, límites y errores).
- **[README.md](README.md)**: inicio rápido, API pública, CLI y métodos RPC.

---

## 1. Resumen de decisiones

| Aspecto | Decisión |
|---------|----------|
| Lenguaje del motor | **Go** 1.27, `CGO_ENABLED=0` (sin `gcc`) |
| Forma de embebido | Motor como **librería importable** (`pkg/engine`); expuesto vía **sidecar** (`cmd/semantic-sidecar`) con IPC **stdio JSON-RPC 2.0** (NDJSON) |
| Modelo semántico | Archivos **TMDL** (`.tmdl`) cargados por `internal/tmdl` + `internal/catalog` |
| Lenguaje de consulta | **SQL semántico** (consulta estructurada `Query`) y **Metrx** (fase 1, conviven; sin inteligencia de tiempo) |
| Base de datos | **Multi-DB**: local (`sqlite` puro en Go; `duckdb` se ejecuta sobre SQLite con dialecto SQLite en builds sin CGO) + `postgres`/`mysql` remotos |
| Datos | **Local + remoto**: archivos SQLite, siembra desde CSV (`csvDir`) y conexiones a BDs remotas |
| Entradas de consulta | **CLI** (`cmd/engine-cli`, desarrollo) + **JSON-RPC** (sidecar) + **API Go** + **LSP** (`cmd/metrx-lsp`, editores) |
| UI de escritorio | **Clarify Hub Desktop**: Rust + GPUI Kit (sin WebView, sin Node) en el repo hermano `clarify-hub-desktop` |
| UI web | **Clarify Hub Web**: React 18 + TypeScript + Vite en el repo hermano `clarify-hub-web` (mock en memoria o cliente JSON-RPC HTTP) |

---

## 2. Arquitectura del motor

El motor es un binario Go (sidecar) que expone JSON-RPC por stdio. La app de escritorio (GPUI) lanza el sidecar como proceso hijo y habla con él por stdin/stdout; aquí solo se describe el contrato IPC.

```mermaid
flowchart TB
    subgraph Consumer["Consumidor del contrato IPC"]
        UI["Clarify Hub Desktop (Rust + GPUI Kit)<br/>o cualquier cliente JSON-RPC"]
    end

    subgraph Sidecar["Go sidecar (binario compilado)"]
        RPC["cmd/semantic-sidecar<br/>loop stdio JSON-RPC (NDJSON)"]
        subgraph EngineAPI["pkg/engine — API pública"]
            EQuery["Engine.Query / QueryMetrx / Preview / PreviewMetrx"]
            ECat["Engine.Catalog / Reload / ReloadTMDL"]
            EConn["Engine.Connections / TestConnection / CreateConnection"]
        end
        subgraph Internals["internal/ — implementación"]
            Model["model/"]
            TMDL["tmdl/"]
            Catalog["catalog/"]
            Query["query/"]
            Metrx["metrx/"]
            Resolver["resolver/"]
            Planner["planner/"]
            Dialect["dialect/"]
            Executor["executor/"]
        end
        RPC --> EngineAPI
        EngineAPI --> Internals
    end

    subgraph Drivers["Drivers de BD (database/sql)"]
        SQLite[("SQLite local<br/>modernc.org/sqlite")]
        Postgres[("Postgres remoto<br/>pgx/v5")]
        MySQL[("MySQL remoto<br/>go-sql-driver/mysql")]
    end

    UI <-->|"stdio JSON-RPC 2.0<br/>stdin / stdout (NDJSON)"| RPC
    Executor --> SQLite
    Executor --> Postgres
    Executor --> MySQL

    style Consumer fill:#e8f4fd,stroke:#2d89ef
    style Sidecar fill:#e6f5e6,stroke:#28a745
    style Drivers fill:#fff4e6,stroke:#fd7e14
```

**Claves del embebido:**

- **Dentro del sidecar**: el motor es una librería importada (sin servidor HTTP interno). `engine.New(cfg)` + `Query`/`QueryMetrx`.
- **IPC**: stdio JSON-RPC 2.0, una línea JSON por mensaje (NDJSON). El consumidor lanza el binario como proceso hijo; peticiones por stdin, respuestas por stdout, logs por stderr. Cero puertos abiertos. Se admiten notificaciones (sin `id`, sin respuesta) y lotes JSON (array).
- **Empaquetado del binario**: compilación multiplataforma con `go build`; las releases de GitHub publican `semantic-sidecar-x86_64-pc-windows-msvc.exe` y su `.sha256` (ver [releases](https://github.com/DosiDeveloper/clarify-hub-semantic-model/releases)). En desarrollo el escritorio lo busca en su carpeta `binaries/`; si no existe, lo descarga desde la última release no borrador, verifica el SHA-256 y lo guarda en `%LOCALAPPDATA%\ClarifyHub\bin\` (ver [README del escritorio](https://github.com/DosiDeveloper/clarify-hub-desktop)).

### 2.1. Pipeline de una consulta

Consulta SQL semántica (`Query` estructurada):

```mermaid
flowchart LR
    Q["Query<br/>{entity, metrics, dimensions,<br/>filters, segments, orderBy, limit}"] --> Cache{"¿En caché?"}
    Cache -- sí --> Return["Result<br/>(cached: true)"]
    Cache -- no --> Cat["Catálogo<br/>grafo de entidades y relaciones"]
    Cat --> Res["Resolver<br/>métricas SQL · joins BFS<br/>fan-out · filtros/segmentos"]
    Res --> SQL["SQL + args<br/>con placeholders del dialecto"]
    SQL --> Dialect["Dialecto efectivo<br/>duckdb/sqlite · postgres · mysql"]
    Dialect --> Exec["Executor<br/>(database/sql)"]
    Exec --> Store["Caché semántica<br/>(TTL)"]
    Exec --> Result["Result<br/>(columns, rows, sql, elapsed_ms, durationMs)"]
    Result --> Return

    style Res fill:#f9d6ff,stroke:#9b59b6
    style Cache fill:#fff9c4,stroke:#f9a825
```

Consulta **Metrx** (`EVALUATE ...`):

```mermaid
flowchart LR
    M["Texto Metrx"] --> Lex["internal/metrx<br/>lexer · parser · AST"]
    Lex --> Scope["Resolver Metrx<br/>DEFINE MEASURE · [medida]<br/>inferencia de entidad base"]
    Scope --> Plan["Compilación a plan SQL<br/>joins BFS · agregados filtrados<br/>FILTER/SUMMARIZE/TOPN/CALCULATE"]
    Plan --> SQLM["SQL + args"]
    SQLM --> DialectM["Dialecto efectivo"] --> ExecM["Executor"] --> ResultM["Result<br/>language: metrx"]
```

### 2.2. Dependencias entre componentes

```mermaid
graph TD
    Engine["pkg/engine"] --> Catalog["internal/catalog"]
    Engine --> Resolver["internal/resolver"]
    Engine --> Executor["internal/executor"]
    Engine --> Planner["internal/planner"]
    Engine --> Query["internal/query"]
    Catalog --> Model["internal/model"]
    Catalog --> TMDL["internal/tmdl"]
    Catalog --> Metrx["internal/metrx"]
    Resolver --> Model
    Resolver --> Query
    Resolver --> Metrx
    Resolver --> Dialect["internal/dialect"]
    Resolver --> Err["internal/errs"]
    Executor --> Dialect
    Executor --> Model
    RPC["internal/rpc"] --> Engine
    RPC --> Err
    CLI["cmd/engine-cli"] --> Engine
    Sidecar["cmd/semantic-sidecar"] --> RPC
    LSP["cmd/metrx-lsp"] --> LSPkg["internal/lsp"]
    LSPkg --> Engine
    LSPkg --> Metrx

    style Engine fill:#c8e6c9,stroke:#2e7d32
    style Resolver fill:#f9d6ff,stroke:#9b59b6
```

---

## 3. Estructura del repositorio (motor)

Solo el backend Go y su documentación. Los clientes viven en repositorios hermanos: `../clarify-hub-desktop` (ver su [README](https://github.com/DosiDeveloper/clarify-hub-desktop)) y `../clarify-hub-web` (ver su [README](https://github.com/DosiDeveloper/clarify-hub-web)).

```text
semantic-engine/
├── cmd/
│   ├── semantic-sidecar/        # main.go: flags + descubrimiento + loop stdio JSON-RPC
│   ├── metrx-lsp/               # language server LSP (stdio) para Metrx
│   └── engine-cli/              # CLI de desarrollo (cobra): validate, catalog, query, repl
├── pkg/
│   └── engine/                  # API pública importable
│       ├── engine.go            # New, Query, Preview, QueryMetrx, PreviewMetrx, Catalog, Reload, ReloadTMDL…
│       └── types.go             # Config, PlanPreview, ReloadResult, ConnectionInfo, CreateConnectionInput
├── internal/
│   ├── errs/                    # errores tipados con códigos estables
│   ├── model/                   # structs del dominio (Entity, Field, Relation, Metric, Segment, Connection)
│   ├── tmdl/                    # lexer/parser TMDL → structs del modelo
│   ├── catalog/                 # carga/validación TMDL, grafo de relaciones, conexiones, vistas de catálogo
│   ├── query/                   # AST de consulta SQL semántica (Query, Filter, OrderBy, Result)
│   ├── metrx/                   # lexer, parser y AST de Metrx (fase 1)
│   ├── lsp/                     # servidor LSP de Metrx (stdio): framing, diagnóstico, completion y hover
│   ├── resolver/                # consulta → SQL + compilador Metrx → SQL (joins BFS, fan-out, agregados)
│   ├── planner/                 # claves y caché semántica con TTL (planner.Key, planner.MetrxKey)
│   ├── dialect/                 # dialectos: duckdb, postgres, mysql, sqlite
│   ├── executor/                # Manager database/sql, drivers, resolución de rutas y siembra CSV
│   └── rpc/                     # loop y manejadores JSON-RPC del sidecar
├── examples/
│   ├── recipes/
│   │   ├── models/              # model.tmdl, connections.tmdl, relationships.tmdl, tables/*.tmdl
│   │   ├── connections.tmdl     # conexiones externas de ejemplo (equivalente a config/connections.tmdl)
│   │   └── data/                # compras.csv, productos.csv, recetas.csv, ingredientes.csv, receta_ingredientes.csv
├── config/
│   └── connections.example.tmdl # plantilla de conexiones local/remotas
├── docs/
│   ├── TMDL.md                  # referencia del subconjunto TMDL
│   └── METRX.md                 # referencia de Metrx fase 1
├── go.mod
├── go.sum
├── README.md
└── ARQUITECTURA-MOTOR-SEMANTICO.md
```

> No existe un directorio `models/` versionado en el repo: ese es el nombre por defecto que buscan la CLI y el sidecar para el modelo del usuario. El modelo de ejemplo está en `examples/recipes/models/`.

---

## 4. Componentes clave

### 4.1. Modelo de dominio y parser TMDL — `internal/model` + `internal/tmdl`

`internal/tmdl` parsea archivos `.tmdl` mediante un árbol de indentación (espacios o tabuladores; tabulador = 4 columnas), comentarios `//`, documentación `///`, bloques multilínea con triple backtick, nombres entre comillas y alias de propiedades (camelCase/snake_case/español). Produce structs de `internal/model`:

- `Entity`: nombre, etiqueta, descripción, fuente (`tabla`, `esquema.tabla`, `conexion.tabla` o `conexion.esquema.tabla`), campos, relaciones, métricas y segmentos.
- `Field`: nombre, tipo (`string|int|float|date|bool`; el TMDL acepta `int64`, `double`, `decimal`, `dateTime`, `boolean`, etc. y se normalizan), etiqueta y descripción.
- `Metric`: nombre, `Formula` (SQL) **o** `Metrx`, etiqueta, descripción, formato y dependencias; `Language()` devuelve `"sql" | "metrx"`.
- `Segment`: condición predefinida para filtrar filas de la entidad.
- `Connection`: tipo (`duckdb`, `sqlite`, `postgres`, `mysql`), `path`, `host`, `port`, `dbname`, `user`, `passwordEnv`, `sslMode`, `csvDir`, `seed`.
- `Relation`: se declara en TMDL con `fromColumn`/`toColumn` y cardinalidades (`fromCardinality`/`toCardinality`); el catálogo lo convierte en aristas del grafo.

Validación en carga (`internal/catalog`): nombres únicos y válidos, tipos correctos, fuentes válidas, conexiones existentes cuando la fuente se califica con conexión, fórmulas no vacías, lenguaje `sql|metrx`, sintaxis Metrx y referencias estructurales de las métricas Metrx (entidades, campos y medidas), dependencias existentes y ausencia de ciclos (también mixtos SQL/Metrx), cardinalidades válidas y segmentos con condición no vacía. Todos los detalles están en **[docs/TMDL.md](docs/TMDL.md)**.

### 4.2. Catálogo — `internal/catalog`

- Carga un **directorio** de modelos (todos los `.tmdl` recursivos, omitiendo subdirectorios ocultos, en orden estable) o un **archivo `.tmdl`**; el archivo externo `connections.tmdl` (`ConnectionsPath`) se aplica después y sobrescribe conexiones con el mismo nombre.
- Construye un **grafo dirigido** de entidades y relaciones (mapas en memoria) con aristas en ambos sentidos, origen y `Fanout`.
- Resuelve la conexión efectiva de cada entidad: conexión explícita de la fuente, `local` si existe, o la única conexión configurada.
- Índice de búsqueda: `FindField("gasto")`, `Search(q)` para autocompletado y vistas `View()`/`EntityView` con métricas (`language`, `formula`), dimensiones (`field`), etiquetas y descripciones.
- Recarga en caliente (`Engine.Reload` desde disco o `Engine.ReloadTMDL` con un documento en memoria) sin reiniciar el sidecar: si falla, el catálogo anterior se conserva. `ReloadTMDL` conserva las conexiones actuales salvo que el documento las redefina.
- Las rutas relativas de conexiones (`path`, `csvDir`) se resuelven desde el directorio de trabajo y, para cada directorio base (directorio de cada archivo de modelo y del archivo de conexiones), en ese directorio y en su padre.

### 4.3. Consulta semántica SQL — `internal/query`

Struct `Query` como entrada normalizada (JSON en RPC, `engine.Query` en Go, flags en CLI):

```go
type Query struct {
    Entity     string    `json:"entity"`
    Dimensions []string  `json:"dimensions,omitempty"` // ej: ["producto", "producto.categoria", "fecha:month"]
    Metrics    []string  `json:"metrics,omitempty"`    // ej: ["gasto_total", "ticket_promedio"]
    Filters    []Filter  `json:"filters,omitempty"`    // campo, operador, valor
    Segments   []string  `json:"segments,omitempty"`
    OrderBy    []OrderBy `json:"orderBy,omitempty"`
    Limit      int       `json:"limit,omitempty"`
    Offset     int       `json:"offset,omitempty"`
    Connection string    `json:"connection,omitempty"` // opcional: forzar conexión
}
```

`Result` (`internal/query/result.go`) se serializa como `{columns, rows, sql, language, cached, elapsed_ms, durationMs}`; `language` solo aparece en consultas Metrx (`"metrx"`).

### 4.4. Resolvedor — `internal/resolver` (el corazón)

1. **Resolución de nombres**: métrica → fórmula SQL (o expansión de la métrica Metrx en el camino Metrx); reemplaza referencias de campo con prefijo de tabla.
2. **Camino de joins**: BFS sobre el grafo de relaciones para unir todas las dimensiones pedidas (ej. `compra → producto → categoria`), comprobando que no cruce conexiones distintas (`JOIN_IMPOSSIBLE`).
3. **Granularidad / fan-out**: detecta joins que multiplicarían filas y reescribe agregados sobre la clave primaria de la base (`COUNT(DISTINCT …)` / subconsultas según corresponda).
4. **Segmentos y filtros**: aplica cláusulas predefinidas y filtros validados contra el catálogo (operadores simbólicos y de palabra: `=`, `!=`, `<>`, `>=`, `<=`, `>`, `<`, `contains`, `not_contains`, `starts_with`, `ends_with`, `like`, `not_like`, `in`, `not_in`, `between`, `is_null`, `is_not_null`).
5. Genera **SQL abstracto con placeholders del dialecto**; los literales van parametrizados, nunca interpolados.
6. En el camino SQL, si una métrica es Metrx devuelve `INVALID_QUERY` indicando usar una consulta Metrx.

### 4.5. Dialecto multi-DB — `internal/dialect`

Interfaz `Dialect`:

```go
type Dialect interface {
    Name() string
    QuoteIdent(name string) string
    Cast(expr, typ string) string
    DateTrunc(unit, expr string) string
    Placeholder(index int) string // index empieza en 1
    LimitOffset(limit, offset int) string
}
```

Implementaciones: `duckdb`, `postgres`, `mysql`, `sqlite`. `For(kind)` mapea tipos de conexión (`duckdb`, `postgres`/`postgresql`/`pgx`, `mysql`/`mariadb`, `sqlite`/`sqlite3`); `Names()` lista `["duckdb","postgres","mysql","sqlite"]`. `NormalizeUnit` traduce granularidades (`day/día`, `week/semana`, `month/mes`, `quarter/trimestre`, `year/año`) para `DateTrunc`.

### 4.6. Ejecutor — `internal/executor`

- `Manager` mantiene un pool `*sql.DB` por conexión lógica, con `AddConnection` en tiempo de ejecución, `Update` al recargar, `Close`, `ConnectionNames` y `EffectiveDialect`.
- Drivers (todos Go puro, sin CGO):
  - **SQLite**: `modernc.org/sqlite` para conexiones `sqlite` y también para `duckdb` (en este build sin CGO, `duckdb` usa almacenamiento SQLite y el dialecto SQLite; `EffectiveDialect` devuelve `sqlite`).
  - **Postgres**: `pgx/v5/stdlib`.
  - **MySQL / MariaDB**: `go-sql-driver/mysql`.
- Pool: 1 conexión máxima en SQLite (mantiene `:memory:` vivo y evita locks); hasta 8 en remotas.
- **Siembra CSV**: si una conexión local tiene `csvDir`, `SeedDirectory` crea una tabla por cada `<nombre>.csv` del directorio (solo si la tabla no existe) cada vez que se abre la conexión.
- Resolución de rutas relativas (`path`, `csvDir`) y timeouts por consulta (`QueryTimeout`, 30 s por defecto).
- Credenciales por variables de entorno: `passwordEnv` si está definido, si no `SEMANTIC_<CONEXION>_PASSWORD`, y como último recurso `SEMANTIC_PG_PASSWORD`/`SEMANTIC_POSTGRES_PASSWORD` o `SEMANTIC_MYSQL_PASSWORD`.

### 4.7. Caché semántica — `internal/planner`

- `planner.Key(generation, connection, query)`: hash SHA-256 de la generación del catálogo, la conexión efectiva y la consulta normalizada.
- `planner.MetrxKey(generation, connection, text)`: clave propia para Metrx con el texto normalizado y `language: "metrx"`.
- TTL configurable (`CacheTTL`: 0 → 60 s por defecto; negativo desactiva la caché). `Get` devuelve una copia; `InvalidateEntities` permite invalidar por entidad; `Clear` se invoca al recargar el modelo (la generación del catálogo cambia y además se limpia).
- La segunda consulta idéntica dentro del TTL responde desde caché (`cached: true`).

### 4.8. API pública — `pkg/engine`

```go
cfg := engine.Config{
    ModelsPath:      "./examples/recipes/models",
    ConnectionsPath: "./config/connections.tmdl", // opcional
    // CacheTTL: 60 * time.Second (0 = 60s por defecto; negativo desactiva)
    // QueryTimeout: 30 * time.Second (0 = 30s)
}
e, err := engine.New(cfg)
defer e.Close()

res, err := e.Query(ctx, query.Query{Entity: "compra", Metrics: []string{"gasto_total"}, Dimensions: []string{"producto"}})
preview, err := e.Preview(ctx, q)
metrxRes, err := e.QueryMetrx(ctx, `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total])`)
metrxPreview, err := e.PreviewMetrx(ctx, `EVALUATE FILTER(compra, compra[total] >= 60)`)
ents := e.Catalog().Entities()
```

Superficie pública: `New`, `Query`, `Preview`, `QueryMetrx`, `PreviewMetrx`, `Catalog`, `Reload`, `ReloadTMDL`, `Connections`, `TestConnection`, `CreateConnection`, `Dialects`, `Close`, `ValidateModels`, `FormatError`. Es la cara que importan cualquier consumidor Go, el sidecar, la CLI y los tests.

### 4.9. Metrx — `internal/metrx` + `internal/resolver/metrx.go`

**Metrx** es el lenguaje de fórmulas y consultas del motor (fase 1, sin inteligencia de tiempo), coexistente con las métricas SQL:

- **Parser/AST** (`internal/metrx`): lexer con comentarios `//`, `--`, `/* */`; referencias `entidad[columna]`, `'entidad con espacios'[columna]` y `[medida]`; literales de número, texto y booleanos; operadores aritméticos/lógicos/comparación (`AND`/`OR`/`NOT`, `&&`/`||`, `IN`/`NOT IN`, `/` división segura, `&` concatenación); `VAR ... RETURN`; documento con `DEFINE MEASURE` (opcional), `EVALUATE` y `ORDER BY`. Los errores de sintaxis llevan línea, columna y offset (`PARSE_ERROR`).
- **Compilador Metrx→SQL** (`internal/resolver/metrx.go`): reutiliza catálogo, inferencia de entidad base, joins BFS, dialectos, placeholders parametrizados y detección de fan-out. Soporta `SUMMARIZECOLUMNS`, `SUMMARIZE`, `FILTER`, `TOPN`, `ORDER BY`, `CALCULATE` con filtros aditivos, `ALL`, iteradores (`SUMX`, `AVERAGEX`, `MINX`, `MAXX`), `COUNTROWS`, `DISTINCTCOUNT`, agregados (`SUM`, `AVERAGE`/`AVG`, `MIN`, `MAX`, `COUNT`/`COUNTA`), escalares (`DIVIDE`, `IF`, `SWITCH`, `IFERROR`, `ISBLANK`, `ABS`, `ROUND`, `DATE`, `CONCATENATE`, `BLANK`, `COALESCE`), etc.
- **Métricas**: `DEFINE MEASURE` añade medidas de sesión; las métricas `language: metrx` del modelo se usan desde Metrx y las métricas SQL se expanden dentro de ellas (incluido dentro de `CALCULATE`, envolviendo sus agregados con el filtro). Una métrica Metrx no puede pedirse por el camino SQL (`query.run` / `Engine.Query`).
- **Límites de fase 1**: una entidad base por consulta, filtros `CALCULATE` aditivos, `ALL` solo como filtro de `CALCULATE`, sin tablas/columnas calculadas, sin relaciones bidireccionales, sin federación entre conexiones y sin inteligencia de tiempo.
- **API**: `Engine.QueryMetrx(ctx, text)` (caché propia `planner.MetrxKey`, `Result.Language = "metrx"`) y `Engine.PreviewMetrx(ctx, text)` (sin ejecutar). En RPC: `query.metrx`; en CLI: `query --metrx`.

```text
DEFINE MEASURE ticket_metrx = DIVIDE(SUM(compra[total]), COUNTROWS(compra))
EVALUATE SUMMARIZECOLUMNS(
    producto[nombre],
    "Gasto", [gasto_total],
    "Ticket", [ticket_metrx]
)
ORDER BY [Gasto] DESC
```

La referencia completa (gramática, funciones, tabla de límites y errores) está en **[docs/METRX.md](docs/METRX.md)**.

### 4.10. LSP de Metrx — `internal/lsp` + `cmd/metrx-lsp`

`cmd/metrx-lsp` expone Metrx a editores mediante **LSP por stdio** (JSON-RPC 2.0 con cabeceras `Content-Length`), implementado solo con la biblioteca estándar:

- **Diagnósticos**: `metrx.ParseQuery` para sintaxis y `Engine.PreviewMetrx` para semántica contra el catálogo (sin abrir BD); el rango señala línea/columna del parser o la referencia culpable. Sin modelo cargado funciona en modo solo sintaxis.
- **Autocompletado y hover**: conscientes del catálogo (`entidades`, `campos`, `medidas` SQL/Metrx), de medidas locales `DEFINE MEASURE` y de alias de `SUMMARIZE`/`SUMMARIZECOLUMNS`; también funciones y palabras clave de Metrx.
- **Recarga**: comando `metrx.reloadModel`, guardado de `.tmdl` y `workspace/didChangeWatchedFiles` recargan el modelo de forma atómica y recalcular diagnósticos.

---

## 5. Protocolo IPC: JSON-RPC 2.0 por stdio

Transporte: stdin (peticiones) / stdout (respuestas) del proceso sidecar, **una línea JSON por mensaje (NDJSON)**. stderr para logs. Se admiten notificaciones (sin `id`: no generan respuesta) y lotes (array de mensajes). Implementación propia en `internal/rpc` (sin dependencia de terceros).

Métodos expuestos:

| Método | Parámetros | Resultado |
|--------|-----------|-----------|
| `catalog.list` | — | `CatalogView`: `{entities:[{name,label,description,source,metrics:[{name,label,formula,language,description}],dimensions:[{name,label,field}]}]}` |
| `catalog.search` | `{query: string}` o `{q: string}` | `CatalogView` filtrado (sin texto devuelve todo) |
| `query.run` | `Query` JSON, o `{query: Query}` | `Result`: `{columns, rows, sql, cached, elapsed_ms, durationMs}` |
| `query.metrx` | `{query: string}` o `{metrx: string}` | `Result` con `language: "metrx"`: `{columns, rows, sql, language, cached, elapsed_ms, durationMs}` |
| `model.reload` | opcional `{tmdl: string}` | `ReloadResult`: `{ok, entities?, error?, errors?}`. Sin `tmdl` (o sin parámetros) relee desde disco; con `tmdl` valida y aplica el documento en memoria conservando las conexiones actuales salvo que se redefinan. Un TMDL inválido devuelve `ok: false` como resultado normal y conserva el catálogo anterior. |
| `connections.list` | — | `{connections: [{id, name, kind, status}]}` |
| `connections.test` | `{id: string}` o `{name: string}` | `{ok: true}` o error tipado (guarda el estado de la conexión) |
| `connections.create` | `CreateConnectionInput`: `{name, kind, path?, host?, port?, dbname?, user?, passwordEnv?, sslMode?, csvDir?, seed?}` | `ConnectionInfo`: `{id, name, kind, status}` (conexión temporal en memoria; no persiste en TMDL) |
| `dialects.list` | — | `{dialects: ["duckdb", "postgres", "mysql", "sqlite"]}` |

### 5.1. Errores

Los errores del motor se serializan como `{code, message, details}` (códigos estables en `internal/errs`: `MODEL_INVALID`, `INVALID_CONFIG`, `INVALID_QUERY`, `ENTITY_NOT_FOUND`, `METRIC_NOT_FOUND`, `DIMENSION_NOT_FOUND`, `FIELD_NOT_FOUND`, `SEGMENT_NOT_FOUND`, `JOIN_IMPOSSIBLE`, `INVALID_FILTER`, `CONNECTION_NOT_FOUND`, `CONNECTION_EXISTS`, `DB_TIMEOUT`, `DB_ERROR`, `PARSE_ERROR`, `INVALID_REQUEST`, `METHOD_NOT_FOUND`, `INTERNAL`). En JSON-RPC se envuelven en `error: {code, message, details: {code: "<CÓDIGO>", details?: ...}}`:

| Código JSON-RPC | Cuándo |
|-----------------|--------|
| `-32700` | JSON inválido. |
| `-32600` | Petición inválida (p. ej. falta `method`, lote vacío). |
| `-32601` | `METHOD_NOT_FOUND`: método no soportado. |
| `-32602` | Parámetros inválidos: `INVALID_REQUEST`, `INVALID_QUERY`, `INVALID_CONFIG`, `PARSE_ERROR`. |
| `-32603` | `INTERNAL` o error no tipado. |
| `-32000` | Resto de errores de aplicación (`MODEL_INVALID`, `ENTITY_NOT_FOUND`, `FIELD_NOT_FOUND`, `METRIC_NOT_FOUND`, `DIMENSION_NOT_FOUND`, `SEGMENT_NOT_FOUND`, `JOIN_IMPOSSIBLE`, `INVALID_FILTER`, `CONNECTION_NOT_FOUND`, `CONNECTION_EXISTS`, `DB_TIMEOUT`, `DB_ERROR`). |

Los errores de sintaxis de Metrx usan `-32602` con `details.code = "PARSE_ERROR"` y `details.details = {line, column, offset}`.

Ejemplo de petición/respuesta:

```json
--> {"jsonrpc":"2.0","id":1,"method":"query.run","params":{"entity":"compra","metrics":["gasto_total"],"dimensions":["producto"],"filters":[{"field":"fecha","op":">=","value":"2026-01-01"}]}}
<-- {"jsonrpc":"2.0","id":1,"result":{"columns":["producto","gasto_total"],"rows":[["Pan",145.5],["Leche",107]],"sql":"SELECT …","cached":false,"elapsed_ms":3,"durationMs":3}}
```

### 5.2. Secuencia de una consulta `query.run`

```mermaid
sequenceDiagram
    autonumber
    participant UI as Cliente (Desktop GPUI u otro)
    participant SC as Go sidecar (JSON-RPC loop)
    participant E as pkg/engine
    participant R as resolver
    participant D as dialect
    participant X as executor (database/sql)
    participant DB as SQLite / Postgres / MySQL

    UI->>SC: query.run {entity, metrics, dimensions, filters} (stdin)
    SC->>E: engine.Query(ctx, q)
    E->>E: ¿caché? (planner.Key)
    alt cache miss
        E->>R: Resolve(q, dialecto)
        R->>R: BFS joins · métricas · filtros · fan-out
        R->>D: placeholders / SQL concreto
        D-->>R: SQL + args
        R-->>E: plan SQL
        E->>X: Execute(conn, sql, args)
        X->>DB: ejecutar SQL parametrizado
        DB-->>X: rows
        X-->>E: Result
        E->>E: guardar en caché (TTL)
    end
    E-->>SC: Result{columns, rows, sql, cached, elapsed_ms, durationMs}
    SC-->>UI: respuesta JSON-RPC (stdout)
```

### 5.3. Recarga del modelo en caliente (`model.reload`)

```mermaid
sequenceDiagram
    autonumber
    participant UI as Cliente (Desktop GPUI u otro)
    participant SC as Go sidecar
    participant E as pkg/engine
    participant Cat as catalog
    participant FS as disco (models/**/*.tmdl)

    alt con parámetro tmdl
        UI->>SC: model.reload {"tmdl": "..."} (stdin)
        SC->>E: ReloadTMDL(texto)
        E->>Cat: LoadTMDL(texto, conexiones retenidas)
    else sin parámetros
        UI->>SC: model.reload (stdin)
        SC->>E: Reload()
        E->>Cat: LoadDir(ModelsPath, ConnectionsPath)
        Cat->>FS: leer archivos .tmdl
        FS-->>Cat: definiciones
    end
    Cat->>Cat: parsear · validar · reconstruir grafo
    alt válido
        E->>E: instalar catálogo · actualizar executor · limpiar caché
        E-->>SC: {ok: true, entities: N}
    else inválido
        E->>E: conservar catálogo y conexiones anteriores
        E-->>SC: {ok: false, error/errors: [...]}
    end
    SC-->>UI: resultado (siempre como result normal, no como error JSON-RPC)
```

---

## 6. Conexiones (local + remoto)

Las conexiones pueden declararse:

- **Inline** en cualquier archivo del modelo (en un bloque `connection <nombre>` en el nivel superior o dentro de `model`).
- En un **archivo externo** `connections.tmdl` indicado por `ConnectionsPath` / `--connections` / `CLARIFY_CONNECTIONS` (por defecto la CLI prueba `config/connections.tmdl` y `examples/recipes/connections.tmdl`). El archivo externo se aplica después y sobrescribe conexiones con el mismo nombre.

Plantilla en `config/connections.example.tmdl`:

```tmdl
connection local
	type: duckdb
	path: "./data/app.duckdb"

connection ventas
	type: postgres
	host: "db.example.com"
	port: 5432
	dbName: "ventas"
	user: "app"
	// contraseña vía passwordEnv o SEMANTIC_PG_PASSWORD

connection inventario
	type: mysql
	host: "10.0.0.5"
	dbName: "inventario"
```

- Cada **entidad** del modelo apunta a una fuente con su conexión: `source: ventas.public.compras` (forma de tres partes). Las formas sin conexión (`tabla`, `esquema.tabla`, `conexion.tabla`) se resuelven al consultar usando la conexión por defecto (`local` si existe; si no, la única configurada).
- **Regla**: una consulta = una conexión (sin federación cross-DB). Intentar unir entidades de conexiones distintas falla con `JOIN_IMPOSSIBLE`.
- Credenciales por variable de entorno, nunca en texto plano en el TMDL del modelo.
- Conexiones locales: `path: ":memory:"` o archivo SQLite; `csvDir` siembra tablas desde CSV si no existen.

```mermaid
flowchart LR
    subgraph Config["connections.tmdl / inline"]
        C1["local<br/>duckdb/sqlite"]
        C2["ventas<br/>postgres"]
        C3["inventario<br/>mysql"]
    end

    subgraph Modelo["models/**/*.tmdl"]
        E1["entidad: compra<br/>fuente: local.main.compras"]
        E2["entidad: producto<br/>fuente: local.main.productos"]
        E3["entidad: factura<br/>fuente: ventas.public.facturas"]
    end

    C1 --> E1
    C1 --> E2
    C2 --> E3
    C3 -.->|"posible, una conexión por consulta"| E4["entidad: stock<br/>fuente: inventario.main.stock"]

    style Config fill:#fff4e6,stroke:#fd7e14
    style Modelo fill:#e6f5e6,stroke:#28a745
```

---

## 7. UI de escritorio (Rust + GPUI Kit) → `clarify-hub-desktop`

La app de escritorio es un proyecto Rust independiente en el repo hermano `clarify-hub-desktop`. Su documentación (requisitos, compilación, pantallas, editor TMDL y estado) está en **[clarify-hub-desktop → README.md](https://github.com/DosiDeveloper/clarify-hub-desktop)** y su [arquitectura](https://github.com/DosiDeveloper/clarify-hub-desktop/blob/main/docs/ARQUITECTURA.md). El cliente web equivalente vive en **[clarify-hub-web](https://github.com/DosiDeveloper/clarify-hub-web)**.

Resumen de la integración:

- UI nativa con **GPUI Kit** (sin WebView, sin Node/npm).
- Cliente JSON-RPC propio (`src/rpc/sidecar.rs`): lanza el sidecar Go como proceso hijo con `std::process::Command`, lee `stdout` línea a línea en un hilo dedicado, despacha respuestas por `id` y usa timeout de 30 s. En Windows usa `CREATE_NO_WINDOW`; al cerrar la app mata el proceso hijo (`Drop`).
- Resolución del binario (`src/rpc/install.rs`): `CLARIFY_SIDECAR`, junto al ejecutable de la app, `binaries/` del crate (`semantic-sidecar-<target>.exe`) o la caché `%LOCALAPPDATA%\ClarifyHub\bin\semantic-sidecar.exe`. Si falta, descarga la última release no borrador de GitHub con asset `semantic-sidecar-x86_64-pc-windows-msvc.exe`, verifica el SHA-256 del asset `.sha256` y escribe el binario de forma atómica antes de lanzarlo.
- Pantallas: **Conexiones**, **Entidades** (explorador), **Consultas** (constructor SQL y editor/ejecutor Metrx), **Resultados** (tabla, SQL generado y gráfico) y **Modelo TMDL** (editor TMDL con `model.reload`).
- El editor de modelo carga y concatena todos los `.tmdl` del directorio de modelos de ejemplo encontrado desde el cwd/ejecutable/manifiesto; al pulsar «Validar y aplicar» envía `{"tmdl": "..."}` a `model.reload` y recarga el catálogo.

---

## 8. Fases de frontend (6 y 7) → `clarify-hub-desktop`

Las fases 1–5 y Metrx 1 (motor y sidecar) se detallan abajo. Las fases de UI viven en la app de escritorio:

| Fase | Contenido | Estado / verificación |
|------|-----------|-----------------------|
| **6** | App GPUI mínima: ventana, shell de navegación, cliente JSON-RPC + sidecar, pantallas base | Implementada; `.\scripts\build.ps1 check/test/build` y roundtrip real contra el sidecar en los tests |
| **7** | UI completa: explorador de entidades, constructor SQL, editor/ejecutor Metrx, resultados con SQL y gráfico, editor TMDL, conexiones | Implementada; empaquetado Windows (ZIP portable + Inno Setup) pendiente |

---

## 9. Plan de implementación (motor: fases 1–5 + Metrx 1)

```mermaid
timeline
    title Roadmap del motor semántico (backend)
    Fase 1 · Catálogo : internal/model + tmdl + catalog : CLI validate : TMDL válido/inválido con errores claros
    Fase 2 · Motor mínimo : pkg/engine.Query : SQLite local : métrica simple + filtro : test con CSV
    Fase 3 · Joins : joins automáticos BFS : dimensiones + granularidad : "gasto_total por producto"
    Fase 4 · Multi-DB : dialectos postgres/mysql : config de conexiones : engine.Query contra Postgres/MySQL
    Fase 5 · Sidecar : JSON-RPC por stdio : query.run end-to-end : sidecar en escritorio
    Metrx 1 · Lenguaje : parser/AST + compilador Metrx→SQL : query.metrx / CLI --metrx : métricas language: metrx
```

| Fase | Contenido | Verificación |
|------|-----------|--------------|
| **1** | `internal/model` + `tmdl` + `catalog` + CLI `validate` | Carga TMDL válido; invalida con errores claros |
| **2** | `pkg/engine.Query` con SQLite local (métrica simple + filtro) y siembra CSV | Test unitario/integración con CSV de ejemplo |
| **3** | Joins automáticos + dimensiones + granularidad + fan-out | Consulta `gasto_total` por `producto` |
| **4** | Dialectos postgres/mysql + configuraciones de conexión + conexiones en tiempo de ejecución | `engine.Query` contra SQLite; drivers Postgres/MySQL registrados |
| **5** | Sidecar JSON-RPC (stdio) + recarga en caliente + conexiones | Roundtrip RPC y test real del escritorio |
| **Metrx 1** | Parser/AST + compilador Metrx→SQL + `query.metrx` / CLI `--metrx` | `EVALUATE SUMMARIZECOLUMNS(...)`, `CALCULATE`, `TOPN`, métricas `language: metrx` y caché propia |

Las **fases 6–7 (UI GPUI)** se implementan en el repo hermano `clarify-hub-desktop` (ver [su README](https://github.com/DosiDeveloper/clarify-hub-desktop)); el espejo web vive en `clarify-hub-web` (ver [su README](https://github.com/DosiDeveloper/clarify-hub-web)).

Dependencias entre fases:

```mermaid
graph LR
    F1["Fase 1<br/>model + tmdl + catalog"] --> F2["Fase 2<br/>engine.Query<br/>SQLite local"]
    F2 --> F3["Fase 3<br/>joins + dimensiones"]
    F3 --> F4["Fase 4<br/>multi-DB"]
    F3 --> F5["Fase 5<br/>sidecar JSON-RPC"]
    F4 --> M1["Metrx 1<br/>lenguaje + compilador"]
    F3 --> M1
    F5 --> F6["Fase 6<br/>desktop GPUI mínimo"]
    F6 --> F7["Fase 7<br/>UI completa"]
    M1 -.-> F7

    style F1 fill:#c8e6c9
    style F5 fill:#c8e6c9
    style M1 fill:#fff9c4
    style F6 fill:#bbdefb
    style F7 fill:#bbdefb
```

---

## 10. Dependencias

### Motor Go (`go.mod`)

| Paquete | Uso |
|---------|-----|
| `modernc.org/sqlite` | Driver SQLite puro en Go (local y fallback de `duckdb` sin CGO) |
| `github.com/jackc/pgx/v5` | Driver Postgres (`pgx/v5/stdlib`) |
| `github.com/go-sql-driver/mysql` | Driver MySQL/MariaDB |
| `github.com/spf13/cobra` | CLI de desarrollo (`cmd/engine-cli`) |

Sin dependencias de JSON-RPC externas (implementación propia en `internal/rpc`), sin drivers nativos/CGO: el modelo se parsea con `internal/tmdl` y el almacenamiento local usa `modernc.org/sqlite`.

### Escritorio (`clarify-hub-desktop/Cargo.toml`)

| Paquete | Uso |
|---------|-----|
| `gpui-kit` | UI nativa, componentes, tablas, gráficos y temas |
| `serde` / `serde_json` | Contrato JSON-RPC y dominio |
| `anyhow` / `tracing` / `tracing-subscriber` | Errores y logs |

Rust ≥ 1.92 con toolchain MSVC (`stable-x86_64-pc-windows-msvc`), Visual Studio Build Tools (C++) y CMake.

---

## 11. Estrategia de tests

```mermaid
flowchart TB
    subgraph Tests["Pirámide de tests del motor"]
        direction TB
        Unit["Unitarios<br/>tmdl · catalog · metrx · resolver (SQL) · dialectos · planner"]
        Int["Integración<br/>SQLite :memory: + CSV · executor"]
        RPC["Sidecar / protocolo<br/>internal/rpc: JSON-RPC por stdin/stdout"]
        Cache["Caché<br/>2ª consulta → cached: true"]
    end
    Unit --> Int --> RPC --> Cache

    style Unit fill:#c8e6c9
    style Cache fill:#bbdefb
```

- **Unitarios**: `internal/tmdl` (parser/errores), `internal/catalog` (validación TMDL, referencias Metrx), `internal/metrx` (lexer/parser), `internal/resolver` (SQL esperado, joins, fan-out y compilador Metrx), `internal/dialect` (quoting, placeholders, casts), `internal/planner` (TTL/claves).
- **Integración**: `internal/executor` (SQLite en memoria + siembra CSV), `internal/rpc` (líneas JSON-RPC, lotes, notificaciones, errores), `pkg/engine` (consultas SQL y Metrx contra el modelo de ejemplo, recarga y caché).
- **CLI**: `cmd/engine-cli` (flags y salida).
- **Escritorio**: `clarify-hub-desktop` ejecuta tests propios (tema y roundtrip real `real_sidecar_roundtrip` contra el sidecar compilado en `binaries/`).
- **Web**: `clarify-hub-web` ejecuta `npm run build` (typecheck + build) y `npm run test:smoke` (recorrido E2E de las cinco pantallas en jsdom contra el mock, incluidas consultas SQL, Metrx y `model.reload`).

Comandos:

```bash
go test ./...   # motor
go vet ./...
go build ./...
```

```powershell
# en clarify-hub-desktop
.\scripts\build.ps1 check
.\scripts\build.ps1 test
```

```bash
# en clarify-hub-web
npm install
npm run build
npm run test:smoke
```

---

## 12. Ejemplo de dominio (recetas / lista de compras)

Modelo de ejemplo en `examples/recipes/models/` (conexión `local` con `csvDir: "../data"` y siembra de CSV). Entidades: `compra`, `producto`, `receta`, `ingrediente` y `receta_ingrediente`.

```tmdl
// examples/recipes/models/connections.tmdl
connection local
	type: duckdb
	path: "../data/recipes.duckdb"
	csvDir: "../data"

// examples/recipes/models/relationships.tmdl
relationship compra_producto
	fromColumn: compra.producto_id
	toColumn: producto.id
	fromCardinality: many
	toCardinality: one

// examples/recipes/models/tables/compra.tmdl
table compra
	source: local.main.compras

	column id
		dataType: int64
	column fecha
		dataType: date
	column producto_id
		dataType: int64
	column cantidad
		dataType: double
	column total
		dataType: double

	measure gasto_total = SUM(total)
	measure ticket_promedio = SUM(total) / COUNT(DISTINCT compra.id)
	measure ticket_metrx = DIVIDE(SUM(compra[total]), COUNTROWS(compra))
		language: metrx
	measure gasto_pan_metrx = CALCULATE(SUM(compra[total]), producto[nombre] = "Pan")
		language: metrx
```

Consulta SQL semántica equivalente:

```json
{
  "entity": "compra",
  "metrics": ["gasto_total"],
  "dimensions": ["producto"],
  "filters": [{"field": "fecha", "op": ">=", "value": "2026-01-01"}]
}
```

Consulta Metrx equivalente:

```text
EVALUATE SUMMARIZECOLUMNS(
    producto[nombre],
    "Gasto", [gasto_total],
    "Ticket", [ticket_metrx]
)
ORDER BY [Gasto] DESC
```

### Diagrama entidad-relación del dominio

```mermaid
erDiagram
    RECETA ||--o{ RECETA_INGREDIENTE : "tiene"
    INGREDIENTE ||--o{ RECETA_INGREDIENTE : "se usa en"
    PRODUCTO ||--o{ COMPRA : "se compra en"
    COMPRA {
        int id PK
        date fecha
        int producto_id FK
        float cantidad
        float total
    }
    PRODUCTO {
        int id PK
        string nombre
        string unidad
        float precio
    }
    RECETA {
        int id PK
        string nombre
        string categoria
        int tiempo_min
    }
    INGREDIENTE {
        int id PK
        string nombre
        string unidad
    }
    RECETA_INGREDIENTE {
        int receta_id FK
        int ingrediente_id FK
        float cantidad
    }
```

### Consulta de ejemplo: `gasto_total por producto`

```mermaid
flowchart LR
    Q["compra.gasto_total<br/>por producto<br/>fecha ≥ 2026-01-01"] --> SQL

    subgraph SQL["SQL generado (dialecto SQLite/DuckDB local)"]
        direction TB
        S1["SELECT producto.nombre, SUM(compra.total) AS gasto_total"]
        S2["FROM compra"]
        S3["JOIN producto ON compra.producto_id = producto.id"]
        S4["WHERE compra.fecha >= ?"]
        S5["GROUP BY producto.nombre"]
        S1 --- S2 --- S3 --- S4 --- S5
    end

    SQL --> Res["Resultado (CSV de ejemplo):<br/>Pan → 145.5<br/>Leche → 107"]

    style SQL fill:#f5f5f5,stroke:#616161
```
