package engine

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dosideveloper/semantic-engine/internal/catalog"
	"github.com/dosideveloper/semantic-engine/internal/dialect"
	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/executor"
	"github.com/dosideveloper/semantic-engine/internal/metrx"
	"github.com/dosideveloper/semantic-engine/internal/model"
	"github.com/dosideveloper/semantic-engine/internal/planner"
	"github.com/dosideveloper/semantic-engine/internal/query"
	"github.com/dosideveloper/semantic-engine/internal/resolver"
)

const (
	defaultCacheTTL     = 60 * time.Second
	defaultQueryTimeout = 30 * time.Second
)

// Engine orquesta catálogo, resolvedor, caché y ejecutor.
type Engine struct {
	cfg Config

	mu       sync.RWMutex
	cat      *catalog.Catalog
	resolver *resolver.Resolver
	cache    *planner.Cache
	exec     *executor.Manager

	statusMu   sync.Mutex
	status     map[string]string
	runtimeMu  sync.Mutex
	runtimeCon map[string]model.Connection
}

// New construye el motor cargando modelos y conexiones.
func New(cfg Config) (*Engine, error) {
	if strings.TrimSpace(cfg.ModelsPath) == "" {
		return nil, errs.New(errs.CodeInvalidConfig, "ModelsPath es obligatorio")
	}
	cacheTTL := cfg.CacheTTL
	if cacheTTL == 0 {
		cacheTTL = defaultCacheTTL
	}
	if cacheTTL < 0 {
		cacheTTL = 0
	}
	if cfg.QueryTimeout <= 0 {
		cfg.QueryTimeout = defaultQueryTimeout
	}

	cat, err := catalog.LoadDir(cfg.ModelsPath, cfg.ConnectionsPath)
	if err != nil {
		return nil, err
	}
	e := &Engine{
		cfg:        cfg,
		cat:        cat,
		resolver:   resolver.New(cat),
		cache:      planner.NewCache(cacheTTL),
		exec:       executor.NewManager(cat.Connections(), cat.BaseDirs()),
		status:     map[string]string{},
		runtimeCon: map[string]model.Connection{},
	}
	return e, nil
}

// Catalog devuelve el catálogo actual (inmutable; se reemplaza al recargar).
func (e *Engine) Catalog() *catalog.Catalog {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cat
}

// Query resuelve y ejecuta una consulta semántica.
func (e *Engine) Query(ctx context.Context, q query.Query) (*query.Result, error) {
	start := time.Now()

	e.mu.RLock()
	defer e.mu.RUnlock()

	ent, ok := e.cat.Entity(strings.TrimSpace(q.Entity))
	if !ok {
		return nil, errs.Newf(errs.CodeEntityNotFound, "entidad desconocida: %q", q.Entity)
	}
	ref, _, err := e.cat.ResolveSource(ent, q.Connection)
	if err != nil {
		return nil, err
	}
	d, err := e.exec.EffectiveDialect(ref.Connection)
	if err != nil {
		return nil, err
	}

	key := planner.Key(e.cat.Generation(), ref.Connection, q)
	if cached, ok := e.cache.Get(key); ok {
		cached.Cached = true
		elapsed := time.Since(start).Milliseconds()
		if elapsed < 1 {
			elapsed = 1
		}
		cached.ElapsedMS = elapsed
		cached.DurationMS = elapsed
		return cached, nil
	}

	plan, err := e.resolver.Resolve(q, d)
	if err != nil {
		return nil, err
	}

	execCtx, cancel := context.WithTimeout(ctx, e.cfg.QueryTimeout)
	defer cancel()
	_, rows, err := e.exec.Execute(execCtx, plan.Connection, plan.SQL, plan.Args)
	if err != nil {
		return nil, err
	}

	elapsed := time.Since(start).Milliseconds()
	if elapsed < 1 {
		elapsed = 1
	}
	res := &query.Result{
		Columns:    append([]string(nil), plan.Columns...),
		Rows:       rows,
		SQL:        plan.SQL,
		Cached:     false,
		ElapsedMS:  elapsed,
		DurationMS: elapsed,
	}
	if res.Columns == nil {
		res.Columns = []string{}
	}
	if res.Rows == nil {
		res.Rows = [][]any{}
	}
	e.cache.Set(key, res, plan.Entities)
	return res, nil
}

// normalizeMetrxText normaliza saltos de línea y recorta espacios exteriores para
// que la clave de caché sea estable.
func normalizeMetrxText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.TrimSpace(text)
}

// prepareMetrx parsea la consulta, infiere la entidad base, resuelve la conexión
// y el dialecto efectivo. El llamador debe mantener e.mu.RLock.
func (e *Engine) prepareMetrx(text string) (*metrx.Query, *model.Entity, string, dialect.Dialect, error) {
	parsed, err := metrx.ParseQuery(text)
	if err != nil {
		return nil, nil, "", nil, err
	}
	base, err := e.resolver.MetrxBase(parsed)
	if err != nil {
		return nil, nil, "", nil, err
	}
	ref, _, err := e.cat.ResolveSource(base, "")
	if err != nil {
		return nil, nil, "", nil, err
	}
	d, err := e.exec.EffectiveDialect(ref.Connection)
	if err != nil {
		return nil, nil, "", nil, err
	}
	return parsed, base, ref.Connection, d, nil
}

// QueryMetrx resuelve (Metrx -> SQL) y ejecuta una consulta de Metrx de fase 1.
func (e *Engine) QueryMetrx(ctx context.Context, text string) (*query.Result, error) {
	start := time.Now()
	normalized := normalizeMetrxText(text)

	e.mu.RLock()
	defer e.mu.RUnlock()

	parsed, base, connection, d, err := e.prepareMetrx(normalized)
	if err != nil {
		return nil, err
	}

	key := planner.MetrxKey(e.cat.Generation(), connection, normalized)
	if cached, ok := e.cache.Get(key); ok {
		cached.Cached = true
		elapsed := time.Since(start).Milliseconds()
		if elapsed < 1 {
			elapsed = 1
		}
		cached.ElapsedMS = elapsed
		cached.DurationMS = elapsed
		return cached, nil
	}

	plan, err := e.resolver.ResolveMetrx(parsed, base, d)
	if err != nil {
		return nil, err
	}

	execCtx, cancel := context.WithTimeout(ctx, e.cfg.QueryTimeout)
	defer cancel()
	_, rows, err := e.exec.Execute(execCtx, plan.Connection, plan.SQL, plan.Args)
	if err != nil {
		return nil, err
	}

	elapsed := time.Since(start).Milliseconds()
	if elapsed < 1 {
		elapsed = 1
	}
	res := &query.Result{
		Columns:    append([]string(nil), plan.Columns...),
		Rows:       rows,
		SQL:        plan.SQL,
		Language:   "metrx",
		Cached:     false,
		ElapsedMS:  elapsed,
		DurationMS: elapsed,
	}
	if res.Columns == nil {
		res.Columns = []string{}
	}
	if res.Rows == nil {
		res.Rows = [][]any{}
	}
	e.cache.Set(key, res, plan.Entities)
	return res, nil
}

// PreviewMetrx compila una consulta de Metrx a SQL sin ejecutarla.
func (e *Engine) PreviewMetrx(ctx context.Context, text string) (*PlanPreview, error) {
	normalized := normalizeMetrxText(text)
	e.mu.RLock()
	defer e.mu.RUnlock()

	parsed, base, _, d, err := e.prepareMetrx(normalized)
	if err != nil {
		return nil, err
	}
	plan, err := e.resolver.ResolveMetrx(parsed, base, d)
	if err != nil {
		return nil, err
	}
	return &PlanPreview{
		SQL:        plan.SQL,
		Args:       plan.Args,
		Columns:    plan.Columns,
		Connection: plan.Connection,
		Language:   "metrx",
	}, nil
}

// PlanPreview es el SQL resuelto de una consulta sin ejecutarla.
type PlanPreview struct {
	SQL        string   `json:"sql"`
	Args       []any    `json:"args"`
	Columns    []string `json:"columns"`
	Connection string   `json:"connection"`
	Language   string   `json:"language,omitempty"`
}

// Preview resuelve una consulta a SQL sin ejecutarla (vista previa / depuración).
func (e *Engine) Preview(ctx context.Context, q query.Query) (*PlanPreview, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	ent, ok := e.cat.Entity(strings.TrimSpace(q.Entity))
	if !ok {
		return nil, errs.Newf(errs.CodeEntityNotFound, "entidad desconocida: %q", q.Entity)
	}
	ref, _, err := e.cat.ResolveSource(ent, q.Connection)
	if err != nil {
		return nil, err
	}
	d, err := e.exec.EffectiveDialect(ref.Connection)
	if err != nil {
		return nil, err
	}
	plan, err := e.resolver.Resolve(q, d)
	if err != nil {
		return nil, err
	}
	return &PlanPreview{
		SQL:        plan.SQL,
		Args:       plan.Args,
		Columns:    plan.Columns,
		Connection: plan.Connection,
	}, nil
}

// Dialects lista los dialectos disponibles.
func (e *Engine) Dialects() []string {
	return dialect.Names()
}

// Connections lista las conexiones configuradas con su estado.
func (e *Engine) Connections(ctx context.Context) []ConnectionInfo {
	e.mu.RLock()
	cat := e.cat
	exec := e.exec
	e.mu.RUnlock()

	conns := cat.Connections()
	e.runtimeMu.Lock()
	for name, conn := range e.runtimeCon {
		conns[name] = conn
	}
	e.runtimeMu.Unlock()

	names := make([]string, 0, len(conns))
	for name := range conns {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]ConnectionInfo, 0, len(names))
	for _, name := range names {
		conn := conns[name]
		kind := strings.ToLower(strings.TrimSpace(conn.Tipo))
		status := e.getStatus(name)
		if status == "" {
			if kind == "duckdb" || kind == "sqlite" {
				pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				if err := exec.Ping(pingCtx, name); err != nil {
					status = "error"
				} else {
					status = "ok"
				}
				cancel()
			} else {
				status = "sin probar"
			}
		}
		out = append(out, ConnectionInfo{ID: name, Name: name, Kind: conn.Tipo, Status: status})
	}
	return out
}

// TestConnection prueba una conexión y guarda su estado.
func (e *Engine) TestConnection(ctx context.Context, name string) error {
	e.mu.RLock()
	exec := e.exec
	e.mu.RUnlock()
	_, known := e.lookupConnection(name)
	if !known {
		err := errs.Newf(errs.CodeConnectionMissing, "conexión desconocida: %q", name)
		e.setStatus(name, "error")
		return err
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := exec.TestConnection(pingCtx, name)
	if err != nil {
		e.setStatus(name, "error")
		return err
	}
	e.setStatus(name, "ok")
	return nil
}

// CreateConnection registra una conexión en tiempo de ejecución (extensión
// local del contrato RPC).
func (e *Engine) CreateConnection(ctx context.Context, in CreateConnectionInput) (ConnectionInfo, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return ConnectionInfo{}, errs.New(errs.CodeInvalidConfig, "la conexión necesita un nombre")
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	switch kind {
	case "duckdb", "sqlite", "postgres", "postgresql", "mysql", "mariadb":
	default:
		return ConnectionInfo{}, errs.Newf(errs.CodeInvalidConfig, "tipo de conexión no soportado: %q", in.Kind)
	}
	if _, exists := e.lookupConnection(name); exists {
		return ConnectionInfo{}, errs.Newf(errs.CodeConnectionExists, "ya existe una conexión con ese nombre: %q", name)
	}
	conn := model.Connection{
		Tipo:        kind,
		Path:        in.Path,
		Host:        in.Host,
		Port:        in.Port,
		DBName:      in.DBName,
		User:        in.User,
		PasswordEnv: in.PasswordEnv,
		SSLMode:     in.SSLMode,
		CSVDir:      in.CSVDir,
		Seed:        in.Seed,
	}
	if kind == "duckdb" || kind == "sqlite" {
		if conn.Path == "" {
			conn.Path = ":memory:"
		}
	} else {
		if conn.Host == "" {
			conn.Host = "localhost"
		}
		if conn.DBName == "" {
			conn.DBName = name
		}
		if conn.User == "" {
			conn.User = "app"
		}
	}
	e.runtimeMu.Lock()
	e.runtimeCon[name] = conn
	e.runtimeMu.Unlock()
	e.mu.RLock()
	exec := e.exec
	e.mu.RUnlock()
	exec.AddConnection(name, conn)
	status := "sin probar"
	if kind == "duckdb" || kind == "sqlite" {
		status = "ok"
	}
	e.setStatus(name, status)
	return ConnectionInfo{ID: name, Name: name, Kind: conn.Tipo, Status: status}, nil
}

func (e *Engine) lookupConnection(name string) (model.Connection, bool) {
	e.mu.RLock()
	cat := e.cat
	e.mu.RUnlock()
	if conn, ok := cat.Connection(name); ok {
		return conn, true
	}
	e.runtimeMu.Lock()
	defer e.runtimeMu.Unlock()
	conn, ok := e.runtimeCon[name]
	return conn, ok
}

func (e *Engine) getStatus(name string) string {
	e.statusMu.Lock()
	defer e.statusMu.Unlock()
	return e.status[name]
}

func (e *Engine) setStatus(name, status string) {
	e.statusMu.Lock()
	e.status[name] = status
	e.statusMu.Unlock()
}

// Reload relee los modelos desde disco. Si la validación falla conserva el
// catálogo anterior.
func (e *Engine) Reload() ReloadResult {
	cat, err := catalog.LoadDir(e.cfg.ModelsPath, e.cfg.ConnectionsPath)
	if err != nil {
		return reloadFailure(err)
	}
	return e.installCatalog(cat)
}

// ReloadTMDL valida y aplica un modelo TMDL recibido en caliente (editor).
// Si falla conserva el catálogo anterior.
func (e *Engine) ReloadTMDL(tmdlContent string) ReloadResult {
	if strings.TrimSpace(tmdlContent) == "" {
		return ReloadResult{OK: false, Error: "el modelo está vacío", Errors: []string{"el modelo está vacío"}}
	}
	e.mu.RLock()
	existing := e.cat
	e.mu.RUnlock()
	baseDir := "."
	if dirs := existing.BaseDirs(); len(dirs) > 0 {
		baseDir = dirs[0]
	}
	files := []catalog.SourceFile{{Name: "<editor>", Content: tmdlContent, BaseDir: baseDir}}
	// Las conexiones actuales se conservan si el TMDL no las redefine.
	cat, err := catalog.Build(catalog.BuildOptions{
		Files:       files,
		Connections: existing.Connections(),
	})
	if err != nil {
		return reloadFailure(err)
	}
	return e.installCatalog(cat)
}

func reloadFailure(err error) ReloadResult {
	res := ReloadResult{OK: false, Error: err.Error()}
	if e, ok := errs.As(err); ok {
		res.Error = e.Message
		if issues, ok := e.Details.([]string); ok && len(issues) > 0 {
			res.Errors = issues
		} else {
			res.Errors = []string{e.Message}
		}
	} else {
		res.Errors = []string{err.Error()}
	}
	return res
}

func (e *Engine) installCatalog(cat *catalog.Catalog) ReloadResult {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cat = cat
	e.resolver = resolver.New(cat)
	e.exec.Update(cat.Connections(), cat.BaseDirs())
	e.cache.Clear()
	return ReloadResult{OK: true, Entities: len(cat.Entities())}
}

// Close libera las conexiones abiertas.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.exec != nil {
		return e.exec.Close()
	}
	return nil
}

// ValidateModels valida un modelo sin ejecutar consultas. Devuelve el número
// de entidades si es válido.
func ValidateModels(modelsPath, connectionsPath string) (int, error) {
	cat, err := catalog.LoadDir(modelsPath, connectionsPath)
	if err != nil {
		return 0, err
	}
	return len(cat.Entities()), nil
}

// FormatError devuelve un mensaje legible para un error del motor.
func FormatError(err error) string {
	if e, ok := errs.As(err); ok {
		if issues, ok := e.Details.([]string); ok && len(issues) > 0 {
			return fmt.Sprintf("%s: %s\n  - %s", e.Code, e.Message, strings.Join(issues, "\n  - "))
		}
		return e.Error()
	}
	if err == nil {
		return ""
	}
	return err.Error()
}
