// engine-cli es la CLI de desarrollo del motor semántico: validar modelos,
// explorar el catálogo y ejecutar consultas sin escribir SQL.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/dosideveloper/semantic-engine/internal/catalog"
	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/query"
	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

type globalOpts struct {
	models      string
	connections string
}

func main() {
	opts := &globalOpts{}
	root := newRootCmd(opts)
	root.SilenceErrors = true
	root.SilenceUsage = true
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, formatErr(err))
		os.Exit(1)
	}
}

func formatErr(err error) string {
	if _, ok := errs.As(err); ok {
		return engine.FormatError(err)
	}
	return err.Error()
}

func newRootCmd(opts *globalOpts) *cobra.Command {
	root := &cobra.Command{
		Use:     "semantic-engine",
		Short:   "CLI de desarrollo del motor semántico de datos",
		Version: "0.1.0",
	}
	root.PersistentFlags().StringVarP(&opts.models, "models", "m", defaultModelsPath(), "directorio o archivo TMDL de modelos")
	root.PersistentFlags().StringVarP(&opts.connections, "connections", "c", defaultConnectionsPath(), "archivo connections.tmdl (opcional)")

	root.AddCommand(newValidateCmd(opts))
	root.AddCommand(newCatalogCmd(opts))
	root.AddCommand(newQueryCmd(opts))
	root.AddCommand(newReplCmd(opts))
	return root
}

func defaultModelsPath() string {
	if env := os.Getenv("CLARIFY_MODELS"); env != "" {
		return env
	}
	for _, cand := range []string{"models", filepath.Join("examples", "recipes", "models")} {
		if info, err := os.Stat(cand); err == nil && info.IsDir() {
			return cand
		}
	}
	return "models"
}

func defaultConnectionsPath() string {
	if env := os.Getenv("CLARIFY_CONNECTIONS"); env != "" {
		return env
	}
	for _, cand := range []string{
		filepath.Join("config", "connections.tmdl"),
		filepath.Join("examples", "recipes", "connections.tmdl"),
	} {
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return ""
}

func newValidateCmd(opts *globalOpts) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "validate [ruta-modelo]",
		Short: "Valida el modelo TMDL y las conexiones",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := opts.models
			if len(args) == 1 {
				path = args[0]
			}
			n, err := engine.ValidateModels(path, opts.connections)
			if err != nil {
				return err
			}
			fmt.Printf("OK: modelo válido (%d entidades) en %s\n", n, path)
			return nil
		},
	}
	return cmd
}

func newCatalogCmd(opts *globalOpts) *cobra.Command {
	var search string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "catalog",
		Short: "Lista o busca entidades, métricas y dimensiones del catálogo",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			eng, err := engine.New(engine.Config{ModelsPath: opts.models, ConnectionsPath: opts.connections})
			if err != nil {
				return err
			}
			defer eng.Close()
			var view catalog.CatalogView
			if strings.TrimSpace(search) != "" {
				view = eng.Catalog().Search(search)
			} else {
				view = eng.Catalog().View()
			}
			if asJSON {
				return printJSON(view)
			}
			printCatalogView(view)
			return nil
		},
	}
	cmd.Flags().StringVarP(&search, "search", "s", "", "texto a buscar (entidades, métricas, dimensiones)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "salida JSON")
	return cmd
}

func newQueryCmd(opts *globalOpts) *cobra.Command {
	var (
		entity               string
		metrics              []string
		dimensions           []string
		filters              []string
		segments             []string
		order                []string
		limit                int
		offset               int
		connection           string
		asJSON               bool
		sqlOnly              bool
		showSQL              bool
		metrxText string
	)
	cmd := &cobra.Command{
		Use:   "query",
		Short: "Ejecuta una consulta semántica (SQL o Metrx)",
		Example: `  semantic-engine query --entidad compra --metrica gasto_total --por producto
  semantic-engine query -e compra -M gasto_total -D producto -f "fecha>=2026-01-01" --sql
  semantic-engine query --metrx 'EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total])'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(metrxText) != "" {
				eng, err := engine.New(engine.Config{ModelsPath: opts.models, ConnectionsPath: opts.connections})
				if err != nil {
					return err
				}
				defer eng.Close()
				ctx := context.Background()
				if sqlOnly {
					preview, err := eng.PreviewMetrx(ctx, metrxText)
					if err != nil {
						return err
					}
					if asJSON {
						return printJSON(preview)
					}
					fmt.Println(preview.SQL)
					if len(preview.Args) > 0 {
						fmt.Fprintf(os.Stderr, "args: %v\n", preview.Args)
					}
					return nil
				}
				res, err := eng.QueryMetrx(ctx, metrxText)
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(res)
				}
				printResult(res)
				if showSQL {
					fmt.Fprintln(os.Stderr, res.SQL)
				}
				return nil
			}
			if strings.TrimSpace(entity) == "" {
				return errs.New(errs.CodeInvalidQuery, "falta la entidad: usa --entity/--entidad")
			}
			q := query.Query{
				Entity:     entity,
				Metrics:    metrics,
				Dimensions: dimensions,
				Segments:   segments,
				Limit:      limit,
				Offset:     offset,
				Connection: connection,
			}
			for _, raw := range filters {
				f, err := parseFilter(raw)
				if err != nil {
					return errs.Newf(errs.CodeInvalidFilter, "filtro inválido %q: %v", raw, err)
				}
				q.Filters = append(q.Filters, f)
			}
			for _, raw := range order {
				ob, err := parseOrder(raw)
				if err != nil {
					return errs.Newf(errs.CodeInvalidQuery, "orden inválido %q: %v", raw, err)
				}
				q.OrderBy = append(q.OrderBy, ob)
			}

			eng, err := engine.New(engine.Config{ModelsPath: opts.models, ConnectionsPath: opts.connections})
			if err != nil {
				return err
			}
			defer eng.Close()
			ctx := context.Background()

			if sqlOnly {
				preview, err := eng.Preview(ctx, q)
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(preview)
				}
				fmt.Println(preview.SQL)
				if len(preview.Args) > 0 {
					fmt.Fprintf(os.Stderr, "args: %v\n", preview.Args)
				}
				return nil
			}

			res, err := eng.Query(ctx, q)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(res)
			}
			printResult(res)
			if showSQL {
				fmt.Fprintln(os.Stderr, res.SQL)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&entity, "entity", "e", "", "entidad base (p. ej. compra)")
	cmd.Flags().StringVarP(&entity, "entidad", "", "", "alias español de --entity")
	cmd.Flags().StringArrayVarP(&metrics, "metric", "M", nil, "métrica a calcular (repetible)")
	cmd.Flags().StringArrayVar(&metrics, "metrica", nil, "alias español de --metric")
	cmd.Flags().StringArrayVarP(&dimensions, "dimension", "D", nil, "dimensión o campo (repetible; admite producto.categoria y fecha:month)")
	cmd.Flags().StringArrayVar(&dimensions, "por", nil, "alias español de --dimension")
	cmd.Flags().StringArrayVarP(&filters, "filter", "f", nil, "filtro: campo op valor (repetible, p. ej. \"fecha>=2026-01-01\")")
	cmd.Flags().StringArrayVar(&filters, "filtro", nil, "alias español de --filter")
	cmd.Flags().StringArrayVarP(&segments, "segment", "s", nil, "segmento predefinido de la entidad (repetible)")
	cmd.Flags().StringArrayVar(&order, "order", nil, "orden: campo[:desc] (repetible)")
	cmd.Flags().StringArrayVar(&order, "orden", nil, "alias español de --order")
	cmd.Flags().IntVar(&limit, "limit", 0, "límite de filas")
	cmd.Flags().IntVar(&offset, "offset", 0, "desplazamiento de filas")
	cmd.Flags().StringVar(&connection, "connection", "", "conexión a usar (opcional)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "salida JSON")
	cmd.Flags().BoolVar(&sqlOnly, "sql", false, "solo mostrar el SQL resuelto (vista previa, sin ejecutar)")
	cmd.Flags().BoolVar(&showSQL, "show-sql", false, "imprimir el SQL ejecutado a stderr")
	cmd.Flags().StringVar(&metrxText, "metrx", "", "consulta de Metrx (p. ej. EVALUATE SUMMARIZECOLUMNS(...))")
	return cmd
}

func printJSON(v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

func printCatalogView(view catalog.CatalogView) {
	writeCatalogView(os.Stdout, view)
}

func writeCatalogView(out io.Writer, view catalog.CatalogView) {
	for _, ent := range view.Entities {
		fmt.Fprintf(out, "%s — %s", ent.Name, ent.Label)
		if ent.Source != "" {
			fmt.Fprintf(out, "  [%s]", ent.Source)
		}
		fmt.Fprintln(out)
		if ent.Description != "" {
			fmt.Fprintf(out, "  %s\n", ent.Description)
		}
		if len(ent.Metrics) > 0 {
			names := make([]string, 0, len(ent.Metrics))
			for _, m := range ent.Metrics {
				names = append(names, m.Name)
			}
			fmt.Fprintf(out, "  métricas: %s\n", strings.Join(names, ", "))
		}
		if len(ent.Dimensions) > 0 {
			names := make([]string, 0, len(ent.Dimensions))
			for _, d := range ent.Dimensions {
				names = append(names, d.Name)
			}
			fmt.Fprintf(out, "  dimensiones: %s\n", strings.Join(names, ", "))
		}
	}
}

func printResult(res *query.Result) {
	writeResult(os.Stdout, os.Stderr, res)
}

func writeResult(out, metaOut io.Writer, res *query.Result) {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, strings.Join(res.Columns, "\t"))
	for _, row := range res.Rows {
		cells := make([]string, len(row))
		for i, cell := range row {
			if cell == nil {
				cells[i] = "NULL"
			} else {
				cells[i] = fmt.Sprint(cell)
			}
		}
		fmt.Fprintln(w, strings.Join(cells, "\t"))
	}
	w.Flush()
	cache := "no"
	if res.Cached {
		cache = "sí"
	}
	lang := ""
	if res.Language != "" {
		lang = " · " + res.Language
	}
	fmt.Fprintf(metaOut, "(%d filas · %d ms · caché: %s%s)\n", len(res.Rows), res.ElapsedMS, cache, lang)
}

var wordOps = map[string]bool{
	"contains": true, "not_contains": true, "starts_with": true, "ends_with": true,
	"like": true, "not_like": true, "in": true, "not_in": true, "between": true,
	"is_null": true, "is_not_null": true,
}

func parseFilter(raw string) (query.Filter, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return query.Filter{}, fmt.Errorf("vacío")
	}
	fields := strings.Fields(s)
	if len(fields) >= 2 && wordOps[strings.ToLower(fields[1])] {
		op := strings.ToLower(fields[1])
		value := strings.TrimSpace(strings.Join(fields[2:], " "))
		return buildFilter(fields[0], op, value)
	}
	// buscar operador simbólico (dos caracteres antes que uno)
	opFound, idx := "", -1
	for i := 1; i < len(s); i++ {
		two := s[i:min(i+2, len(s))]
		if two == ">=" || two == "<=" || two == "!=" || two == "<>" {
			opFound = two
			idx = i
			break
		}
		if s[i] == '=' || s[i] == '>' || s[i] == '<' {
			opFound = string(s[i])
			idx = i
			break
		}
	}
	if idx <= 0 {
		return query.Filter{}, fmt.Errorf("no se encontró operador (usa: campo op valor)")
	}
	field := strings.TrimSpace(s[:idx])
	value := strings.TrimSpace(s[idx+len(opFound):])
	return buildFilter(field, opFound, value)
}

func buildFilter(field, op, value string) (query.Filter, error) {
	field = strings.TrimSpace(field)
	if field == "" {
		return query.Filter{}, fmt.Errorf("falta el campo")
	}
	value = strings.TrimSpace(value)
	if len(value) >= 2 {
		if (value[0] == '\'' && value[len(value)-1] == '\'') || (value[0] == '"' && value[len(value)-1] == '"') {
			value = value[1 : len(value)-1]
		}
	}
	f := query.Filter{Field: field, Op: op}
	switch op {
	case "is_null", "is_not_null":
		return f, nil
	case "in", "not_in", "between":
		parts := strings.Split(value, ",")
		vals := make([]any, 0, len(parts))
		for _, p := range parts {
			vals = append(vals, strings.TrimSpace(p))
		}
		if len(vals) == 0 || (len(vals) == 1 && fmt.Sprint(vals[0]) == "") {
			return query.Filter{}, fmt.Errorf("el operador %s necesita valores separados por coma", op)
		}
		f.Value = vals
	default:
		if value == "" {
			return query.Filter{}, fmt.Errorf("falta el valor para %s", op)
		}
		f.Value = value
	}
	return f, nil
}

func parseOrder(raw string) (query.OrderBy, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return query.OrderBy{}, fmt.Errorf("vacío")
	}
	desc := false
	isDir := func(dir string) (bool, bool) {
		switch strings.ToLower(strings.TrimSpace(dir)) {
		case "desc", "descendente":
			return true, true
		case "asc", "ascendente":
			return false, true
		}
		return false, false
	}
	fields := strings.Fields(s)
	if len(fields) == 2 {
		if d, ok := isDir(fields[1]); ok {
			desc = d
			s = fields[0]
		}
	} else if i := strings.LastIndex(s, ":"); i > 0 {
		if d, ok := isDir(s[i+1:]); ok {
			desc = d
			s = strings.TrimSpace(s[:i])
		}
	}
	if s == "" {
		return query.OrderBy{}, fmt.Errorf("falta el campo")
	}
	return query.OrderBy{Field: s, Desc: desc}, nil
}
