// Package resolver convierte una consulta lógica en SQL concreto:
// resuelve nombres, encuentra caminos de joins (BFS sobre el grafo de
// relaciones), califica campos en fórmulas, valida filtros contra el catálogo
// y serializa con el dialecto activo.
package resolver

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dosideveloper/semantic-engine/internal/catalog"
	"github.com/dosideveloper/semantic-engine/internal/dialect"
	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/model"
	"github.com/dosideveloper/semantic-engine/internal/query"
)

// Resolver resuelve consultas contra un catálogo.
type Resolver struct {
	cat *catalog.Catalog
}

// New crea un resolver para el catálogo dado.
func New(cat *catalog.Catalog) *Resolver {
	return &Resolver{cat: cat}
}

// Plan es el resultado de resolver una consulta: SQL parametrizado + metadata.
type Plan struct {
	SQL        string
	Args       []any
	Columns    []string
	Connection string
	Entities   []string // entidades involucradas (lineage para la caché)
	Fanout     bool
}

type resolvedExpr struct {
	SQL       string
	Entity    string
	Field     string
	FieldType string
}

type joinSpec struct {
	Entity    string
	Condition string
}

type resolveCtx struct {
	r       *Resolver
	q       query.Query
	d       dialect.Dialect
	base    *model.Entity
	joins   []joinSpec
	joined  map[string]bool
	args    []any
	fanout  bool
	entUsed map[string]bool
}

// Resolve transforma la consulta en un Plan ejecutable con el dialecto dado.
func (r *Resolver) Resolve(q query.Query, d dialect.Dialect) (*Plan, error) {
	entName := strings.TrimSpace(q.Entity)
	if entName == "" {
		return nil, errs.New(errs.CodeInvalidQuery, "falta la entidad de la consulta")
	}
	base, ok := r.cat.Entity(entName)
	if !ok {
		return nil, errs.Newf(errs.CodeEntityNotFound, "entidad desconocida: %q", entName).
			WithDetails(map[string]any{"entity": entName, "available": r.entityNames()})
	}
	if len(q.Metrics) == 0 && len(q.Dimensions) == 0 {
		return nil, errs.New(errs.CodeInvalidQuery, "selecciona al menos una métrica o una dimensión")
	}
	if q.Limit < 0 || q.Offset < 0 {
		return nil, errs.New(errs.CodeInvalidQuery, "limit y offset deben ser positivos")
	}

	c := &resolveCtx{
		r:       r,
		q:       q,
		d:       d,
		base:    base,
		joined:  map[string]bool{base.Nombre: true},
		entUsed: map[string]bool{base.Nombre: true},
	}

	// Resolver fuente base (conexión + tabla).
	baseRef, baseConn, err := r.cat.ResolveSource(base, q.Connection)
	if err != nil {
		return nil, err
	}

	// 1. Dimensiones
	dimExprs := make([]resolvedExpr, 0, len(q.Dimensions))
	columns := make([]string, 0, len(q.Dimensions)+len(q.Metrics))
	aliasSeen := map[string]bool{}
	for _, raw := range q.Dimensions {
		alias := strings.TrimSpace(raw)
		if alias == "" {
			return nil, errs.New(errs.CodeInvalidQuery, "dimensión vacía")
		}
		if aliasSeen[alias] {
			return nil, errs.Newf(errs.CodeInvalidQuery, "columna duplicada en la consulta: %q", alias)
		}
		aliasSeen[alias] = true
		expr, err := c.resolveExpr(raw, true, errs.CodeDimensionNotFound)
		if err != nil {
			return nil, err
		}
		dimExprs = append(dimExprs, expr)
		columns = append(columns, alias)
	}

	// 2. Métricas
	metricSQL := make([]string, 0, len(q.Metrics))
	metricAliases := make([]string, 0, len(q.Metrics))
	for _, raw := range q.Metrics {
		alias := strings.TrimSpace(raw)
		if alias == "" {
			return nil, errs.New(errs.CodeInvalidQuery, "métrica vacía")
		}
		if aliasSeen[alias] {
			return nil, errs.Newf(errs.CodeInvalidQuery, "columna duplicada en la consulta: %q", alias)
		}
		aliasSeen[alias] = true
		sql, err := c.resolveMetric(raw)
		if err != nil {
			return nil, err
		}
		metricSQL = append(metricSQL, sql)
		metricAliases = append(metricAliases, alias)
		columns = append(columns, alias)
	}

	// 3. ORDER BY (debe resolver joins antes de emitir SQL)
	type orderSpec struct {
		expr string
		desc bool
	}
	orders := make([]orderSpec, 0, len(q.OrderBy))
	for _, ob := range q.OrderBy {
		field := strings.TrimSpace(ob.Field)
		if field == "" {
			return nil, errs.New(errs.CodeInvalidQuery, "orderBy con campo vacío")
		}
		if aliasSeen[field] {
			orders = append(orders, orderSpec{expr: d.QuoteIdent(field), desc: ob.Desc})
			continue
		}
		expr, err := c.resolveExpr(field, true, errs.CodeFieldNotFound)
		if err != nil {
			return nil, err
		}
		orders = append(orders, orderSpec{expr: expr.SQL, desc: ob.Desc})
	}

	// 4. Filtros
	where := make([]string, 0, len(q.Filters)+len(q.Segments))
	for _, f := range q.Filters {
		cond, err := c.buildFilter(f)
		if err != nil {
			return nil, err
		}
		where = append(where, "("+cond+")")
	}

	// 5. Segmentos
	for _, segName := range q.Segments {
		seg, ok := base.Segment(segName)
		if !ok {
			return nil, errs.Newf(errs.CodeSegmentNotFound, "segmento desconocido %q en la entidad %q", segName, base.Nombre)
		}
		cond, err := c.qualifySQL(base, seg.Condicion, map[string]bool{})
		if err != nil {
			return nil, err
		}
		where = append(where, "("+cond+")")
	}

	// Fan-out: si algún join multiplica filas, los COUNT(*) pasan a COUNT(DISTINCT pk).
	if c.fanout {
		pk := base.DisplayField()
		if _, ok := base.Field("id"); ok {
			pk = "id"
		}
		pkExpr := d.QuoteIdent(base.Nombre) + "." + d.QuoteIdent(pk)
		for i, m := range metricSQL {
			metricSQL[i] = rewriteCountStar(m, pkExpr)
		}
	}

	// --- Ensamblar SQL ---
	var sb strings.Builder
	sb.WriteString("SELECT ")
	selectParts := make([]string, 0, len(dimExprs)+len(metricSQL))
	for i, de := range dimExprs {
		selectParts = append(selectParts, de.SQL+" AS "+d.QuoteIdent(columns[i]))
	}
	for i, ms := range metricSQL {
		selectParts = append(selectParts, ms+" AS "+d.QuoteIdent(metricAliases[i]))
	}
	sb.WriteString(strings.Join(selectParts, ", "))
	sb.WriteString("\nFROM ")
	sb.WriteString(tableExpr(baseRef, baseConn, d))
	sb.WriteString(" AS ")
	sb.WriteString(d.QuoteIdent(base.Nombre))

	// Joins en el orden en que se descubrieron (siempre con el extremo previo ya unido).
	for _, j := range c.joins {
		je, ok := r.cat.Entity(j.Entity)
		if !ok {
			return nil, errs.Newf(errs.CodeJoinImpossible, "entidad de join inexistente %q", j.Entity)
		}
		ref, conn, err := r.cat.ResolveSource(je, q.Connection)
		if err != nil {
			return nil, err
		}
		if ref.Connection != baseRef.Connection {
			return nil, errs.Newf(errs.CodeJoinImpossible,
				"no se puede unir %q (conexión %s) con %q (conexión %s): federación cross-DB no soportada",
				base.Nombre, baseRef.Connection, je.Nombre, ref.Connection)
		}
		sb.WriteString("\nJOIN ")
		sb.WriteString(tableExpr(ref, conn, d))
		sb.WriteString(" AS ")
		sb.WriteString(d.QuoteIdent(je.Nombre))
		sb.WriteString(" ON ")
		sb.WriteString(j.Condition)
	}

	if len(where) > 0 {
		sb.WriteString("\nWHERE ")
		sb.WriteString(strings.Join(where, " AND "))
	}
	if len(dimExprs) > 0 {
		groupParts := make([]string, 0, len(dimExprs))
		for _, de := range dimExprs {
			groupParts = append(groupParts, de.SQL)
		}
		sb.WriteString("\nGROUP BY ")
		sb.WriteString(strings.Join(groupParts, ", "))
	}
	if len(orders) > 0 {
		orderParts := make([]string, 0, len(orders))
		for _, o := range orders {
			dir := "ASC"
			if o.desc {
				dir = "DESC"
			}
			orderParts = append(orderParts, o.expr+" "+dir)
		}
		sb.WriteString("\nORDER BY ")
		sb.WriteString(strings.Join(orderParts, ", "))
	}
	if clause := d.LimitOffset(q.Limit, q.Offset); clause != "" {
		sb.WriteString("\n")
		sb.WriteString(clause)
	}

	entities := make([]string, 0, len(c.entUsed))
	for name := range c.entUsed {
		entities = append(entities, name)
	}
	sort.Strings(entities)

	args := c.args
	if args == nil {
		args = []any{}
	}
	return &Plan{
		SQL:        sb.String(),
		Args:       args,
		Columns:    columns,
		Connection: baseRef.Connection,
		Entities:   entities,
		Fanout:     c.fanout,
	}, nil
}

func (r *Resolver) entityNames() []string {
	ents := r.cat.Entities()
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		names = append(names, e.Nombre)
	}
	return names
}

// ---------------------------------------------------------------------------
// Resolución de campos / dimensiones
// ---------------------------------------------------------------------------

var granularitySplit = regexp.MustCompile(`^(.*):([A-Za-zÁÉÍÓÚáéíóúñÑ]+)$`)

// resolveExpr resuelve una dimensión o campo de filtro/orden a una expresión SQL.
//
// Formatos:
//   - campo                      (de la entidad base)
//   - entidad_relacionada        (campo visible de la entidad relacionada)
//   - entidad.campo              (campo de una entidad relacionada)
//   - a.b.campo                  (cadena explícita de relaciones)
//   - campo:granularidad         (day/week/month/quarter/year o español)
func (c *resolveCtx) resolveExpr(raw string, allowGranularity bool, notFoundCode string) (resolvedExpr, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return resolvedExpr{}, errs.New(notFoundCode, "campo vacío")
	}

	unit := ""
	basePart := text
	if allowGranularity {
		if m := granularitySplit.FindStringSubmatch(text); m != nil {
			if u, ok := dialect.NormalizeUnit(m[2]); ok {
				basePart = m[1]
				unit = u
			}
		}
	}

	var targetEntity *model.Entity
	var fieldName string

	if strings.Contains(basePart, ".") {
		parts := strings.Split(basePart, ".")
		for _, p := range parts {
			if !isPlainIdent(p) {
				return resolvedExpr{}, errs.Newf(notFoundCode, "referencia inválida %q", raw)
			}
		}
		curName := c.base.Nombre
		if len(parts) == 2 {
			// entidad.campo: la entidad puede alcanzarse por BFS (varios saltos).
			ent, ok := c.r.cat.Entity(parts[0])
			if !ok {
				return resolvedExpr{}, errs.Newf(notFoundCode, "entidad inexistente %q en %q", parts[0], raw)
			}
			if _, ok := ent.Field(parts[1]); !ok {
				return resolvedExpr{}, errs.Newf(notFoundCode,
					"campo desconocido %q en la entidad %q (consulta: %q)", parts[1], ent.Nombre, raw)
			}
			if err := c.ensureJoined(ent.Nombre); err != nil {
				return resolvedExpr{}, err
			}
			curName = ent.Nombre
		} else {
			// a.b.campo: cadena explícita de relaciones directas.
			for _, seg := range parts[:len(parts)-1] {
				if seg == curName {
					continue
				}
				edge := c.directEdge(curName, seg)
				if edge == nil {
					return resolvedExpr{}, errs.Newf(errs.CodeJoinImpossible,
						"no existe una relación directa entre %q y %q (consulta: %q)", curName, seg, raw)
				}
				curName = seg
			}
		}
		ent, ok := c.r.cat.Entity(curName)
		if !ok {
			return resolvedExpr{}, errs.Newf(notFoundCode, "entidad inexistente %q en %q", curName, raw)
		}
		if _, ok := ent.Field(parts[len(parts)-1]); !ok {
			return resolvedExpr{}, errs.Newf(notFoundCode,
				"campo desconocido %q en la entidad %q (consulta: %q)", parts[len(parts)-1], ent.Nombre, raw)
		}
		targetEntity = ent
		fieldName = parts[len(parts)-1]
		if err := c.ensureJoined(ent.Nombre); err != nil {
			return resolvedExpr{}, err
		}
	} else {
		if !isPlainIdent(basePart) {
			return resolvedExpr{}, errs.Newf(notFoundCode, "nombre de campo inválido %q", raw)
		}
		// 1) campo de la entidad base
		if _, ok := c.base.Field(basePart); ok {
			targetEntity = c.base
			fieldName = basePart
		} else if basePart == c.base.Nombre {
			targetEntity = c.base
			fieldName = c.base.DisplayField()
		} else if target, ok := c.r.cat.Entity(basePart); ok {
			// 2) nombre de una entidad relacionada alcanzable
			path, err := c.r.pathTo(c.base.Nombre, target.Nombre)
			if err != nil {
				return resolvedExpr{}, errs.Newf(notFoundCode,
					"no se encontró %q como campo de %q ni como entidad relacionada", raw, c.base.Nombre)
			}
			if err := c.ensureJoined(target.Nombre); err != nil {
				return resolvedExpr{}, err
			}
			_ = path
			targetEntity = target
			fieldName = target.DisplayField()
			if _, ok := target.Field(fieldName); !ok {
				return resolvedExpr{}, errs.Newf(notFoundCode,
					"la entidad relacionada %q no tiene campos", target.Nombre)
			}
		} else {
			return resolvedExpr{}, errs.Newf(notFoundCode,
				"%q no es un campo de %q ni una entidad relacionada", raw, c.base.Nombre).
				WithDetails(map[string]any{"field": raw, "entity": c.base.Nombre})
		}
	}

	field, ok := targetEntity.Field(fieldName)
	if !ok {
		return resolvedExpr{}, errs.Newf(notFoundCode,
			"campo desconocido %q en la entidad %q", fieldName, targetEntity.Nombre)
	}
	expr := c.d.QuoteIdent(targetEntity.Nombre) + "." + c.d.QuoteIdent(fieldName)
	if unit != "" {
		if strings.ToLower(field.Tipo) != model.TypeDate {
			return resolvedExpr{}, errs.Newf(errs.CodeInvalidQuery,
				"la granularidad %q solo aplica a campos de tipo date (%q es %s)", unit, raw, field.Tipo)
		}
		expr = c.d.DateTrunc(unit, expr)
	}
	c.entUsed[targetEntity.Nombre] = true
	return resolvedExpr{SQL: expr, Entity: targetEntity.Nombre, Field: fieldName, FieldType: field.Tipo}, nil
}

func (c *resolveCtx) directEdge(from, to string) *catalog.Edge {
	for _, e := range c.r.cat.Edges(from) {
		if e.To == to {
			edge := e
			return &edge
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Grafo de joins (BFS)
// ---------------------------------------------------------------------------

type parentLink struct {
	from string
	edge catalog.Edge
}

// pathTo busca el camino más corto (BFS) entre dos entidades.
func (r *Resolver) pathTo(base, target string) ([]catalog.Edge, error) {
	if base == target {
		return nil, nil
	}
	visited := map[string]bool{base: true}
	parent := map[string]parentLink{}
	queue := []string{base}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, e := range r.cat.Edges(cur) {
			if visited[e.To] {
				continue
			}
			visited[e.To] = true
			parent[e.To] = parentLink{from: cur, edge: e}
			if e.To == target {
				// reconstruir camino
				var rev []catalog.Edge
				node := target
				for node != base {
					link := parent[node]
					rev = append(rev, link.edge)
					node = link.from
				}
				path := make([]catalog.Edge, 0, len(rev))
				for i := len(rev) - 1; i >= 0; i-- {
					path = append(path, rev[i])
				}
				return path, nil
			}
			queue = append(queue, e.To)
		}
	}
	return nil, errs.Newf(errs.CodeJoinImpossible,
		"no existe un camino de relaciones entre %q y %q", base, target)
}

// ensureJoined añade (en orden) los joins necesarios para alcanzar target.
func (c *resolveCtx) ensureJoined(target string) error {
	if target == c.base.Nombre || c.joined[target] {
		return nil
	}
	path, err := c.r.pathTo(c.base.Nombre, target)
	if err != nil {
		return err
	}
	for _, edge := range path {
		if c.joined[edge.To] {
			continue
		}
		cond, err := qualifyJoinOn(edge.Relation.On, c.d)
		if err != nil {
			return err
		}
		c.joins = append(c.joins, joinSpec{Entity: edge.To, Condition: cond})
		c.joined[edge.To] = true
		c.entUsed[edge.To] = true
		if edge.Fanout {
			c.fanout = true
		}
	}
	return nil
}

func qualifyJoinOn(on string, d dialect.Dialect) (string, error) {
	parts := strings.Split(on, "=")
	if len(parts) != 2 {
		return "", errs.Newf(errs.CodeModelInvalid, "condición de join inválida: %q", on)
	}
	render := func(side string) (string, error) {
		ep := strings.Split(strings.TrimSpace(side), ".")
		if len(ep) != 2 {
			return "", errs.Newf(errs.CodeModelInvalid, "referencia de join inválida: %q", side)
		}
		return d.QuoteIdent(ep[0]) + "." + d.QuoteIdent(ep[1]), nil
	}
	left, err := render(parts[0])
	if err != nil {
		return "", err
	}
	right, err := render(parts[1])
	if err != nil {
		return "", err
	}
	return left + " = " + right, nil
}

// ---------------------------------------------------------------------------
// Métricas y fórmulas
// ---------------------------------------------------------------------------

func (c *resolveCtx) resolveMetric(req string) (string, error) {
	target := c.base
	metricName := req
	if strings.Contains(req, ".") {
		parts := strings.Split(req, ".")
		if len(parts) != 2 || !isPlainIdent(parts[0]) || !isPlainIdent(parts[1]) {
			return "", errs.Newf(errs.CodeMetricNotFound, "métrica inválida %q", req)
		}
		ent, ok := c.r.cat.Entity(parts[0])
		if !ok {
			return "", errs.Newf(errs.CodeEntityNotFound, "entidad desconocida %q en métrica %q", parts[0], req)
		}
		if err := c.ensureJoined(ent.Nombre); err != nil {
			return "", err
		}
		target = ent
		metricName = parts[1]
	}
	if _, ok := target.Metric(metricName); !ok {
		available := make([]string, 0, len(target.Metricas))
		for _, m := range target.Metricas {
			available = append(available, m.Nombre)
		}
		return "", errs.Newf(errs.CodeMetricNotFound,
			"métrica desconocida %q en la entidad %q", metricName, target.Nombre).
			WithDetails(map[string]any{"metric": metricName, "entity": target.Nombre, "available": available})
	}
	c.entUsed[target.Nombre] = true
	return c.expandMetric(target, metricName, map[string]bool{})
}

func (c *resolveCtx) expandMetric(ent *model.Entity, name string, stack map[string]bool) (string, error) {
	if stack[name] {
		return "", errs.Newf(errs.CodeInvalidQuery, "dependencia circular entre métricas: %q", name)
	}
	m, ok := ent.Metric(name)
	if !ok {
		return "", errs.Newf(errs.CodeMetricNotFound, "métrica desconocida %q en la entidad %q", name, ent.Nombre)
	}
	if m.IsMetrx() {
		return "", errs.Newf(errs.CodeInvalidQuery,
			"la métrica %q de la entidad %q está definida como Metrx y no puede expandirse como fórmula SQL; usa una consulta de Metrx",
			name, ent.Nombre)
	}
	stack[name] = true
	defer delete(stack, name)
	expr, err := c.qualifySQL(ent, m.Formula, stack)
	if err != nil {
		return "", errs.Newf(errs.CodeInvalidQuery, "métrica %q: %v", name, err)
	}
	return expr, nil
}

var sqlKeywords = map[string]bool{
	"SELECT": true, "FROM": true, "WHERE": true, "AND": true, "OR": true, "NOT": true,
	"NULL": true, "IS": true, "IN": true, "CASE": true, "WHEN": true, "THEN": true,
	"ELSE": true, "END": true, "AS": true, "DISTINCT": true, "TRUE": true, "FALSE": true,
	"BETWEEN": true, "LIKE": true, "ILIKE": true, "CAST": true, "INTERVAL": true,
	"DATE": true, "TIMESTAMP": true, "NUMERIC": true, "DECIMAL": true, "INTEGER": true,
	"INT": true, "FLOAT": true, "DOUBLE": true, "VARCHAR": true, "TEXT": true,
	"BOOLEAN": true, "DAY": true, "MONTH": true, "YEAR": true, "WEEK": true,
	"HOUR": true, "MINUTE": true, "SECOND": true, "ESCAPE": true, "FILTER": true,
	"OVER": true, "PARTITION": true, "BY": true, "ASC": true, "DESC": true,
}

// qualifySQL califica campos de una entidad, valida referencias y expande
// referencias a otras métricas de la misma entidad.
func (c *resolveCtx) qualifySQL(ent *model.Entity, text string, stack map[string]bool) (string, error) {
	var out strings.Builder
	i := 0
	n := len(text)
	for i < n {
		ch := text[i]
		// Literales de cadena
		if ch == '\'' {
			j := i + 1
			for j < n {
				if text[j] == '\'' {
					if j+1 < n && text[j+1] == '\'' {
						j += 2
						continue
					}
					j++
					break
				}
				j++
			}
			out.WriteString(text[i:j])
			i = j
			continue
		}
		// Identificadores ya entre comillas dobles
		if ch == '"' {
			j := i + 1
			for j < n {
				if text[j] == '"' {
					if j+1 < n && text[j+1] == '"' {
						j += 2
						continue
					}
					j++
					break
				}
				j++
			}
			out.WriteString(text[i:j])
			i = j
			continue
		}
		if isIdentStart(ch) {
			j := i
			for j < n && isIdentPart(text[j]) {
				j++
			}
			word := text[i:j]

			// Referencia calificada entidad.campo
			if j < n && text[j] == '.' {
				k := j
				parts := []string{word}
				for k < n && text[k] == '.' {
					m := k + 1
					if m >= n || !isIdentStart(text[m]) {
						break
					}
					e := m
					for e < n && isIdentPart(text[e]) {
						e++
					}
					parts = append(parts, text[m:e])
					k = e
				}
				if len(parts) >= 2 {
					if len(parts) != 2 {
						return "", fmt.Errorf("referencia calificada inválida %q", strings.Join(parts, "."))
					}
					refEnt, ok := c.r.cat.Entity(parts[0])
					if !ok {
						return "", fmt.Errorf("referencia a entidad inexistente %q", parts[0])
					}
					if _, ok := refEnt.Field(parts[1]); !ok {
						return "", fmt.Errorf("campo inexistente %q en la entidad %q", parts[1], parts[0])
					}
					if err := c.ensureJoined(parts[0]); err != nil {
						return "", err
					}
					out.WriteString(c.d.QuoteIdent(parts[0]))
					out.WriteString(".")
					out.WriteString(c.d.QuoteIdent(parts[1]))
					c.entUsed[parts[0]] = true
					i = k
					continue
				}
			}

			// Llamada a función: palabra seguida de '('
			k := j
			for k < n && (text[k] == ' ' || text[k] == '\t' || text[k] == '\n' || text[k] == '\r') {
				k++
			}
			if k < n && text[k] == '(' {
				out.WriteString(word)
				i = j
				continue
			}
			if sqlKeywords[strings.ToUpper(word)] {
				out.WriteString(word)
				i = j
				continue
			}
			if _, ok := ent.Metric(word); ok {
				sub, err := c.expandMetric(ent, word, stack)
				if err != nil {
					return "", err
				}
				out.WriteString("(")
				out.WriteString(sub)
				out.WriteString(")")
				i = j
				continue
			}
			if _, ok := ent.Field(word); ok {
				out.WriteString(c.d.QuoteIdent(ent.Nombre))
				out.WriteString(".")
				out.WriteString(c.d.QuoteIdent(word))
				c.entUsed[ent.Nombre] = true
				i = j
				continue
			}
			return "", fmt.Errorf("referencia desconocida %q: no es campo ni métrica de %q", word, ent.Nombre)
		}
		out.WriteByte(ch)
		i++
	}
	return out.String(), nil
}

// ---------------------------------------------------------------------------
// Filtros
// ---------------------------------------------------------------------------

func (c *resolveCtx) addArg(v any) string {
	c.args = append(c.args, v)
	return c.d.Placeholder(len(c.args))
}

func (c *resolveCtx) buildFilter(f query.Filter) (string, error) {
	fieldName := strings.TrimSpace(f.Field)
	if fieldName == "" {
		return "", errs.New(errs.CodeInvalidFilter, "filtro sin campo")
	}
	expr, err := c.resolveExpr(fieldName, true, errs.CodeFieldNotFound)
	if err != nil {
		if e, ok := errs.As(err); ok {
			return "", errs.Newf(errs.CodeInvalidFilter, "filtro sobre %q: %s", fieldName, e.Message).WithDetails(e.Details)
		}
		return "", errs.Newf(errs.CodeInvalidFilter, "filtro sobre %q: %v", fieldName, err)
	}
	op := strings.ToLower(strings.TrimSpace(f.Op))
	sqlExpr := expr.SQL

	switch op {
	case "=", "==":
		v, err := coerceValue(f.Value, expr.FieldType)
		if err != nil {
			return "", filterValueErr(fieldName, op, err)
		}
		return sqlExpr + " = " + c.addArg(v), nil
	case "!=", "<>":
		v, err := coerceValue(f.Value, expr.FieldType)
		if err != nil {
			return "", filterValueErr(fieldName, op, err)
		}
		return sqlExpr + " <> " + c.addArg(v), nil
	case ">", ">=", "<", "<=":
		v, err := coerceValue(f.Value, expr.FieldType)
		if err != nil {
			return "", filterValueErr(fieldName, op, err)
		}
		return sqlExpr + " " + op + " " + c.addArg(v), nil
	case "contains", "not_contains", "starts_with", "ends_with":
		if f.Value == nil {
			return "", errs.Newf(errs.CodeInvalidFilter, "el filtro %q sobre %q necesita un valor", op, fieldName)
		}
		text := fmt.Sprint(f.Value)
		pattern := text
		switch op {
		case "contains", "not_contains":
			pattern = "%" + text + "%"
		case "starts_with":
			pattern = text + "%"
		case "ends_with":
			pattern = "%" + text
		}
		like := "LOWER(" + c.d.Cast(sqlExpr, "string") + ") LIKE LOWER(" + c.addArg(pattern) + ")"
		if op == "not_contains" {
			return "NOT (" + like + ")", nil
		}
		return like, nil
	case "like", "not_like":
		if f.Value == nil {
			return "", errs.Newf(errs.CodeInvalidFilter, "el filtro %q sobre %q necesita un valor", op, fieldName)
		}
		like := c.d.Cast(sqlExpr, "string") + " LIKE " + c.addArg(fmt.Sprint(f.Value))
		if op == "not_like" {
			return "NOT (" + like + ")", nil
		}
		return like, nil
	case "is_null":
		return sqlExpr + " IS NULL", nil
	case "is_not_null":
		return sqlExpr + " IS NOT NULL", nil
	case "in", "not_in":
		values, ok := toSlice(f.Value)
		if !ok || len(values) == 0 {
			return "", errs.Newf(errs.CodeInvalidFilter, "el filtro %q sobre %q espera una lista no vacía", op, fieldName)
		}
		phs := make([]string, 0, len(values))
		for _, raw := range values {
			v, err := coerceValue(raw, expr.FieldType)
			if err != nil {
				return "", filterValueErr(fieldName, op, err)
			}
			phs = append(phs, c.addArg(v))
		}
		not := ""
		if op == "not_in" {
			not = "NOT "
		}
		return sqlExpr + " " + not + "IN (" + strings.Join(phs, ", ") + ")", nil
	case "between":
		values, ok := toSlice(f.Value)
		if !ok || len(values) != 2 {
			return "", errs.Newf(errs.CodeInvalidFilter, "el filtro \"between\" sobre %q espera una lista de dos valores", fieldName)
		}
		lo, err := coerceValue(values[0], expr.FieldType)
		if err != nil {
			return "", filterValueErr(fieldName, op, err)
		}
		hi, err := coerceValue(values[1], expr.FieldType)
		if err != nil {
			return "", filterValueErr(fieldName, op, err)
		}
		return sqlExpr + " BETWEEN " + c.addArg(lo) + " AND " + c.addArg(hi), nil
	default:
		return "", errs.Newf(errs.CodeInvalidFilter,
			"operador de filtro no soportado %q (usa =, !=, >, >=, <, <=, contains, in, between, is_null, ...)", f.Op)
	}
}

func filterValueErr(field, op string, cause error) error {
	return errs.Newf(errs.CodeInvalidFilter, "valor inválido para el filtro %q sobre %q: %v", op, field, cause)
}

func coerceValue(v any, fieldType string) (any, error) {
	if v == nil {
		return nil, fmt.Errorf("valor nulo no permitido (usa is_null)")
	}
	switch strings.ToLower(fieldType) {
	case model.TypeInt:
		switch x := v.(type) {
		case float64:
			if x != float64(int64(x)) {
				return nil, fmt.Errorf("se esperaba un entero, llegó %v", x)
			}
			return int64(x), nil
		case int:
			return int64(x), nil
		case int64:
			return x, nil
		case string:
			n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("se esperaba un entero, llegó %q", x)
			}
			return n, nil
		default:
			return nil, fmt.Errorf("se esperaba un entero, llegó %T", v)
		}
	case model.TypeFloat:
		switch x := v.(type) {
		case float64:
			return x, nil
		case float32:
			return float64(x), nil
		case int:
			return float64(x), nil
		case int64:
			return float64(x), nil
		case string:
			f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
			if err != nil {
				return nil, fmt.Errorf("se esperaba un número, llegó %q", x)
			}
			return f, nil
		default:
			return nil, fmt.Errorf("se esperaba un número, llegó %T", v)
		}
	case model.TypeBool:
		switch x := v.(type) {
		case bool:
			return x, nil
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(x))
			if err != nil {
				return nil, fmt.Errorf("se esperaba un booleano, llegó %q", x)
			}
			return b, nil
		case float64:
			return x != 0, nil
		default:
			return nil, fmt.Errorf("se esperaba un booleano, llegó %T", v)
		}
	case model.TypeDate:
		switch x := v.(type) {
		case string:
			return x, nil
		default:
			return fmt.Sprint(x), nil
		}
	default: // string
		switch x := v.(type) {
		case string:
			return x, nil
		default:
			return fmt.Sprint(x), nil
		}
	}
}

func toSlice(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case []string:
		out := make([]any, len(x))
		for i, s := range x {
			out[i] = s
		}
		return out, true
	case nil:
		return nil, false
	default:
		return nil, false
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func tableExpr(ref catalog.TableRef, conn model.Connection, d dialect.Dialect) string {
	kind := strings.ToLower(conn.Tipo)
	parts := []string{}
	if d.Name() != "sqlite" && kind != "sqlite" {
		if ref.Schema != "" {
			parts = append(parts, ref.Schema)
		}
	} else {
		// SQLite no maneja esquemas: solo la tabla.
	}
	parts = append(parts, ref.Table)
	quoted := make([]string, 0, len(parts))
	for _, p := range parts {
		quoted = append(quoted, d.QuoteIdent(p))
	}
	return strings.Join(quoted, ".")
}

var countStarRe = regexp.MustCompile(`(?i)^\s*\(*\s*COUNT\s*\(\s*(\*|1)\s*\)\s*\)*\s*$`)

func rewriteCountStar(expr, pkExpr string) string {
	if countStarRe.MatchString(expr) {
		return "COUNT(DISTINCT " + pkExpr + ")"
	}
	return expr
}

func isIdentStart(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func isPlainIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if i == 0 {
			if !isIdentStart(s[i]) {
				return false
			}
		} else if !isIdentPart(s[i]) {
			return false
		}
	}
	return true
}
