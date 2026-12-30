// Package dialect abstrae las diferencias de SQL entre DuckDB, Postgres,
// MySQL y SQLite.
package dialect

import (
	"fmt"
	"strings"

	"github.com/dosideveloper/semantic-engine/internal/errs"
)

// Dialect es la interfaz que debe implementar cada motor SQL.
type Dialect interface {
	Name() string
	QuoteIdent(name string) string
	Cast(expr, typ string) string
	DateTrunc(unit, expr string) string
	Placeholder(index int) string // index empieza en 1
	LimitOffset(limit, offset int) string
}

// Quote escapa un identificador entre comillas dobles.
func Quote(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// QuotePath cotiza un identificador compuesto (esquema.tabla).
func QuotePath(parts ...string) string {
	quoted := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		quoted = append(quoted, Quote(p))
	}
	return strings.Join(quoted, ".")
}

// NormalizeUnit traduce granularidades en español/inglés a unidad canónica.
func NormalizeUnit(unit string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "day", "dia", "día", "d":
		return "day", true
	case "week", "semana", "sem":
		return "week", true
	case "month", "mes", "m":
		return "month", true
	case "quarter", "trimestre", "q", "trim":
		return "quarter", true
	case "year", "ano", "año", "anio", "y":
		return "year", true
	default:
		return "", false
	}
}

// For devuelve el dialecto para un tipo de conexión.
func For(kind string) (Dialect, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "duckdb":
		return duckdbDialect{}, nil
	case "postgres", "postgresql", "pgx":
		return postgresDialect{}, nil
	case "mysql", "mariadb":
		return mysqlDialect{}, nil
	case "sqlite", "sqlite3":
		return sqliteDialect{}, nil
	default:
		return nil, errs.Newf(errs.CodeInvalidConfig, "dialecto no soportado: %q", kind)
	}
}

// Names lista los dialectos soportados.
func Names() []string {
	return []string{"duckdb", "postgres", "mysql", "sqlite"}
}

// ---------------------------------------------------------------------------
// DuckDB
// ---------------------------------------------------------------------------

type duckdbDialect struct{}

func (duckdbDialect) Name() string                  { return "duckdb" }
func (duckdbDialect) QuoteIdent(name string) string { return Quote(name) }
func (duckdbDialect) Placeholder(int) string        { return "?" }
func (duckdbDialect) LimitOffset(limit, offset int) string {
	return limitOffset("duckdb", limit, offset)
}

func (duckdbDialect) Cast(expr, typ string) string {
	return "CAST(" + expr + " AS " + castType(map[string]string{
		"string": "VARCHAR", "int": "INTEGER", "float": "DOUBLE",
		"bool": "BOOLEAN", "date": "DATE",
	}, typ) + ")"
}

func (duckdbDialect) DateTrunc(unit, expr string) string {
	return fmt.Sprintf("DATE_TRUNC('%s', %s)", canonicalUnit(unit), expr)
}

// ---------------------------------------------------------------------------
// Postgres
// ---------------------------------------------------------------------------

type postgresDialect struct{}

func (postgresDialect) Name() string                  { return "postgres" }
func (postgresDialect) QuoteIdent(name string) string { return Quote(name) }
func (postgresDialect) Placeholder(index int) string  { return fmt.Sprintf("$%d", index) }
func (postgresDialect) LimitOffset(limit, offset int) string {
	return limitOffset("postgres", limit, offset)
}

func (postgresDialect) Cast(expr, typ string) string {
	return "CAST(" + expr + " AS " + castType(map[string]string{
		"string": "VARCHAR", "int": "INTEGER", "float": "DOUBLE PRECISION",
		"bool": "BOOLEAN", "date": "DATE",
	}, typ) + ")"
}

func (postgresDialect) DateTrunc(unit, expr string) string {
	return fmt.Sprintf("DATE_TRUNC('%s', %s)", canonicalUnit(unit), expr)
}

// ---------------------------------------------------------------------------
// MySQL
// ---------------------------------------------------------------------------

type mysqlDialect struct{}

func (mysqlDialect) Name() string { return "mysql" }
func (mysqlDialect) QuoteIdent(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}
func (mysqlDialect) Placeholder(int) string { return "?" }
func (mysqlDialect) LimitOffset(limit, offset int) string {
	return limitOffset("mysql", limit, offset)
}

func (mysqlDialect) Cast(expr, typ string) string {
	return "CAST(" + expr + " AS " + castType(map[string]string{
		"string": "CHAR", "int": "SIGNED", "float": "DOUBLE",
		"bool": "SIGNED", "date": "DATE",
	}, typ) + ")"
}

func (mysqlDialect) DateTrunc(unit, expr string) string {
	switch canonicalUnit(unit) {
	case "day":
		return fmt.Sprintf("DATE(%s)", expr)
	case "week":
		return fmt.Sprintf("DATE_SUB(DATE(%s), INTERVAL WEEKDAY(%s) DAY)", expr, expr)
	case "month":
		return fmt.Sprintf("DATE_FORMAT(%s, '%%Y-%%m-01')", expr)
	case "quarter":
		return fmt.Sprintf("STR_TO_DATE(CONCAT(YEAR(%s), '-', LPAD((QUARTER(%s) - 1) * 3 + 1, 2, '0'), '-01'), '%%Y-%%m-%%d')", expr, expr)
	default: // year
		return fmt.Sprintf("DATE_FORMAT(%s, '%%Y-01-01')", expr)
	}
}

// ---------------------------------------------------------------------------
// SQLite (motor local embebido en build sin CGO)
// ---------------------------------------------------------------------------

type sqliteDialect struct{}

func (sqliteDialect) Name() string                  { return "sqlite" }
func (sqliteDialect) QuoteIdent(name string) string { return Quote(name) }
func (sqliteDialect) Placeholder(int) string        { return "?" }
func (sqliteDialect) LimitOffset(limit, offset int) string {
	return limitOffset("sqlite", limit, offset)
}

func (sqliteDialect) Cast(expr, typ string) string {
	return "CAST(" + expr + " AS " + castType(map[string]string{
		"string": "TEXT", "int": "INTEGER", "float": "REAL",
		"bool": "INTEGER", "date": "TEXT",
	}, typ) + ")"
}

func (sqliteDialect) DateTrunc(unit, expr string) string {
	switch canonicalUnit(unit) {
	case "day":
		return fmt.Sprintf("date(%s)", expr)
	case "week":
		return fmt.Sprintf("date(%s, '-' || ((CAST(strftime('%%w', %s) AS INTEGER) + 6) %% 7) || ' days')", expr, expr)
	case "month":
		return fmt.Sprintf("strftime('%%Y-%%m-01', %s)", expr)
	case "quarter":
		return fmt.Sprintf("strftime('%%Y-', %s) || printf('%%02d', ((CAST(strftime('%%m', %s) AS INTEGER) - 1) / 3) * 3 + 1) || '-01'", expr, expr)
	default: // year
		return fmt.Sprintf("strftime('%%Y-01-01', %s)", expr)
	}
}

// ---------------------------------------------------------------------------
// utilidades
// ---------------------------------------------------------------------------

func castType(mapping map[string]string, typ string) string {
	if t, ok := mapping[strings.ToLower(strings.TrimSpace(typ))]; ok {
		return t
	}
	return strings.ToUpper(typ)
}

func canonicalUnit(unit string) string {
	if u, ok := NormalizeUnit(unit); ok {
		return u
	}
	return strings.ToLower(unit)
}

func limitOffset(kind string, limit, offset int) string {
	if limit <= 0 && offset <= 0 {
		return ""
	}
	switch kind {
	case "mysql":
		if limit <= 0 {
			return fmt.Sprintf("LIMIT 18446744073709551615 OFFSET %d", offset)
		}
		if offset > 0 {
			return fmt.Sprintf("LIMIT %d OFFSET %d", limit, offset)
		}
		return fmt.Sprintf("LIMIT %d", limit)
	case "sqlite":
		if limit <= 0 {
			return fmt.Sprintf("LIMIT -1 OFFSET %d", offset)
		}
		if offset > 0 {
			return fmt.Sprintf("LIMIT %d OFFSET %d", limit, offset)
		}
		return fmt.Sprintf("LIMIT %d", limit)
	default:
		if limit > 0 && offset > 0 {
			return fmt.Sprintf("LIMIT %d OFFSET %d", limit, offset)
		}
		if limit > 0 {
			return fmt.Sprintf("LIMIT %d", limit)
		}
		return fmt.Sprintf("OFFSET %d", offset)
	}
}
