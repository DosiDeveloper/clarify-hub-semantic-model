// Package tmdl parsea el subconjunto de TMDL (Tabular Model Definition
// Language) que usa el motor semántico: conexiones, tablas, columnas,
// medidas, segmentos y relaciones.
//
// El formato es el de TMDL: archivos .tmdl con declaraciones indentadas,
// propiedades `clave: valor`, bloques `///` para documentación y expresiones
// multilínea delimitadas con triple acento grave (```).
package tmdl

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/dosideveloper/semantic-engine/internal/model"
)

// File es un documento TMDL en memoria.
type File struct {
	Name    string
	Content string
}

// TableDecl es una tabla TMDL ya convertida a entidad del modelo.
type TableDecl struct {
	Entity model.Entity
	File   string
	Line   int
}

// Relationship es una relación declarada en un bloque `relationship`.
type Relationship struct {
	Name      string
	FromTable string
	FromCol   string
	ToTable   string
	ToCol     string
	Kind      string // model.RelManyToOne, model.RelOneToMany, ...
	File      string
	Line      int
}

// On devuelve la condición de igualdad equivalente para el modelo.
func (r Relationship) On() string {
	return fmt.Sprintf("%s.%s = %s.%s", r.FromTable, r.FromCol, r.ToTable, r.ToCol)
}

// Document es el resultado de parsear varios archivos TMDL.
type Document struct {
	ModelName     string
	Connections   map[string]model.Connection
	Tables        []TableDecl
	Relationships []Relationship
}

// ParseFiles parsea todos los archivos y devuelve el documento agregado y la
// lista de errores de sintaxis/estructura (con archivo y línea).
func ParseFiles(files []File) (*Document, []string) {
	doc := &Document{Connections: map[string]model.Connection{}}
	var issues []string
	for _, f := range files {
		p := &parser{file: f, lines: splitLines(f.Content)}
		p.parseFile(doc)
		issues = append(issues, p.issues...)
	}
	return doc, issues
}

// ParseConnections parsea un archivo de conexiones y devuelve su mapa.
func ParseConnections(file File) (map[string]model.Connection, []string) {
	doc, issues := ParseFiles([]File{file})
	return doc.Connections, issues
}

func splitLines(content string) []string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	return strings.Split(content, "\n")
}

type node struct {
	line     int
	indent   int
	text     string
	code     string
	hasCode  bool
	doc      string
	children []*node
}

type parser struct {
	file   File
	lines  []string
	idx    int
	issues []string
}

func (p *parser) addIssue(line int, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	p.issues = append(p.issues, fmt.Sprintf("%s:%d: TMDL inválido: %s", p.file.Name, line, msg))
}

func (p *parser) parseFile(doc *Document) {
	roots := p.parseNodes()
	for _, n := range roots {
		p.parseTop(doc, n)
	}
}

func (p *parser) parseNodes() []*node {
	var roots []*node
	var stack []*node
	var pendingDoc []string
	for p.idx < len(p.lines) {
		raw := p.lines[p.idx]
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			p.idx++
			continue
		}
		if strings.HasPrefix(trimmed, "///") {
			pendingDoc = append(pendingDoc, strings.TrimSpace(strings.TrimPrefix(trimmed, "///")))
			p.idx++
			continue
		}
		if strings.HasPrefix(trimmed, "//") {
			p.idx++
			continue
		}

		n := &node{line: p.idx + 1, indent: countIndent(raw), text: trimmed}
		if len(pendingDoc) > 0 {
			n.doc = strings.Join(pendingDoc, "\n")
			pendingDoc = nil
		}
		p.idx++
		if strings.Contains(n.text, "```") {
			p.captureFence(n)
		}

		for len(stack) > 0 && stack[len(stack)-1].indent >= n.indent {
			stack = stack[:len(stack)-1]
		}
		if len(stack) == 0 {
			roots = append(roots, n)
		} else {
			parent := stack[len(stack)-1]
			parent.children = append(parent.children, n)
		}
		stack = append(stack, n)
	}
	return roots
}

// captureFence extrae el contenido de una expresión o valor delimitado por
// triple acento grave, ya sea en la misma línea o en las líneas siguientes.
func (p *parser) captureFence(n *node) {
	first := strings.Index(n.text, "```")
	after := n.text[first+3:]
	if closeIdx := strings.Index(after, "```"); closeIdx >= 0 {
		n.code = after[:closeIdx]
		n.hasCode = true
		return
	}
	var block []string
	closed := false
	for p.idx < len(p.lines) {
		line := p.lines[p.idx]
		if closeIdx := strings.Index(line, "```"); closeIdx >= 0 {
			if prefix := strings.TrimSpace(line[:closeIdx]); prefix != "" {
				block = append(block, prefix)
			}
			p.idx++
			closed = true
			break
		}
		block = append(block, line)
		p.idx++
	}
	if !closed {
		p.addIssue(n.line, "bloque de triple acento grave sin cerrar")
	}
	n.code = dedentLines(block)
	n.hasCode = true
}

func countIndent(s string) int {
	width := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ':
			width++
		case '\t':
			width += 4
		default:
			return width
		}
	}
	return width
}

func stripIndent(s string, width int) string {
	removed := 0
	i := 0
	for i < len(s) && removed < width {
		switch s[i] {
		case ' ':
			removed++
		case '\t':
			removed += 4
		default:
			return s[i:]
		}
		i++
	}
	return s[i:]
}

func dedentLines(lines []string) string {
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return ""
	}
	minIndent := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := countIndent(line)
		if minIndent < 0 || indent < minIndent {
			minIndent = indent
		}
	}
	if minIndent < 0 {
		minIndent = 0
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			out[i] = ""
			continue
		}
		out[i] = stripIndent(line, minIndent)
	}
	return strings.Join(out, "\n")
}

func (p *parser) parseTop(doc *Document, n *node) {
	word, rest := firstWord(n.text)
	switch strings.ToLower(word) {
	case "model":
		name, _ := parseIdentPrefix(rest)
		if doc.ModelName == "" {
			doc.ModelName = name
		}
		p.parseModelBlock(doc, n)
	case "table":
		p.parseTable(doc, n, rest)
	case "relationship":
		p.parseRelationship(doc, n, rest)
	case "connection":
		p.parseConnection(doc, n, rest)
	case "database", "ref", "annotation", "cultureinfo", "querygroup", "expression", "perspective", "role":
		// Metadatos TMDL que este subconjunto no necesita.
	default:
		p.addIssue(n.line, "declaración no reconocida %q", n.text)
	}
}

func (p *parser) parseModelBlock(doc *Document, n *node) {
	for _, c := range n.children {
		word, rest := firstWord(c.text)
		if strings.EqualFold(word, "connection") {
			p.parseConnection(doc, c, rest)
		}
	}
}

func (p *parser) parseTable(doc *Document, n *node, rest string) {
	name, _ := parseIdentPrefix(rest)
	if name == "" {
		p.addIssue(n.line, "table sin nombre")
		return
	}
	ent := model.Entity{Nombre: name}
	for _, c := range n.children {
		word, r := firstWord(c.text)
		switch strings.ToLower(word) {
		case "column":
			if field, ok := p.parseColumn(c, r); ok {
				ent.Campos = append(ent.Campos, field)
			}
		case "measure":
			if metric, ok := p.parseMeasure(c, r); ok {
				ent.Metricas = append(ent.Metricas, metric)
			}
		case "segment":
			if seg, ok := p.parseSegment(c, r); ok {
				ent.Segmentos = append(ent.Segmentos, seg)
			}
		case "partition", "annotation", "hierarchy", "calculationgroup", "calculationitem",
			"variation", "extendedcolumn", "columnpermission", "tablepermission",
			"detailrowsdefinition", "refreshpolicy":
			// Bloques TMDL no representados en el modelo semántico.
		default:
			if key, val, ok := splitKeyValue(c.text); ok {
				p.applyTableProperty(&ent, c, key, val)
			} else {
				p.addIssue(c.line, "declaración no reconocida en table %q: %q", name, c.text)
			}
		}
	}
	if ent.Descripcion == "" && n.doc != "" {
		ent.Descripcion = n.doc
	}
	doc.Tables = append(doc.Tables, TableDecl{Entity: ent, File: p.file.Name, Line: n.line})
}

func (p *parser) applyTableProperty(ent *model.Entity, n *node, key, val string) {
	switch normalizeKey(key) {
	case "label", "etiqueta":
		ent.Etiqueta = propertyValue(n, val)
	case "description", "descripcion":
		ent.Descripcion = propertyValue(n, val)
	case "source", "fuente":
		ent.Fuente = propertyValue(n, val)
	}
}

func (p *parser) parseColumn(n *node, rest string) (model.Field, bool) {
	name, _ := parseIdentPrefix(rest)
	if name == "" {
		p.addIssue(n.line, "column sin nombre")
		return model.Field{}, false
	}
	field := model.Field{Nombre: name}
	for _, c := range n.children {
		key, val, ok := splitKeyValue(c.text)
		if !ok {
			continue
		}
		switch normalizeKey(key) {
		case "datatype", "type", "tipo":
			field.Tipo = canonicalType(propertyValue(c, val))
		case "label", "etiqueta":
			field.Etiqueta = propertyValue(c, val)
		case "description", "descripcion":
			field.Descripcion = propertyValue(c, val)
		}
	}
	if field.Descripcion == "" && n.doc != "" {
		field.Descripcion = n.doc
	}
	return field, true
}

func (p *parser) parseMeasure(n *node, rest string) (model.Metric, bool) {
	name, after := parseIdentPrefix(rest)
	if name == "" {
		p.addIssue(n.line, "measure sin nombre")
		return model.Metric{}, false
	}
	if !strings.HasPrefix(after, "=") {
		p.addIssue(n.line, "measure %q: falta '=' con la expresión", name)
		return model.Metric{}, false
	}
	expr := strings.TrimSpace(strings.TrimPrefix(after, "="))
	if n.hasCode {
		expr = strings.TrimSpace(n.code)
	}
	if expr == "" {
		p.addIssue(n.line, "measure %q: fórmula vacía", name)
		return model.Metric{}, false
	}

	metric := model.Metric{Nombre: name}
	language := "sql"
	for _, c := range n.children {
		key, val, ok := splitKeyValue(c.text)
		if !ok {
			continue
		}
		switch normalizeKey(key) {
		case "language", "lenguaje":
			language = strings.ToLower(strings.TrimSpace(propertyValue(c, val)))
		case "label", "etiqueta":
			metric.Etiqueta = propertyValue(c, val)
		case "description", "descripcion":
			metric.Descripcion = propertyValue(c, val)
		case "formatstring", "format", "formato":
			metric.Formato = propertyValue(c, val)
		case "dependson", "dependencies", "dependencias", "dependency", "dependencia":
			for _, dep := range parseList(propertyValue(c, val)) {
				if !containsString(metric.Dependencias, dep) {
					metric.Dependencias = append(metric.Dependencias, dep)
				}
			}
		}
	}
	switch language {
	case "", "sql":
		metric.Formula = expr
	case "metrx":
		metric.Metrx = expr
	default:
		p.addIssue(n.line, "measure %q: lenguaje %q inválido (sql|metrx)", name, language)
		return model.Metric{}, false
	}
	if metric.Descripcion == "" && n.doc != "" {
		metric.Descripcion = n.doc
	}
	return metric, true
}

func (p *parser) parseSegment(n *node, rest string) (model.Segment, bool) {
	name, after := parseIdentPrefix(rest)
	if name == "" {
		p.addIssue(n.line, "segment sin nombre")
		return model.Segment{}, false
	}
	seg := model.Segment{Nombre: name}
	if n.hasCode {
		seg.Condicion = strings.TrimSpace(n.code)
	} else if strings.HasPrefix(after, "=") {
		seg.Condicion = strings.TrimSpace(strings.TrimPrefix(after, "="))
	}
	for _, c := range n.children {
		key, val, ok := splitKeyValue(c.text)
		if !ok {
			continue
		}
		switch normalizeKey(key) {
		case "condition", "condicion", "expression", "expresion":
			seg.Condicion = propertyValue(c, val)
		case "label", "etiqueta":
			seg.Etiqueta = propertyValue(c, val)
		case "description", "descripcion":
			seg.Descripcion = propertyValue(c, val)
		}
	}
	seg.Condicion = strings.TrimSpace(seg.Condicion)
	if seg.Descripcion == "" && n.doc != "" {
		seg.Descripcion = n.doc
	}
	return seg, true
}

func (p *parser) parseRelationship(doc *Document, n *node, rest string) {
	name, _ := parseIdentPrefix(rest)
	rel := Relationship{Name: name, File: p.file.Name, Line: n.line}
	var fromRaw, toRaw, fromCard, toCard string
	for _, c := range n.children {
		key, val, ok := splitKeyValue(c.text)
		if !ok {
			continue
		}
		value := strings.TrimSpace(propertyValue(c, val))
		switch normalizeKey(key) {
		case "fromcolumn":
			fromRaw = value
		case "tocolumn":
			toRaw = value
		case "fromcardinality":
			fromCard = strings.ToLower(value)
		case "tocardinality":
			toCard = strings.ToLower(value)
		}
	}
	if fromRaw == "" {
		p.addIssue(n.line, "relationship %q: falta fromColumn", name)
		return
	}
	if toRaw == "" {
		p.addIssue(n.line, "relationship %q: falta toColumn", name)
		return
	}
	fromTable, fromCol, ok := splitTableColumn(fromRaw)
	if !ok {
		p.addIssue(n.line, "relationship %q: fromColumn inválido %q (usa tabla.columna)", name, fromRaw)
		return
	}
	toTable, toCol, ok := splitTableColumn(toRaw)
	if !ok {
		p.addIssue(n.line, "relationship %q: toColumn inválido %q (usa tabla.columna)", name, toRaw)
		return
	}
	if fromCard == "" {
		fromCard = "many"
	}
	if toCard == "" {
		toCard = "one"
	}
	kind, ok := relationKind(fromCard, toCard)
	if !ok {
		p.addIssue(n.line, "relationship %q: cardinalidades inválidas %q/%q (one|many)", name, fromCard, toCard)
		return
	}
	rel.FromTable, rel.FromCol = fromTable, fromCol
	rel.ToTable, rel.ToCol = toTable, toCol
	rel.Kind = kind
	doc.Relationships = append(doc.Relationships, rel)
}

func (p *parser) parseConnection(doc *Document, n *node, rest string) {
	name, _ := parseIdentPrefix(rest)
	if name == "" {
		p.addIssue(n.line, "connection sin nombre")
		return
	}
	var conn model.Connection
	for _, c := range n.children {
		key, val, ok := splitKeyValue(c.text)
		if !ok {
			continue
		}
		value := propertyValue(c, val)
		switch normalizeKey(key) {
		case "type", "tipo", "kind":
			conn.Tipo = strings.ToLower(strings.TrimSpace(value))
		case "path":
			conn.Path = value
		case "host":
			conn.Host = value
		case "port":
			port, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				p.addIssue(c.line, "connection %q: puerto inválido %q", name, value)
			} else {
				conn.Port = port
			}
		case "dbname", "database", "db":
			conn.DBName = value
		case "user", "usuario":
			conn.User = value
		case "passwordenv":
			conn.PasswordEnv = value
		case "sslmode":
			conn.SSLMode = value
		case "csvdir":
			conn.CSVDir = value
		case "seed":
			seed, ok := parseBool(value)
			if !ok {
				p.addIssue(c.line, "connection %q: seed inválido %q (true|false)", name, value)
			} else {
				conn.Seed = seed
			}
		default:
			p.addIssue(c.line, "connection %q: propiedad no reconocida %q", name, key)
		}
	}
	doc.Connections[name] = conn
}

func firstWord(s string) (word, rest string) {
	s = strings.TrimSpace(s)
	i := 0
	for i < len(s) && !unicode.IsSpace(rune(s[i])) {
		i++
	}
	return s[:i], strings.TrimSpace(s[i:])
}

func parseIdentPrefix(s string) (name, rest string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	if s[0] == '\'' || s[0] == '"' {
		quote := s[0]
		var b strings.Builder
		i := 1
		for i < len(s) {
			if s[i] == quote {
				if i+1 < len(s) && s[i+1] == quote {
					b.WriteByte(quote)
					i += 2
					continue
				}
				return b.String(), strings.TrimSpace(s[i+1:])
			}
			b.WriteByte(s[i])
			i++
		}
		return b.String(), ""
	}
	i := 0
	for i < len(s) && !unicode.IsSpace(rune(s[i])) && s[i] != '=' {
		i++
	}
	return s[:i], strings.TrimSpace(s[i:])
}

func splitKeyValue(text string) (key, val string, ok bool) {
	idx := strings.IndexByte(text, ':')
	if idx <= 0 {
		return "", "", false
	}
	key = strings.TrimSpace(text[:idx])
	if key == "" || strings.ContainsAny(key, " \t") {
		return "", "", false
	}
	return key, strings.TrimSpace(text[idx+1:]), true
}

func normalizeKey(key string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	key = strings.ReplaceAll(key, "_", "")
	key = strings.ReplaceAll(key, "-", "")
	return key
}

func propertyValue(n *node, raw string) string {
	if n.hasCode {
		return n.code
	}
	return unquoteValue(raw)
}

func unquoteValue(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) < 2 {
		return s
	}
	quote := s[0]
	if (quote != '"' && quote != '\'') || s[len(s)-1] != quote {
		return s
	}
	inner := s[1 : len(s)-1]
	if quote == '\'' {
		return strings.ReplaceAll(inner, "''", "'")
	}
	var b strings.Builder
	for i := 0; i < len(inner); i++ {
		if inner[i] == '\\' && i+1 < len(inner) {
			next := inner[i+1]
			if next == '"' || next == '\\' {
				b.WriteByte(next)
				i++
				continue
			}
		}
		b.WriteByte(inner[i])
	}
	return b.String()
}

func parseList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		raw = strings.TrimSpace(raw[1 : len(raw)-1])
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if v := unquoteValue(strings.TrimSpace(part)); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func parseBool(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "si", "sí", "yes":
		return true, true
	case "false", "0", "no":
		return false, true
	default:
		return false, false
	}
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func canonicalType(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "string", "text":
		return model.TypeString
	case "int", "int64", "integer", "long":
		return model.TypeInt
	case "float", "double", "decimal", "real", "number":
		return model.TypeFloat
	case "date", "datetime":
		return model.TypeDate
	case "bool", "boolean":
		return model.TypeBool
	default:
		return strings.TrimSpace(raw)
	}
}

func splitTableColumn(raw string) (table, column string, ok bool) {
	s := strings.TrimSpace(raw)
	idx := strings.LastIndex(s, ".")
	if idx <= 0 || idx == len(s)-1 {
		return "", "", false
	}
	table = unquoteValue(strings.TrimSpace(s[:idx]))
	column = unquoteValue(strings.TrimSpace(s[idx+1:]))
	if table == "" || column == "" {
		return "", "", false
	}
	return table, column, true
}

func relationKind(from, to string) (string, bool) {
	normalize := func(raw string) string {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "one", "1":
			return "one"
		case "many", "*":
			return "many"
		default:
			return ""
		}
	}
	f, t := normalize(from), normalize(to)
	switch {
	case f == "many" && t == "one":
		return model.RelManyToOne, true
	case f == "one" && t == "many":
		return model.RelOneToMany, true
	case f == "one" && t == "one":
		return model.RelOneToOne, true
	case f == "many" && t == "many":
		return model.RelManyToMany, true
	default:
		return "", false
	}
}
