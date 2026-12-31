# Metrx: lenguaje de consulta semántica (fase 1)

**Metrx** es el lenguaje de fórmulas y consultas del motor semántico. En la fase 1 convive con las métricas SQL:

- Una **medida Metrx** se declara en TMDL con `language: metrx` y contiene una *expresión* Metrx.
- Una **consulta Metrx** es un documento `EVALUATE ...` (opcionalmente con `DEFINE MEASURE` y `ORDER BY`) que se envía a la API, la CLI o el sidecar.
- Las métricas SQL (`language: sql`, por defecto) se pueden usar dentro de Metrx como `[medida]`; las métricas Metrx solo se usan desde Metrx (no se pueden pedir por `query.run`).

> Esta referencia describe el subconjunto implementado por `internal/metrx`, `internal/resolver/metrx.go` e `internal/catalog`. El modelo y las conexiones se definen en **[TMDL.md](./TMDL.md)**.

---

## 1. Cómo se usa

### 1.1. Medida Metrx en TMDL

```tmdl
measure ticket_metrx = DIVIDE(SUM(compra[total]), COUNTROWS(compra))
	language: metrx
	label: Ticket promedio (Metrx)

measure gasto_pan_metrx = CALCULATE(SUM(compra[total]), producto[nombre] = "Pan")
	language: metrx
	label: Gasto en Pan (Metrx)
```

- La expresión se parsea con `ParseExpression`: es una **expresión** Metrx, no un documento con `EVALUATE`.
- Al cargar el modelo se validan la sintaxis, las referencias `entidad[columna]` y `[medida]` y los ciclos (incluidos los mixtos SQL/Metrx).
- Una medida Metrx puede llamar a medidas SQL y Metrx del modelo; una medida SQL solo se expande como SQL.

### 1.2. Consulta Metrx

| Consumo | Uso |
|---------|-----|
| API Go | `e.QueryMetrx(ctx, texto)` devuelve `*Result` con `Language: "metrx"`; `e.PreviewMetrx(ctx, texto)` devuelve `PlanPreview` con `SQL`, `Args`, `Columns`, `Connection` y `Language: "metrx"` sin ejecutar. |
| JSON-RPC | `query.metrx` con `{"query": "EVALUATE ..."}` o `{"metrx": "EVALUATE ..."}`. |
| CLI | `engine-cli query --metrx 'EVALUATE ...'`; `--sql` muestra solo el SQL compilado, `--show-sql` imprime el SQL ejecutado en `stderr`, `--json` devuelve el resultado completo. |
| REPL | `engine-cli repl`: consulta Metrx directa, `:sql`/`:run` para compilar/ejecutar, `:gen` para generar consultas desde el catálogo y `:load` para cargar TMDL con sus fuentes (ver README). |
| LSP | `metrx-lsp` (`cmd/metrx-lsp`): diagnósticos de sintaxis y semántica, autocompletado de campos/medidas/entidades/funciones y hover; recarga el modelo al guardar `.tmdl` o con el comando `metrx.reloadModel` (ver README). |
| Caché | Las consultas Metrx tienen clave de caché propia (`planner.MetrxKey`) normalizada (saltos de línea y espacios exteriores). |

### 1.3. Editor (LSP)

`cmd/metrx-lsp` expone el lenguaje a cualquier editor compatible con LSP por stdio. Con un modelo cargado (`--models` o `CLARIFY_MODELS`), cada documento abierto se valida con `metrx.ParseQuery` y, si la sintaxis es correcta, con `Engine.PreviewMetrx`; el primer error se publica como diagnóstico en el rango de la referencia culpable. Sin modelo solo se valida la sintaxis y se ofrecen funciones y palabras clave. El autocompletado distingue `entidad[` (campos), `[` (medidas, medidas locales de `DEFINE` y alias de `SUMMARIZE`/`SUMMARIZECOLUMNS`) y contexto general; el hover muestra la firma de funciones, palabras clave, entidades, campos y fórmulas de medidas. Detalles de flags y configuración en el **[README](../README.md#lsp-de-metrx-cmdmetrx-lsp)**.

---

## 2. Léxico

### 2.1. Espacios y comentarios

- Espacios, tabuladores, `\r` y saltos de línea se ignoran.
- Comentarios de línea: `// ...` y `-- ...`.
- Comentarios de bloque: `/* ... */`. Un bloque sin cerrar produce error de sintaxis (`comentario /* sin cerrar`).

### 2.2. Identificadores

- **Identificador normal**: letras ASCII, `_`, bytes UTF-8 ≥ 0x80 para el primer carácter; después también dígitos. Se usan para entidades, variables, funciones y palabras clave (estas no distinguen mayúsculas/minúsculas).
- **Identificador entre comillas simples**: `'entidad con espacios'`. Las comillas simples internas se escapan duplicándolas (`''`). Sirve para entidades con espacios: `'Mi Entidad'[columna]`.
- **Referencia de columna**: `entidad[columna]`. La entidad puede ser un identificador normal o entre comillas simples. `columna` es todo lo que hay entre `[` y `]`, recortado; no puede estar vacío.
- **Referencia de medida**: `[nombre]`. El nombre se recorta; no puede estar vacío.

Los nombres de entidades, campos y medidas se resuelven sin distinguir mayúsculas/minúsculas.

### 2.3. Literales

| Literal | Sintaxis | Notas |
|---------|----------|-------|
| Número | `12`, `12.5`, `.5`, `1e3`, `2.5e-2` | Entero o decimal; exponente opcional con signo. Se conserva el texto original en el SQL. |
| Texto | `"hola"` | Las comillas dobles internas se escapan duplicándolas (`""`). Se envía como argumento parametrizado. |
| Booleano | `TRUE`, `FALSE` | Sin distinguir mayúsculas/minúsculas. |
| Fecha | `DATE(2026, 1, 31)` | Ver §6.1: solo tres literales enteros válidos como fecha de calendario. |

> No existe un literal `NULL`: usa `BLANK()`.

### 2.4. Operadores y signos

`( )`, `{ }`, `,`, `+`, `-`, `*`, `/`, `&`, `=`, `==`, `<>`, `!=`, `<`, `<=`, `>`, `>=`, `&&`, `||`.

- `==` equivale a `=`.
- `!=` equivale a `<>`.
- `&&` equivale a `AND`; `||` equivale a `OR`.
- Un `|` aislado o un `!` aislado producen error de sintaxis (indica usar `||` o `<>`/`!=`).

---

## 3. Expresiones

### 3.1. Precedencia

De menor a mayor:

| Nivel | Operadores | Asociatividad |
|-------|-----------|---------------|
| 1 | `OR`, `\|\|` | Izquierda |
| 2 | `AND`, `&&` | Izquierda |
| 3 | `=`, `==`, `<>`, `!=`, `<`, `<=`, `>`, `>=`, `IN`, `NOT IN` | Izquierda (no encadenables) |
| 4 | `&` (concatenación de texto) | Izquierda |
| 5 | `+`, `-` (binarios) | Izquierda |
| 6 | `*`, `/` | Izquierda |
| 7 | `+`, `-` unarios; `NOT` lógico | Prefijo |

- `NOT expr` se parsea con la precedencia de comparación: `NOT a = b` es `NOT (a = b)`.
- `IN` / `NOT IN` usan llaves: `producto[nombre] IN {"Pan", "Leche"}`. La lista no puede estar vacía y puede contener expresiones separadas por comas.

### 3.2. Semántica de operadores

- `+`, `-`, `*` son aritméticos.
- `/` es **división segura**: si el denominador es `0` o `NULL`, devuelve `NULL`; si no, divide el numerador convertido a `float` entre el denominador. Es equivalente a `DIVIDE(a, b)` sin tercer argumento.
- `&` y `CONCATENATE` concatenan texto; en MySQL usan `CONCAT(...)`, en el resto convierten ambos lados a `string` y usan `||`.
- Comparaciones (`=`, `<>`, `<`, etc.) devuelven booleano SQL; `AND`/`OR`/`NOT` se trasladan tal cual.
- Las expresiones se compilan con **argumentos parametrizados** (marcadores del dialecto activo); los literales nunca se interpolan en el SQL.

### 3.3. Referencias a columnas y medidas

- `entidad[columna]` resuelve la entidad y el campo en el catálogo; si la entidad no es la base, el compilador añade automáticamente el join por el grafo de relaciones (BFS). Una entidad o campo inexistente produce `ENTITY_NOT_FOUND` / `FIELD_NOT_FOUND`.
- `[medida]` busca primero en las medidas `DEFINE MEASURE` de la consulta (primero las calificadas para la entidad propietaria y luego las no calificadas) y después en las medidas del modelo:
  - Se busca primero en la entidad propietaria del contexto; si no está, se busca en todo el catálogo.
  - Si el nombre existe en varias entidades y no hay una preferida, produce error de ambigüedad (`INVALID_QUERY`); si no existe, `METRIC_NOT_FOUND`.
  - Una medida Metrx se expande como expresión; una medida SQL se expande como su SQL con los joins necesarios.
  - Las dependencias circulares entre medidas producen error (`dependencia circular entre medidas de Metrx`).

### 3.4. Variables (`VAR ... RETURN`)

```text
VAR base = SUM(compra[total])
VAR costo = SUM(compra[cantidad]) * 10
RETURN DIVIDE(base - costo, base)
```

- Las variables solo pueden aparecer al inicio de una expresión (`VAR nombre = expr ... RETURN expr`).
- Se permiten varias declaraciones `VAR` consecutivas; los nombres de variable son identificadores (o identificadores entre comillas simples) y se resuelven sin distinguir mayúsculas/minúsculas.
- Cada `VAR` puede usar variables declaradas antes. La expresión del cuerpo se compila sustituyendo cada variable por su SQL.
- Un identificador suelto que no sea variable ni función produce error (`identificador inesperado ...`); las columnas siempre se referencian como `entidad[columna]` y las medidas como `[medida]`.

---

## 4. Documento de consulta

Gramática de un documento Metrx:

```text
consulta   := [ DEFINE ( MEASURE nombre_medida '=' expr )+ ]
              EVALUATE expr_tabla
              [ ORDER BY item_orden ( ',' item_orden )* ] EOF

nombre_medida := '[' nombre ']'
               | identificador_o_cadena
               | ( identificador_o_cadena ) '[' nombre ']'

item_orden := expr [ ASC | DESC ]     // ASC por defecto
```

### 4.1. `DEFINE MEASURE`

Añade medidas locales a la consulta. Formas aceptadas:

```text
DEFINE
  MEASURE [ticket] = DIVIDE(SUM(compra[total]), COUNTROWS(compra))
  MEASURE compra gasto_pan = CALCULATE(SUM(compra[total]), producto[nombre] = "Pan")
  MEASURE gasto_pan = CALCULATE(SUM(compra[total]), producto[nombre] = "Pan")
EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_pan], "Ticket", [ticket])
```

- `DEFINE` es opcional; si aparece, debe contener al menos un `MEASURE`.
- Una medida calificada `entidad [nombre]` o `entidad[nombre]` asocia la medida a esa entidad (se valida que exista; si no, `ENTITY_NOT_FOUND`). Las medidas no calificadas son globales de la sesión.
- Nombres duplicados en el mismo ámbito (misma entidad o globales) producen error (`DEFINE MEASURE duplicada`).
- La medida local tiene prioridad sobre una medida del modelo con el mismo nombre en la resolución de `[nombre]`.

### 4.2. `EVALUATE`

`EVALUATE` es obligatorio y debe ir seguido de una **expresión de tabla** (§5). No hay más sentencias en el documento.

### 4.3. `ORDER BY`

- Ordena el resultado de la consulta; se puede indicar `ASC` (por defecto) o `DESC`.
- Varios criterios separados por comas.
- Cada expresión se resuelve primero contra los **alias de salida** de la tabla (`[Alias]`, `Alias`, `"Alias"` o `entidad[columna]` cuyo nombre de columna coincida con un alias, sin distinguir mayúsculas). Si no coincide, se compila como expresión escalar normal.
- `TOPN` ordena antes de aplicar el límite y respeta el `ORDER BY` posterior de la consulta.

### 4.4. Errores de sintaxis

Los errores de lexer/parser tienen el código `PARSE_ERROR` con el mensaje:

```text
Metrx: línea <L>, columna <C>: <detalle>
```

y detalles `{"line": L, "column": C, "offset": O}`. En JSON-RPC responden con `-32602`, `details.code = "PARSE_ERROR"` y `details.details.{line,column,offset}`. Una consulta vacía produce `consulta de Metrx vacía`.

---

## 5. Expresiones de tabla

### 5.1. Entidad (tabla de detalle)

```text
EVALUATE compra
EVALUATE FILTER(compra, compra[total] >= 60)
```

- Una entidad como expresión de tabla devuelve las **filas de detalle** de esa entidad: todas sus columnas declaradas, con `SELECT DISTINCT` y los filtros de `FILTER` aplicados.
- La entidad de la expresión de tabla es la **entidad base** de la consulta (también se puede inferir en `SUMMARIZECOLUMNS`, ver §5.4).

### 5.2. `FILTER(tabla, condición)`

- En el nivel superior y dentro de `SUMMARIZE`, `FILTER` solo puede envolver una **entidad** o otro `FILTER` de entidad:

  ```text
  FILTER(compra, compra[total] >= 60)
  FILTER(FILTER(compra, compra[total] >= 60), producto[nombre] = "Pan")
  ```

  Los predicados se combinan con `AND` en el `WHERE` de la consulta.

- La condición debe ser una **expresión de fila**: no puede contener medidas `[medida]`, funciones de agregado (`SUM`, `COUNTROWS`, `CALCULATE`, etc.) ni llamadas a `FILTER` como valor. En caso contrario produce `la condición de filtro de Metrx debe ser una expresión de fila sin medidas ni agregados`.
- `FILTER` también es la tabla permitida en `COUNTROWS`, `SUMX`, `AVERAGEX`, `MINX` y `MAXX` (incluido `FILTER(entidad, ...)` anidado).

### 5.3. `SUMMARIZE(tabla, ...)` y `SUMMARIZECOLUMNS(...)`

```text
SUMMARIZECOLUMNS(
  producto[nombre],                    // dimensiones (referencias entidad[columna])
  "Gasto", [gasto_total],              // pares "Nombre", expresión
  "Ticket", [ticket_metrx]
)

SUMMARIZE(
  FILTER(compra, compra[total] >= 60),
  producto[nombre],
  "Gasto", SUM(compra[total])
)
```

- `SUMMARIZECOLUMNS` infiere la entidad base a partir de las referencias de todos sus argumentos. `SUMMARIZE` recibe como primer argumento la entidad base o un `FILTER` sobre ella.
- Los argumentos iniciales hasta el primer literal de texto son **dimensiones** y deben ser referencias `entidad[columna]` (no expresiones arbitrarias). A partir del primer texto, los argumentos se leen como pares `"Nombre", expresión`; el nombre no puede estar vacío.
- Debe haber al menos una dimensión o un par medida; si falta el segundo elemento de un par o hay un argumento de dimensión después de los pares, se produce error de sintaxis/consulta.
- Los alias de salida son: para dimensiones, el nombre de la columna (`producto[nombre]` → columna `nombre`); para medidas, el texto entre comillas. No se permiten alias duplicados (sin distinguir mayúsculas).
- Resultado: `SELECT` de dimensiones y medidas con `GROUP BY` sobre las dimensiones; si no hay dimensiones, una única fila agregada. Si hay dimensiones y medidas, se agrupa por las dimensiones.

### 5.4. Inferencia de la entidad base

- Si la expresión de tabla es una entidad, `FILTER(entidad, ...)`, `SUMMARIZE(entidad, ...)` o `TOPN(n, tabla, ...)`, la entidad base es la de esa tabla (debe coincidir con la entidad que resuelva la fuente; si no, error).
- En `SUMMARIZECOLUMNS`, se recogen las entidades referenciadas por columnas, medidas del modelo (dueño de la medida) y medidas de `DEFINE`/Metrx (siguiendo sus referencias). Se elige como base el primer candidato (primero dueños de medidas, luego entidades referenciadas) que tenga camino de joins a todas las entidades referenciadas.
- Si no hay referencias suficientes: `no se pudo inferir la entidad base...`. Si ninguna entidad conecta todas las referencias: `JOIN_IMPOSSIBLE`.

### 5.5. `TOPN(n, tabla, expresión [, orden])`

```text
TOPN(3, SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total]), [Gasto], DESC)
```

- `n` debe ser un **literal entero positivo** (`3`, no `3.0`, no una expresión); si no, error.
- `tabla` es una expresión de tabla; `expresión` se resuelve contra los alias de esa tabla (o se compila como expresión).
- `orden` es opcional; por defecto `DESC`:
  - `ASC` / `DESC` (identificador o texto, sin distinguir mayúsculas)
  - `0` = `DESC`, `1` = `ASC`
  - `TRUE` = `ASC`, `FALSE` = `DESC`
- El límite es el menor entre `n` y el límite que ya tuviera la tabla; el orden de `TOPN` se antepone al `ORDER BY` existente.
- En `ORDER BY` de la consulta el criterio final se añade después al `ORDER BY` generado.

---

## 6. Funciones

Los nombres de función no distinguen mayúsculas/minúsculas. Los recuentos de argumentos son estrictos salvo que se indique «al menos».

### 6.1. Escalares y lógicas

| Función | Args | Comportamiento |
|---------|------|----------------|
| `BLANK()` | 0 | Devuelve `NULL`. |
| `DATE(año, mes, día)` | 3 | Solo literales enteros; valida fecha de calendario real y genera un parámetro `YYYY-MM-DD`. |
| `IF(cond, entonces [, si_no])` | 2–3 | `CASE WHEN cond THEN entonces ELSE si_no END`; `si_no` por defecto `NULL`. |
| `SWITCH(expr, valor1, res1, ..., [defecto])` | ≥3 | `CASE expr WHEN valor1 THEN res1 ... [ELSE defecto] END`; con un número impar de argumentos tras `expr`, el último es el valor por defecto. |
| `DIVIDE(a, b [, alt])` | 2–3 | División segura: si `b` es `0` o `NULL` devuelve `alt` (por defecto `NULL`); si no, `a` convertido a `float` / `b`. |
| `IFERROR(valor, alt)` | 2 | `CASE WHEN valor IS NULL THEN alt ELSE valor END` (en la fase 1 trata `NULL` como error; no captura errores del motor SQL). |
| `ISBLANK(valor)` | 1 | `valor IS NULL`. |
| `ABS(valor)` | 1 | `ABS(valor)`. |
| `ROUND(valor [, decimales])` | 1–2 | `decimales` por defecto `0`; en Postgres hace `ROUND(CAST(valor AS NUMERIC), decimales)`, en el resto `ROUND(valor, decimales)`. |
| `CONCATENATE(a, b)` | 2 | Igual que `a & b` (ver §3.2). |
| `COALESCE(a, b, ...)` | ≥1 | `COALESCE(...)`. |

### 6.2. Agregados

| Función | Args | Comportamiento |
|---------|------|----------------|
| `SUM(x)` | 1 | `SUM(x)` (con el filtro de agregación de `CALCULATE` si aplica). |
| `AVERAGE(x)`, `AVG(x)` | 1 | `AVG(x)`. |
| `MIN(x)` | 1 | `MIN(x)`. |
| `MAX(x)` | 1 | `MAX(x)`. |
| `COUNT(x)`, `COUNTA(x)` | 1 | Ambos compilan a `COUNT(x)`. |
| `DISTINCTCOUNT(x)` | 1 | `COUNT(DISTINCT x)`. |
| `COUNTROWS(tabla)` | 1 | Cuenta filas distintas de `tabla` (entidad o `FILTER(entidad, ...)`) usando la clave primaria: campo `id` si existe; si no, el campo visible de la entidad. Aplica las condiciones de `FILTER` como `COUNT(DISTINCT CASE WHEN ... THEN pk ELSE NULL END)`. |
| `SUMX(tabla, expr)`, `AVERAGEX(tabla, expr)`, `MINX(tabla, expr)`, `MAXX(tabla, expr)` | 2 | Iteran `tabla` (entidad o `FILTER`) y agregan `CASE WHEN condiciones THEN expr ELSE NULL END` con `SUM`, `AVG`, `MIN` o `MAX`. La `expr` **no puede contener medidas ni agregados**. |

Notas:

- `SUM`, `AVERAGE`/`AVG`, `MIN`, `MAX`, `COUNT`/`COUNTA`, `DISTINCTCOUNT` y los iteradores `*X` requieren exactamente 1 o 2 argumentos según la tabla; usar otro número produce error (`... espera N argumento(s)`).
- No hay `COUNTBLANK`, `STDEV`, `VAR.P`, `MEDIAN`, etc. en la fase 1.

### 6.3. `CALCULATE` y `ALL`

```text
CALCULATE(expresión [, filtro_fila | ALL(entidad) | ALL(entidad[columna])]...)
```

- Requiere al menos 1 argumento; los argumentos adicionales son filtros.
- Un filtro de fila es una condición booleana sin medidas ni agregados (se comprueba con la misma lista de funciones de agregado y referencias `[medida]`).
- Los filtros de fila de `CALCULATE` se acumulan con los filtros externos y se aplican a las funciones de agregación de la expresión como `CASE WHEN (filtro) THEN arg ELSE NULL END` (también dentro de `SUMX`, `COUNTROWS`, etc.). Funciona tanto con expresiones Metrx como con medidas SQL expandidas (se envuelven sus agregados).
- `ALL(entidad)` o `ALL(entidad[columna])` solo se acepta como argumento de filtro de `CALCULATE`; fuera de ahí produce `ALL solo se soporta como filtro dentro de CALCULATE`.
- Semántica de `ALL` en fase 1:
  - Con `ALL(entidad)` (sin columna) la expresión se recalcula en una subconsulta escalar sin agrupación y **sin los filtros de consulta** (`FILTER` de la consulta) que afecten a esa entidad; los filtros de `CALCULATE` y demás filtros de consulta se conservan.
  - `ALL(entidad[columna])` se acepta sintácticamente; en la fase 1 no elimina filtros de consulta por columna, solo entra en la misma ruta de subconsulta escalar.
  - `ALL` no acepta varias entidades/columnas ni otras funciones `ALL*`.
- `CALCULATE` con `ALL` no mantiene el contexto de agrupación de dimensiones de la consulta; se usa como expresión escalar en una medida.

---

## 7. Compilación, límites y errores

### 7.1. Compilación a SQL

- El compilador reutiliza el catálogo, el grafo de relaciones (joins BFS), los dialectos (`duckdb`, `postgres`, `mysql`, `sqlite`), los placeholders parametrizados y la detección de fan-out (si una relación multiplica filas, reescribe `COUNT(*)` sobre la clave primaria de la base).
- Las columnas de entidades unidas se califican con su nombre de entidad; las dimensiones y medidas de salida usan los alias descritos en §5.
- Las consultas de detalle usan `SELECT DISTINCT`; las agregadas usan `GROUP BY` con las dimensiones.
- Los joins entre entidades de **conexiones distintas** fallan con `JOIN_IMPOSSIBLE` (`federación cross-DB no soportada`).
- Una consulta puede ser una única conexión (la de la entidad base).

### 7.2. Límites de la fase 1

- Una única entidad base por consulta.
- Sin inteligencia de tiempo (no hay `TOTALYTD`, `SAMEPERIODLASTYEAR`, tablas de fechas, etc.).
- Sin tablas calculadas ni columnas calculadas.
- Sin relaciones bidireccionales ni propagación de filtros fuera de las relaciones declaradas.
- Sin federación entre conexiones/BD.
- `CALCULATE`: filtros aditivos de fila más `ALL(entidad)`/`ALL(entidad[columna])`; sin modificadores de relación ni filtros de tabla arbitrarios.
- `FILTER`: en tabla solo entidad o `FILTER` anidado de entidad; en agregados/iteradores solo entidad o `FILTER(entidad, ...)`; nunca como expresión escalar.
- `TOPN`: `n` literal entero positivo.
- `ALL`: solo dentro de `CALCULATE`.
- Las dimensiones de `SUMMARIZE`/`SUMMARIZECOLUMNS` deben ser referencias `entidad[columna]`.
- Las medidas Metrx no se pueden usar en la ruta SQL semántica (`Engine.Query` / `query.run`): error `la métrica ... está definida como Metrx y no puede expandirse como fórmula SQL; usa una consulta de Metrx`.

### 7.3. Códigos de error

| Código | Cuándo |
|--------|--------|
| `PARSE_ERROR` | Sintaxis Metrx inválida (lexer/parser). |
| `INVALID_QUERY` | Consulta Metrx inválida: función no soportada, aridad incorrecta, alias duplicado, filtro con medida/agregado, límites de fase 1, ambigüedad de medida, etc. |
| `ENTITY_NOT_FOUND` | Entidad inexistente en una referencia, `FILTER`, `TOPN` o `DEFINE MEASURE`. |
| `FIELD_NOT_FOUND` | Columna inexistente en `entidad[columna]`. |
| `METRIC_NOT_FOUND` | `[medida]` inexistente; incluye la lista de medidas disponibles en `details`. |
| `JOIN_IMPOSSIBLE` | No hay camino de joins que una todas las referencias, o se intenta unir conexiones distintas. |
| `CONNECTION_NOT_FOUND` | Fuente/entidad sin conexión configurada o conexión declarada inexistente. |

Los errores tipados se serializan como `{code, message, details}` en la API; por JSON-RPC usan `-32602` para `PARSE_ERROR`/`INVALID_QUERY`/`INVALID_REQUEST`/`INVALID_CONFIG` y `-32000` para el resto (ver README del motor).

---

## 8. Ejemplos con el modelo de ejemplo

Modelo: `examples/recipes/models/` (entidades `compra`, `producto`, `receta`, `ingrediente`, `receta_ingrediente`; conexión `local` con CSVs de `examples/recipes/data/`).

### 8.1. `SUMMARIZECOLUMNS` con medida SQL y medida Metrx

```text
EVALUATE SUMMARIZECOLUMNS(
  producto[nombre],
  "Gasto", [gasto_total],
  "Ticket", [ticket_metrx]
)
ORDER BY [Gasto] DESC
```

- `[gasto_total]` es una medida SQL (`SUM(total)` de `compra`); `[ticket_metrx]` es una medida Metrx (`DIVIDE(SUM(compra[total]), COUNTROWS(compra))`).
- Salida: columnas `nombre`, `Gasto`, `Ticket`; ordenada por `Gasto` descendente.

### 8.2. `FILTER` de detalle

```text
EVALUATE FILTER(compra, compra[total] >= 60)
```

Devuelve las columnas de `compra` (`id`, `fecha`, `producto_id`, `cantidad`, `total`) para las filas que cumplen la condición.

### 8.3. `TOPN` y `SUMMARIZE`

```text
EVALUATE TOPN(
  3,
  SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total]),
  [Gasto],
  DESC
)
```

```text
EVALUATE SUMMARIZE(
  FILTER(compra, compra[total] >= 60),
  producto[nombre],
  "Gasto", SUM(compra[total])
)
```

### 8.4. `CALCULATE` con filtro de fila y con `ALL`

```text
EVALUATE SUMMARIZECOLUMNS(
  producto[nombre],
  "Gasto", [gasto_total],
  "GastoPan", CALCULATE([gasto_total], producto[nombre] = "Pan")
)
```

```text
EVALUATE SUMMARIZE(
  FILTER(compra, compra[total] >= 60),
  "Total", [gasto_total],
  "TotalSinFiltro", CALCULATE([gasto_total], ALL(compra))
)
```

### 8.5. `DEFINE MEASURE` y `VAR`

```text
DEFINE
  MEASURE ticket = DIVIDE(SUM(compra[total]), COUNTROWS(compra))
  MEASURE margen = VAR t = [gasto_total] RETURN DIVIDE(t * 0.15, t)
EVALUATE SUMMARIZECOLUMNS(
  producto[nombre],
  "Ticket local", [ticket],
  "Margen", [margen]
)
```

### 8.6. CLI y sidecar

```bash
# CLI: solo SQL compilado
go run ./cmd/engine-cli query --models examples/recipes/models --sql \
  --metrx 'EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total]) ORDER BY [Gasto] DESC'

# CLI: ejecutar y mostrar resultado + SQL en stderr
go run ./cmd/engine-cli query --models examples/recipes/models --show-sql \
  --metrx 'EVALUATE FILTER(compra, compra[total] >= 60)'
```

```json
{"jsonrpc":"2.0","id":1,"method":"query.metrx","params":{"query":"EVALUATE SUMMARIZECOLUMNS(producto[nombre], \"Gasto\", [gasto_total]) ORDER BY [Gasto] DESC"}}
```

La respuesta de `query.metrx` y `Engine.QueryMetrx` tiene la forma de un `Result` normal (`columns`, `rows`, `sql`, `cached`, `elapsed`/`durationMs`) con `language: "metrx"`.
