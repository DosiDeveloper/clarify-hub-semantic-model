package lsp

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/dosideveloper/semantic-engine/internal/catalog"
	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/metrx"
	"github.com/dosideveloper/semantic-engine/internal/model"
)

var (
	msgRefRe   = regexp.MustCompile(`"([^"]+)"|\[([^\]]+)\]`)
	msgWordRe  = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
	posRe      = regexp.MustCompile(`línea\s+(\d+),\s+columna\s+(\d+)`)
	orderByRe  = regexp.MustCompile(`(?i)\bORDER\s+BY\b`)
	evaluateRe = regexp.MustCompile(`(?i)\bEVALUATE\b`)
)

// validate devuelve los diagnósticos de un documento Metrx: sintaxis siempre y
// semántica (referencias, medidas, funciones, joins...) si hay modelo cargado.
func (s *Server) validate(ctx context.Context, text string) []Diagnostic {
	diags := make([]Diagnostic, 0, 1)
	if strings.TrimSpace(text) == "" {
		return diags
	}
	if _, err := metrx.ParseQuery(text); err != nil {
		return append(diags, diagnosticFromErr(text, err))
	}
	if s.eng == nil {
		return diags
	}
	if _, err := s.eng.PreviewMetrx(ctx, text); err != nil {
		diags = append(diags, diagnosticFromErr(text, err))
	}
	return diags
}

func diagnosticFromErr(text string, err error) Diagnostic {
	d := Diagnostic{Severity: severityError, Source: "metrx", Message: err.Error()}
	typed, ok := errs.As(err)
	if !ok {
		d.Range = firstTokenRange(text)
		return d
	}
	d.Code = typed.Code
	if typed.Message != "" {
		d.Message = typed.Message
	}
	if r, ok := locateError(text, typed); ok {
		d.Range = r
	} else {
		d.Range = firstTokenRange(text)
	}
	return d
}

// locateError intenta señalar el token culpable de un error tipado del motor.
// Los errores de sintaxis traen línea/columna; los semánticos se localizan
// buscando las referencias que aparecen en sus detalles o en el mensaje.
func locateError(text string, e *errs.Error) (Range, bool) {
	if e.Code == errs.CodeParseError {
		if off, ok := parseErrorOffset(text, e); ok {
			return rangeAtOffset(text, off), true
		}
	}
	details, _ := e.Details.(map[string]any)
	if details != nil {
		entity, _ := details["entity"].(string)
		field, _ := details["field"].(string)
		metric, _ := details["metric"].(string)
		if field != "" {
			if entity != "" {
				if r, ok := findColumnRefRange(text, entity, field); ok {
					return r, true
				}
			}
			if r, ok := findBracketRange(text, field); ok {
				return r, true
			}
		}
		if metric != "" {
			if r, ok := findBracketRange(text, metric); ok {
				return r, true
			}
		}
		if entity != "" {
			if r, ok := findEntityPrefix(text, entity); ok {
				return r, true
			}
		}
	}
	for _, name := range messageRefs(e.Message) {
		if r, ok := findEntityPrefix(text, name); ok {
			return r, true
		}
		if r, ok := findBracketRange(text, name); ok {
			return r, true
		}
		if r, ok := findWordRange(text, name); ok {
			return r, true
		}
	}
	for _, word := range msgWordRe.FindAllString(e.Message, -1) {
		if _, ok := findFunction(word); ok {
			if r, ok := findWordRange(text, word); ok {
				return r, true
			}
		}
	}
	return Range{}, false
}

func parseErrorOffset(text string, e *errs.Error) (int, bool) {
	if details, ok := e.Details.(map[string]any); ok {
		if off, ok := intFromAny(details["offset"]); ok {
			if off < 0 {
				off = 0
			}
			if off > len(text) {
				off = len(text)
			}
			return off, true
		}
		line, lok := intFromAny(details["line"])
		col, cok := intFromAny(details["column"])
		if lok && cok && line > 0 && col > 0 {
			return offsetAt(text, Position{Line: line - 1, Character: col - 1}), true
		}
	}
	if m := posRe.FindStringSubmatch(e.Message); len(m) == 3 {
		line, _ := strconv.Atoi(m[1])
		col, _ := strconv.Atoi(m[2])
		if line > 0 && col > 0 {
			return offsetAt(text, Position{Line: line - 1, Character: col - 1}), true
		}
	}
	return 0, false
}

func intFromAny(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case string:
		i, err := strconv.Atoi(n)
		return i, err == nil
	}
	return 0, false
}

func messageRefs(msg string) []string {
	var out []string
	for _, m := range msgRefRe.FindAllStringSubmatch(msg, -1) {
		name := m[1]
		if name == "" {
			name = m[2]
		}
		if strings.TrimSpace(name) != "" {
			out = append(out, name)
		}
	}
	return out
}

func compileFold(needle string) (*regexp.Regexp, bool) {
	if needle == "" {
		return nil, false
	}
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(needle))
	if err != nil {
		return nil, false
	}
	return re, true
}

// findWordRange busca needle como palabra completa sin distinguir mayúsculas.
func findWordRange(text, needle string) (Range, bool) {
	re, ok := compileFold(needle)
	if !ok {
		return Range{}, false
	}
	for _, loc := range re.FindAllStringIndex(text, -1) {
		start, end := loc[0], loc[1]
		if (start == 0 || !isWordByte(text[start-1])) && (end == len(text) || !isWordByte(text[end])) {
			return Range{Start: positionAt(text, start), End: positionAt(text, end)}, true
		}
	}
	return Range{}, false
}

// findEntityPrefix localiza una referencia del tipo `entidad[...]`.
func findEntityPrefix(text, entity string) (Range, bool) {
	for i := 0; i < len(text); i++ {
		if text[i] != '[' {
			continue
		}
		name, start, ok := identBefore(text, i)
		if !ok || !strings.EqualFold(name, entity) {
			continue
		}
		end := i
		for end > start && isSpaceByte(text[end-1]) {
			end--
		}
		return Range{Start: positionAt(text, start), End: positionAt(text, end)}, true
	}
	return Range{}, false
}

// findBracketRange localiza `[...]` cuyo contenido (recortado) coincide con name.
func findBracketRange(text, name string) (Range, bool) {
	for i := 0; i < len(text); i++ {
		if text[i] != '[' {
			continue
		}
		closeRel := strings.IndexByte(text[i+1:], ']')
		if closeRel < 0 {
			continue
		}
		start, end := trimBounds(text, i+1, i+1+closeRel)
		if start < end && strings.EqualFold(text[start:end], name) {
			return Range{Start: positionAt(text, start), End: positionAt(text, end)}, true
		}
	}
	return Range{}, false
}

func findColumnRefRange(text, entity, field string) (Range, bool) {
	for i := 0; i < len(text); i++ {
		if text[i] != '[' {
			continue
		}
		name, _, ok := identBefore(text, i)
		if !ok || !strings.EqualFold(name, entity) {
			continue
		}
		closeRel := strings.IndexByte(text[i+1:], ']')
		if closeRel < 0 {
			continue
		}
		start, end := trimBounds(text, i+1, i+1+closeRel)
		if start < end && strings.EqualFold(text[start:end], field) {
			return Range{Start: positionAt(text, start), End: positionAt(text, end)}, true
		}
	}
	return Range{}, false
}

func trimBounds(text string, start, end int) (int, int) {
	for start < end && isSpaceByte(text[start]) {
		start++
	}
	for end > start && isSpaceByte(text[end-1]) {
		end--
	}
	return start, end
}

// ---------------------------------------------------------------------------
// Catálogo y consultas locales
// ---------------------------------------------------------------------------

func (s *Server) catalog() *catalog.Catalog {
	if s.eng == nil {
		return nil
	}
	return s.eng.Catalog()
}

func lookupEntity(cat *catalog.Catalog, name string) (*model.Entity, bool) {
	if cat == nil {
		return nil, false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, false
	}
	if ent, ok := cat.Entity(name); ok {
		return ent, true
	}
	for _, ent := range cat.Entities() {
		if strings.EqualFold(ent.Nombre, name) {
			return ent, true
		}
	}
	return nil, false
}

func lookupField(ent *model.Entity, name string) (model.Field, bool) {
	name = strings.TrimSpace(name)
	if ent == nil || name == "" {
		return model.Field{}, false
	}
	for _, f := range ent.Campos {
		if strings.EqualFold(f.Nombre, name) {
			return f, true
		}
	}
	return model.Field{}, false
}

// parseLocalQuery intenta parsear el documento y, si está incompleto (lo
// habitual mientras se escribe), recupera el bloque DEFINE y/o EVALUATE para
// que el autocompletado y el hover conozcan medidas locales y alias.
func parseLocalQuery(text string) *metrx.Query {
	if q, err := metrx.ParseQuery(text); err == nil {
		return q
	}
	if loc := orderByRe.FindStringIndex(text); loc != nil && loc[0] > 0 {
		if q, err := metrx.ParseQuery(text[:loc[0]]); err == nil {
			return q
		}
	}
	if loc := evaluateRe.FindStringIndex(text); loc != nil && loc[0] > 0 {
		if q, err := metrx.ParseQuery(text[:loc[0]] + "\nEVALUATE _"); err == nil {
			return q
		}
	}
	return nil
}

// queryAliases extrae los alias de salida de SUMMARIZECOLUMNS/SUMMARIZE.
func queryAliases(q *metrx.Query) []string {
	if q == nil || q.Evaluate == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	metrx.Walk(q.Evaluate, func(e metrx.Expr) {
		call, ok := e.(*metrx.CallExpr)
		if !ok {
			return
		}
		name := strings.ToUpper(call.Name)
		if name != "SUMMARIZECOLUMNS" && name != "SUMMARIZE" {
			return
		}
		start := 0
		if name == "SUMMARIZE" {
			start = 1
		}
		for i := start; i+1 < len(call.Args); i++ {
			lit, ok := call.Args[i].(*metrx.StringLit)
			if !ok {
				continue
			}
			alias := strings.TrimSpace(lit.Value)
			if alias != "" && !seen[strings.ToLower(alias)] {
				seen[strings.ToLower(alias)] = true
				out = append(out, alias)
			}
			i++ // saltar la expresión asociada al alias
		}
	})
	return out
}

type measureCandidate struct {
	Name   string
	Detail string
	Doc    string
	Kind   int
}

func collectMeasureCandidates(cat *catalog.Catalog, q *metrx.Query) []measureCandidate {
	seen := map[string]bool{}
	out := make([]measureCandidate, 0, 8)
	add := func(c measureCandidate) {
		key := strings.ToLower(strings.TrimSpace(c.Name))
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, c)
	}
	if q != nil {
		for _, d := range q.Define {
			detail := "medida local (DEFINE MEASURE)"
			if d.Entity != "" {
				detail = "medida local de " + d.Entity
			}
			add(measureCandidate{Name: d.Name, Detail: detail, Doc: "Medida definida en la consulta con `DEFINE MEASURE`.", Kind: kindVariable})
		}
		for _, alias := range queryAliases(q) {
			add(measureCandidate{
				Name:   alias,
				Detail: "alias de salida",
				Doc:    "Alias de salida de `SUMMARIZE`/`SUMMARIZECOLUMNS`; puedes referenciarlo como `[" + alias + "]` en `ORDER BY`.",
				Kind:   kindVariable,
			})
		}
	}
	if cat != nil {
		for _, ent := range cat.Entities() {
			for _, m := range ent.Metricas {
				lang := "SQL"
				if m.IsMetrx() {
					lang = "Metrx"
				}
				add(measureCandidate{
					Name:   m.Nombre,
					Detail: fmt.Sprintf("medida %s · %s", lang, ent.Nombre),
					Doc:    metricMarkdown(ent.Nombre, m),
					Kind:   kindProperty,
				})
			}
		}
	}
	return out
}

func markdownPtr(md string) *MarkupContent {
	return &MarkupContent{Kind: "markdown", Value: md}
}

func entityMarkdown(ent *model.Entity) string {
	var b strings.Builder
	if ent.Etiqueta != "" {
		fmt.Fprintf(&b, "**%s** — %s · entidad\n\n", ent.Nombre, ent.Etiqueta)
	} else {
		fmt.Fprintf(&b, "**%s** · entidad\n\n", ent.Nombre)
	}
	if ent.Descripcion != "" {
		fmt.Fprintf(&b, "%s\n\n", ent.Descripcion)
	}
	if ent.Fuente != "" {
		fmt.Fprintf(&b, "fuente: `%s`\n\n", ent.Fuente)
	}
	if len(ent.Campos) > 0 {
		names := make([]string, 0, len(ent.Campos))
		for _, f := range ent.Campos {
			names = append(names, f.Nombre)
		}
		fmt.Fprintf(&b, "campos: %s\n\n", strings.Join(names, ", "))
	}
	if len(ent.Metricas) > 0 {
		names := make([]string, 0, len(ent.Metricas))
		for _, m := range ent.Metricas {
			names = append(names, m.Nombre)
		}
		fmt.Fprintf(&b, "métricas: %s\n", strings.Join(names, ", "))
	}
	return strings.TrimSpace(b.String())
}

func fieldMarkdown(ent *model.Entity, f model.Field) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s[%s]** · columna `%s`\n\n", ent.Nombre, f.Nombre, f.Tipo)
	if f.Etiqueta != "" {
		fmt.Fprintf(&b, "%s", f.Etiqueta)
		if f.Descripcion != "" {
			fmt.Fprintf(&b, " — %s", f.Descripcion)
		}
		b.WriteString("\n")
	} else if f.Descripcion != "" {
		fmt.Fprintf(&b, "%s\n", f.Descripcion)
	}
	return strings.TrimSpace(b.String())
}

func metricMarkdown(entity string, m model.Metric) string {
	var b strings.Builder
	lang := "SQL"
	fence := "sql"
	if m.IsMetrx() {
		lang = "Metrx"
		fence = "metrx"
	}
	if m.Etiqueta != "" {
		fmt.Fprintf(&b, "**%s** — %s · medida %s (`%s`)\n\n", m.Nombre, m.Etiqueta, lang, entity)
	} else {
		fmt.Fprintf(&b, "**%s** · medida %s (`%s`)\n\n", m.Nombre, lang, entity)
	}
	if m.Descripcion != "" {
		fmt.Fprintf(&b, "%s\n\n", m.Descripcion)
	}
	if expr := strings.TrimSpace(m.Expression()); expr != "" {
		fmt.Fprintf(&b, "```%s\n%s\n```\n", fence, expr)
	}
	return strings.TrimSpace(b.String())
}

func functionMarkdown(fn functionInfo) string {
	return fmt.Sprintf("**%s** · función\n\n%s", fn.Signature, fn.Doc)
}

func keywordMarkdown(kw keywordInfo) string {
	return fmt.Sprintf("**%s** · palabra clave\n\n%s", kw.Word, kw.Doc)
}

// ---------------------------------------------------------------------------
// Autocompletado
// ---------------------------------------------------------------------------

// completionItems devuelve las propuestas según el contexto léxico: campos de
// una entidad dentro de `entidad[`, medidas/alias dentro de `[`, o
// palabras clave, funciones, entidades y medidas en el resto.
func (s *Server) completionItems(text string, offset int) []CompletionItem {
	items := make([]CompletionItem, 0, 32)
	st := scanPrefix(text, offset)
	if st.inLineComment || st.inBlockComment || st.quote != 0 {
		return items
	}
	cat := s.catalog()
	q := parseLocalQuery(text)

	if st.bracket >= 0 {
		if name, start, ok := identBefore(text, st.bracket); ok {
			// Hay un identificador delante del '[': es una referencia
			// entidad[columna], salvo que sea una palabra clave que precede a
			// una medida (ORDER BY [, RETURN [...). Si la entidad no existe y
			// no es palabra clave no hay nada válido que sugerir.
			quoted := start < len(text) && text[start] == '\''
			if ent, found := lookupEntity(cat, name); found {
				for _, f := range ent.Campos {
					detail := "columna"
					if f.Tipo != "" {
						detail = "columna · " + f.Tipo
					}
					items = append(items, CompletionItem{
						Label:         f.Nombre,
						Kind:          kindField,
						Detail:        detail,
						Documentation: markdownPtr(fieldMarkdown(ent, f)),
						InsertText:    f.Nombre,
					})
				}
				return items
			}
			if quoted || !isClauseKeyword(name) {
				return items
			}
		}
		for _, m := range collectMeasureCandidates(cat, q) {
			items = append(items, CompletionItem{
				Label:         m.Name,
				Kind:          m.Kind,
				Detail:        m.Detail,
				Documentation: markdownPtr(m.Doc),
				InsertText:    m.Name,
			})
		}
		return items
	}

	if cat != nil {
		for _, ent := range cat.Entities() {
			detail := fmt.Sprintf("entidad · %d campos · %d métricas", len(ent.Campos), len(ent.Metricas))
			items = append(items, CompletionItem{
				Label:         ent.Nombre,
				Kind:          kindClass,
				Detail:        detail,
				Documentation: markdownPtr(entityMarkdown(ent)),
				InsertText:    ent.Nombre,
				SortText:      "0" + strings.ToLower(ent.Nombre),
			})
		}
	}
	for _, m := range collectMeasureCandidates(cat, q) {
		items = append(items, CompletionItem{
			Label:         m.Name,
			Kind:          m.Kind,
			Detail:        m.Detail,
			Documentation: markdownPtr(m.Doc),
			InsertText:    "[" + m.Name + "]",
			SortText:      "1" + strings.ToLower(m.Name),
		})
	}
	for _, fn := range functionCatalog {
		items = append(items, CompletionItem{
			Label:         fn.Name,
			Kind:          kindFunction,
			Detail:        fn.Signature,
			Documentation: markdownPtr(functionMarkdown(fn)),
			InsertText:    fn.Name,
			SortText:      "2" + strings.ToLower(fn.Name),
		})
	}
	for _, kw := range keywordCatalog {
		items = append(items, CompletionItem{
			Label:         kw.Word,
			Kind:          kindKeyword,
			Detail:        "palabra clave",
			Documentation: markdownPtr(keywordMarkdown(kw)),
			InsertText:    kw.Word,
			SortText:      "3" + strings.ToLower(kw.Word),
		})
	}
	return items
}

// ---------------------------------------------------------------------------
// Hover
// ---------------------------------------------------------------------------

func (s *Server) hover(text string, offset int) *Hover {
	st := scanPrefix(text, offset)
	if st.inLineComment || st.inBlockComment || st.quote != 0 {
		return nil
	}
	cat := s.catalog()
	q := parseLocalQuery(text)

	if st.bracket >= 0 {
		open := st.bracket
		closeRel := strings.IndexByte(text[open+1:], ']')
		if closeRel < 0 {
			return nil
		}
		start, end := trimBounds(text, open+1, open+1+closeRel)
		if start >= end {
			return nil
		}
		name := text[start:end]
		r := &Range{Start: positionAt(text, start), End: positionAt(text, end)}
		if entityName, _, ok := identBefore(text, open); ok {
			if ent, ok := lookupEntity(cat, entityName); ok {
				if f, ok := lookupField(ent, name); ok {
					return &Hover{Contents: MarkupContent{Kind: "markdown", Value: fieldMarkdown(ent, f)}, Range: r}
				}
				return nil
			}
		}
		if md, ok := measureHover(cat, q, name); ok {
			return &Hover{Contents: MarkupContent{Kind: "markdown", Value: md}, Range: r}
		}
		return nil
	}

	start, end, word, ok := wordAt(text, offset)
	if !ok {
		return nil
	}
	r := &Range{Start: positionAt(text, start), End: positionAt(text, end)}
	followedByParen := false
	for i := end; i < len(text); i++ {
		if isSpaceByte(text[i]) {
			continue
		}
		followedByParen = text[i] == '('
		break
	}
	if fn, ok := findFunction(word); ok && followedByParen {
		return &Hover{Contents: MarkupContent{Kind: "markdown", Value: functionMarkdown(fn)}, Range: r}
	}
	if kw, ok := findKeyword(word); ok {
		return &Hover{Contents: MarkupContent{Kind: "markdown", Value: keywordMarkdown(kw)}, Range: r}
	}
	if ent, ok := lookupEntity(cat, word); ok {
		return &Hover{Contents: MarkupContent{Kind: "markdown", Value: entityMarkdown(ent)}, Range: r}
	}
	if fn, ok := findFunction(word); ok {
		return &Hover{Contents: MarkupContent{Kind: "markdown", Value: functionMarkdown(fn)}, Range: r}
	}
	if md, ok := measureHover(cat, q, word); ok {
		return &Hover{Contents: MarkupContent{Kind: "markdown", Value: md}, Range: r}
	}
	return nil
}

func measureHover(cat *catalog.Catalog, q *metrx.Query, name string) (string, bool) {
	if q != nil {
		for _, d := range q.Define {
			if strings.EqualFold(strings.TrimSpace(d.Name), strings.TrimSpace(name)) {
				md := fmt.Sprintf("**%s** · medida local (DEFINE MEASURE)\n\nMedida definida en esta consulta.", d.Name)
				if d.Entity != "" {
					md = fmt.Sprintf("**%s[%s]** · medida local (DEFINE MEASURE)\n\nMedida local de la entidad `%s`.", d.Entity, d.Name, d.Entity)
				}
				return md, true
			}
		}
		for _, alias := range queryAliases(q) {
			if strings.EqualFold(alias, strings.TrimSpace(name)) {
				return fmt.Sprintf("**%s** · alias de salida\n\nAlias de `SUMMARIZE`/`SUMMARIZECOLUMNS`; referéncialo como `[%s]` en `ORDER BY`.", alias, alias), true
			}
		}
	}
	if cat != nil {
		for _, ent := range cat.Entities() {
			for _, m := range ent.Metricas {
				if strings.EqualFold(m.Nombre, strings.TrimSpace(name)) {
					return metricMarkdown(ent.Nombre, m), true
				}
			}
		}
	}
	return "", false
}
