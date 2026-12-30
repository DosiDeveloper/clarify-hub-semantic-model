// Package executor ejecuta SQL contra las conexiones configuradas.
//
// Drivers registrados:
//   - local (sqlite / duckdb): SQLite puro en Go (modernc.org/sqlite). En
//     builds sin CGO, las conexiones de tipo duckdb usan este motor local con
//     dialecto compatible (ver EffectiveDialect).
//   - postgres: pgx/v5 stdlib (puro Go).
//   - mysql: go-sql-driver/mysql (puro Go).
package executor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"

	"github.com/dosideveloper/semantic-engine/internal/dialect"
	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/model"
)

// Manager mantiene las conexiones abiertas (pool por conexión lógica).
type Manager struct {
	mu       sync.Mutex
	conns    map[string]model.Connection
	baseDirs []string
	dbs      map[string]*sql.DB
}

// NewManager crea un manager con las conexiones dadas.
func NewManager(conns map[string]model.Connection, baseDirs []string) *Manager {
	copied := make(map[string]model.Connection, len(conns))
	for k, v := range conns {
		copied[k] = v
	}
	return &Manager{
		conns:    copied,
		baseDirs: append([]string{}, baseDirs...),
		dbs:      map[string]*sql.DB{},
	}
}

// Update reemplaza las conexiones y cierra los pools abiertos.
func (m *Manager) Update(conns map[string]model.Connection, baseDirs []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, db := range m.dbs {
		_ = db.Close()
		delete(m.dbs, name)
	}
	m.conns = make(map[string]model.Connection, len(conns))
	for k, v := range conns {
		m.conns[k] = v
	}
	m.baseDirs = append([]string{}, baseDirs...)
}

// AddConnection registra una conexión nueva en tiempo de ejecución.
func (m *Manager) AddConnection(name string, conn model.Connection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.conns[name] = conn
	if db, ok := m.dbs[name]; ok {
		_ = db.Close()
		delete(m.dbs, name)
	}
}

// Close cierra todos los pools.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var firstErr error
	for name, db := range m.dbs {
		if err := db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		delete(m.dbs, name)
	}
	return firstErr
}

// Connection devuelve la configuración de una conexión.
func (m *Manager) Connection(name string) (model.Connection, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	conn, ok := m.conns[name]
	return conn, ok
}

// ConnectionNames devuelve los nombres de conexiones configuradas.
func (m *Manager) ConnectionNames() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.conns))
	for k := range m.conns {
		out = append(out, k)
	}
	return out
}

// EffectiveDialect devuelve el dialecto con el que realmente se ejecuta una
// conexión. En este build sin CGO, duckdb se ejecuta sobre SQLite local.
func (m *Manager) EffectiveDialect(name string) (dialect.Dialect, error) {
	m.mu.Lock()
	conn, ok := m.conns[name]
	m.mu.Unlock()
	if !ok {
		return nil, errs.Newf(errs.CodeConnectionMissing, "conexión desconocida: %q", name)
	}
	return dialectFor(conn)
}

func dialectFor(conn model.Connection) (dialect.Dialect, error) {
	kind := strings.ToLower(strings.TrimSpace(conn.Tipo))
	switch kind {
	case "duckdb":
		// Sin CGO no hay driver nativo de DuckDB: el almacenamiento local es
		// SQLite y por tanto el SQL debe ser compatible con SQLite.
		return dialect.For("sqlite")
	case "sqlite":
		return dialect.For("sqlite")
	case "postgres", "postgresql":
		return dialect.For("postgres")
	case "mysql", "mariadb":
		return dialect.For("mysql")
	default:
		return nil, errs.Newf(errs.CodeInvalidConfig, "tipo de conexión no soportado: %q", conn.Tipo)
	}
}

func (m *Manager) open(ctx context.Context, name string) (*sql.DB, model.Connection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	conn, ok := m.conns[name]
	if !ok {
		return nil, model.Connection{}, errs.Newf(errs.CodeConnectionMissing, "conexión desconocida: %q", name)
	}
	if db, ok := m.dbs[name]; ok {
		return db, conn, nil
	}

	kind := strings.ToLower(strings.TrimSpace(conn.Tipo))
	var (
		driver string
		dsn    string
		err    error
	)
	switch kind {
	case "duckdb", "sqlite":
		driver = "sqlite"
		dsn, err = m.localDSN(name, conn)
		if err != nil {
			return nil, model.Connection{}, err
		}
	case "postgres", "postgresql":
		driver = "pgx"
		dsn = postgresDSN(name, conn)
	case "mysql", "mariadb":
		driver = "mysql"
		dsn = mysqlDSN(name, conn)
	default:
		return nil, model.Connection{}, errs.Newf(errs.CodeInvalidConfig, "tipo de conexión no soportado: %q", conn.Tipo)
	}

	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, model.Connection{}, errs.Wrap(errs.CodeDBError, fmt.Sprintf("no se pudo abrir la conexión %q", name), err)
	}
	if driver == "sqlite" {
		// Un solo pool connection: mantiene viva una BD :memory: y evita locks.
		db.SetMaxOpenConns(1)
	} else {
		db.SetMaxOpenConns(8)
		db.SetMaxIdleConns(2)
	}

	// Para conexiones locales, si hay csv_dir, crear tablas desde CSVs.
	if driver == "sqlite" && strings.TrimSpace(conn.CSVDir) != "" {
		csvDir := m.resolvePath(conn.CSVDir)
		if err := SeedDirectory(ctx, db, csvDir); err != nil {
			_ = db.Close()
			return nil, model.Connection{}, errs.Wrap(errs.CodeDBError,
				fmt.Sprintf("no se pudieron cargar los CSV de la conexión %q", name), err)
		}
	}

	m.dbs[name] = db
	return db, conn, nil
}

func (m *Manager) localDSN(name string, conn model.Connection) (string, error) {
	raw := strings.TrimSpace(conn.Path)
	if raw == ":memory:" || raw == "" && strings.EqualFold(conn.Tipo, "sqlite") {
		safe := strings.NewReplacer("/", "_", "\\", "_", " ", "_").Replace(name)
		return "file:semantic-" + safe + "?mode=memory&cache=shared", nil
	}
	resolved := m.resolvePath(raw)
	if resolved == ":memory:" {
		return "file::memory:?cache=shared", nil
	}
	dir := filepath.Dir(resolved)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", errs.Wrap(errs.CodeInvalidConfig, fmt.Sprintf("no se pudo crear el directorio %q", dir), err)
		}
	}
	return resolved, nil
}

// resolvePath busca una ruta relativa en cwd, junto a los archivos de modelo
// o junto a su directorio padre. Si no existe aún, elige una ubicación
// razonable (el padre del directorio del modelo para rutas tipo ../data/...).
func (m *Manager) resolvePath(p string) string {
	p = filepath.FromSlash(strings.TrimSpace(p))
	if p == "" || filepath.IsAbs(p) || p == ":memory:" {
		return p
	}
	// Windows: distingue :memory: transformado por FromSlash
	if p == ":memory:" {
		return p
	}
	cwd, _ := os.Getwd()
	var candidates []string
	if cwd != "" {
		candidates = append(candidates, filepath.Join(cwd, p))
	}
	for _, base := range m.baseDirs {
		candidates = append(candidates, filepath.Join(base, p))
		parent := filepath.Dir(base)
		if parent != "" && parent != base {
			candidates = append(candidates, filepath.Join(parent, p))
		}
	}
	for _, cand := range candidates {
		if _, err := os.Stat(cand); err == nil {
			return filepath.Clean(cand)
		}
	}
	// No existe: elegir destino de creación.
	if len(m.baseDirs) > 0 {
		parent := filepath.Dir(m.baseDirs[0])
		return filepath.Clean(filepath.Join(parent, p))
	}
	return filepath.Clean(p)
}

func envPassword(name string, conn model.Connection, generic ...string) string {
	if strings.TrimSpace(conn.PasswordEnv) != "" {
		return os.Getenv(conn.PasswordEnv)
	}
	safe := strings.ToUpper(name)
	safe = strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(safe)
	if v := os.Getenv("SEMANTIC_" + safe + "_PASSWORD"); v != "" {
		return v
	}
	for _, g := range generic {
		if v := os.Getenv(g); v != "" {
			return v
		}
	}
	return ""
}

func postgresDSN(name string, conn model.Connection) string {
	port := conn.Port
	if port == 0 {
		port = 5432
	}
	host := conn.Host
	if host == "" {
		host = "localhost"
	}
	sslmode := conn.SSLMode
	if sslmode == "" {
		sslmode = "disable"
	}
	u := &url.URL{
		Scheme: "postgres",
		Host:   fmt.Sprintf("%s:%d", host, port),
		Path:   "/" + conn.DBName,
	}
	if conn.User != "" {
		password := envPassword(name, conn, "SEMANTIC_PG_PASSWORD", "SEMANTIC_POSTGRES_PASSWORD")
		if password != "" {
			u.User = url.UserPassword(conn.User, password)
		} else {
			u.User = url.User(conn.User)
		}
	}
	q := url.Values{}
	q.Set("sslmode", sslmode)
	u.RawQuery = q.Encode()
	return u.String()
}

func mysqlDSN(name string, conn model.Connection) string {
	port := conn.Port
	if port == 0 {
		port = 3306
	}
	host := conn.Host
	if host == "" {
		host = "localhost"
	}
	password := envPassword(name, conn, "SEMANTIC_MYSQL_PASSWORD")
	auth := conn.User
	if password != "" {
		auth += ":" + password
	}
	return fmt.Sprintf("%s@tcp(%s:%d)/%s?parseTime=true&charset=utf8mb4", auth, host, port, conn.DBName)
}

// Ping verifica que una conexión responde.
func (m *Manager) Ping(ctx context.Context, name string) error {
	db, _, err := m.open(ctx, name)
	if err != nil {
		return err
	}
	if err := db.PingContext(ctx); err != nil {
		return classifyError(fmt.Sprintf("la conexión %q no responde", name), err)
	}
	return nil
}

// Execute ejecuta una consulta y devuelve columnas + filas listas para JSON.
func (m *Manager) Execute(ctx context.Context, name, sqlText string, args []any) ([]string, [][]any, error) {
	db, _, err := m.open(ctx, name)
	if err != nil {
		return nil, nil, err
	}
	rows, err := db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, nil, classifyError("error ejecutando la consulta", err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, nil, classifyError("error leyendo columnas", err)
	}
	result := make([][]any, 0)
	for rows.Next() {
		raw := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, classifyError("error leyendo filas", err)
		}
		row := make([]any, len(cols))
		for i, v := range raw {
			row[i] = normalizeValue(v)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, classifyError("error recorriendo el resultado", err)
	}
	if cols == nil {
		cols = []string{}
	}
	return cols, result, nil
}

func normalizeValue(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case []byte:
		return string(x)
	case time.Time:
		if x.Hour() == 0 && x.Minute() == 0 && x.Second() == 0 && x.Nanosecond() == 0 {
			return x.Format("2006-01-02")
		}
		return x.Format(time.RFC3339)
	case int:
		return int64(x)
	case int32:
		return int64(x)
	case float32:
		return float64(x)
	case bool, string, int64, float64:
		return x
	default:
		return fmt.Sprint(x)
	}
}

func classifyError(message string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return errs.Wrap(errs.CodeDBTimeout, "la consulta excedió el tiempo límite", err)
	}
	return errs.Wrap(errs.CodeDBError, message, err)
}

// TestConnection abre y hace ping (usado por connections.test).
func (m *Manager) TestConnection(ctx context.Context, name string) error {
	if _, ok := m.Connection(name); !ok {
		return errs.Newf(errs.CodeConnectionMissing, "conexión desconocida: %q", name)
	}
	return m.Ping(ctx, name)
}
