package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/dosideveloper/semantic-engine/internal/catalog"
	"github.com/dosideveloper/semantic-engine/internal/model"
	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

const replHelp = `Comandos:
  :load <modelo> [conexiones]  Carga TMDL (archivo o directorio) y sus fuentes/conexiones
  :reload                      Recarga el modelo actual desde disco
  :tmdl <archivo>              Aplica un documento TMDL en caliente (conserva conexiones)
  :catalog [texto]             Muestra o busca en el catálogo
  :conns                       Lista conexiones y estado de las fuentes
  :test <conexión>             Prueba una conexión (abre la BD y siembra CSV si aplica)
  :gen <entidad> [dims] [| métricas]
                               Genera y ejecuta una consulta Metrx
  :sql [metrx]                 Compila a SQL sin ejecutar (última consulta si se omite)
  :run [metrx]                 Ejecuta una consulta Metrx (última consulta si se omite)
  :status                      Modelo y conexiones cargados
  :help                        Esta ayuda
  :quit                        Salir

Consulta Metrx directa (texto que no empieza por ':' ni '.'):
  EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total]) ORDER BY [Gasto] DESC
  Multilínea: termina la línea con \ o deja paréntesis/llaves sin cerrar.

Ejemplos:
  :load examples/recipes/models
  :gen compra | gasto_total, ticket_metrx
  :gen compra producto[nombre], producto[categoria] | gasto_total
`

func newReplCmd(opts *globalOpts) *cobra.Command {
	return &cobra.Command{
		Use:   "repl",
		Short: "REPL interactivo para generar/ejecutar consultas Metrx y cargar TMDL con sus fuentes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			r := newRepl(opts.models, opts.connections, os.Stdin, os.Stdout, os.Stderr, stdinIsTerminal())
			return r.Run(ctx)
		},
	}
}

func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

type repl struct {
	models      string
	connections string
	eng         *engine.Engine
	lastQuery   string

	reader *bufio.Reader
	out    io.Writer
	errOut io.Writer
	prompt bool
}

func newRepl(modelsPath, connectionsPath string, in io.Reader, out, errOut io.Writer, prompt bool) *repl {
	return &repl{
		models:      modelsPath,
		connections: connectionsPath,
		reader:      bufio.NewReader(in),
		out:         out,
		errOut:      errOut,
		prompt:      prompt,
	}
}

// Run inicia el REPL, carga el modelo inicial (si es posible) y procesa la
// entrada hasta EOF o :quit.
func (r *repl) Run(ctx context.Context) error {
	if r.prompt {
		fmt.Fprintln(r.out, "Semantic Engine REPL — Metrx + TMDL")
		fmt.Fprintln(r.out, "Escribe una consulta Metrx (EVALUATE ...) o :help para ver comandos.")
		fmt.Fprintln(r.out)
	}
	r.start(ctx)
	defer r.close()

	var buf strings.Builder
	for {
		if r.prompt {
			if buf.Len() > 0 {
				fmt.Fprint(r.out, "...> ")
			} else {
				fmt.Fprint(r.out, "semantic> ")
			}
		}
		line, readErr := r.reader.ReadString('\n')
		if len(line) == 0 && readErr != nil {
			break
		}
		text := strings.TrimRight(line, "\r\n")

		if buf.Len() == 0 {
			trimmed := strings.TrimSpace(text)
			if trimmed == "" {
				if readErr != nil {
					break
				}
				continue
			}
			if strings.HasPrefix(trimmed, ":") || strings.HasPrefix(trimmed, ".") {
				if r.handleCommand(ctx, trimmed[1:]) {
					return nil
				}
				if readErr != nil {
					break
				}
				continue
			}
		}

		trimmedRight := strings.TrimRight(text, " \t")
		cont := strings.HasSuffix(trimmedRight, "\\")
		if cont {
			text = strings.TrimSuffix(trimmedRight, "\\")
		}
		buf.WriteString(text)
		buf.WriteByte('\n')

		if cont || metrxIncomplete(buf.String()) {
			if readErr == nil {
				continue
			}
		}
		stmt := strings.TrimSpace(buf.String())
		buf.Reset()
		if stmt != "" {
			r.lastQuery = cleanMetrxText(stmt)
			r.executeQuery(ctx, stmt, false)
		}
		if readErr != nil {
			break
		}
	}
	if rest := strings.TrimSpace(buf.String()); rest != "" {
		r.lastQuery = cleanMetrxText(rest)
		r.executeQuery(ctx, rest, false)
	}
	return nil
}

func (r *repl) close() {
	if r.eng != nil {
		_ = r.eng.Close()
		r.eng = nil
	}
}

func (r *repl) start(ctx context.Context) {
	if strings.TrimSpace(r.models) == "" {
		return
	}
	eng, err := engine.New(engine.Config{ModelsPath: r.models, ConnectionsPath: r.connections})
	if err != nil {
		fmt.Fprintf(r.errOut, "aviso: no se pudo cargar el modelo inicial: %s\n", formatErr(err))
		fmt.Fprintln(r.errOut, "usa :load <ruta> para cargar un modelo TMDL")
		return
	}
	r.eng = eng
	r.printLoaded(ctx, "Modelo cargado")
}

func (r *repl) printLoaded(ctx context.Context, prefix string) {
	if r.eng == nil {
		return
	}
	ents := r.eng.Catalog().Entities()
	fmt.Fprintf(r.out, "%s: %s (%d entidades)\n", prefix, r.models, len(ents))
	if len(ents) > 0 {
		names := make([]string, 0, len(ents))
		for _, e := range ents {
			names = append(names, e.Nombre)
		}
		fmt.Fprintf(r.out, "entidades: %s\n", strings.Join(names, ", "))
	}
	r.printConnections(ctx)
}

func (r *repl) printConnections(ctx context.Context) {
	if r.eng == nil {
		return
	}
	infos := r.eng.Connections(ctx)
	if len(infos) == 0 {
		fmt.Fprintln(r.out, "conexiones: (ninguna)")
		return
	}
	fmt.Fprintln(r.out, "conexiones:")
	w := tabwriter.NewWriter(r.out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "  nombre\ttipo\testado")
	for _, c := range infos {
		fmt.Fprintf(w, "  %s\t%s\t%s\n", c.Name, c.Kind, c.Status)
	}
	w.Flush()
}

func (r *repl) errorf(format string, args ...any) {
	fmt.Fprintf(r.errOut, "error: "+format+"\n", args...)
}

func (r *repl) printErr(err error) {
	fmt.Fprintf(r.errOut, "error: %s\n", formatErr(err))
}

func (r *repl) needEngine() bool {
	if r.eng == nil {
		r.errorf("no hay modelo cargado; usa :load <ruta>")
		return false
	}
	return true
}

// handleCommand ejecuta un comando del REPL (sin el prefijo ':' o '.').
// Devuelve true si el REPL debe terminar.
func (r *repl) handleCommand(ctx context.Context, input string) bool {
	name, rest := splitFirst(strings.TrimSpace(input))
	rest = strings.TrimSpace(rest)
	switch strings.ToLower(name) {
	case "help", "ayuda", "?":
		fmt.Fprint(r.out, replHelp)
	case "quit", "exit", "salir", "q":
		return true
	case "load", "cargar", "abrir":
		r.cmdLoad(ctx, rest)
	case "reload", "recargar":
		r.cmdReload(ctx)
	case "tmdl", "load-tmdl", "cargar-tmdl":
		r.cmdTMDL(ctx, rest)
	case "catalog", "catalogo", "catálogo", "cat":
		r.cmdCatalog(rest)
	case "conns", "connections", "conexiones":
		if r.needEngine() {
			r.printConnections(ctx)
		}
	case "test", "probar":
		r.cmdTest(ctx, rest)
	case "gen", "generar":
		r.cmdGen(ctx, rest)
	case "run", "ejecutar", "exec":
		r.cmdQuery(ctx, rest, false)
	case "sql", "preview", "vista", "plan":
		r.cmdQuery(ctx, rest, true)
	case "status", "estado":
		r.cmdStatus(ctx)
	case "":
		r.errorf("comando vacío; usa :help")
	default:
		r.errorf("comando desconocido %q; usa :help", name)
	}
	return false
}

func (r *repl) cmdLoad(ctx context.Context, rest string) {
	args, err := splitArgs(rest)
	if err != nil {
		r.errorf("%v", err)
		return
	}
	if len(args) == 0 || len(args) > 2 {
		r.errorf("uso: :load <modelo.tmdl|directorio> [connections.tmdl]")
		return
	}
	modelsPath := args[0]
	connPath := ""
	if len(args) == 2 {
		connPath = args[1]
	} else {
		connPath = detectConnectionsPath(modelsPath)
	}
	eng, err := engine.New(engine.Config{ModelsPath: modelsPath, ConnectionsPath: connPath})
	if err != nil {
		r.printErr(err)
		return
	}
	if r.eng != nil {
		_ = r.eng.Close()
	}
	r.eng = eng
	r.models = modelsPath
	r.connections = connPath
	r.lastQuery = ""
	r.printLoaded(ctx, "Modelo cargado")
}

func detectConnectionsPath(modelsPath string) string {
	info, err := os.Stat(modelsPath)
	if err != nil || info.IsDir() {
		return ""
	}
	cand := filepath.Join(filepath.Dir(modelsPath), "connections.tmdl")
	if st, err := os.Stat(cand); err == nil && !st.IsDir() {
		return cand
	}
	return ""
}

func (r *repl) cmdReload(ctx context.Context) {
	if !r.needEngine() {
		return
	}
	res := r.eng.Reload()
	if !res.OK {
		fmt.Fprintf(r.errOut, "error: no se pudo recargar el modelo: %s\n", res.Error)
		for _, issue := range res.Errors {
			fmt.Fprintf(r.errOut, "  - %s\n", issue)
		}
		return
	}
	fmt.Fprintf(r.out, "Modelo recargado: %d entidades\n", res.Entities)
	r.printConnections(ctx)
}

func (r *repl) cmdTMDL(ctx context.Context, rest string) {
	if !r.needEngine() {
		return
	}
	args, err := splitArgs(rest)
	if err != nil {
		r.errorf("%v", err)
		return
	}
	if len(args) != 1 {
		r.errorf("uso: :tmdl <archivo.tmdl>")
		return
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		r.errorf("no se pudo leer %q: %v", args[0], err)
		return
	}
	res := r.eng.ReloadTMDL(string(data))
	if !res.OK {
		fmt.Fprintf(r.errOut, "error: TMDL inválido: %s\n", res.Error)
		for _, issue := range res.Errors {
			fmt.Fprintf(r.errOut, "  - %s\n", issue)
		}
		return
	}
	r.lastQuery = ""
	fmt.Fprintf(r.out, "TMDL aplicado: %d entidades\n", res.Entities)
	r.printConnections(ctx)
}

func (r *repl) cmdCatalog(search string) {
	if !r.needEngine() {
		return
	}
	var view catalog.CatalogView
	if strings.TrimSpace(search) != "" {
		view = r.eng.Catalog().Search(search)
	} else {
		view = r.eng.Catalog().View()
	}
	writeCatalogView(r.out, view)
}

func (r *repl) cmdTest(ctx context.Context, rest string) {
	if !r.needEngine() {
		return
	}
	args, err := splitArgs(rest)
	if err != nil {
		r.errorf("%v", err)
		return
	}
	if len(args) != 1 {
		r.errorf("uso: :test <conexión>")
		return
	}
	if err := r.eng.TestConnection(ctx, args[0]); err != nil {
		r.printErr(err)
		return
	}
	fmt.Fprintf(r.out, "conexión %s: ok\n", args[0])
}

func (r *repl) cmdStatus(ctx context.Context) {
	if !r.needEngine() {
		return
	}
	conns := strings.TrimSpace(r.connections)
	if conns == "" {
		conns = "(inline)"
	}
	fmt.Fprintf(r.out, "modelo: %s\n", r.models)
	fmt.Fprintf(r.out, "conexiones: %s\n", conns)
	fmt.Fprintf(r.out, "entidades: %d\n", len(r.eng.Catalog().Entities()))
	r.printConnections(ctx)
}

func (r *repl) cmdGen(ctx context.Context, rest string) {
	if !r.needEngine() {
		return
	}
	text, err := generateMetrx(r.eng.Catalog(), rest)
	if err != nil {
		r.errorf("%v", err)
		return
	}
	r.lastQuery = text
	fmt.Fprintf(r.out, "Consulta Metrx generada:\n%s\n\n", text)
	r.executeQuery(ctx, text, false)
}

func (r *repl) cmdQuery(ctx context.Context, rest string, preview bool) {
	if !r.needEngine() {
		return
	}
	text := rest
	if strings.TrimSpace(text) == "" {
		if strings.TrimSpace(r.lastQuery) == "" {
			r.errorf("no hay consulta previa; escribe una consulta Metrx o usa :gen")
			return
		}
		text = r.lastQuery
	}
	text = cleanMetrxText(text)
	r.lastQuery = text
	r.executeQuery(ctx, text, preview)
}

func cleanMetrxText(text string) string {
	t := strings.TrimSpace(text)
	t = strings.TrimRight(t, ";")
	return strings.TrimSpace(t)
}

func (r *repl) executeQuery(ctx context.Context, text string, preview bool) {
	if !r.needEngine() {
		return
	}
	queryText := cleanMetrxText(text)
	if preview {
		plan, err := r.eng.PreviewMetrx(ctx, queryText)
		if err != nil {
			r.printErr(err)
			return
		}
		fmt.Fprintln(r.out, plan.SQL)
		if len(plan.Args) > 0 {
			fmt.Fprintf(r.out, "args: %v\n", plan.Args)
		}
		if len(plan.Columns) > 0 {
			fmt.Fprintf(r.out, "columnas: %s\n", strings.Join(plan.Columns, ", "))
		}
		if plan.Connection != "" {
			fmt.Fprintf(r.out, "conexión: %s\n", plan.Connection)
		}
		return
	}
	res, err := r.eng.QueryMetrx(ctx, queryText)
	if err != nil {
		r.printErr(err)
		return
	}
	writeResult(r.out, r.out, res)
}

func splitFirst(s string) (first, rest string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	for i, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			return s[:i], strings.TrimSpace(s[i:])
		}
	}
	return s, ""
}

// splitArgs separa argumentos respetando comillas simples/dobles (rutas con
// espacios). No interpreta escapes para no romper rutas de Windows.
func splitArgs(s string) ([]string, error) {
	var args []string
	var b strings.Builder
	var quote byte
	hasToken := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			b.WriteByte(c)
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
			hasToken = true
		case ' ', '\t', '\n', '\r':
			if hasToken {
				args = append(args, b.String())
				b.Reset()
				hasToken = false
			}
		default:
			b.WriteByte(c)
			hasToken = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("comilla sin cerrar en los argumentos")
	}
	if hasToken {
		args = append(args, b.String())
	}
	return args, nil
}

// metrxIncomplete indica si el texto acumulado necesita más líneas: comillas,
// comentario de bloque o paréntesis/llaves/corchetes sin cerrar.
func metrxIncomplete(src string) bool {
	var stack []byte
	inLineComment := false
	inBlockComment := false
	inString := false
	var quote byte
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inLineComment {
			if c == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if c == '*' && i+1 < len(src) && src[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if inString {
			if c == quote {
				if i+1 < len(src) && src[i+1] == quote {
					i++
					continue
				}
				inString = false
			}
			continue
		}
		switch c {
		case '/':
			if i+1 < len(src) && src[i+1] == '/' {
				inLineComment = true
				i++
			} else if i+1 < len(src) && src[i+1] == '*' {
				inBlockComment = true
				i++
			}
		case '-':
			if i+1 < len(src) && src[i+1] == '-' {
				inLineComment = true
				i++
			}
		case '"', '\'':
			inString = true
			quote = c
		case '(', '[', '{':
			stack = append(stack, c)
		case ')', ']', '}':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return inBlockComment || inString || len(stack) > 0
}

// generateMetrx construye una consulta Metrx a partir del catálogo:
//   :gen <entidad> [dimensiones...] [| métricas...]
func generateMetrx(cat *catalog.Catalog, spec string) (string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return "", fmt.Errorf("uso: :gen <entidad> [dimensiones...] [| métricas...]")
	}
	left, right, hasMetrics := strings.Cut(spec, "|")
	fields := splitSpecList(left)
	if len(fields) == 0 {
		return "", fmt.Errorf("falta la entidad: :gen <entidad> [dimensiones...] [| métricas...]")
	}
	ent, ok := findEntity(cat, fields[0])
	if !ok {
		return "", fmt.Errorf("entidad desconocida: %q", fields[0])
	}

	dimSpecs := fields[1:]
	if len(dimSpecs) == 0 {
		if dim := defaultDimension(cat, ent); dim != "" {
			dimSpecs = []string{dim}
		}
	}
	dims := make([]string, 0, len(dimSpecs))
	for _, raw := range dimSpecs {
		dim, err := resolveDimSpec(cat, ent, raw)
		if err != nil {
			return "", err
		}
		dims = append(dims, dim)
	}

	var metricSpecs []string
	if hasMetrics {
		metricSpecs = splitSpecList(right)
	} else {
		for _, m := range ent.Metricas {
			metricSpecs = append(metricSpecs, m.Nombre)
		}
	}
	metrics := make([]model.Metric, 0, len(metricSpecs))
	for _, raw := range metricSpecs {
		m, err := resolveMetricSpec(cat, ent, raw)
		if err != nil {
			return "", err
		}
		metrics = append(metrics, m)
	}
	if len(dims) == 0 && len(metrics) == 0 {
		return "", fmt.Errorf("la entidad %q no tiene dimensiones ni métricas para generar la consulta", ent.Nombre)
	}

	var lines []string
	used := map[string]bool{}
	firstDimCol := ""
	for _, d := range dims {
		lines = append(lines, "  "+d)
		if open := strings.Index(d, "["); open >= 0 && strings.HasSuffix(d, "]") {
			col := d[open+1 : len(d)-1]
			used[strings.ToLower(col)] = true
			if firstDimCol == "" {
				firstDimCol = col
			}
		}
	}
	firstAlias := ""
	for _, m := range metrics {
		alias := m.Nombre
		baseAlias := alias
		for n := 2; used[strings.ToLower(alias)]; n++ {
			alias = fmt.Sprintf("%s_%d", baseAlias, n)
		}
		used[strings.ToLower(alias)] = true
		lines = append(lines, fmt.Sprintf("  %q, [%s]", alias, m.Nombre))
		if firstAlias == "" {
			firstAlias = alias
		}
	}

	var b strings.Builder
	b.WriteString("EVALUATE SUMMARIZECOLUMNS(\n")
	b.WriteString(strings.Join(lines, ",\n"))
	b.WriteString("\n)")
	if firstAlias != "" {
		b.WriteString("\nORDER BY [" + firstAlias + "] DESC")
	} else if firstDimCol != "" {
		b.WriteString("\nORDER BY [" + firstDimCol + "]")
	}
	return b.String(), nil
}

func defaultDimension(cat *catalog.Catalog, ent *model.Entity) string {
	for _, rel := range ent.Relaciones {
		if target, ok := findEntity(cat, rel.Entidad); ok {
			return target.Nombre + "[" + target.DisplayField() + "]"
		}
	}
	if len(ent.Campos) > 0 {
		return ent.Nombre + "[" + ent.DisplayField() + "]"
	}
	return ""
}

func resolveDimSpec(cat *catalog.Catalog, base *model.Entity, spec string) (string, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return "", fmt.Errorf("dimensión vacía")
	}
	if open := strings.Index(s, "["); open > 0 && strings.HasSuffix(s, "]") {
		table := strings.TrimSpace(s[:open])
		table = strings.Trim(table, "'")
		table = strings.ReplaceAll(table, "''", "'")
		col := strings.TrimSpace(s[open+1 : len(s)-1])
		ent, ok := findEntity(cat, table)
		if !ok {
			return "", fmt.Errorf("entidad desconocida en dimensión %q", spec)
		}
		field, ok := findField(ent, col)
		if !ok {
			return "", fmt.Errorf("campo desconocido %q en la entidad %q", col, ent.Nombre)
		}
		return ent.Nombre + "[" + field.Nombre + "]", nil
	}
	if dot := strings.Index(s, "."); dot > 0 {
		table := strings.TrimSpace(s[:dot])
		col := strings.TrimSpace(s[dot+1:])
		ent, ok := findEntity(cat, table)
		if !ok {
			return "", fmt.Errorf("entidad desconocida en dimensión %q", spec)
		}
		field, ok := findField(ent, col)
		if !ok {
			return "", fmt.Errorf("campo desconocido %q en la entidad %q", col, ent.Nombre)
		}
		return ent.Nombre + "[" + field.Nombre + "]", nil
	}
	if field, ok := findField(base, s); ok {
		return base.Nombre + "[" + field.Nombre + "]", nil
	}
	for _, rel := range base.Relaciones {
		if strings.EqualFold(rel.Entidad, s) {
			if target, ok := findEntity(cat, rel.Entidad); ok {
				return target.Nombre + "[" + target.DisplayField() + "]", nil
			}
		}
	}
	if target, ok := findEntity(cat, s); ok {
		return target.Nombre + "[" + target.DisplayField() + "]", nil
	}
	return "", fmt.Errorf("dimensión desconocida %q (usa entidad[campo] o entidad.campo)", spec)
}

func resolveMetricSpec(cat *catalog.Catalog, base *model.Entity, spec string) (model.Metric, error) {
	s := strings.TrimSpace(spec)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if s == "" {
		return model.Metric{}, fmt.Errorf("métrica vacía")
	}
	if dot := strings.Index(s, "."); dot > 0 {
		entName := strings.TrimSpace(s[:dot])
		mName := strings.TrimSpace(s[dot+1:])
		ent, ok := findEntity(cat, entName)
		if !ok {
			return model.Metric{}, fmt.Errorf("entidad desconocida en métrica %q", spec)
		}
		if m, ok := findMetric(ent, mName); ok {
			return m, nil
		}
		return model.Metric{}, fmt.Errorf("métrica desconocida %q en la entidad %q", mName, ent.Nombre)
	}
	if m, ok := findMetric(base, s); ok {
		return m, nil
	}
	var found []model.Metric
	for _, ent := range cat.Entities() {
		if m, ok := findMetric(ent, s); ok {
			found = append(found, m)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return model.Metric{}, fmt.Errorf("métrica desconocida %q", spec)
	default:
		return model.Metric{}, fmt.Errorf("la métrica %q es ambigua; califícala como entidad.métrica", spec)
	}
}

func findEntity(cat *catalog.Catalog, name string) (*model.Entity, bool) {
	name = strings.TrimSpace(name)
	for _, ent := range cat.Entities() {
		if strings.EqualFold(ent.Nombre, name) {
			return ent, true
		}
	}
	return nil, false
}

func findField(ent *model.Entity, name string) (model.Field, bool) {
	name = strings.TrimSpace(name)
	for _, f := range ent.Campos {
		if strings.EqualFold(f.Nombre, name) {
			return f, true
		}
	}
	return model.Field{}, false
}

func findMetric(ent *model.Entity, name string) (model.Metric, bool) {
	name = strings.TrimSpace(name)
	for _, m := range ent.Metricas {
		if strings.EqualFold(m.Nombre, name) {
			return m, true
		}
	}
	return model.Metric{}, false
}

// splitSpecList separa por comas o espacios fuera de comillas y corchetes.
func splitSpecList(s string) []string {
	var out []string
	var b strings.Builder
	brackets, braces := 0, 0
	var quote byte
	flush := func() {
		if t := strings.TrimSpace(b.String()); t != "" {
			out = append(out, t)
		}
		b.Reset()
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			b.WriteByte(c)
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
			b.WriteByte(c)
		case '[':
			brackets++
			b.WriteByte(c)
		case ']':
			if brackets > 0 {
				brackets--
			}
			b.WriteByte(c)
		case '{':
			braces++
			b.WriteByte(c)
		case '}':
			if braces > 0 {
				braces--
			}
			b.WriteByte(c)
		case ',', ' ', '\t', '\n', '\r':
			if brackets == 0 && braces == 0 {
				flush()
			} else {
				b.WriteByte(c)
			}
		default:
			b.WriteByte(c)
		}
	}
	flush()
	return out
}
