package lsp

import "strings"

// functionInfo describe una función de Metrx para autocompletado y hover.
type functionInfo struct {
	Name      string
	Signature string
	Doc       string
}

// keywordInfo describe una palabra clave de Metrx.
type keywordInfo struct {
	Word string
	Doc  string
}

// functionCatalog replica las funciones soportadas en docs/METRX.md §6.
var functionCatalog = []functionInfo{
	{Name: "BLANK", Signature: "BLANK()", Doc: "Devuelve `NULL`."},
	{Name: "DATE", Signature: "DATE(año, mes, día)", Doc: "Fecha de calendario a partir de tres literales enteros; genera un parámetro `YYYY-MM-DD`."},
	{Name: "IF", Signature: "IF(cond, entonces [, si_no])", Doc: "Condicional: `CASE WHEN cond THEN entonces ELSE si_no END`; `si_no` por defecto es `NULL`."},
	{Name: "SWITCH", Signature: "SWITCH(expr, valor1, res1, ..., [defecto])", Doc: "Selección por casos: `CASE expr WHEN valor1 THEN res1 ... [ELSE defecto] END`."},
	{Name: "DIVIDE", Signature: "DIVIDE(a, b [, alt])", Doc: "División segura: si `b` es `0` o `NULL` devuelve `alt` (por defecto `NULL`); si no, `a` convertido a `float` entre `b`."},
	{Name: "IFERROR", Signature: "IFERROR(valor, alt)", Doc: "Devuelve `alt` si `valor` es `NULL`; si no, `valor`."},
	{Name: "ISBLANK", Signature: "ISBLANK(valor)", Doc: "`valor IS NULL`."},
	{Name: "ABS", Signature: "ABS(valor)", Doc: "Valor absoluto."},
	{Name: "ROUND", Signature: "ROUND(valor [, decimales])", Doc: "Redondea `valor` al número de decimales indicado (por defecto `0`)."},
	{Name: "CONCATENATE", Signature: "CONCATENATE(a, b)", Doc: "Concatena texto; equivalente a `a & b`."},
	{Name: "COALESCE", Signature: "COALESCE(a, b, ...)", Doc: "Devuelve el primer argumento no nulo."},
	{Name: "SUM", Signature: "SUM(x)", Doc: "Suma de `x` (con los filtros de `CALCULATE` si aplica)."},
	{Name: "AVERAGE", Signature: "AVERAGE(x)", Doc: "Media de `x`; alias `AVG`."},
	{Name: "AVG", Signature: "AVG(x)", Doc: "Media de `x`; alias `AVERAGE`."},
	{Name: "MIN", Signature: "MIN(x)", Doc: "Mínimo de `x`."},
	{Name: "MAX", Signature: "MAX(x)", Doc: "Máximo de `x`."},
	{Name: "COUNT", Signature: "COUNT(x)", Doc: "Cuenta valores no nulos de `x`; alias `COUNTA`."},
	{Name: "COUNTA", Signature: "COUNTA(x)", Doc: "Cuenta valores no nulos de `x`; alias `COUNT`."},
	{Name: "DISTINCTCOUNT", Signature: "DISTINCTCOUNT(x)", Doc: "Cuenta valores distintos de `x` (`COUNT(DISTINCT x)`)."},
	{Name: "COUNTROWS", Signature: "COUNTROWS(tabla)", Doc: "Cuenta filas distintas de una entidad o `FILTER(entidad, ...)` usando su clave primaria."},
	{Name: "SUMX", Signature: "SUMX(tabla, expr)", Doc: "Itera `tabla` (entidad o `FILTER`) y suma `expr`; `expr` no puede contener medidas ni agregados."},
	{Name: "AVERAGEX", Signature: "AVERAGEX(tabla, expr)", Doc: "Itera `tabla` y promedia `expr`; `expr` no puede contener medidas ni agregados."},
	{Name: "MINX", Signature: "MINX(tabla, expr)", Doc: "Itera `tabla` y calcula el mínimo de `expr`; `expr` no puede contener medidas ni agregados."},
	{Name: "MAXX", Signature: "MAXX(tabla, expr)", Doc: "Itera `tabla` y calcula el máximo de `expr`; `expr` no puede contener medidas ni agregados."},
	{Name: "CALCULATE", Signature: "CALCULATE(expresión [, filtro_fila | ALL(entidad) | ALL(entidad[columna])]...)", Doc: "Evalúa la expresión con filtros de fila o `ALL(...)` adicionales."},
	{Name: "ALL", Signature: "ALL(entidad | entidad[columna])", Doc: "Solo como filtro dentro de `CALCULATE`: recalcula sin los filtros de consulta de la entidad."},
	{Name: "FILTER", Signature: "FILTER(tabla, condición)", Doc: "Tabla o entidad filtrada por una condición de fila sin medidas ni agregados."},
	{Name: "SUMMARIZE", Signature: "SUMMARIZE(tabla, dims..., \"Nombre\", expr, ...)", Doc: "Agrupa `tabla` por dimensiones y calcula métricas con alias con nombre."},
	{Name: "SUMMARIZECOLUMNS", Signature: "SUMMARIZECOLUMNS(dims..., \"Nombre\", expr, ...)", Doc: "Agrupa por dimensiones `entidad[columna]` y calcula métricas con alias; infiere la entidad base."},
	{Name: "TOPN", Signature: "TOPN(n, tabla, expresión [, orden])", Doc: "Limita `tabla` a las `n` primeras filas según la expresión y el orden (`DESC` por defecto)."},
}

// keywordCatalog describe las palabras clave del documento y las expresiones.
var keywordCatalog = []keywordInfo{
	{Word: "EVALUATE", Doc: "Obligatoria en una consulta Metrx; introduce la expresión de tabla."},
	{Word: "DEFINE", Doc: "Opcional al inicio: declara medidas locales `MEASURE ... = ...`."},
	{Word: "MEASURE", Doc: "Declara una medida local dentro de `DEFINE`."},
	{Word: "ORDER BY", Doc: "Ordena el resultado de la consulta por uno o más criterios."},
	{Word: "ASC", Doc: "Orden ascendente (por defecto)."},
	{Word: "DESC", Doc: "Orden descendente."},
	{Word: "VAR", Doc: "Declara una variable local en una expresión `VAR nombre = expr ... RETURN expr`."},
	{Word: "RETURN", Doc: "Devuelve la expresión final de un bloque `VAR`."},
	{Word: "AND", Doc: "Conjunción lógica; equivalente a `&&`."},
	{Word: "OR", Doc: "Disyunción lógica; equivalente a `||`."},
	{Word: "NOT", Doc: "Negación lógica; `NOT IN` niega una lista entre llaves."},
	{Word: "IN", Doc: "Pertenencia a una lista entre llaves: `expr IN {a, b}`."},
	{Word: "TRUE", Doc: "Literal booleano verdadero."},
	{Word: "FALSE", Doc: "Literal booleano falso."},
}

func findFunction(name string) (functionInfo, bool) {
	for _, fn := range functionCatalog {
		if strings.EqualFold(fn.Name, name) {
			return fn, true
		}
	}
	return functionInfo{}, false
}

// isClauseKeyword indica si name es una palabra clave que puede preceder
// directamente a una referencia de medida como `ORDER BY [Gasto]`.
func isClauseKeyword(name string) bool {
	if strings.EqualFold(name, "BY") {
		return true
	}
	_, ok := findKeyword(name)
	return ok
}

func findKeyword(word string) (keywordInfo, bool) {
	for _, kw := range keywordCatalog {
		if strings.EqualFold(kw.Word, word) {
			return kw, true
		}
	}
	return keywordInfo{}, false
}
