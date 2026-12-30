// Package catalog carga, valida y expone el catálogo semántico: entidades,
// campos, relaciones (grafo), métricas, segmentos y conexiones.
package catalog

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/metrx"
	"github.com/dosideveloper/semantic-engine/internal/model"
	"github.com/dosideveloper/semantic-engine/internal/tmdl"
)

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Edge es una arista del grafo de relaciones. Se almacena en ambos sentidos.
type Edge struct {
	From     string
	To       string
	Origin   string // entidad que declaró la relación
	Relation model.Relation
	Forward  bool // true si se recorre en el sentido declarado (Origin -> Relation.Entidad)
	Fanout   bool // true si recorrer la arista multiplica filas de From
}

// SourceFile es un archivo TMDL de modelo en memoria.
type SourceFile struct {
	Name    string // ruta o nombre para mensajes de error
	Content string
	BaseDir string // directorio para resolver rutas relativas de conexiones
}

// BuildOptions agrupa los insumos para construir un catálogo.
type BuildOptions struct {
	Files           []SourceFile
	ConnectionsPath string
	Connections     map[string]model.Connection // conexiones base (p. ej. retenidas en caliente)
}

// Catalog es el catálogo semántico inmutable una vez construido.
type Catalog struct {
	entities    map[string]*model.Entity
	order       []string
	connections map[string]model.Connection
	edges       map[string][]Edge
	defaultConn string
	generation  uint64
	sources     map[string]string
	baseDirs    []string
}

var generationSeq uint64
var generationMu sync.Mutex

func nextGeneration() uint64 {
	generationMu.Lock()
	defer generationMu.Unlock()
	generationSeq++
	return generationSeq
}

// LoadDir carga un directorio (o un archivo TMDL) de modelos y opcionalmente
// un archivo de conexiones.
func LoadDir(modelsPath, connectionsPath string) (*Catalog, error) {
	info, err := os.Stat(modelsPath)
	if err != nil {
		return nil, errs.Wrap(errs.CodeInvalidConfig, fmt.Sprintf("no se puede leer el modelo en %q", modelsPath), err)
	}

	var paths []string
	if info.IsDir() {
		err := filepath.WalkDir(modelsPath, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				if path != modelsPath && strings.HasPrefix(entry.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.EqualFold(filepath.Ext(entry.Name()), ".tmdl") {
				paths = append(paths, path)
			}
			return nil
		})
		if err != nil {
			return nil, errs.Wrap(errs.CodeInvalidConfig, fmt.Sprintf("no se puede leer el directorio de modelos %q", modelsPath), err)
		}
		sort.Strings(paths)
	} else {
		paths = []string{modelsPath}
	}
	if len(paths) == 0 {
		return nil, errs.Newf(errs.CodeModelInvalid, "no se encontraron archivos .tmdl de modelo en %q", modelsPath)
	}

	files := make([]SourceFile, 0, len(paths))
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, errs.Wrap(errs.CodeInvalidConfig, fmt.Sprintf("no se pudo leer %q", p), err)
		}
		files = append(files, SourceFile{Name: p, Content: string(data), BaseDir: filepath.Dir(p)})
	}
	return Build(BuildOptions{Files: files, ConnectionsPath: connectionsPath})
}

// LoadConnections lee un archivo connections.tmdl.
func LoadConnections(path string) (map[string]model.Connection, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errs.Wrap(errs.CodeInvalidConfig, fmt.Sprintf("no se pudo leer conexiones %q", path), err)
	}
	conns, issues := tmdl.ParseConnections(tmdl.File{Name: path, Content: string(data)})
	if len(issues) > 0 {
		return nil, errs.New(errs.CodeModelInvalid, fmt.Sprintf("TMDL de conexiones inválido en %s", path)).
			WithDetails(issues)
	}
	if len(conns) == 0 {
		return map[string]model.Connection{}, nil
	}
	return conns, nil
}

// Build parsea, valida y construye un catálogo completo.
func Build(opts BuildOptions) (*Catalog, error) {
	var issues []string
	connections := map[string]model.Connection{}
	for k, v := range opts.Connections {
		connections[k] = v
	}

	var baseDirs []string
	sources := map[string]string{}
	tmdlFiles := make([]tmdl.File, 0, len(opts.Files))
	for _, file := range opts.Files {
		sources[file.Name] = file.Content
		if file.BaseDir != "" {
			baseDirs = append(baseDirs, file.BaseDir)
		}
		tmdlFiles = append(tmdlFiles, tmdl.File{Name: file.Name, Content: file.Content})
	}
	doc, parseIssues := tmdl.ParseFiles(tmdlFiles)
	issues = append(issues, parseIssues...)
	// Las conexiones inline del modelo pisan las retenidas.
	for name, conn := range doc.Connections {
		connections[name] = conn
	}

	if opts.ConnectionsPath != "" {
		conns, err := LoadConnections(opts.ConnectionsPath)
		if err != nil {
			issues = append(issues, err.Error())
		} else {
			for name, conn := range conns {
				connections[name] = conn
			}
			if abs, err := filepath.Abs(opts.ConnectionsPath); err == nil {
				baseDirs = append(baseDirs, filepath.Dir(abs))
			}
		}
	}

	entities := map[string]*model.Entity{}
	for _, table := range doc.Tables {
		key := table.Entity.Nombre
		if _, dup := entities[key]; dup {
			issues = append(issues, fmt.Sprintf("%s:%d: entidad duplicada %q", table.File, table.Line, key))
			continue
		}
		ent := table.Entity
		ent.Nombre = key
		entities[key] = &ent
	}

	for _, rel := range doc.Relationships {
		origin, ok := entities[rel.FromTable]
		if !ok {
			issues = append(issues, fmt.Sprintf("%s:%d: relación %q: entidad origen inexistente %q", rel.File, rel.Line, rel.Name, rel.FromTable))
			continue
		}
		if rel.Kind == "" {
			continue
		}
		origin.Relaciones = append(origin.Relaciones, model.Relation{
			Entidad: rel.ToTable,
			Tipo:    rel.Kind,
			On:      rel.On(),
		})
	}

	names := make([]string, 0, len(entities))
	for name := range entities {
		names = append(names, name)
	}
	sort.Strings(names)

	if len(opts.Files) == 0 && len(issues) == 0 {
		issues = append(issues, "el modelo está vacío: no hay entidades definidas")
	}

	// Validar conexiones.
	connNames := make([]string, 0, len(connections))
	for name := range connections {
		connNames = append(connNames, name)
	}
	sort.Strings(connNames)
	for _, name := range connNames {
		if !identRe.MatchString(name) {
			issues = append(issues, fmt.Sprintf("conexión %q: nombre inválido (usa letras, números y _)", name))
		}
		issues = append(issues, validateConnection(name, connections[name])...)
	}

	// Validar entidades.
	for _, name := range names {
		ent := entities[name]
		issues = append(issues, validateEntity(ent, entities, connections)...)
	}

	if len(issues) > 0 {
		return nil, errs.New(errs.CodeModelInvalid, "el modelo contiene errores de validación").
			WithDetails(issues)
	}

	// Construir grafo de relaciones en ambos sentidos.
	edges := map[string][]Edge{}
	for _, name := range names {
		ent := entities[name]
		for _, rel := range ent.Relaciones {
			fanForward := rel.Tipo == model.RelOneToMany || rel.Tipo == model.RelManyToMany
			fanReverse := rel.Tipo == model.RelManyToOne || rel.Tipo == model.RelManyToMany
			edges[name] = append(edges[name], Edge{
				From: name, To: rel.Entidad, Origin: name, Relation: rel,
				Forward: true, Fanout: fanForward,
			})
			edges[rel.Entidad] = append(edges[rel.Entidad], Edge{
				From: rel.Entidad, To: name, Origin: name, Relation: rel,
				Forward: false, Fanout: fanReverse,
			})
		}
	}

	defaultConn := ""
	if _, ok := connections["local"]; ok {
		defaultConn = "local"
	} else if len(connNames) == 1 {
		defaultConn = connNames[0]
	}

	sort.Strings(baseDirs)
	baseDirs = uniqueStrings(baseDirs)
	return &Catalog{
		entities:    entities,
		order:       names,
		connections: connections,
		edges:       edges,
		defaultConn: defaultConn,
		generation:  nextGeneration(),
		sources:     sources,
		baseDirs:    baseDirs,
	}, nil
}

func uniqueStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func validateConnection(name string, conn model.Connection) []string {
	var issues []string
	kind := strings.ToLower(strings.TrimSpace(conn.Tipo))
	switch kind {
	case "duckdb", "sqlite":
		if strings.TrimSpace(conn.Path) == "" {
			issues = append(issues, fmt.Sprintf("conexión %q: falta path para tipo %s", name, kind))
		}
	case "postgres", "postgresql", "mysql":
		if strings.TrimSpace(conn.Host) == "" {
			issues = append(issues, fmt.Sprintf("conexión %q: falta host", name))
		}
		if strings.TrimSpace(conn.DBName) == "" {
			issues = append(issues, fmt.Sprintf("conexión %q: falta dbname", name))
		}
		if strings.TrimSpace(conn.User) == "" {
			issues = append(issues, fmt.Sprintf("conexión %q: falta user", name))
		}
		if conn.Port < 0 || conn.Port > 65535 {
			issues = append(issues, fmt.Sprintf("conexión %q: puerto inválido %d", name, conn.Port))
		}
	default:
		issues = append(issues, fmt.Sprintf("conexión %q: tipo %q no soportado (duckdb, postgres, mysql, sqlite)", name, conn.Tipo))
	}
	return issues
}

func validateEntity(ent *model.Entity, entities map[string]*model.Entity, connections map[string]model.Connection) []string {
	var issues []string
	prefix := func(msg string) string { return fmt.Sprintf("entidad %q: %s", ent.Nombre, msg) }

	if !identRe.MatchString(ent.Nombre) {
		issues = append(issues, prefix("nombre inválido (usa letras, números y _)"))
	}
	if strings.TrimSpace(ent.Fuente) == "" {
		issues = append(issues, prefix("falta fuente"))
	} else if _, _, _, err := model.SourceParts(ent.Fuente); err != nil {
		issues = append(issues, prefix(err.Error()))
	} else {
		parts := strings.Split(ent.Fuente, ".")
		if len(parts) == 3 {
			if _, ok := connections[parts[0]]; !ok {
				issues = append(issues, prefix(fmt.Sprintf("la fuente %q referencia la conexión inexistente %q", ent.Fuente, parts[0])))
			}
		}
	}

	if len(ent.Campos) == 0 {
		issues = append(issues, prefix("debe declarar al menos un campo"))
	}
	fields := map[string]bool{}
	for _, f := range ent.Campos {
		if !identRe.MatchString(f.Nombre) {
			issues = append(issues, prefix(fmt.Sprintf("campo %q: nombre inválido", f.Nombre)))
		}
		if fields[f.Nombre] {
			issues = append(issues, prefix(fmt.Sprintf("campo duplicado %q", f.Nombre)))
		}
		fields[f.Nombre] = true
		switch strings.ToLower(f.Tipo) {
		case model.TypeString, model.TypeInt, model.TypeFloat, model.TypeDate, model.TypeBool:
		default:
			issues = append(issues, prefix(fmt.Sprintf("campo %q: tipo %q inválido (string|int|float|date|bool)", f.Nombre, f.Tipo)))
		}
	}

	// Relaciones (existencia de target; la condición se valida cuando ya hay
	// todas las entidades cargadas).
	for _, rel := range ent.Relaciones {
		if strings.TrimSpace(rel.Entidad) == "" {
			issues = append(issues, prefix("relación sin entidad destino"))
			continue
		}
		if _, ok := entities[rel.Entidad]; !ok {
			issues = append(issues, prefix(fmt.Sprintf("la relación apunta a la entidad inexistente %q", rel.Entidad)))
			continue
		}
		switch lenientRelType(rel.Tipo) {
		case model.RelManyToOne, model.RelOneToMany, model.RelOneToOne, model.RelManyToMany:
		default:
			issues = append(issues, prefix(fmt.Sprintf("relación con %q: tipo %q inválido (muchos_a_uno|uno_a_muchos|uno_a_uno)", rel.Entidad, rel.Tipo)))
		}
		if err := validateJoinOn(ent.Nombre, rel, entities); err != nil {
			issues = append(issues, prefix(err.Error()))
		}
	}

	metricNames := map[string]bool{}
	for _, m := range ent.Metricas {
		if !identRe.MatchString(m.Nombre) {
			issues = append(issues, prefix(fmt.Sprintf("métrica %q: nombre inválido", m.Nombre)))
		}
		if metricNames[m.Nombre] {
			issues = append(issues, prefix(fmt.Sprintf("métrica duplicada %q", m.Nombre)))
		}
		metricNames[m.Nombre] = true
		formula := strings.TrimSpace(m.Formula)
		metrxText := strings.TrimSpace(m.Metrx)
		switch {
		case formula == "" && metrxText == "":
			issues = append(issues, prefix(fmt.Sprintf("métrica %q: fórmula vacía", m.Nombre)))
		case formula != "" && metrxText != "":
			issues = append(issues, prefix(fmt.Sprintf("métrica %q: no puede combinar fórmula SQL y Metrx", m.Nombre)))
		case metrxText != "":
			expr, err := metrx.ParseExpression(metrxText)
			if err != nil {
				issues = append(issues, prefix(fmt.Sprintf("métrica %q: Metrx inválida: %s", m.Nombre, metrxErrMessage(err))))
			} else {
				issues = append(issues, validateMetrxRefs(ent, m, expr, entities)...)
			}
		default:
			if err := checkBalanced(formula); err != nil {
				issues = append(issues, prefix(fmt.Sprintf("métrica %q: %v", m.Nombre, err)))
			}
		}
	}
	// Dependencias declaradas entre métricas.
	for _, m := range ent.Metricas {
		for _, dep := range m.Dependencias {
			if !metricNames[dep] {
				issues = append(issues, prefix(fmt.Sprintf("métrica %q: dependencia inexistente %q", m.Nombre, dep)))
			}
		}
	}
	if cycles := metricCycles(ent); len(cycles) > 0 {
		issues = append(issues, prefix(fmt.Sprintf("dependencias circulares entre métricas: %s", strings.Join(cycles, ", "))))
	}

	segmentNames := map[string]bool{}
	for _, s := range ent.Segmentos {
		if !identRe.MatchString(s.Nombre) {
			issues = append(issues, prefix(fmt.Sprintf("segmento %q: nombre inválido", s.Nombre)))
		}
		if segmentNames[s.Nombre] {
			issues = append(issues, prefix(fmt.Sprintf("segmento duplicado %q", s.Nombre)))
		}
		segmentNames[s.Nombre] = true
		if strings.TrimSpace(s.Condicion) == "" {
			issues = append(issues, prefix(fmt.Sprintf("segmento %q: condición vacía", s.Nombre)))
		}
	}
	return issues
}

func lenientRelType(t string) string {
	return strings.ToLower(strings.TrimSpace(t))
}

func validateJoinOn(origin string, rel model.Relation, entities map[string]*model.Entity) error {
	on := strings.TrimSpace(rel.On)
	if on == "" {
		return fmt.Errorf("relación con %q: falta la condición `on`", rel.Entidad)
	}
	parts := strings.Split(on, "=")
	if len(parts) != 2 {
		return fmt.Errorf("relación con %q: `on` debe ser una igualdad entidad.campo = entidad.campo", rel.Entidad)
	}
	sides := []string{strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])}
	seen := map[string]bool{}
	for _, side := range sides {
		ep := strings.Split(side, ".")
		if len(ep) != 2 {
			return fmt.Errorf("relación con %q: referencia inválida %q en `on`", rel.Entidad, side)
		}
		entName, fieldName := ep[0], ep[1]
		if entName != origin && entName != rel.Entidad {
			return fmt.Errorf("relación con %q: %q no pertenece a las entidades de la relación", rel.Entidad, side)
		}
		ent, ok := entities[entName]
		if !ok {
			return fmt.Errorf("relación con %q: entidad inexistente %q en `on`", rel.Entidad, entName)
		}
		if _, ok := ent.Field(fieldName); !ok {
			return fmt.Errorf("relación con %q: campo inexistente %q en `on`", rel.Entidad, side)
		}
		seen[entName] = true
	}
	if !seen[origin] || !seen[rel.Entidad] {
		return fmt.Errorf("relación con %q: `on` debe unir %q con %q", rel.Entidad, origin, rel.Entidad)
	}
	return nil
}

func checkBalanced(expr string) error {
	depth := 0
	inString := false
	for _, r := range expr {
		if r == '\'' {
			inString = !inString
			continue
		}
		if inString {
			continue
		}
		switch r {
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				return fmt.Errorf("paréntesis desbalanceados")
			}
		}
	}
	if depth != 0 {
		return fmt.Errorf("paréntesis desbalanceados")
	}
	return nil
}

func metricCycles(ent *model.Entity) []string {
	metrics := map[string]model.Metric{}
	for _, m := range ent.Metricas {
		metrics[m.Nombre] = m
	}
	state := map[string]int{}
	var cycles []string
	var visit func(name string, stack []string)
	visit = func(name string, stack []string) {
		switch state[name] {
		case 1:
			cycles = append(cycles, name)
			return
		case 2:
			return
		}
		state[name] = 1
		m, ok := metrics[name]
		if ok {
			deps := append([]string{}, m.Dependencias...)
			// dependencias implícitas: referencias a otras métricas en la fórmula
			if m.IsMetrx() {
				if expr, err := metrx.ParseExpression(m.Metrx); err == nil {
					for _, ref := range metrx.MeasureRefs(expr) {
						if canonical, found := metricNameFold(metrics, ref); found && canonical != name && !contains(deps, canonical) {
							deps = append(deps, canonical)
						}
					}
				}
			} else {
				for other := range metrics {
					if other != name && containsWord(m.Formula, other) && !contains(deps, other) {
						deps = append(deps, other)
					}
				}
			}
			for _, d := range deps {
				if _, ok := metrics[d]; ok {
					visit(d, append(stack, name))
				}
			}
		}
		state[name] = 2
	}
	names := make([]string, 0, len(metrics))
	for name := range metrics {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		visit(name, nil)
	}
	return uniqueStrings(cycles)
}

func metrxErrMessage(err error) string {
	if e, ok := errs.As(err); ok {
		return e.Message
	}
	return err.Error()
}

func metricNameFold(metrics map[string]model.Metric, name string) (string, bool) {
	if _, ok := metrics[name]; ok {
		return name, true
	}
	for candidate := range metrics {
		if strings.EqualFold(candidate, name) {
			return candidate, true
		}
	}
	return "", false
}

// validateMetrxRefs valida referencias estructurales de una métrica de Metrx contra
// el modelo: entidades/campos de ColumnRef y medidas de MeasureRef.
func validateMetrxRefs(ent *model.Entity, m model.Metric, expr metrx.Expr, entities map[string]*model.Entity) []string {
	var issues []string
	prefix := func(msg string) string {
		return fmt.Sprintf("métrica %q: %s", m.Nombre, msg)
	}
	for _, ref := range metrx.ColumnRefs(expr) {
		target, ok := entityFold(entities, ref.Table)
		if !ok {
			issues = append(issues, prefix(fmt.Sprintf("referencia a entidad inexistente %s[%s]", ref.Table, ref.Column)))
			continue
		}
		if _, ok := fieldFold(target, ref.Column); !ok {
			issues = append(issues, prefix(fmt.Sprintf("referencia a campo inexistente %s[%s]", target.Nombre, ref.Column)))
		}
	}
	for _, name := range metrx.MeasureRefs(expr) {
		if _, ok := metricFoldModel(ent, name); ok {
			continue
		}
		found := false
		for _, other := range entities {
			if _, ok := metricFoldModel(other, name); ok {
				found = true
				break
			}
		}
		if !found {
			issues = append(issues, prefix(fmt.Sprintf("referencia a medida inexistente [%s]", name)))
		}
	}
	return issues
}

func entityFold(entities map[string]*model.Entity, name string) (*model.Entity, bool) {
	if e, ok := entities[name]; ok {
		return e, true
	}
	for candidate, e := range entities {
		if strings.EqualFold(candidate, name) {
			return e, true
		}
	}
	return nil, false
}

func fieldFold(ent *model.Entity, name string) (model.Field, bool) {
	if f, ok := ent.Field(name); ok {
		return f, true
	}
	for _, f := range ent.Campos {
		if strings.EqualFold(f.Nombre, name) {
			return f, true
		}
	}
	return model.Field{}, false
}

func metricFoldModel(ent *model.Entity, name string) (model.Metric, bool) {
	if m, ok := ent.Metric(name); ok {
		return m, true
	}
	for _, m := range ent.Metricas {
		if strings.EqualFold(m.Nombre, name) {
			return m, true
		}
	}
	return model.Metric{}, false
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func containsWord(expr, word string) bool {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(word) + `\b`)
	return re.MatchString(expr)
}

// ---------------------------------------------------------------------------
// Consultas de catálogo
// ---------------------------------------------------------------------------

// Generation identifica la versión del catálogo.
func (c *Catalog) Generation() uint64 { return c.generation }

// BaseDirs devuelve los directorios base de los archivos cargados.
func (c *Catalog) BaseDirs() []string {
	return append([]string{}, c.baseDirs...)
}

// Sources devuelve los archivos fuente originales (nombre -> contenido).
func (c *Catalog) Sources() map[string]string {
	out := make(map[string]string, len(c.sources))
	for k, v := range c.sources {
		out[k] = v
	}
	return out
}

// Entities devuelve las entidades ordenadas por nombre.
func (c *Catalog) Entities() []*model.Entity {
	out := make([]*model.Entity, 0, len(c.order))
	for _, name := range c.order {
		out = append(out, c.entities[name])
	}
	return out
}

// Entity busca una entidad por nombre.
func (c *Catalog) Entity(name string) (*model.Entity, bool) {
	ent, ok := c.entities[name]
	return ent, ok
}

// Connections devuelve una copia del mapa de conexiones.
func (c *Catalog) Connections() map[string]model.Connection {
	out := make(map[string]model.Connection, len(c.connections))
	for k, v := range c.connections {
		out[k] = v
	}
	return out
}

// Connection busca una conexión por nombre.
func (c *Catalog) Connection(name string) (model.Connection, bool) {
	conn, ok := c.connections[name]
	return conn, ok
}

// DefaultConnection devuelve la conexión por defecto ("" si no hay).
func (c *Catalog) DefaultConnection() string { return c.defaultConn }

// Edges devuelve las aristas salientes de una entidad.
func (c *Catalog) Edges(entity string) []Edge {
	edges := c.edges[entity]
	out := make([]Edge, len(edges))
	copy(out, edges)
	return out
}

// TableRef describe la tabla física resuelta de una entidad.
type TableRef struct {
	Connection string
	Schema     string
	Table      string
}

// ResolveSource resuelve la conexión y la tabla física de una entidad.
// override, si no está vacío, fuerza una conexión.
func (c *Catalog) ResolveSource(ent *model.Entity, override string) (TableRef, model.Connection, error) {
	parts := strings.Split(strings.TrimSpace(ent.Fuente), ".")
	connName, schema, table := "", "", ""
	switch len(parts) {
	case 1:
		table = parts[0]
	case 2:
		if _, ok := c.connections[parts[0]]; ok {
			connName, table = parts[0], parts[1]
		} else {
			schema, table = parts[0], parts[1]
		}
	case 3:
		connName, schema, table = parts[0], parts[1], parts[2]
	default:
		return TableRef{}, model.Connection{}, errs.Newf(errs.CodeModelInvalid, "fuente inválida %q", ent.Fuente)
	}
	if override != "" {
		if _, ok := c.connections[override]; !ok {
			return TableRef{}, model.Connection{}, errs.Newf(errs.CodeConnectionMissing, "conexión desconocida: %q", override)
		}
		connName = override
	}
	if connName == "" {
		connName = c.defaultConn
	}
	conn, ok := c.connections[connName]
	if !ok {
		if connName == "" {
			return TableRef{}, model.Connection{}, errs.Newf(errs.CodeConnectionMissing, "no hay conexiones configuradas para la entidad %q", ent.Nombre)
		}
		return TableRef{}, model.Connection{}, errs.Newf(errs.CodeConnectionMissing, "conexión inexistente %q para la entidad %q", connName, ent.Nombre)
	}
	if schema == "" {
		switch strings.ToLower(conn.Tipo) {
		case "duckdb":
			schema = "main"
		case "postgres", "postgresql":
			schema = "public"
		}
	}
	return TableRef{Connection: connName, Schema: schema, Table: table}, conn, nil
}

// ---------------------------------------------------------------------------
// Vista para la UI (catalog.list / catalog.search)
// ---------------------------------------------------------------------------

// CatalogView es la representación JSON del catálogo que consume la UI.
type CatalogView struct {
	Entities []EntityView `json:"entities"`
}

// EntityView es una entidad tal como la ve la UI.
type EntityView struct {
	Name        string          `json:"name"`
	Label       string          `json:"label,omitempty"`
	Description string          `json:"description,omitempty"`
	Source      string          `json:"source,omitempty"`
	Metrics     []MetricView    `json:"metrics"`
	Dimensions  []DimensionView `json:"dimensions"`
}

// MetricView es una métrica visible en el catálogo.
type MetricView struct {
	Name        string `json:"name"`
	Label       string `json:"label,omitempty"`
	Formula     string `json:"formula,omitempty"`
	Language    string `json:"language,omitempty"`
	Description string `json:"description,omitempty"`
}

// DimensionView es una dimensión visible en el catálogo.
type DimensionView struct {
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`
	Field string `json:"field,omitempty"`
}

func entityView(ent *model.Entity, c *Catalog) EntityView {
	view := EntityView{
		Name:        ent.Nombre,
		Label:       firstNonEmpty(ent.Etiqueta, humanize(ent.Nombre)),
		Description: ent.Descripcion,
		Source:      ent.Fuente,
		Metrics:     []MetricView{},
		Dimensions:  []DimensionView{},
	}
	for _, m := range ent.Metricas {
		view.Metrics = append(view.Metrics, MetricView{
			Name:        m.Nombre,
			Label:       firstNonEmpty(m.Etiqueta, humanize(m.Nombre)),
			Formula:     m.Expression(),
			Language:    m.Language(),
			Description: m.Descripcion,
		})
	}
	for _, f := range ent.Campos {
		view.Dimensions = append(view.Dimensions, DimensionView{
			Name:  f.Nombre,
			Label: firstNonEmpty(f.Etiqueta, humanize(f.Nombre)),
			Field: f.Nombre,
		})
	}
	// Dimensiones de relación: p. ej. "producto" -> producto.nombre.
	seen := map[string]bool{}
	for _, f := range ent.Campos {
		seen[f.Nombre] = true
	}
	for _, rel := range ent.Relaciones {
		target, ok := c.entities[rel.Entidad]
		if !ok || seen[rel.Entidad] {
			continue
		}
		seen[rel.Entidad] = true
		view.Dimensions = append(view.Dimensions, DimensionView{
			Name:  rel.Entidad,
			Label: firstNonEmpty(target.Etiqueta, humanize(rel.Entidad)),
			Field: target.DisplayField(),
		})
	}
	return view
}

// View devuelve el catálogo completo para la UI.
func (c *Catalog) View() CatalogView {
	view := CatalogView{Entities: []EntityView{}}
	for _, name := range c.order {
		view.Entities = append(view.Entities, entityView(c.entities[name], c))
	}
	return view
}

// Search filtra el catálogo por texto (nombre, etiqueta, descripción,
// métricas y dimensiones). Si el texto está vacío devuelve el catálogo entero.
func (c *Catalog) Search(q string) CatalogView {
	needle := normalize(q)
	if needle == "" {
		return c.View()
	}
	view := CatalogView{Entities: []EntityView{}}
	for _, name := range c.order {
		ent := c.entities[name]
		ev := entityView(ent, c)
		if containsNormalized(ent.Nombre, needle) ||
			containsNormalized(ent.Etiqueta, needle) ||
			containsNormalized(ent.Descripcion, needle) {
			view.Entities = append(view.Entities, ev)
			continue
		}
		var metrics []MetricView
		for _, m := range ev.Metrics {
			if containsNormalized(m.Name, needle) || containsNormalized(m.Label, needle) ||
				containsNormalized(m.Formula, needle) || containsNormalized(m.Description, needle) {
				metrics = append(metrics, m)
			}
		}
		var dims []DimensionView
		for _, d := range ev.Dimensions {
			if containsNormalized(d.Name, needle) || containsNormalized(d.Label, needle) {
				dims = append(dims, d)
			}
		}
		if len(metrics) == 0 && len(dims) == 0 {
			continue
		}
		ev.Metrics = metrics
		ev.Dimensions = dims
		if ev.Metrics == nil {
			ev.Metrics = []MetricView{}
		}
		if ev.Dimensions == nil {
			ev.Dimensions = []DimensionView{}
		}
		view.Entities = append(view.Entities, ev)
	}
	return view
}

// FindField busca coincidencias aproximadas de campos/métricas (autocompletado).
func (c *Catalog) FindField(term string) []string {
	needle := normalize(term)
	if needle == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if !seen[s] && containsNormalized(s, needle) {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, name := range c.order {
		ent := c.entities[name]
		add(ent.Nombre)
		for _, f := range ent.Campos {
			add(ent.Nombre + "." + f.Nombre)
		}
		for _, m := range ent.Metricas {
			add(ent.Nombre + "." + m.Nombre)
		}
	}
	sort.Strings(out)
	return out
}

func normalize(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		switch r {
		case 'á', 'à', 'ä', 'â':
			r = 'a'
		case 'é', 'è', 'ë', 'ê':
			r = 'e'
		case 'í', 'ì', 'ï', 'î':
			r = 'i'
		case 'ó', 'ò', 'ö', 'ô':
			r = 'o'
		case 'ú', 'ù', 'ü', 'û':
			r = 'u'
		case 'ñ':
			r = 'n'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func containsNormalized(haystack, needle string) bool {
	return strings.Contains(normalize(haystack), needle)
}

func humanize(s string) string {
	s = strings.ReplaceAll(s, "_", " ")
	if s == "" {
		return s
	}
	runes := []rune(s)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
