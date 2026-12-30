package resolver

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dosideveloper/semantic-engine/internal/catalog"
	"github.com/dosideveloper/semantic-engine/internal/dialect"
	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/metrx"
	"github.com/dosideveloper/semantic-engine/internal/model"
)

// ---------------------------------------------------------------------------
// Ámbito de medidas definidas en la consulta (DEFINE MEASURE)
// ---------------------------------------------------------------------------

type metrxLocalMeasure struct {
	Entity string // canónico; vacío si no está calificada
	Name   string
	Expr   metrx.Expr
}

type metrxMeasureScope struct {
	byName   map[string]metrxLocalMeasure
	byEntity map[string]map[string]metrxLocalMeasure
}

func newMetrxMeasureScope(r *Resolver, defs []metrx.MeasureDef) (*metrxMeasureScope, error) {
	s := &metrxMeasureScope{
		byName:   map[string]metrxLocalMeasure{},
		byEntity: map[string]map[string]metrxLocalMeasure{},
	}
	for _, def := range defs {
		name := strings.TrimSpace(def.Name)
		if name == "" {
			return nil, errs.New(errs.CodeInvalidQuery, "DEFINE MEASURE necesita un nombre")
		}
		entity := strings.TrimSpace(def.Entity)
		if entity != "" {
			ent, ok := r.findEntityFold(entity)
			if !ok {
				return nil, errs.Newf(errs.CodeEntityNotFound, "entidad desconocida %q en DEFINE MEASURE", entity)
			}
			entity = ent.Nombre
		}
		local := metrxLocalMeasure{Entity: entity, Name: name, Expr: def.Expr}
		nameKey := strings.ToLower(name)
		if entity == "" {
			if _, dup := s.byName[nameKey]; dup {
				return nil, errs.Newf(errs.CodeInvalidQuery, "DEFINE MEASURE duplicada: %q", name)
			}
			s.byName[nameKey] = local
			continue
		}
		entKey := strings.ToLower(entity)
		if s.byEntity[entKey] == nil {
			s.byEntity[entKey] = map[string]metrxLocalMeasure{}
		}
		if _, dup := s.byEntity[entKey][nameKey]; dup {
			return nil, errs.Newf(errs.CodeInvalidQuery, "DEFINE MEASURE duplicada: %s[%s]", entity, name)
		}
		s.byEntity[entKey][nameKey] = local
	}
	return s, nil
}

func (s *metrxMeasureScope) lookup(name string, owner *model.Entity) (metrxLocalMeasure, bool) {
	if s == nil {
		return metrxLocalMeasure{}, false
	}
	key := strings.ToLower(strings.TrimSpace(name))
	if owner != nil {
		if local, ok := s.byEntity[strings.ToLower(owner.Nombre)][key]; ok {
			return local, true
		}
	}
	local, ok := s.byName[key]
	return local, ok
}

func (s *metrxMeasureScope) localKey(def metrxLocalMeasure) string {
	return "local:" + strings.ToLower(def.Entity) + ":" + strings.ToLower(def.Name)
}

// ---------------------------------------------------------------------------
// Búsquedas insensibles a mayúsculas en el catálogo
// ---------------------------------------------------------------------------

func (r *Resolver) findEntityFold(name string) (*model.Entity, bool) {
	name = strings.TrimSpace(name)
	if ent, ok := r.cat.Entity(name); ok {
		return ent, true
	}
	for _, ent := range r.cat.Entities() {
		if strings.EqualFold(ent.Nombre, name) {
			return ent, true
		}
	}
	return nil, false
}

func metrxFieldFold(ent *model.Entity, name string) (model.Field, bool) {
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

func (r *Resolver) entityFieldFold(table, column string) (*model.Entity, model.Field, error) {
	ent, ok := r.findEntityFold(table)
	if !ok {
		return nil, model.Field{}, errs.Newf(errs.CodeEntityNotFound, "entidad desconocida %q en referencia %s[%s]", table, table, column)
	}
	field, ok := metrxFieldFold(ent, column)
	if !ok {
		return nil, model.Field{}, errs.Newf(errs.CodeFieldNotFound,
			"campo desconocido %q en la entidad %q", column, ent.Nombre).
			WithDetails(map[string]any{"field": column, "entity": ent.Nombre})
	}
	return ent, field, nil
}

func metrxMetricFold(ent *model.Entity, name string) (model.Metric, bool) {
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

func (r *Resolver) findModelMetric(name string, preferred *model.Entity) (*model.Entity, model.Metric, error) {
	name = strings.TrimSpace(name)
	if preferred != nil {
		if m, ok := metrxMetricFold(preferred, name); ok {
			return preferred, m, nil
		}
	}
	var owners []*model.Entity
	var found model.Metric
	for _, ent := range r.cat.Entities() {
		if m, ok := metrxMetricFold(ent, name); ok {
			owners = append(owners, ent)
			found = m
		}
	}
	switch len(owners) {
	case 1:
		return owners[0], found, nil
	case 0:
		available := []string{}
		for _, ent := range r.cat.Entities() {
			for _, m := range ent.Metricas {
				available = append(available, m.Nombre)
			}
		}
		return nil, model.Metric{}, errs.Newf(errs.CodeMetricNotFound, "medida de Metrx desconocida [%s]", name).
			WithDetails(map[string]any{"metric": name, "available": available})
	default:
		names := make([]string, 0, len(owners))
		for _, o := range owners {
			names = append(names, o.Nombre)
		}
		return nil, model.Metric{}, errs.Newf(errs.CodeInvalidQuery,
			"la medida [%s] es ambigua (existe en %s); usa DEFINE MEASURE o una referencia explícita en una métrica de Metrx",
			name, strings.Join(names, ", "))
	}
}

// ---------------------------------------------------------------------------
// Inferencia de la entidad base
// ---------------------------------------------------------------------------

// MetrxBase infiere la entidad base de una consulta de Metrx a partir de sus
// referencias (medidas del modelo, medidas DEFINE y columnas).
func (r *Resolver) MetrxBase(q *metrx.Query) (*model.Entity, error) {
	scope, err := newMetrxMeasureScope(r, q.Define)
	if err != nil {
		return nil, err
	}
	return r.inferMetrxBase(q.Evaluate, scope)
}

func (r *Resolver) inferMetrxBase(tableExpr metrx.Expr, scope *metrxMeasureScope) (*model.Entity, error) {
	if ent, err := r.metrxTableEntity(tableExpr); err != nil {
		return nil, err
	} else if ent != nil {
		return ent, nil
	}
	call := unwrapSummarizeColumns(tableExpr)
	if call == nil {
		return nil, errs.Newf(errs.CodeInvalidQuery,
			"expresión de tabla de Metrx no soportada: %s (usa SUMMARIZECOLUMNS, SUMMARIZE, FILTER, TOPN o una entidad)",
			metrxExprLabel(tableExpr))
	}
	finder := &metrxBaseFinder{
		r:         r,
		scope:     scope,
		seenEnt:   map[string]bool{},
		seenOwner: map[string]bool{},
		visited:   map[string]bool{},
	}
	for _, arg := range call.Args {
		if err := finder.visit(arg, nil); err != nil {
			return nil, err
		}
	}
	return finder.choose()
}

// metrxTableEntity devuelve la entidad fija de expresiones de tabla que la
// declaran explícitamente (entidad, FILTER(entidad,...), SUMMARIZE(entidad,...),
// TOPN(n, tabla,...)). Devuelve nil si hay que inferirla (SUMMARIZECOLUMNS).
func (r *Resolver) metrxTableEntity(e metrx.Expr) (*model.Entity, error) {
	switch n := e.(type) {
	case *metrx.NameExpr:
		ent, ok := r.findEntityFold(n.Name)
		if !ok {
			return nil, errs.Newf(errs.CodeEntityNotFound, "entidad desconocida %q en consulta de Metrx", n.Name)
		}
		return ent, nil
	case *metrx.CallExpr:
		switch strings.ToUpper(n.Name) {
		case "FILTER":
			if len(n.Args) != 2 {
				return nil, errs.Newf(errs.CodeInvalidQuery, "FILTER espera 2 argumentos (tabla, condición)")
			}
			return r.metrxTableEntity(n.Args[0])
		case "TOPN":
			if len(n.Args) < 3 || len(n.Args) > 4 {
				return nil, errs.Newf(errs.CodeInvalidQuery, "TOPN espera 3 o 4 argumentos (n, tabla, expresión [, orden])")
			}
			return r.metrxTableEntity(n.Args[1])
		case "SUMMARIZE":
			if len(n.Args) < 1 {
				return nil, errs.Newf(errs.CodeInvalidQuery, "SUMMARIZE necesita una tabla")
			}
			return r.metrxTableEntity(n.Args[0])
		case "SUMMARIZECOLUMNS":
			return nil, nil
		default:
			return nil, errs.Newf(errs.CodeInvalidQuery, "función de tabla de Metrx no soportada: %s", n.Name)
		}
	default:
		return nil, nil
	}
}

// unwrapSummarizeColumns desenvuelve TOPN(...) hasta encontrar un
// SUMMARIZECOLUMNS, que es la forma cuya entidad base hay que inferir.
func unwrapSummarizeColumns(e metrx.Expr) *metrx.CallExpr {
	call, ok := e.(*metrx.CallExpr)
	if !ok {
		return nil
	}
	if strings.EqualFold(call.Name, "SUMMARIZECOLUMNS") {
		return call
	}
	if strings.EqualFold(call.Name, "TOPN") && len(call.Args) >= 3 {
		return unwrapSummarizeColumns(call.Args[1])
	}
	return nil
}

type metrxBaseFinder struct {
	r            *Resolver
	scope        *metrxMeasureScope
	entities     []string
	seenEnt      map[string]bool
	metricOwners []string
	seenOwner    map[string]bool
	visited      map[string]bool
}

func (f *metrxBaseFinder) addEntity(name string) {
	if !f.seenEnt[name] {
		f.seenEnt[name] = true
		f.entities = append(f.entities, name)
	}
}

func (f *metrxBaseFinder) addMetricOwner(name string) {
	if !f.seenOwner[name] {
		f.seenOwner[name] = true
		f.metricOwners = append(f.metricOwners, name)
	}
}

func (f *metrxBaseFinder) visit(e metrx.Expr, owner *model.Entity) error {
	if e == nil {
		return nil
	}
	switch n := e.(type) {
	case *metrx.ColumnRef:
		ent, _, err := f.r.entityFieldFold(n.Table, n.Column)
		if err != nil {
			return err
		}
		f.addEntity(ent.Nombre)
	case *metrx.MeasureRef:
		if def, ok := f.scope.lookup(n.Name, owner); ok {
			key := f.scope.localKey(def)
			if f.visited[key] {
				return nil
			}
			f.visited[key] = true
			own := owner
			if def.Entity != "" {
				if ent, ok := f.r.findEntityFold(def.Entity); ok {
					own = ent
				}
			}
			return f.visit(def.Expr, own)
		}
		ownerEnt, metric, err := f.r.findModelMetric(n.Name, owner)
		if err != nil {
			return err
		}
		f.addMetricOwner(ownerEnt.Nombre)
		key := "metric:" + ownerEnt.Nombre + "." + metric.Nombre
		if f.visited[key] {
			return nil
		}
		f.visited[key] = true
		if metric.IsMetrx() {
			expr, err := metrx.ParseExpression(metric.Metrx)
			if err != nil {
				return err
			}
			if err := f.visit(expr, ownerEnt); err != nil {
				return err
			}
		}
	case *metrx.UnaryExpr:
		return f.visit(n.X, owner)
	case *metrx.BinaryExpr:
		if err := f.visit(n.Left, owner); err != nil {
			return err
		}
		return f.visit(n.Right, owner)
	case *metrx.CallExpr:
		for _, arg := range n.Args {
			if err := f.visit(arg, owner); err != nil {
				return err
			}
		}
	case *metrx.InExpr:
		if err := f.visit(n.X, owner); err != nil {
			return err
		}
		for _, item := range n.List {
			if err := f.visit(item, owner); err != nil {
				return err
			}
		}
	case *metrx.VarExpr:
		for _, b := range n.Bindings {
			if err := f.visit(b.Expr, owner); err != nil {
				return err
			}
		}
		return f.visit(n.Body, owner)
	}
	return nil
}

func (f *metrxBaseFinder) choose() (*model.Entity, error) {
	if len(f.entities) == 0 && len(f.metricOwners) == 0 {
		return nil, errs.New(errs.CodeInvalidQuery,
			"no se pudo inferir la entidad base de la consulta de Metrx: no hay referencias a entidades, columnas ni medidas")
	}
	var candidates []string
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			candidates = append(candidates, name)
		}
	}
	for _, name := range f.metricOwners {
		add(name)
	}
	for _, name := range f.entities {
		add(name)
	}
	for _, cand := range candidates {
		ok := true
		for _, target := range f.entities {
			if target == cand {
				continue
			}
			if _, err := f.r.pathTo(cand, target); err != nil {
				ok = false
				break
			}
		}
		if ok {
			if ent, found := f.r.findEntityFold(cand); found {
				return ent, nil
			}
		}
	}
	return nil, errs.Newf(errs.CodeJoinImpossible,
		"ninguna entidad conecta todas las referencias de Metrx (%s)", strings.Join(f.entities, ", "))
}

// ---------------------------------------------------------------------------
// Compilador Metrx -> SQL
// ---------------------------------------------------------------------------

type metrxTokenArgs struct {
	values []any
}

func (a *metrxTokenArgs) add(v any) string {
	idx := len(a.values)
	a.values = append(a.values, v)
	return fmt.Sprintf("\x00D%d\x00", idx)
}

type metrxCond struct {
	SQL      string
	Entities []string
}

type metrxSelect struct {
	SQL   string
	Alias string
}

type metrxOrder struct {
	SQL  string
	Desc bool
}

type metrxTable struct {
	Dims     []metrxSelect
	Measures []metrxSelect
	Order    []metrxOrder
	Limit    int
	Detail   bool
}

type metrxAllSpec struct {
	Entity    string
	Column    string
	HasColumn bool
}

type metrxCompiler struct {
	r          *Resolver
	c          *resolveCtx
	d          dialect.Dialect
	base       *model.Entity
	baseRef    catalog.TableRef
	baseConn   model.Connection
	scope      *metrxMeasureScope
	args       *metrxTokenArgs
	stack      map[string]bool
	aggFilter  string
	queryConds []metrxCond
	parsed     map[string]metrx.Expr
}

// ResolveMetrx compila una consulta de Metrx a SQL para el dialecto indicado.
func (r *Resolver) ResolveMetrx(q *metrx.Query, base *model.Entity, d dialect.Dialect) (*Plan, error) {
	scope, err := newMetrxMeasureScope(r, q.Define)
	if err != nil {
		return nil, err
	}
	if base == nil {
		base, err = r.inferMetrxBase(q.Evaluate, scope)
		if err != nil {
			return nil, err
		}
	} else {
		canonical, ok := r.findEntityFold(base.Nombre)
		if !ok {
			return nil, errs.Newf(errs.CodeEntityNotFound, "entidad base desconocida %q", base.Nombre)
		}
		base = canonical
	}
	baseRef, baseConn, err := r.cat.ResolveSource(base, "")
	if err != nil {
		return nil, err
	}
	c := &resolveCtx{
		r:       r,
		d:       d,
		base:    base,
		joined:  map[string]bool{base.Nombre: true},
		entUsed: map[string]bool{base.Nombre: true},
	}
	x := &metrxCompiler{
		r:        r,
		c:        c,
		d:        d,
		base:     base,
		baseRef:  baseRef,
		baseConn: baseConn,
		scope:    scope,
		args:     &metrxTokenArgs{},
		stack:    map[string]bool{},
		parsed:   map[string]metrx.Expr{},
	}

	table, err := x.compileTable(q.Evaluate)
	if err != nil {
		return nil, err
	}
	for _, item := range q.OrderBy {
		orderSQL, err := x.orderByExpr(item.Expr, table)
		if err != nil {
			return nil, err
		}
		table.Order = append(table.Order, metrxOrder{SQL: orderSQL, Desc: item.Desc})
	}
	return x.buildPlan(table)
}

func metrxExprLabel(e metrx.Expr) string {
	switch n := e.(type) {
	case *metrx.NameExpr:
		return n.Name
	case *metrx.CallExpr:
		return n.Name + "(...)"
	case *metrx.ColumnRef:
		return n.Table + "[" + n.Column + "]"
	case *metrx.MeasureRef:
		return "[" + n.Name + "]"
	case *metrx.StringLit:
		return strconv.Quote(n.Value)
	default:
		return fmt.Sprintf("%T", e)
	}
}

func (x *metrxCompiler) compileTable(e metrx.Expr) (*metrxTable, error) {
	switch n := e.(type) {
	case *metrx.NameExpr:
		ent, ok := x.r.findEntityFold(n.Name)
		if !ok {
			return nil, errs.Newf(errs.CodeEntityNotFound, "entidad desconocida %q en consulta de Metrx", n.Name)
		}
		if ent.Nombre != x.base.Nombre {
			return nil, errs.Newf(errs.CodeInvalidQuery, "la entidad %q no coincide con la entidad base %q", ent.Nombre, x.base.Nombre)
		}
		return x.detailTable(), nil
	case *metrx.CallExpr:
		switch strings.ToUpper(n.Name) {
		case "SUMMARIZECOLUMNS":
			return x.compileSummarizeColumns(n)
		case "SUMMARIZE":
			return x.compileSummarize(n)
		case "FILTER":
			ent, preds, err := x.collectEntityFilter(n)
			if err != nil {
				return nil, err
			}
			if ent.Nombre != x.base.Nombre {
				return nil, errs.Newf(errs.CodeInvalidQuery, "FILTER envuelve la entidad %q pero la base es %q", ent.Nombre, x.base.Nombre)
			}
			for _, pred := range preds {
				if err := x.addPredicateCond(pred); err != nil {
					return nil, err
				}
			}
			return x.detailTable(), nil
		case "TOPN":
			return x.compileTopN(n)
		default:
			return nil, errs.Newf(errs.CodeInvalidQuery, "función de tabla de Metrx no soportada: %s", n.Name)
		}
	default:
		return nil, errs.Newf(errs.CodeInvalidQuery, "expresión de tabla de Metrx no soportada: %s", metrxExprLabel(e))
	}
}

func (x *metrxCompiler) detailTable() *metrxTable {
	dims := make([]metrxSelect, 0, len(x.base.Campos))
	for _, f := range x.base.Campos {
		sql := x.d.QuoteIdent(x.base.Nombre) + "." + x.d.QuoteIdent(f.Nombre)
		dims = append(dims, metrxSelect{SQL: sql, Alias: f.Nombre})
	}
	return &metrxTable{Dims: dims, Detail: true}
}

func (x *metrxCompiler) collectEntityFilter(e metrx.Expr) (*model.Entity, []metrx.Expr, error) {
	switch n := e.(type) {
	case *metrx.NameExpr:
		ent, ok := x.r.findEntityFold(n.Name)
		if !ok {
			return nil, nil, errs.Newf(errs.CodeEntityNotFound, "entidad desconocida %q en FILTER", n.Name)
		}
		return ent, nil, nil
	case *metrx.CallExpr:
		if !strings.EqualFold(n.Name, "FILTER") {
			return nil, nil, errs.Newf(errs.CodeInvalidQuery,
				"FILTER solo puede envolver una entidad o otro FILTER de entidad en la fase 1 (llegó %s)", n.Name)
		}
		if len(n.Args) != 2 {
			return nil, nil, errs.New(errs.CodeInvalidQuery, "FILTER espera 2 argumentos (tabla, condición)")
		}
		ent, preds, err := x.collectEntityFilter(n.Args[0])
		if err != nil {
			return nil, nil, err
		}
		return ent, append(preds, n.Args[1]), nil
	default:
		return nil, nil, errs.Newf(errs.CodeInvalidQuery,
			"FILTER solo se soporta sobre una entidad en la fase 1 (tabla: %s)", metrxExprLabel(e))
	}
}

// splitSummarizeArgs separa argumentos de SUMMARIZE/SUMMARIZECOLUMNS en
// dimensiones iniciales y pares ("Nombre", expresión).
func splitSummarizeArgs(args []metrx.Expr) ([]metrx.Expr, []metrxSelect, []metrx.Expr, error) {
	var dims []metrx.Expr
	type pair struct {
		name string
		expr metrx.Expr
		pos  metrx.Pos
	}
	var pairs []pair
	i := 0
	for i < len(args) {
		if _, isStr := args[i].(*metrx.StringLit); isStr {
			break
		}
		dims = append(dims, args[i])
		i++
	}
	for i < len(args) {
		lit, ok := args[i].(*metrx.StringLit)
		if !ok {
			return nil, nil, nil, errs.Newf(errs.CodeInvalidQuery,
				"se esperaba \"Nombre\" para una medida y llegó %s", metrxExprLabel(args[i]))
		}
		if i+1 >= len(args) {
			return nil, nil, nil, errs.Newf(errs.CodeInvalidQuery,
				"la medida %q necesita una expresión de Metrx", lit.Value)
		}
		if strings.TrimSpace(lit.Value) == "" {
			return nil, nil, nil, errs.New(errs.CodeInvalidQuery, "el nombre de una medida de la consulta no puede estar vacío")
		}
		pairs = append(pairs, pair{name: lit.Value, expr: args[i+1], pos: lit.Pos})
		i += 2
	}
	outPairs := make([]metrxSelect, 0, len(pairs))
	outExprs := make([]metrx.Expr, 0, len(pairs))
	for _, p := range pairs {
		outPairs = append(outPairs, metrxSelect{Alias: p.name})
		outExprs = append(outExprs, p.expr)
	}
	return dims, outPairs, outExprs, nil
}

func (x *metrxCompiler) compileDimensions(dimArgs []metrx.Expr) ([]metrxSelect, error) {
	out := make([]metrxSelect, 0, len(dimArgs))
	for _, arg := range dimArgs {
		ref, ok := arg.(*metrx.ColumnRef)
		if !ok {
			return nil, errs.Newf(errs.CodeInvalidQuery,
				"las dimensiones de una tabla de Metrx deben ser referencias entidad[columna] (llegó %s)", metrxExprLabel(arg))
		}
		_, field, sql, err := x.resolveColumn(ref)
		if err != nil {
			return nil, err
		}
		out = append(out, metrxSelect{SQL: sql, Alias: field.Nombre})
	}
	return out, nil
}

func (x *metrxCompiler) compileMeasureColumns(pairs []metrxSelect, exprs []metrx.Expr, dims []metrxSelect, posHint int) ([]metrxSelect, error) {
	seen := map[string]bool{}
	for _, d := range dims {
		seen[strings.ToLower(d.Alias)] = true
	}
	out := make([]metrxSelect, 0, len(pairs))
	for i, p := range pairs {
		key := strings.ToLower(p.Alias)
		if seen[key] {
			return nil, errs.Newf(errs.CodeInvalidQuery, "columna duplicada en la consulta de Metrx: %q", p.Alias)
		}
		seen[key] = true
		sql, err := x.compile(exprs[i], x.base, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, metrxSelect{SQL: sql, Alias: p.Alias})
	}
	return out, nil
}

func (x *metrxCompiler) compileSummarizeColumns(call *metrx.CallExpr) (*metrxTable, error) {
	if len(call.Args) == 0 {
		return nil, errs.New(errs.CodeInvalidQuery, "SUMMARIZECOLUMNS necesita al menos una dimensión o medida")
	}
	dimArgs, pairs, exprs, err := splitSummarizeArgs(call.Args)
	if err != nil {
		return nil, err
	}
	if len(dimArgs) == 0 && len(pairs) == 0 {
		return nil, errs.New(errs.CodeInvalidQuery, "SUMMARIZECOLUMNS necesita al menos una dimensión o medida")
	}
	dims, err := x.compileDimensions(dimArgs)
	if err != nil {
		return nil, err
	}
	measures, err := x.compileMeasureColumns(pairs, exprs, dims, 0)
	if err != nil {
		return nil, err
	}
	return &metrxTable{Dims: dims, Measures: measures}, nil
}

func (x *metrxCompiler) compileSummarize(call *metrx.CallExpr) (*metrxTable, error) {
	if len(call.Args) < 1 {
		return nil, errs.New(errs.CodeInvalidQuery, "SUMMARIZE necesita una tabla")
	}
	ent, preds, err := x.collectEntityFilter(call.Args[0])
	if err != nil {
		return nil, err
	}
	if ent.Nombre != x.base.Nombre {
		return nil, errs.Newf(errs.CodeInvalidQuery, "SUMMARIZE usa la entidad %q pero la base es %q", ent.Nombre, x.base.Nombre)
	}
	for _, pred := range preds {
		if err := x.addPredicateCond(pred); err != nil {
			return nil, err
		}
	}
	dimArgs, pairs, exprs, err := splitSummarizeArgs(call.Args[1:])
	if err != nil {
		return nil, err
	}
	if len(dimArgs) == 0 && len(pairs) == 0 {
		return nil, errs.New(errs.CodeInvalidQuery, "SUMMARIZE necesita al menos una dimensión o medida")
	}
	dims, err := x.compileDimensions(dimArgs)
	if err != nil {
		return nil, err
	}
	measures, err := x.compileMeasureColumns(pairs, exprs, dims, 0)
	if err != nil {
		return nil, err
	}
	return &metrxTable{Dims: dims, Measures: measures}, nil
}

func (x *metrxCompiler) compileTopN(call *metrx.CallExpr) (*metrxTable, error) {
	if len(call.Args) < 3 || len(call.Args) > 4 {
		return nil, errs.New(errs.CodeInvalidQuery, "TOPN espera 3 o 4 argumentos (n, tabla, expresión [, orden])")
	}
	nLit, ok := call.Args[0].(*metrx.NumberLit)
	if !ok {
		return nil, errs.New(errs.CodeInvalidQuery, "el primer argumento de TOPN debe ser un entero positivo")
	}
	n64, err := strconv.ParseInt(nLit.Raw, 10, 64)
	if err != nil || n64 <= 0 {
		return nil, errs.New(errs.CodeInvalidQuery, "el primer argumento de TOPN debe ser un entero positivo")
	}
	table, err := x.compileTable(call.Args[1])
	if err != nil {
		return nil, err
	}
	desc, err := parseTopNDirection(call.Args, len(call.Args) == 4)
	if err != nil {
		return nil, err
	}
	orderSQL, err := x.orderByExpr(call.Args[2], table)
	if err != nil {
		return nil, err
	}
	table.Order = append([]metrxOrder{{SQL: orderSQL, Desc: desc}}, table.Order...)
	if table.Limit == 0 || int(n64) < table.Limit {
		table.Limit = int(n64)
	}
	return table, nil
}

func parseTopNDirection(args []metrx.Expr, provided bool) (bool, error) {
	if !provided {
		return true, nil
	}
	switch d := args[3].(type) {
	case *metrx.NameExpr:
		if strings.EqualFold(d.Name, "ASC") {
			return false, nil
		}
		if strings.EqualFold(d.Name, "DESC") {
			return true, nil
		}
	case *metrx.StringLit:
		if strings.EqualFold(d.Value, "ASC") {
			return false, nil
		}
		if strings.EqualFold(d.Value, "DESC") {
			return true, nil
		}
	case *metrx.NumberLit:
		if d.Raw == "0" {
			return true, nil
		}
		if d.Raw == "1" {
			return false, nil
		}
	case *metrx.BoolLit:
		if d.Value {
			return false, nil
		}
		return true, nil
	}
	return false, errs.New(errs.CodeInvalidQuery, "el orden de TOPN debe ser ASC/DESC (o 0/1)")
}

func (x *metrxCompiler) findAlias(table *metrxTable, name string) (string, bool) {
	for _, d := range table.Dims {
		if strings.EqualFold(d.Alias, name) {
			return d.Alias, true
		}
	}
	for _, m := range table.Measures {
		if strings.EqualFold(m.Alias, name) {
			return m.Alias, true
		}
	}
	return "", false
}

func (x *metrxCompiler) orderByExpr(e metrx.Expr, table *metrxTable) (string, error) {
	switch v := e.(type) {
	case *metrx.MeasureRef:
		if alias, ok := x.findAlias(table, v.Name); ok {
			return x.d.QuoteIdent(alias), nil
		}
	case *metrx.NameExpr:
		if alias, ok := x.findAlias(table, v.Name); ok {
			return x.d.QuoteIdent(alias), nil
		}
	case *metrx.StringLit:
		if alias, ok := x.findAlias(table, v.Value); ok {
			return x.d.QuoteIdent(alias), nil
		}
	case *metrx.ColumnRef:
		if alias, ok := x.findAlias(table, v.Column); ok {
			return x.d.QuoteIdent(alias), nil
		}
	}
	sql, err := x.compile(e, x.base, nil)
	if err != nil {
		return "", err
	}
	return sql, nil
}

// ---------------------------------------------------------------------------
// Resolución de columnas y filtros de fila
// ---------------------------------------------------------------------------

func (x *metrxCompiler) resolveColumn(ref *metrx.ColumnRef) (*model.Entity, model.Field, string, error) {
	ent, field, err := x.r.entityFieldFold(ref.Table, ref.Column)
	if err != nil {
		return nil, model.Field{}, "", err
	}
	if err := x.c.ensureJoined(ent.Nombre); err != nil {
		return nil, model.Field{}, "", err
	}
	x.c.entUsed[ent.Nombre] = true
	sql := x.d.QuoteIdent(ent.Nombre) + "." + x.d.QuoteIdent(field.Nombre)
	return ent, field, sql, nil
}

func (x *metrxCompiler) addPredicateCond(pred metrx.Expr) error {
	if containsAggregate(pred) {
		return errs.Newf(errs.CodeInvalidQuery,
			"la condición de filtro de Metrx debe ser una expresión de fila sin medidas ni agregados: %s", metrxExprLabel(pred))
	}
	sql, err := x.compile(pred, x.base, nil)
	if err != nil {
		return err
	}
	x.queryConds = append(x.queryConds, metrxCond{SQL: "(" + sql + ")", Entities: x.entitiesOfExpr(pred)})
	return nil
}

func (x *metrxCompiler) entitiesOfExpr(e metrx.Expr) []string {
	seen := map[string]bool{}
	var out []string
	for _, ref := range metrx.ColumnRefs(e) {
		ent, ok := x.r.findEntityFold(ref.Table)
		if !ok {
			continue
		}
		if !seen[ent.Nombre] {
			seen[ent.Nombre] = true
			out = append(out, ent.Nombre)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Compilación de expresiones
// ---------------------------------------------------------------------------

func (x *metrxCompiler) compile(e metrx.Expr, owner *model.Entity, vars map[string]string) (string, error) {
	switch n := e.(type) {
	case *metrx.NumberLit:
		return n.Raw, nil
	case *metrx.StringLit:
		return x.args.add(n.Value), nil
	case *metrx.BoolLit:
		if n.Value {
			return "TRUE", nil
		}
		return "FALSE", nil
	case *metrx.NameExpr:
		if vars != nil {
			if val, ok := vars[strings.ToLower(n.Name)]; ok {
				return val, nil
			}
		}
		return "", errs.Newf(errs.CodeInvalidQuery,
			"identificador inesperado %q en expresión de Metrx (¿falta una variable VAR o entidad[columna]?)", n.Name)
	case *metrx.ColumnRef:
		_, _, sql, err := x.resolveColumn(n)
		return sql, err
	case *metrx.MeasureRef:
		return x.compileMeasureRef(n.Name, owner)
	case *metrx.UnaryExpr:
		xsql, err := x.compile(n.X, owner, vars)
		if err != nil {
			return "", err
		}
		switch n.Op {
		case "NOT":
			return "(NOT (" + xsql + "))", nil
		case "-":
			return "(-(" + xsql + "))", nil
		case "+":
			return "(+(" + xsql + "))", nil
		default:
			return "", errs.Newf(errs.CodeInvalidQuery, "operador unario de Metrx no soportado: %q", n.Op)
		}
	case *metrx.BinaryExpr:
		left, err := x.compile(n.Left, owner, vars)
		if err != nil {
			return "", err
		}
		right, err := x.compile(n.Right, owner, vars)
		if err != nil {
			return "", err
		}
		switch n.Op {
		case "+", "-", "*", "=", "<>", "<", "<=", ">", ">=":
			return "(" + left + " " + n.Op + " " + right + ")", nil
		case "/":
			return safeDivideSQL(x.d, left, right, "NULL"), nil
		case "&":
			return concatSQL(x.d, left, right), nil
		case "AND":
			return "((" + left + ") AND (" + right + "))", nil
		case "OR":
			return "((" + left + ") OR (" + right + "))", nil
		default:
			return "", errs.Newf(errs.CodeInvalidQuery, "operador de Metrx no soportado: %q", n.Op)
		}
	case *metrx.InExpr:
		xsql, err := x.compile(n.X, owner, vars)
		if err != nil {
			return "", err
		}
		items := make([]string, 0, len(n.List))
		for _, item := range n.List {
			isql, err := x.compile(item, owner, vars)
			if err != nil {
				return "", err
			}
			items = append(items, isql)
		}
		not := ""
		if n.Not {
			not = "NOT "
		}
		return "(" + xsql + " " + not + "IN (" + strings.Join(items, ", ") + "))", nil
	case *metrx.VarExpr:
		next := map[string]string{}
		for k, v := range vars {
			next[k] = v
		}
		for _, b := range n.Bindings {
			sql, err := x.compile(b.Expr, owner, next)
			if err != nil {
				return "", err
			}
			next[strings.ToLower(b.Name)] = sql
		}
		return x.compile(n.Body, owner, next)
	case *metrx.CallExpr:
		return x.compileCall(n, owner, vars)
	default:
		return "", errs.Newf(errs.CodeInvalidQuery, "expresión de Metrx no soportada (%T)", e)
	}
}

func (x *metrxCompiler) compileMeasureRef(name string, owner *model.Entity) (string, error) {
	if def, ok := x.scope.lookup(name, owner); ok {
		key := x.scope.localKey(def)
		if x.stack[key] {
			return "", errs.Newf(errs.CodeInvalidQuery, "dependencia circular entre medidas de Metrx: %q", name)
		}
		x.stack[key] = true
		defer delete(x.stack, key)
		own := owner
		if def.Entity != "" {
			if ent, found := x.r.findEntityFold(def.Entity); found {
				own = ent
			}
		}
		sql, err := x.compile(def.Expr, own, nil)
		if err != nil {
			return "", err
		}
		return "(" + sql + ")", nil
	}

	ownerEnt, metric, err := x.r.findModelMetric(name, owner)
	if err != nil {
		return "", err
	}
	if err := x.c.ensureJoined(ownerEnt.Nombre); err != nil {
		return "", err
	}
	x.c.entUsed[ownerEnt.Nombre] = true
	key := "metric:" + ownerEnt.Nombre + "." + metric.Nombre
	if x.stack[key] {
		return "", errs.Newf(errs.CodeInvalidQuery, "dependencia circular entre medidas de Metrx: %q", metric.Nombre)
	}
	x.stack[key] = true
	defer delete(x.stack, key)

	if metric.IsMetrx() {
		expr, ok := x.parsed[key]
		if !ok {
			expr, err = metrx.ParseExpression(metric.Metrx)
			if err != nil {
				return "", err
			}
			x.parsed[key] = expr
		}
		sql, err := x.compile(expr, ownerEnt, nil)
		if err != nil {
			return "", err
		}
		return "(" + sql + ")", nil
	}
	sub, err := x.c.expandMetric(ownerEnt, metric.Nombre, map[string]bool{})
	if err != nil {
		return "", err
	}
	if x.aggFilter != "" {
		sub = applyAggFilterSQL(sub, x.aggFilter)
	}
	return "(" + sub + ")", nil
}

var aggSQLFuncs = map[string]bool{
	"SUM": true, "AVG": true, "MIN": true, "MAX": true, "COUNT": true,
}

// applyAggFilterSQL aplica un filtro de fila (de CALCULATE) a las funciones
// agregadas de una expresión SQL ya calificada, envolviendo sus argumentos en
// CASE WHEN. Permite que CALCULATE funcione también sobre métricas SQL.
func applyAggFilterSQL(sqlText, cond string) string {
	if cond == "" {
		return sqlText
	}
	var out strings.Builder
	i := 0
	n := len(sqlText)
	for i < n {
		ch := sqlText[i]
		if ch == '\'' {
			j := i + 1
			for j < n {
				if sqlText[j] == '\'' {
					if j+1 < n && sqlText[j+1] == '\'' {
						j += 2
						continue
					}
					j++
					break
				}
				j++
			}
			out.WriteString(sqlText[i:j])
			i = j
			continue
		}
		if isIdentStart(ch) {
			j := i
			for j < n && isIdentPart(sqlText[j]) {
				j++
			}
			word := sqlText[i:j]
			up := strings.ToUpper(word)
			k := j
			for k < n && (sqlText[k] == ' ' || sqlText[k] == '\t' || sqlText[k] == '\n' || sqlText[k] == '\r') {
				k++
			}
			if aggSQLFuncs[up] && k < n && sqlText[k] == '(' {
				if end, ok := matchParen(sqlText, k); ok {
					inner := sqlText[k+1 : end]
					trimmed := strings.TrimSpace(inner)
					switch {
					case up == "COUNT" && len(trimmed) >= len("DISTINCT") && strings.EqualFold(trimmed[:len("DISTINCT")], "DISTINCT"):
						rest := strings.TrimSpace(trimmed[len("DISTINCT"):])
						out.WriteString("COUNT(DISTINCT " + caseWhenSQL(cond, rest) + ")")
					case trimmed == "*":
						out.WriteString("COUNT(CASE WHEN (" + cond + ") THEN 1 ELSE NULL END)")
					default:
						out.WriteString(up + "(" + caseWhenSQL(cond, inner) + ")")
					}
					i = end + 1
					continue
				}
			}
			out.WriteString(word)
			i = j
			continue
		}
		out.WriteByte(ch)
		i++
	}
	return out.String()
}

// matchParen devuelve el índice del ')' que cierra el '(' en openIdx,
// ignorando literales de texto con comillas simples.
func matchParen(s string, openIdx int) (int, bool) {
	depth := 0
	for i := openIdx; i < len(s); i++ {
		switch s[i] {
		case '\'':
			i++
			for i < len(s) {
				if s[i] == '\'' {
					if i+1 < len(s) && s[i+1] == '\'' {
						i++
					} else {
						break
					}
				}
				i++
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}

func (x *metrxCompiler) compileCall(call *metrx.CallExpr, owner *model.Entity, vars map[string]string) (string, error) {
	fn := strings.ToUpper(call.Name)
	needArgs := func(min, max int) error {
		if len(call.Args) < min || len(call.Args) > max {
			if min == max {
				return errs.Newf(errs.CodeInvalidQuery, "%s espera %d argumento(s)", call.Name, min)
			}
			return errs.Newf(errs.CodeInvalidQuery, "%s espera entre %d y %d argumentos", call.Name, min, max)
		}
		return nil
	}

	switch fn {
	case "CALCULATE":
		return x.compileCalculate(call, owner, vars)
	case "ALL":
		return "", errs.New(errs.CodeInvalidQuery, "ALL solo se soporta como filtro dentro de CALCULATE")
	case "FILTER":
		return "", errs.New(errs.CodeInvalidQuery,
			"FILTER solo se soporta como tabla de EVALUATE/COUNTROWS/SUMX/... en la fase 1")
	case "BLANK":
		if err := needArgs(0, 0); err != nil {
			return "", err
		}
		return "NULL", nil
	case "DATE":
		return x.compileDate(call)
	case "IF":
		if err := needArgs(2, 3); err != nil {
			return "", err
		}
		cond, err := x.compile(call.Args[0], owner, vars)
		if err != nil {
			return "", err
		}
		thenSQL, err := x.compile(call.Args[1], owner, vars)
		if err != nil {
			return "", err
		}
		elseSQL := "NULL"
		if len(call.Args) == 3 {
			elseSQL, err = x.compile(call.Args[2], owner, vars)
			if err != nil {
				return "", err
			}
		}
		return "(CASE WHEN (" + cond + ") THEN (" + thenSQL + ") ELSE (" + elseSQL + ") END)", nil
	case "SWITCH":
		return x.compileSwitch(call, owner, vars)
	case "DIVIDE":
		if err := needArgs(2, 3); err != nil {
			return "", err
		}
		a, err := x.compile(call.Args[0], owner, vars)
		if err != nil {
			return "", err
		}
		b, err := x.compile(call.Args[1], owner, vars)
		if err != nil {
			return "", err
		}
		alt := "NULL"
		if len(call.Args) == 3 {
			alt, err = x.compile(call.Args[2], owner, vars)
			if err != nil {
				return "", err
			}
		}
		return safeDivideSQL(x.d, a, b, alt), nil
	case "IFERROR":
		if err := needArgs(2, 2); err != nil {
			return "", err
		}
		val, err := x.compile(call.Args[0], owner, vars)
		if err != nil {
			return "", err
		}
		alt, err := x.compile(call.Args[1], owner, vars)
		if err != nil {
			return "", err
		}
		return "(CASE WHEN (" + val + ") IS NULL THEN (" + alt + ") ELSE (" + val + ") END)", nil
	case "ISBLANK":
		if err := needArgs(1, 1); err != nil {
			return "", err
		}
		val, err := x.compile(call.Args[0], owner, vars)
		if err != nil {
			return "", err
		}
		return "((" + val + ") IS NULL)", nil
	case "ABS":
		if err := needArgs(1, 1); err != nil {
			return "", err
		}
		val, err := x.compile(call.Args[0], owner, vars)
		if err != nil {
			return "", err
		}
		return "ABS(" + val + ")", nil
	case "ROUND":
		if err := needArgs(1, 2); err != nil {
			return "", err
		}
		val, err := x.compile(call.Args[0], owner, vars)
		if err != nil {
			return "", err
		}
		digits := "0"
		if len(call.Args) == 2 {
			digits, err = x.compile(call.Args[1], owner, vars)
			if err != nil {
				return "", err
			}
		}
		if x.d.Name() == "postgres" {
			return "ROUND(CAST((" + val + ") AS NUMERIC), " + digits + ")", nil
		}
		return "ROUND((" + val + "), " + digits + ")", nil
	case "CONCATENATE":
		if err := needArgs(2, 2); err != nil {
			return "", err
		}
		a, err := x.compile(call.Args[0], owner, vars)
		if err != nil {
			return "", err
		}
		b, err := x.compile(call.Args[1], owner, vars)
		if err != nil {
			return "", err
		}
		return concatSQL(x.d, a, b), nil
	case "COALESCE":
		if len(call.Args) < 1 {
			return "", errs.New(errs.CodeInvalidQuery, "COALESCE necesita al menos un argumento")
		}
		parts := make([]string, 0, len(call.Args))
		for _, arg := range call.Args {
			sql, err := x.compile(arg, owner, vars)
			if err != nil {
				return "", err
			}
			parts = append(parts, sql)
		}
		return "COALESCE(" + strings.Join(parts, ", ") + ")", nil
	case "SUM", "AVERAGE", "AVG", "MIN", "MAX", "COUNT", "COUNTA", "DISTINCTCOUNT":
		if err := needArgs(1, 1); err != nil {
			return "", err
		}
		arg, err := x.compile(call.Args[0], owner, vars)
		if err != nil {
			return "", err
		}
		filtered := x.withAggFilter(arg)
		switch fn {
		case "SUM":
			return "SUM(" + filtered + ")", nil
		case "AVERAGE", "AVG":
			return "AVG(" + filtered + ")", nil
		case "MIN":
			return "MIN(" + filtered + ")", nil
		case "MAX":
			return "MAX(" + filtered + ")", nil
		case "COUNT", "COUNTA":
			return "COUNT(" + filtered + ")", nil
		default: // DISTINCTCOUNT
			return "COUNT(DISTINCT " + filtered + ")", nil
		}
	case "COUNTROWS":
		if err := needArgs(1, 1); err != nil {
			return "", err
		}
		ent, conds, err := x.tableSource(call.Args[0], owner, vars)
		if err != nil {
			return "", err
		}
		if err := x.c.ensureJoined(ent.Nombre); err != nil {
			return "", err
		}
		x.c.entUsed[ent.Nombre] = true
		cond := joinAnd(append(conds, x.aggFilter))
		pk := x.pkSQL(ent)
		if cond == "" {
			return "COUNT(DISTINCT " + pk + ")", nil
		}
		return "COUNT(DISTINCT CASE WHEN (" + cond + ") THEN " + pk + " ELSE NULL END)", nil
	case "SUMX", "AVERAGEX", "MINX", "MAXX":
		if err := needArgs(2, 2); err != nil {
			return "", err
		}
		if containsAggregate(call.Args[1]) {
			return "", errs.Newf(errs.CodeInvalidQuery,
				"%s espera una expresión de fila sin medidas ni agregados", call.Name)
		}
		ent, conds, err := x.tableSource(call.Args[0], owner, vars)
		if err != nil {
			return "", err
		}
		if err := x.c.ensureJoined(ent.Nombre); err != nil {
			return "", err
		}
		rowSQL, err := x.compile(call.Args[1], owner, vars)
		if err != nil {
			return "", err
		}
		cond := joinAnd(append(conds, x.aggFilter))
		arg := caseWhenSQL(cond, rowSQL)
		switch fn {
		case "SUMX":
			return "SUM(" + arg + ")", nil
		case "AVERAGEX":
			return "AVG(" + arg + ")", nil
		case "MINX":
			return "MIN(" + arg + ")", nil
		default:
			return "MAX(" + arg + ")", nil
		}
	default:
		return "", errs.Newf(errs.CodeInvalidQuery, "función de Metrx no soportada: %s", call.Name)
	}
}

func (x *metrxCompiler) compileSwitch(call *metrx.CallExpr, owner *model.Entity, vars map[string]string) (string, error) {
	if len(call.Args) < 3 {
		return "", errs.New(errs.CodeInvalidQuery, "SWITCH necesita al menos 3 argumentos")
	}
	subject, err := x.compile(call.Args[0], owner, vars)
	if err != nil {
		return "", err
	}
	rest := call.Args[1:]
	hasDefault := len(rest)%2 == 1
	pairCount := len(rest) / 2
	var sb strings.Builder
	sb.WriteString("(CASE ")
	sb.WriteString(subject)
	for i := 0; i < pairCount; i++ {
		val, err := x.compile(rest[i*2], owner, vars)
		if err != nil {
			return "", err
		}
		res, err := x.compile(rest[i*2+1], owner, vars)
		if err != nil {
			return "", err
		}
		sb.WriteString(" WHEN ")
		sb.WriteString(val)
		sb.WriteString(" THEN ")
		sb.WriteString("(")
		sb.WriteString(res)
		sb.WriteString(")")
	}
	if hasDefault {
		def, err := x.compile(rest[len(rest)-1], owner, vars)
		if err != nil {
			return "", err
		}
		sb.WriteString(" ELSE (")
		sb.WriteString(def)
		sb.WriteString(")")
	}
	sb.WriteString(" END)")
	return sb.String(), nil
}

func (x *metrxCompiler) compileDate(call *metrx.CallExpr) (string, error) {
	if len(call.Args) != 3 {
		return "", errs.New(errs.CodeInvalidQuery, "DATE espera 3 argumentos (año, mes, día)")
	}
	nums := make([]int, 3)
	for i, arg := range call.Args {
		lit, ok := arg.(*metrx.NumberLit)
		if !ok {
			return "", errs.New(errs.CodeInvalidQuery, "DATE espera literales enteros (año, mes, día)")
		}
		n, err := strconv.Atoi(lit.Raw)
		if err != nil {
			return "", errs.New(errs.CodeInvalidQuery, "DATE espera literales enteros (año, mes, día)")
		}
		nums[i] = n
	}
	y, m, d := nums[0], nums[1], nums[2]
	if m < 1 || m > 12 || d < 1 || d > 31 {
		return "", errs.Newf(errs.CodeInvalidQuery, "fecha inválida en DATE(%d, %d, %d)", y, m, d)
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || int(t.Month()) != m || t.Day() != d {
		return "", errs.Newf(errs.CodeInvalidQuery, "fecha inválida en DATE(%d, %d, %d)", y, m, d)
	}
	return x.args.add(fmt.Sprintf("%04d-%02d-%02d", y, m, d)), nil
}

func (x *metrxCompiler) withAggFilter(arg string) string {
	return caseWhenSQL(x.aggFilter, arg)
}

func caseWhenSQL(cond, expr string) string {
	if cond == "" {
		return expr
	}
	return "CASE WHEN (" + cond + ") THEN (" + expr + ") ELSE NULL END"
}

func joinAnd(parts []string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		kept = append(kept, "("+p+")")
	}
	return strings.Join(kept, " AND ")
}

func safeDivideSQL(d dialect.Dialect, a, b, alt string) string {
	return fmt.Sprintf("(CASE WHEN (%s) = 0 OR (%s) IS NULL THEN %s ELSE %s / (%s) END)",
		b, b, alt, d.Cast("("+a+")", "float"), b)
}

func concatSQL(d dialect.Dialect, a, b string) string {
	if d.Name() == "mysql" {
		return "CONCAT(" + a + ", " + b + ")"
	}
	return "(" + d.Cast("("+a+")", "string") + " || " + d.Cast("("+b+")", "string") + ")"
}

func (x *metrxCompiler) pkSQL(ent *model.Entity) string {
	pk := "id"
	if _, ok := metrxFieldFold(ent, "id"); !ok {
		pk = ent.DisplayField()
	}
	return x.d.QuoteIdent(ent.Nombre) + "." + x.d.QuoteIdent(pk)
}

// tableSource interpreta una tabla usada por COUNTROWS/SUMX/...:
// entidad o FILTER(entidad, condición) anidados.
func (x *metrxCompiler) tableSource(e metrx.Expr, owner *model.Entity, vars map[string]string) (*model.Entity, []string, error) {
	switch n := e.(type) {
	case *metrx.NameExpr:
		ent, ok := x.r.findEntityFold(n.Name)
		if !ok {
			return nil, nil, errs.Newf(errs.CodeEntityNotFound, "entidad desconocida %q en consulta de Metrx", n.Name)
		}
		return ent, nil, nil
	case *metrx.CallExpr:
		if !strings.EqualFold(n.Name, "FILTER") {
			return nil, nil, errs.Newf(errs.CodeInvalidQuery,
				"se esperaba una entidad o FILTER(entidad, condición) y llegó %s(...)", n.Name)
		}
		if len(n.Args) != 2 {
			return nil, nil, errs.New(errs.CodeInvalidQuery, "FILTER espera 2 argumentos (tabla, condición)")
		}
		ent, conds, err := x.tableSource(n.Args[0], owner, vars)
		if err != nil {
			return nil, nil, err
		}
		if containsAggregate(n.Args[1]) {
			return nil, nil, errs.New(errs.CodeInvalidQuery,
				"la condición de FILTER debe ser una expresión de fila sin medidas ni agregados")
		}
		sql, err := x.compile(n.Args[1], owner, vars)
		if err != nil {
			return nil, nil, err
		}
		return ent, append(conds, "("+sql+")"), nil
	default:
		return nil, nil, errs.Newf(errs.CodeInvalidQuery,
			"tabla de Metrx no soportada en iterador: %s", metrxExprLabel(e))
	}
}

var metrxAggregateFuncs = map[string]bool{
	"SUM": true, "AVERAGE": true, "AVG": true, "MIN": true, "MAX": true,
	"COUNT": true, "COUNTA": true, "DISTINCTCOUNT": true, "COUNTROWS": true,
	"SUMX": true, "AVERAGEX": true, "MINX": true, "MAXX": true,
	"CALCULATE": true,
}

func containsAggregate(e metrx.Expr) bool {
	found := false
	metrx.Walk(e, func(n metrx.Expr) {
		switch v := n.(type) {
		case *metrx.MeasureRef:
			found = true
		case *metrx.CallExpr:
			if metrxAggregateFuncs[strings.ToUpper(v.Name)] {
				found = true
			}
		}
	})
	return found
}

func (x *metrxCompiler) parseAll(call *metrx.CallExpr) (metrxAllSpec, error) {
	if len(call.Args) != 1 {
		return metrxAllSpec{}, errs.New(errs.CodeInvalidQuery, "ALL espera 1 argumento (entidad o entidad[columna])")
	}
	switch arg := call.Args[0].(type) {
	case *metrx.NameExpr:
		ent, ok := x.r.findEntityFold(arg.Name)
		if !ok {
			return metrxAllSpec{}, errs.Newf(errs.CodeEntityNotFound, "entidad desconocida %q en ALL", arg.Name)
		}
		return metrxAllSpec{Entity: ent.Nombre}, nil
	case *metrx.ColumnRef:
		ent, field, _, err := x.resolveColumn(arg)
		if err != nil {
			return metrxAllSpec{}, err
		}
		return metrxAllSpec{Entity: ent.Nombre, Column: field.Nombre, HasColumn: true}, nil
	default:
		return metrxAllSpec{}, errs.Newf(errs.CodeInvalidQuery,
			"ALL espera una entidad o entidad[columna] (llegó %s)", metrxExprLabel(arg))
	}
}

func (x *metrxCompiler) compileCalculate(call *metrx.CallExpr, owner *model.Entity, vars map[string]string) (string, error) {
	if len(call.Args) < 1 {
		return "", errs.New(errs.CodeInvalidQuery, "CALCULATE necesita al menos una expresión")
	}
	var predSQLs []string
	var alls []metrxAllSpec
	for _, filterArg := range call.Args[1:] {
		if c, ok := filterArg.(*metrx.CallExpr); ok && strings.EqualFold(c.Name, "ALL") {
			spec, err := x.parseAll(c)
			if err != nil {
				return "", err
			}
			alls = append(alls, spec)
			continue
		}
		if containsAggregate(filterArg) {
			return "", errs.New(errs.CodeInvalidQuery,
				"los filtros de CALCULATE deben ser condiciones de fila sin medidas ni agregados")
		}
		sql, err := x.compile(filterArg, owner, vars)
		if err != nil {
			return "", err
		}
		predSQLs = append(predSQLs, "("+sql+")")
	}

	savedFilter := x.aggFilter
	combined := joinAnd(append([]string{savedFilter}, predSQLs...))

	if len(alls) == 0 {
		x.aggFilter = combined
		inner, err := x.compile(call.Args[0], owner, vars)
		x.aggFilter = savedFilter
		if err != nil {
			return "", err
		}
		return "(" + inner + ")", nil
	}

	// CALCULATE con ALL: se recalcula la expresión en una subconsulta escalar
	// sin agrupación (sin el contexto de filtro de las dimensiones) y sin los
	// filtros de consulta que afecten a las entidades indicadas en ALL(entidad).
	removed := map[string]bool{}
	for _, spec := range alls {
		if !spec.HasColumn {
			removed[strings.ToLower(spec.Entity)] = true
		}
	}
	x.aggFilter = combined
	inner, err := x.compile(call.Args[0], owner, vars)
	x.aggFilter = savedFilter
	if err != nil {
		return "", err
	}
	var where []string
	for _, cond := range x.queryConds {
		drop := false
		if len(removed) > 0 {
			for _, ent := range cond.Entities {
				if removed[strings.ToLower(ent)] {
					drop = true
					break
				}
			}
		}
		if !drop {
			where = append(where, "("+cond.SQL+")")
		}
	}
	fromSQL, err := x.fromSQL()
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	sb.WriteString("(SELECT ")
	sb.WriteString(inner)
	sb.WriteString("\nFROM ")
	sb.WriteString(fromSQL)
	if len(where) > 0 {
		sb.WriteString("\nWHERE ")
		sb.WriteString(strings.Join(where, " AND "))
	}
	sb.WriteString(")")
	return sb.String(), nil
}

// ---------------------------------------------------------------------------
// Ensamblado del SQL final
// ---------------------------------------------------------------------------

func (x *metrxCompiler) fromSQL() (string, error) {
	var sb strings.Builder
	sb.WriteString(tableExpr(x.baseRef, x.baseConn, x.d))
	sb.WriteString(" AS ")
	sb.WriteString(x.d.QuoteIdent(x.base.Nombre))
	for _, j := range x.c.joins {
		je, ok := x.r.cat.Entity(j.Entity)
		if !ok {
			return "", errs.Newf(errs.CodeJoinImpossible, "entidad de join inexistente %q", j.Entity)
		}
		ref, conn, err := x.r.cat.ResolveSource(je, "")
		if err != nil {
			return "", err
		}
		if ref.Connection != x.baseRef.Connection {
			return "", errs.Newf(errs.CodeJoinImpossible,
				"no se puede unir %q (conexión %s) con %q (conexión %s): federación cross-DB no soportada",
				x.base.Nombre, x.baseRef.Connection, je.Nombre, ref.Connection)
		}
		sb.WriteString("\nJOIN ")
		sb.WriteString(tableExpr(ref, conn, x.d))
		sb.WriteString(" AS ")
		sb.WriteString(x.d.QuoteIdent(je.Nombre))
		sb.WriteString(" ON ")
		sb.WriteString(j.Condition)
	}
	return sb.String(), nil
}

func (x *metrxCompiler) buildPlan(table *metrxTable) (*Plan, error) {
	var selectParts []string
	var columns []string
	var groupSQL []string

	if table.Detail {
		for _, field := range x.base.Campos {
			sql := x.d.QuoteIdent(x.base.Nombre) + "." + x.d.QuoteIdent(field.Nombre)
			selectParts = append(selectParts, sql+" AS "+x.d.QuoteIdent(field.Nombre))
			columns = append(columns, field.Nombre)
		}
	} else {
		for _, dim := range table.Dims {
			selectParts = append(selectParts, dim.SQL+" AS "+x.d.QuoteIdent(dim.Alias))
			columns = append(columns, dim.Alias)
			groupSQL = append(groupSQL, dim.SQL)
		}
		for _, m := range table.Measures {
			sql := m.SQL
			if x.c.fanout {
				sql = rewriteCountStar(sql, x.pkSQL(x.base))
			}
			selectParts = append(selectParts, sql+" AS "+x.d.QuoteIdent(m.Alias))
			columns = append(columns, m.Alias)
		}
	}
	if len(selectParts) == 0 {
		return nil, errs.New(errs.CodeInvalidQuery, "la consulta de Metrx no selecciona ninguna columna")
	}

	fromSQL, err := x.fromSQL()
	if err != nil {
		return nil, err
	}

	var sb strings.Builder
	if table.Detail {
		sb.WriteString("SELECT DISTINCT ")
	} else {
		sb.WriteString("SELECT ")
	}
	sb.WriteString(strings.Join(selectParts, ", "))
	sb.WriteString("\nFROM ")
	sb.WriteString(fromSQL)
	if len(x.queryConds) > 0 {
		where := make([]string, 0, len(x.queryConds))
		for _, cond := range x.queryConds {
			where = append(where, "("+cond.SQL+")")
		}
		sb.WriteString("\nWHERE ")
		sb.WriteString(strings.Join(where, " AND "))
	}
	if len(groupSQL) > 0 {
		sb.WriteString("\nGROUP BY ")
		sb.WriteString(strings.Join(groupSQL, ", "))
	}
	if len(table.Order) > 0 {
		orderParts := make([]string, 0, len(table.Order))
		for _, o := range table.Order {
			dir := "ASC"
			if o.Desc {
				dir = "DESC"
			}
			orderParts = append(orderParts, o.SQL+" "+dir)
		}
		sb.WriteString("\nORDER BY ")
		sb.WriteString(strings.Join(orderParts, ", "))
	}
	if clause := x.d.LimitOffset(table.Limit, 0); clause != "" {
		sb.WriteString("\n")
		sb.WriteString(clause)
	}

	sqlText, args := x.finalizeSQL(sb.String())

	entities := make([]string, 0, len(x.c.entUsed))
	for name := range x.c.entUsed {
		entities = append(entities, name)
	}
	sort.Strings(entities)

	return &Plan{
		SQL:        sqlText,
		Args:       args,
		Columns:    columns,
		Connection: x.baseRef.Connection,
		Entities:   entities,
		Fanout:     x.c.fanout,
	}, nil
}

var metrxTokenRe = regexp.MustCompile("\x00D(\\d+)\x00")

func (x *metrxCompiler) finalizeSQL(sqlText string) (string, []any) {
	args := make([]any, 0, len(x.args.values))
	out := metrxTokenRe.ReplaceAllStringFunc(sqlText, func(tok string) string {
		m := metrxTokenRe.FindStringSubmatch(tok)
		idx, _ := strconv.Atoi(m[1])
		args = append(args, x.args.values[idx])
		return x.d.Placeholder(len(args))
	})
	return out, args
}
