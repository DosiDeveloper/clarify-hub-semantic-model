package executor

import (
	"context"
	"database/sql"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// SeedDirectory carga todos los *.csv de dir como tablas del motor local
// (SQLite). Solo crea las tablas que aún no existen; las tablas existentes se
// respetan. Cada archivo `recetas.csv` se convierte en la tabla `recetas`.
func SeedDirectory(ctx context.Context, db *sql.DB, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("no se pudo leer csv_dir %q: %w", dir, err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.EqualFold(filepath.Ext(e.Name()), ".csv") {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)
	for _, name := range files {
		if err := seedFile(ctx, db, filepath.Join(dir, name), name); err != nil {
			return err
		}
	}
	return nil
}

func seedFile(ctx context.Context, db *sql.DB, path, fileName string) error {
	table := sanitizeIdent(strings.TrimSuffix(fileName, filepath.Ext(fileName)))
	if table == "" {
		return nil
	}
	exists, err := tableExists(ctx, db, table)
	if err != nil {
		return fmt.Errorf("%s: %w", fileName, err)
	}
	if exists {
		return nil
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%s: %w", fileName, err)
	}
	defer f.Close()
	reader := csv.NewReader(f)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	records, err := reader.ReadAll()
	if err != nil {
		return fmt.Errorf("%s: CSV inválido: %w", fileName, err)
	}
	if len(records) == 0 {
		return nil
	}
	header := records[0]
	columns := make([]string, len(header))
	seen := map[string]bool{}
	for i, h := range header {
		col := sanitizeIdent(h)
		if col == "" {
			col = "col_" + strconv.Itoa(i+1)
		}
		base := col
		for n := 2; seen[col]; n++ {
			col = base + "_" + strconv.Itoa(n)
		}
		seen[col] = true
		columns[i] = col
	}
	data := records[1:]
	rows := make([][]string, 0, len(data))
	for _, rec := range data {
		if len(rec) == 1 && strings.TrimSpace(rec[0]) == "" {
			continue
		}
		row := make([]string, len(columns))
		copy(row, rec)
		rows = append(rows, row)
	}

	// Inferencia de tipos por columna.
	types := make([]string, len(columns))
	for c := range columns {
		allInt, allFloat, any := true, true, false
		for _, row := range rows {
			val := strings.TrimSpace(row[c])
			if val == "" {
				continue
			}
			any = true
			if _, err := strconv.ParseInt(val, 10, 64); err != nil {
				allInt = false
			}
			if _, err := strconv.ParseFloat(val, 64); err != nil {
				allFloat = false
			}
		}
		switch {
		case any && allInt:
			types[c] = "INTEGER"
		case any && allFloat:
			types[c] = "REAL"
		default:
			types[c] = "TEXT"
		}
	}

	colDefs := make([]string, len(columns))
	for i := range columns {
		colDefs[i] = quoteSQLite(columns[i]) + " " + types[i]
	}
	create := fmt.Sprintf("CREATE TABLE %s (%s)", quoteSQLite(table), strings.Join(colDefs, ", "))
	if _, err := db.ExecContext(ctx, create); err != nil {
		return fmt.Errorf("%s: no se pudo crear la tabla %s: %w", fileName, table, err)
	}
	if len(rows) == 0 {
		return nil
	}

	placeholders := make([]string, len(columns))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	insert := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		quoteSQLite(table), joinQuoted(columns), strings.Join(placeholders, ", "))

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", fileName, err)
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, insert)
	if err != nil {
		return fmt.Errorf("%s: %w", fileName, err)
	}
	defer stmt.Close()
	for _, row := range rows {
		args := make([]any, len(columns))
		for i := range columns {
			raw := strings.TrimSpace(row[i])
			if raw == "" {
				args[i] = nil
				continue
			}
			switch types[i] {
			case "INTEGER":
				n, err := strconv.ParseInt(raw, 10, 64)
				if err != nil {
					args[i] = raw
				} else {
					args[i] = n
				}
			case "REAL":
				f, err := strconv.ParseFloat(raw, 64)
				if err != nil {
					args[i] = raw
				} else {
					args[i] = f
				}
			default:
				args[i] = raw
			}
		}
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			return fmt.Errorf("%s: no se pudo insertar en %s: %w", fileName, table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", fileName, err)
	}
	return nil
}

func tableExists(ctx context.Context, db *sql.DB, table string) (bool, error) {
	var name string
	err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name = ?", table).Scan(&name)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func joinQuoted(cols []string) string {
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = quoteSQLite(c)
	}
	return strings.Join(quoted, ", ")
}

func quoteSQLite(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func sanitizeIdent(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	var b strings.Builder
	prevUnderscore := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) && b.Len() > 0 {
			if r < 128 {
				b.WriteRune(r)
				prevUnderscore = false
			}
		} else if unicode.IsDigit(r) {
			b.WriteRune(r)
			prevUnderscore = false
		} else if !prevUnderscore && b.Len() > 0 {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return ""
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "t_" + out
	}
	return out
}
