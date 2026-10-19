# Arquitectura: Motor Semántico de Datos (backend Go)

**Documento principal del motor.** El frontend Tauri (UI de escritorio, empaquetado, fases de UI) está en el repo del producto: **[clarify-hub → docs/FRONTEND-TAURI.md](https://github.com/dosideveloper/clarify-hub/blob/main/docs/FRONTEND-TAURI.md)**.

**Stack**: Go (motor) · Go sidecar (IPC stdio JSON-RPC) · DuckDB local + multi-DB remoto
**Objetivo**: Motor semántico construido desde cero, embebible en una app de escritorio (la UI se documenta en el repo del producto).

---

## 1. Resumen de decisiones

| Aspecto | Decisión |
|---------|----------|
| Lenguaje del motor | **Go** |
| Forma de embebido | Motor como **librería importable** (`pkg/engine`); expuesto vía **Go sidecar** con IPC **stdio JSON-RPC 2.0** |
| Base de datos | **Multi-DB**: DuckDB (local, inicial) + Postgres/MySQL (remoto) |
| Datos | **Local + remoto**: archivos locales y conexiones a BDs remotas |
| Entradas de consulta | **CLI** (desarrollo) + **JSON-RPC** (para cualquier UI) |
| UI de escritorio | **Tauri** — ver [clarify-hub → FRONTEND-TAURI.md](https://github.com/dosideveloper/clarify-hub/blob/main/docs/FRONTEND-TAURI.md) |

---

## 2. Arquitectura del motor

El motor es un binario Go (sidecar) que expone JSON-RPC por stdio. La UI de escritorio (Tauri) se documenta en el repo del producto; aquí solo se ve el límite del contrato IPC.

```mermaid
flowchart TB
    subgraph Consumer["Consumidor del contrato IPC"]
        UI["UI Tauri / otro cliente<br/>(ver FRONTEND-TAURI.md en clarify-hub)"]
    end

    subgraph Sidecar["Go sidecar (binario compilado)"]
        RPC["cmd/semantic-sidecar<br/>loop stdio JSON-RPC"]
        subgraph EngineAPI["pkg/engine — API pública"]
            EQuery["Engine.Query(ctx, q)"]
            ECat["Engine.Catalog()"]
        end
        subgraph Internals["internal/ — implementación"]
            Model["model/"]
            Catalog["catalog/"]
            Resolver["resolver/"]
            Planner["planner/"]
            Executor["executor/"]
            Dialect["dialect/"]
        end
        RPC --> EngineAPI
        EngineAPI --> Internals
    end

    subgraph Drivers["Drivers de BD"]
        DuckDB[("DuckDB local")]
        Postgres[("Postgres remoto")]
        MySQL[("MySQL remoto")]
    end

    UI <-->|"stdio JSON-RPC 2.0<br/>stdin / stdout"| RPC
    Executor --> DuckDB
    Executor --> Postgres
    Executor --> MySQL

    style Consumer fill:#e8f4fd,stroke:#2d89ef
    style Sidecar fill:#e6f5e6,stroke:#28a745
    style Drivers fill:#fff4e6,stroke:#fd7e14
```

**Claves del embebido:**
- **Dentro del sidecar**: el motor es librería importada (sin servidor HTTP interno). `engine.New(cfg)` + `engine.Query(...)`.
- **IPC**: stdio JSON-RPC 2.0. El consumidor (Tauri u otro) lanza el binario como proceso hijo; peticiones por stdin, respuestas por stdout. Cero puertos abiertos.
- **Empaquetado del binario**: compilación multiplataforma; el integrador con Tauri lo declara como `externalBin` (detalles en [FRONTEND-TAURI.md §7](https://github.com/dosideveloper/clarify-hub/blob/main/docs/FRONTEND-TAURI.md)).

### 2.1. Pipeline de una consulta

```mermaid
flowchart LR
    Q["Query<br/>{entidad, métricas,<br/>dimensiones, filtros}"] --> Cache{"¿En caché?"}
    Cache -- sí --> Return["Result<br/>(cached: true)"]
    Cache -- no --> Cat["Catálogo<br/>grafo de metadatos"]
    Cat --> Res["Resolvedor<br/>nombres · joins BFS<br/>granularidad · filtros"]
    Res --> SQL["SQL abstracto"]
    SQL --> Dialect["Dialecto activo<br/>duckdb / postgres / mysql"]
    Dialect --> Exec["Ejecutor<br/>(driver BD)"]
    Exec --> Store["Caché semántica<br/>(TTL)"]
    Exec --> Result["Result<br/>(columns, rows, sql)"]
    Result --> Return

    style Res fill:#f9d6ff,stroke:#9b59b6
    style Cache fill:#fff9c4,stroke:#f9a825
```

### 2.2. Dependencias entre componentes

```mermaid
graph TD
    Engine["pkg/engine"] --> Catalog["internal/catalog"]
    Engine --> Resolver["internal/resolver"]
    Engine --> Executor["internal/executor"]
    Catalog --> Model["internal/model"]
    Resolver --> Model
    Resolver --> Dialect["internal/dialect"]
    Resolver --> Planner["internal/planner"]
    Executor --> Dialect
    Planner --> Catalog
    RPC["internal/rpc"] --> Engine

    style Engine fill:#c8e6c9,stroke:#2e7d32
    style Resolver fill:#f9d6ff,stroke:#9b59b6
```

---

## 3. Estructura del repositorio (motor)

Solo el backend Go. El frontend (web/, tauri/) se ve en [FRONTEND-TAURI.md](https://github.com/dosideveloper/clarify-hub/blob/main/docs/FRONTEND-TAURI.md) del repo clarify-hub.

```
semantic-engine/
├── cmd/
│   ├── semantic-sidecar/        # main.go delgada: loop stdio JSON-RPC
│   │   └── main.go
│   └── engine-cli/              # CLI de desarrollo (cobra)
│       └── main.go
├── pkg/
│   └── engine/                  # API pública importable
│       ├── Engine.go            # New(cfg) *Engine; Query; Catalog
│       └── types.go             # Query, Result, Entity, Metric, Error
├── internal/
│   ├── model/                   # entidades del motor (structs + YAML tags)
│   ├── catalog/                 # parser YAML + grafo de metadatos
│   ├── query/                   # AST de consulta (Query struct)
│   ├── resolver/                # petición → SQL (joins, métricas, granularidad)
│   ├── planner/                 # optimización + caché semántica
│   ├── dialect/                 # abstracción multi-DB (duckdb, postgres, mysql)
│   ├── executor/                # driver interface + implementaciones
│   └── rpc/                     # manejadores JSON-RPC del sidecar
├── examples/
│   └── recipes/                 # modelo recetas + lista compra
│       ├── models/recipes.yaml  # definición semántica
│       └── data/                # recetas.csv, ingredientes.csv, compras.csv…
├── models/                      # definiciones YAML del usuario final
├── config/
│   └── connections.example.yaml # conexiones local/remote
├── tests/
├── go.mod
├── go.sum
└── README.md
```

---

## 4. Componentes clave

### 4.1. Modelo de dominio — `internal/model`

Tipos Go con tags YAML que representan la definición semántica:

- `Entity`: nombre, fuente (tabla/conexión), campos, relaciones, métricas, segmentos.
- `Field`: nombre, tipo (`string|int|float|date|bool`), descripción.
- `Relation`: target entity, tipo (`muchos_a_uno`, `uno_a_muchos`, `uno_a_uno`), condición `on`.
- `Metric`: nombre, fórmula SQL, formato, dependencias.
- `Segment`: cláusula predefinida (`activo = TRUE`).

Validación en carga: tipos correctos, fórmulas no vacías, nombres únicos, referencias existentes.

### 4.2. Catálogo — `internal/catalog`

- Carga todos los YAML de `models/` y construye un **grafo dirigido** de entidades y relaciones (mapas en memoria).
- Índice de búsqueda: `FindField("gasto")`, búsqueda semántica para autocompletado.
- Validación en carga: referencias rotas, joins imposibles → errores claros y amigables.
- Recarga en caliente (`model.reload`) sin reiniciar el sidecar.

### 4.3. Lenguaje de consulta — `internal/query`

Struct `Query` como entrada normalizada:

```go
type Query struct {
    Entity     string
    Dimensions []string   // ej: ["producto", "producto.categoria"]
    Metrics    []string   // ej: ["gasto_total", "ticket_promedio"]
    Filters    []Filter   // campo, operador, valor
    OrderBy    []OrderBy
    Limit      int
    Connection string     // opcional: forzar conexión
}
```

Entradas equivalentes: JSON (RPC), flags CLI (`--metrica gasto_total --por producto`), o lenguaje SQL-like simple.

### 4.4. Resolvedor — `internal/resolver` (el corazón)

1. **Resolución de nombres**: métrica → fórmula SQL; reemplaza referencias de campo con prefijo de tabla.
2. **Camino de joins**: BFS sobre el grafo de relaciones para unir todas las dimensiones pedidas (ej. `compra → producto → categoria`).
3. **Granularidad / fan-out**: detecta joins que multiplicarían filas y usa subconsultas o `COUNT(DISTINCT)` según definición declarada.
4. **Segmentos y filtros**: aplica cláusulas predefinidas y filtros arbitrarios **validados contra el catálogo** (previene inyección SQL).
5. Genera **SQL abstracto**; lo serializa al final el dialecto activo.

### 4.5. Dialecto multi-DB — `internal/dialect`

Interfaz `Dialect`:

```go
type Dialect interface {
    QuoteIdent(name string) string
    Cast(expr, typ string) string
    DateTrunc(unit, expr string) string
    Placeholders(n int) []string  // ?, $1, :name…
    LimitOffset(limit, offset int) string
}
```

Implementaciones: `duckdb` (inicial), `postgres`, `mysql` (futuro `sqlite`).

### 4.6. Ejecutor — `internal/executor`

- Interfaz `Driver`: `Query(ctx, sql, args) (*Result, error)`.
- Implementaciones:
  - **DuckDB** vía `database/sql` + `go-duckdb` (local, archivos `.duckdb` o CSVs).
  - **Postgres** vía `pgx`.
  - **MySQL** vía `go-sql-driver/mysql` (futuro).
- Pool de conexiones, timeouts, errores tipados.

### 4.7. Caché semántica — `internal/planner`

- Key = hash(métricas + dimensiones + filtros + rango temporal + conexión).
- TTL configurable; invalidación por entidad afectada (lineage básico).
- La segunda consulta idéntica responde desde caché (medible en tests).

### 4.8. API pública — `pkg/engine`

```go
cfg := engine.Config{ ModelsPath: "./models", ConnectionsPath: "./config/connections.yaml" }
e, err := engine.New(cfg)
res, err := e.Query(ctx, query.Query{ Entity: "compra", Metrics: []string{"gasto_total"}, Dimensions: []string{"producto"} })
ents := e.Catalog().Entities()
```

Esta es la cara que importa cualquier consumidor Go (el sidecar, la CLI, tests).

---

## 5. Protocolo IPC: JSON-RPC 2.0 por stdio

Transporte: stdin (peticiones) / stdout (respuestas) del proceso sidecar. stderr para logs.

Métodos expuestos:

| Método | Parámetros | Resultado |
|--------|-----------|-----------|
| `catalog.list` | — | Lista de entidades, campos, métricas |
| `catalog.search` | `{q: string}` | Coincidencias del índice semántico |
| `query.run` | `Query` (JSON) | `{columns, rows, sql, cached, durationMs}` |
| `model.reload` | — | Validación + recarga del catálogo |
| `connections.list` | — | Conexiones configuradas y estado |
| `connections.test` | `{name}` | Éxito/error de la conexión |
| `dialects.list` | — | Dialectos soportados |

Errores tipados: `{code, message, details}` con mensajes amigables (ej. `METRIC_NOT_FOUND`, `JOIN_IMPOSSIBLE`, `DB_TIMEOUT`).

Ejemplo de petición/respuesta:

```json
--> {"jsonrpc":"2.0","id":1,"method":"query.run","params":{"entity":"compra","metrics":["gasto_total"],"dimensions":["producto"],"filters":[{"field":"fecha","op":">=","value":"2026-01-01"}]}}
<-- {"jsonrpc":"2.0","id":1,"result":{"columns":["producto","gasto_total"],"rows":[["Pan",120.5],["Leche",89.0]],"sql":"SELECT …","cached":false,"durationMs":42}}
```

### 5.1. Secuencia de una consulta `query.run`

```mermaid
sequenceDiagram
    autonumber
    participant UI as Cliente UI<br/>(Tauri u otro)
    participant SC as Go sidecar<br/>(JSON-RPC loop)
    participant E as pkg/engine
    participant R as resolver
    participant D as dialect
    participant X as executor (driver)
    participant DB as DuckDB / Postgres

    UI->>SC: query.run {entity, metrics, dimensions, filters} (stdin)
    SC->>E: engine.Query(ctx, q)
    E->>E: ¿caché? (planner)
    alt cache miss
        E->>R: resolve(q)
        R->>R: BFS joins · métricas · filtros
        R->>D: serialize(SQL abstracto)
        D-->>R: SQL concreto
        R-->>E: SQL + args
        E->>X: executor.Query(sql, args)
        X->>DB: ejecutar SQL
        DB-->>X: rows
        X-->>E: Result
        E->>E: guardar en caché (TTL)
    end
    E-->>SC: Result{columns, rows, sql, cached, durationMs}
    SC-->>UI: respuesta JSON-RPC (stdout)
```

### 5.2. Recarga del modelo en caliente (`model.reload`)

```mermaid
sequenceDiagram
    autonumber
    participant UI as Cliente UI<br/>(Tauri u otro)
    participant SC as Go sidecar
    participant Cat as catalog
    participant FS as models/*.yaml

    UI->>SC: model.reload (stdin)
    SC->>Cat: reload()
    Cat->>FS: leer YAMLs
    FS-->>Cat: definiciones
    Cat->>Cat: validar · reconstruir grafo
    alt válido
        Cat-->>SC: {entities: N, errors: []}
    else inválido
        Cat-->>SC: {entities: previo, errors: [...]}
    end
    SC-->>UI: resultado (se conserva catálogo previo si falla)
```

---

## 6. Conexiones (local + remoto)

Definidas en `~/.semantic-engine/connections.yaml` o `config/connections.yaml`:

```yaml
conexiones:
  local:
    tipo: duckdb
    path: "./data/app.duckdb"
  ventas:
    tipo: postgres
    host: "db.example.com"
    port: 5432
    dbname: "ventas"
    user: "app"
    # password via variable de entorno SEMANTIC_PG_PASSWORD
  inventario:
    tipo: mysql
    host: "10.0.0.5"
    dbname: "inventario"
```

- Cada **entidad** del modelo apunta a una conexión: `fuente: ventas.public.compras`.
- **Regla inicial**: una consulta = una conexión (sin federación cross-DB). Federación es fase futura.
- Credenciales por variable de entorno, nunca en texto plano en el YAML del modelo.

```mermaid
flowchart LR
    subgraph Config["connections.yaml"]
        C1["local<br/>duckdb"]
        C2["ventas<br/>postgres"]
        C3["inventario<br/>mysql"]
    end

    subgraph Modelo["recipes.yaml"]
        E1["entidad: compra<br/>fuente: local.main.compras"]
        E2["entidad: producto<br/>fuente: local.main.productos"]
        E3["entidad: factura<br/>fuente: ventas.public.facturas"]
    end

    C1 --> E1
    C1 --> E2
    C2 --> E3
    C3 -.->|"futuro"| E4["entidad: stock<br/>fuente: inventario.main.stock"]

    style Config fill:#fff4e6,stroke:#fd7e14
    style Modelo fill:#e6f5e6,stroke:#28a745
```

---

## 7. UI de escritorio (Tauri) → repo clarify-hub

Todo lo relacionado con la UI explorador BI, configuración Tauri, cliente JSON-RPC en el frontend y empaquetado de la app está en **[clarify-hub → docs/FRONTEND-TAURI.md](https://github.com/dosideveloper/clarify-hub/blob/main/docs/FRONTEND-TAURI.md)**:

- Pantallas y flujo de la UI (§4 del frontend)
- Cliente TypeScript JSON-RPC (§5)
- `tauri.conf.json` y `externalBin` (§6)
- Empaquetado y distribución (§7)

---

## 8. Fases de frontend (6 y 7) → repo clarify-hub

Las fases 1–5 (motor y sidecar) se detallan abajo; las fases de UI (6–7) viven en el documento de frontend del repo [clarify-hub](https://github.com/dosideveloper/clarify-hub/blob/main/docs/FRONTEND-TAURI.md).

---

## 9. Plan de implementación (motor: fases 1–5)

```mermaid
timeline
    title Roadmap del motor semántico (backend)
    Fase 1 · Catálogo : internal/model + catalog : CLI validate : YAML válido/inválido con errores claros
    Fase 2 · Motor mínimo : pkg/engine.Query : DuckDB local : métrica simple + filtro : test con CSV
    Fase 3 · Joins : joins automáticos BFS : dimensiones + granularidad : "gasto_total por producto"
    Fase 4 · Multi-DB : dialectos postgres/mysql : config de conexiones : engine.Query contra Postgres
    Fase 5 · Sidecar : JSON-RPC por stdio : cliente Go/Node : query.run end-to-end
```

| Fase | Contenido | Verificación |
|------|-----------|--------------|
| **1** | `internal/model` + `catalog` + CLI `validate` | Carga YAML válido; invalida con errores claros |
| **2** | `pkg/engine.Query` con DuckDB local (métrica simple + filtro) | Test unitario con CSV de ejemplo |
| **3** | Joins automáticos + dimensiones + granularidad | Consulta `gasto_total por producto` |
| **4** | Dialectos postgres/mysql + config de conexiones | `engine.Query` contra Postgres de prueba |
| **5** | Sidecar JSON-RPC (stdio) | Cliente Go/Node envía `query.run`, recibe JSON |

Las **fases 6–7 (UI Tauri)** están en [clarify-hub → FRONTEND-TAURI.md](https://github.com/dosideveloper/clarify-hub/blob/main/docs/FRONTEND-TAURI.md) §8.

Dependencias entre fases:

```mermaid
graph LR
    F1["Fase 1<br/>model + catalog"] --> F2["Fase 2<br/>engine.Query<br/>DuckDB"]
    F2 --> F3["Fase 3<br/>joins + dimensiones"]
    F3 --> F4["Fase 4<br/>multi-DB"]
    F3 --> F5["Fase 5<br/>sidecar JSON-RPC"]
    F5 -.-> F6["Fase 6<br/>Tauri mínimo<br/>(clarify-hub)"]
    F6 -.-> F7["Fase 7<br/>UI completa<br/>(clarify-hub)"]

    style F1 fill:#c8e6c9
    style F5 fill:#c8e6c9
    style F6 fill:#bbdefb
    style F7 fill:#bbdefb
```

---

## 10. Dependencias Go

| Paquete | Uso |
|---------|-----|
| `github.com/marcboeker/go-duckdb` | Driver DuckDB (local) |
| `github.com/jackc/pgx/v5` | Driver Postgres |
| `github.com/go-sql-driver/mysql` | Driver MySQL |
| `go.yaml.in/yaml/v4` | Parseo del modelo YAML |
| `github.com/spf13/cobra` | CLI de desarrollo |
| `github.com/sourcegraph/jsonrpc2` | JSON-RPC (o implementación propia mínima) |

Dependencias del frontend (React/Svelte, Chart.js, Tauri API): en [clarify-hub → FRONTEND-TAURI.md](https://github.com/dosideveloper/clarify-hub/blob/main/docs/FRONTEND-TAURI.md) §9.

---

## 11. Estrategia de tests

```mermaid
flowchart TB
    subgraph Tests["Pirámide de tests"]
        direction TB
        Unit["Unitarios<br/>catalog · resolver (golden SQL) · dialectos"]
        Int["Integración<br/>DuckDB :memory: + CSVs · Postgres (docker)"]
        RPC["Sidecar / protocolo<br/>JSON-RPC por pipe"]
        Cache["Caché<br/>2ª consulta → cached: true"]
    end
    Unit --> Int --> RPC --> Cache

    style Unit fill:#c8e6c9
    style Cache fill:#bbdefb
```

- **Unitarios**: catalog (parseo/validación), resolver (SQL esperado como *golden file*), dialectos (quoting, placeholders).
- **Integración**: DuckDB en memoria (`:memory:`) con los CSVs de ejemplo; Postgres vía docker (fase 4).
- **Sidecar**: test de protocolo (escribir JSON-RPC por pipe, verificar respuesta).
- **Caché**: segunda consulta idéntica → `cached: true`.

---

## 12. Ejemplo de dominio (recetas / lista de compras)

Modelo `examples/recipes/models/recipes.yaml`:

```yaml
conexiones:
  local: { tipo: duckdb, path: "./data/recipes.duckdb" }

entidades:
  receta:
    fuente: local.main.recetas
    campos:
      - { nombre: id, tipo: int }
      - { nombre: nombre, tipo: string }
      - { nombre: categoria, tipo: string }
      - { nombre: tiempo_min, tipo: int }
    relaciones:
      - entidad: receta_ingrediente
        tipo: uno_a_muchos
        on: "receta.id = receta_ingrediente.receta_id"

  producto:
    fuente: local.main.productos
    campos:
      - { nombre: id, tipo: int }
      - { nombre: nombre, tipo: string }
      - { nombre: unidad, tipo: string }
      - { nombre: precio, tipo: float }

  compra:
    fuente: local.main.compras
    campos:
      - { nombre: id, tipo: int }
      - { nombre: fecha, tipo: date }
      - { nombre: producto_id, tipo: int }
      - { nombre: cantidad, tipo: float }
      - { nombre: total, tipo: float }
    relaciones:
      - entidad: producto
        tipo: muchos_a_uno
        on: "compra.producto_id = producto.id"
    metricas:
      - { nombre: gasto_total, formula: "SUM(total)" }
      - { nombre: ticket_promedio, formula: "SUM(total) / COUNT(DISTINCT compra.id)" }
```

Consulta equivalente por la UI:

```
entidad: compra
metricas: [gasto_total]
dimensiones: [producto]
filtros: [fecha >= 2026-01-01]
```

### Diagrama entidad-relación del dominio

```mermaid
erDiagram
    RECETA ||--o{ RECETA_INGREDIENTIENE : "tiene"
    INGREDIENTE ||--o{ RECETA_INGREDIENTIENE : "se usa en"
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
    RECETA_INGREDIENTIENE {
        int receta_id FK
        int ingrediente_id FK
        float cantidad
    }
```

### Consulta de ejemplo: `gasto_total por producto`

```mermaid
flowchart LR
    Q["compra.gasto_total<br/>por producto<br/>fecha ≥ 2026-01-01"] --> SQL

    subgraph SQL["SQL generado (DuckDB)"]
        direction TB
        S1["SELECT producto.nombre, SUM(compra.total) AS gasto_total"]
        S2["FROM compra"]
        S3["JOIN producto ON compra.producto_id = producto.id"]
        S4["WHERE compra.fecha >= '2026-01-01'"]
        S5["GROUP BY producto.nombre"]
        S1 --- S2 --- S3 --- S4 --- S5
    end

    SQL --> Res["Resultado:<br/>Pan → 120.5<br/>Leche → 89.0"]

    style SQL fill:#f5f5f5,stroke:#616161
```
