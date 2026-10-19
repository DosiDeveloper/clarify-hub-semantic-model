# semantic-engine

> Motor semántico de datos en **Go**: define entidades, métricas y relaciones en YAML y consulta sin escribir SQL. Diseñado para embeberse como **librería** o exponerse vía **sidecar JSON-RPC por stdio**.

Repo privado de Clarify Hub. La UI de escritorio (Tauri) vive en [`clarify-hub`](https://github.com/dosideveloper/clarify-hub) y consume este motor.

---

## Qué hace

- **Modelo semántico en YAML**: entidades, campos, relaciones, métricas y segmentos.
- **Resolvedor**: convierte una consulta lógica (`gasto_total por producto`) en SQL con joins automáticos (BFS sobre el grafo de relaciones).
- **Multi-DB**: DuckDB (local), Postgres, MySQL — vía dialectos intercambiables.
- **Caché semántica**: TTL por métrica + filtros.
- **Dos formas de consumo**:
  - Librería Go: `engine.New(cfg)` + `engine.Query(ctx, q)`
  - Sidecar: binario con JSON-RPC 2.0 por stdin/stdout (para la app Tauri)

## Arquitectura

La documentación completa (diagramas Mermaid, componentes, protocolo IPC, plan de fases) está en **[ARQUITECTURA-MOTOR-SEMANTICO.md](./ARQUITECTURA-MOTOR-SEMANTICO.md)**.

```
semantic-engine/
├── cmd/
│   ├── semantic-sidecar/    # sidecar: loop JSON-RPC por stdio (fase 5)
│   └── engine-cli/          # CLI de desarrollo (fase 1)
├── pkg/engine/              # API pública importable
├── internal/                # model · catalog · resolver · planner · executor · dialect · rpc
├── examples/recipes/        # modelo de ejemplo: recetas + compras (fase 2)
└── config/                  # connections.example.yaml
```

## Estado

| Fase | Contenido | Estado |
|------|-----------|--------|
| 1 | Catálogo (`model` + `catalog`) + CLI `validate` | ⬜ |
| 2 | `engine.Query` con DuckDB local | ⬜ |
| 3 | Joins automáticos + dimensiones | ⬜ |
| 4 | Multi-DB (Postgres/MySQL) | ⬜ |
| 5 | Sidecar JSON-RPC (stdio) | ⬜ |

## Uso (futuro)

```go
import "github.com/dosideveloper/semantic-engine/pkg/engine"

cfg := engine.Config{ ModelsPath: "./models", ConnectionsPath: "./config/connections.yaml" }
e, _ := engine.New(cfg)
res, _ := e.Query(ctx, engine.Query{ Entity: "compra", Metrics: []string{"gasto_total"}, Dimensions: []string{"producto"} })
```

## Consumo desde otro repo privado (GOPRIVATE)

```bash
export GOPRIVATE=github.com/dosideveloper/*
export GONOSUMDB=github.com/dosideveloper/*
# Autenticación: SSH key o PAT con scope repo
go get github.com/dosideveloper/semantic-engine@latest
```

## Desarrollo

```bash
go build ./...
go test ./...
```

---

Made in Venezuela 🇻🇪
