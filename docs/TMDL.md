# TMDL: formato de modelo semántico

El motor carga el modelo semántico desde **TMDL** (*Tabular Model Definition Language*): archivos `.tmdl` con declaraciones indentadas, propiedades `clave: valor`, documentación con `///` y expresiones multilínea delimitadas con triple acento grave (`` ``` ``).

> Este documento describe el **subconjunto de TMDL que implementa `semantic-engine`**. No es la especificación completa de TMDL de Microsoft: solo se interpretan las declaraciones y propiedades listadas aquí. Las declaraciones TMDL conocidas que el motor no necesita (por ejemplo `database`, `ref`, `annotation`, `perspective`, `role` o `partition`) se ignoran; una declaración desconocida en el nivel superior produce un error de sintaxis.

El lenguaje de consulta del motor es **[Metrx](./METRX.md)**. Ambos conviven: una medida TMDL puede ser SQL (`language: sql`, por defecto) o Metrx (`language: metrx`).

---

## 1. Carga del modelo

### 1.1. Archivos y directorios

- `ModelsPath` puede ser un **directorio** o un **archivo `.tmdl`**.
- Si es un directorio, se cargan **todos** los archivos `.tmdl` de forma recursiva (la extensión no distingue mayúsculas/minúsculas), ordenados por ruta. Los subdirectorios ocultos (cuyo nombre empieza por `.`) se omiten.
- Las declaraciones de todos los archivos se combinan en un único documento lógico: una tabla puede estar en un archivo y sus relaciones en otro.
- Las rutas de los archivos son libres. El modelo de ejemplo usa esta organización:

```text
examples/recipes/models/
├── model.tmdl              # model recipes
├── connections.tmdl        # connection local
├── relationships.tmdl      # relationship ...
└── tables/
    ├── compra.tmdl
    ├── ingrediente.tmdl
    ├── producto.tmdl
    ├── receta.tmdl
    └── receta_ingrediente.tmdl
```

- Un archivo que solo contiene `model <nombre>` es TMDL válido y produce un catálogo vacío. El sidecar usa esto para arrancar sin modelo y recibir uno después con `model.reload`.
- Si `ModelsPath` no contiene ningún `.tmdl`, la carga falla con `MODEL_INVALID`.

### 1.2. Conexiones

Las conexiones pueden declararse:

- **Inline** dentro de los archivos de modelo (en cualquier archivo `.tmdl`, o anidadas en un bloque `model`).
- En un archivo externo `connections.tmdl` indicado por `ConnectionsPath` / `--connections` / `CLARIFY_CONNECTIONS`.

El archivo externo se aplica después de parsear los modelos, por lo que una conexión con el mismo nombre en `connections.tmdl` sobrescribe la declarada inline. Si se indica un `ConnectionsPath` que no existe o no es TMDL válido, la carga falla.

Si el modelo se recarga en memoria con `model.reload` y un documento TMDL (`{"tmdl": "..."}`), las conexiones que ya tenía el catálogo se conservan salvo que el documento las redefina. Las rutas relativas se buscan en el directorio de trabajo y, para cada directorio base (directorio de cada archivo de modelo y del archivo de conexiones), en ese directorio y en su directorio padre. Si la ruta aún no existe, se elige una ubicación bajo el padre del primer directorio base.

### 1.3. Conexión por defecto y fuentes

Cada tabla declara `source` con uno de estos formatos:

| Formato | Significado |
|---------|-------------|
| `tabla` | Tabla sin esquema ni conexión explícita. |
| `esquema.tabla` | Esquema y tabla; usa la conexión por defecto. |
| `conexion.tabla` | Conexión y tabla (si `conexion` existe en el catálogo). |
| `conexion.esquema.tabla` | Forma recomendada y no ambigua. |

La conexión por defecto es `local` si existe; si no, la única conexión configurada. Si hay varias y ninguna se llama `local`, la fuente debe calificar la conexión. Cuando no se indica esquema, se asume `main` para `duckdb` y `public` para `postgres`/`postgresql`.

---

## 2. Sintaxis TMDL

### 2.1. Indentación

La jerarquía se define por la indentación. Se admiten tabuladores y espacios; para comparar, un tabulador equivale a 4 espacios.

- Un nodo hijo debe tener **más** indentación que su padre.
- Los nodos hermanos deben tener la **misma** indentación; al dedentarse se cierra el bloque anterior.
- Se recomienda usar tabuladores de forma consistente, como en los ejemplos del repositorio.

```tmdl
table compra
	source: local.main.compras

	column total
		dataType: double
		description: Importe de la línea
```

Las líneas en blanco se ignoran.

### 2.2. Comentarios y documentación

- `//` al inicio de una línea (ignorando espacios) es un comentario de línea y se ignora.
- `--` **no** es comentario TMDL: solo `//`.
- `///` al inicio de una línea es documentación. Las líneas `///` consecutivas se unen con saltos de línea y se asocian a la siguiente declaración o propiedad. Si esa declaración no tiene una propiedad `description` explícita, el texto de `///` se usa como descripción (en `table`, `column`, `measure` y `segment`).
- Los comentarios `//` al final de una línea de declaración **no** se eliminan; no los uses como comentarios inline.

```tmdl
/// Catálogo de productos de la compra
table producto
	source: local.main.productos
	column nombre
		dataType: string
```

### 2.3. Propiedades y valores

Las propiedades se escriben `clave: valor`. El nombre de la clave no distingue mayúsculas/minúsculas y se normaliza quitando `_` y `-`: `dataType`, `data_type` y `datatype` son equivalentes.

- Los valores con comillas dobles admiten `\"` y `\\`; los valores con comillas simples admiten `''` para escapar una comilla simple.
- Los valores sin comillas se toman hasta el final de la línea (recortando espacios).
- Algunas propiedades de lista (`dependsOn`) aceptan valores separados por comas, con o sin corchetes: `a, b` o `[a, b]`.

### 2.4. Bloques multilínea con triple acento grave

Una expresión o valor puede escribirse entre tres acentos graves (`` ``` ``), en la misma línea o en varias. El contenido se desindenta automáticamente y se recortan las líneas vacías al inicio y al final.

````tmdl
measure margen = ```
	DIVIDE(SUM(compra[total]), COUNTROWS(compra))
	```
	language: metrx

measure nota = ```
	Expresión de ejemplo
	```
	description: ```
	Texto largo
	en varias líneas
	```
````

El bloque debe cerrarse; si no, se reporta `TMDL inválido: bloque de triple acento grave sin cerrar`.

### 2.5. Identificadores

Los nombres de conexiones, tablas, columnas, medidas y segmentos deben cumplir `^[A-Za-z_][A-Za-z0-9_]*$` (letras ASCII, números y `_`, empezando por letra o `_`). Los nombres de relaciones no se validan con esa expresión, pero se recomienda usar el mismo formato.

---

## 3. Declaraciones

Resumen de declaraciones de nivel superior:

| Declaración | Uso |
|-------------|-----|
| `model <nombre>` | Nombre lógico del modelo y bloque opcional para conexiones anidadas. |
| `connection <nombre>` | Configuración de una conexión local o remota. |
| `table <nombre>` | Tabla/entidad semántica con columnas, medidas y segmentos. |
| `relationship <nombre>` | Relación entre dos tablas (usada para joins automáticos y fan-out). |

### 3.1. `model`

```tmdl
model recipes
	description: Modelo semántico de ejemplo

	connection local
		type: duckdb
		path: "../data/recipes.duckdb"
```

- El nombre del **primer** bloque `model` del conjunto de archivos se conserva como nombre del modelo.
- Los bloques `connection` anidados se interpretan como conexiones normales.
- El resto de propiedades o hijos del bloque `model` (por ejemplo `description`) se aceptan y se ignoran; no afectan al catálogo.
- `model` es opcional: un archivo puede contener solo `table`, `relationship` o `connection`.

### 3.2. `connection <nombre>`

| Propiedad | Alias aceptados | Obligatoria | Descripción |
|-----------|-----------------|-------------|-------------|
| `type` | `tipo`, `kind` | Sí | `duckdb`, `sqlite`, `postgres`, `postgresql` o `mysql`. |
| `path` | — | Local (`duckdb`/`sqlite`) | Ruta del archivo local, o `:memory:`. |
| `host` | — | Remota | Host del servidor. |
| `port` | — | No | Puerto; por defecto `5432` (Postgres) o `3306` (MySQL). |
| `dbName` | `database`, `db` | Remota | Nombre de la base de datos. |
| `user` | `usuario` | Remota | Usuario de la base de datos. |
| `passwordEnv` | — | No | Nombre de la variable de entorno que contiene la contraseña. |
| `sslMode` | — | No | Modo SSL de Postgres; por defecto `disable`. |
| `csvDir` | — | No | Directorio con archivos `.csv` para sembrar tablas locales. |
| `seed` | — | No | Booleano aceptado por el parser (`true`/`false`, `1`/`0`, `si`/`sí`, `yes`/`no`); en la fase 1 no modifica la carga. |

**Contraseñas.** Nunca se escriben en TMDL. Se resuelven en este orden:

1. La variable indicada en `passwordEnv`.
2. `SEMANTIC_<NOMBRE_CONEXION>_PASSWORD` (nombre en mayúsculas, sustituyendo espacios, `.` y `-` por `_`).
3. `SEMANTIC_PG_PASSWORD` o `SEMANTIC_POSTGRES_PASSWORD` para Postgres; `SEMANTIC_MYSQL_PASSWORD` para MySQL.

**Conexiones locales y CSV.** En builds con `CGO_ENABLED=0` no hay driver nativo de DuckDB: tanto `duckdb` como `sqlite` se ejecutan con SQLite puro en Go (`modernc.org/sqlite`) y dialecto `sqlite`. Si se indica `csvDir`, al abrir la conexión se crea una tabla por cada archivo `<nombre>.csv` del directorio (con ese nombre de tabla) si aún no existe; las tablas existentes no se modifican. Los CSV de ejemplo viven en `examples/recipes/data/`.

```tmdl
connection local
	type: duckdb
	path: "../data/recipes.duckdb"
	csvDir: "../data"

connection ventas
	type: postgres
	host: db.example.com
	port: 5432
	dbName: ventas
	user: app
	sslMode: disable
	// La contraseña se lee de SEMANTIC_VENTAS_PASSWORD o de passwordEnv

connection inventario
	type: mysql
	host: 10.0.0.5
	port: 3306
	dbName: inventario
	user: app
```

### 3.3. `table <nombre>`

| Propiedad | Alias | Descripción |
|-----------|-------|-------------|
| `label` | `etiqueta` | Nombre visible para la UI. Si falta, se humaniza el nombre. |
| `description` | `descripcion` | Descripción visible. Si falta, se usa la documentación `///`. |
| `source` | `fuente` | Origen de datos (`conexion.esquema.tabla` o formatos de §1.3). Obligatorio. |

Hijos permitidos: `column`, `measure` y `segment`. Algunos bloques TMDL no representados (`partition`, `annotation`, `hierarchy`, `calculationgroup`, etc.) se ignoran. Una tabla debe declarar al menos una columna.

### 3.4. `column <nombre>`

| Propiedad | Alias | Descripción |
|-----------|-------|-------------|
| `dataType` | `type`, `tipo` | Tipo lógico de la columna. |
| `label` | `etiqueta` | Nombre visible. |
| `description` | `descripcion` | Descripción; si falta, se usa `///`. |

Tipos TMDL aceptados y su tipo canónico en el motor:

| Valor en TMDL | Tipo canónico |
|---------------|---------------|
| `string`, `text` | `string` |
| `int`, `int64`, `integer`, `long` | `int` |
| `float`, `double`, `decimal`, `real`, `number` | `float` |
| `date`, `dateTime` | `date` |
| `bool`, `boolean` | `bool` |

Cualquier otro valor se conserva y falla la validación (`string|int|float|date|bool`). La comparación de tipos no distingue mayúsculas/minúsculas.

```tmdl
column total
	dataType: double
	label: Total
	description: Importe total de la línea de compra
```

### 3.5. `measure <nombre> = <expresión>`

La expresión puede ir en la misma línea o en un bloque `` ``` ``. Si el bloque está presente, sustituye a la expresión en línea.

| Propiedad | Alias | Descripción |
|-----------|-------|-------------|
| `language` | `lenguaje` | `sql` (por defecto) o `metrx`. |
| `label` | `etiqueta` | Nombre visible. |
| `description` | `descripcion` | Descripción; si falta, se usa `///`. |
| `formatString` | `format`, `formato` | Formato de presentación (texto informativo; la UI lo muestra si está disponible). |
| `dependsOn` | `dependencies`, `dependencias`, `dependency`, `dependencia` | Lista de medidas de la misma tabla de las que depende. |

Reglas:

- La fórmula no puede estar vacía.
- `language` debe ser `sql` (o vacío) o `metrx`; otro valor produce error.
- Una medida SQL (`language: sql`, por defecto) se valida comprobando paréntesis balanceados, dependencias declaradas y ciclos; el motor no valida la gramática SQL completa al cargar.
- Una medida Metrx (`language: metrx`) se parsea con el parser de Metrx, se comprueban las referencias `entidad[columna]` y `[medida]` y se detectan ciclos. Su expresión es una **expresión** de Metrx (no un documento con `EVALUATE`).
- Las dependencias se detectan también de forma implícita: referencias `[medida]` en Metrx y aparición del nombre de otra medida en una fórmula SQL. `dependsOn` sirve para declararlas explícitamente; cada nombre debe existir en la tabla.
- Las medidas SQL y Metrx conviven en la misma tabla y pueden referenciarse entre sí desde Metrx. Una medida `language: metrx` no puede pedirse por la ruta SQL (`query.run` / `Engine.Query`); se usa desde una consulta Metrx.

```tmdl
measure gasto_total = SUM(total)
	label: Gasto total
	description: Suma del total de cada compra

measure ticket_promedio = SUM(total) / COUNT(DISTINCT compra.id)
	label: Ticket promedio

measure ticket_metrx = DIVIDE(SUM(compra[total]), COUNTROWS(compra))
	language: metrx
	label: Ticket promedio (Metrx)
	dependsOn: gasto_total
```

### 3.6. `segment <nombre>`

Un segmento es un filtro predefinido sobre las filas de la tabla.

| Propiedad | Alias | Descripción |
|-----------|-------|-------------|
| `condition` | `condicion`, `expression`, `expresion` | Condición SQL de fila. También puede escribirse inline: `segment nombre = condición`. |
| `label` | `etiqueta` | Nombre visible. |
| `description` | `descripcion` | Descripción; si falta, se usa `///`. |

La condición no puede ser vacía. Los segmentos se usan desde consultas semánticas SQL (`Query.Segments` / `query.run` / CLI `--segment`); no son referenciables desde Metrx en la fase 1.

```tmdl
segment rapidas
	label: Rápidas
	condition: tiempo_min <= 30
	description: Recetas de 30 minutos o menos

segment desde_2026 = fecha >= '2026-01-01'
```

### 3.7. `relationship <nombre>`

```tmdl
relationship compra_producto
	fromColumn: compra.producto_id
	toColumn: producto.id
	fromCardinality: many
	toCardinality: one
```

| Propiedad | Descripción |
|-----------|-------------|
| `fromColumn` | Columna origen en formato `tabla.columna`. Obligatoria. |
| `toColumn` | Columna destino en formato `tabla.columna`. Obligatoria. |
| `fromCardinality` | `one`/`1` o `many`/`*`. Por defecto `many`. |
| `toCardinality` | `one`/`1` o `many`/`*`. Por defecto `one`. |

La cardinalidad se traduce al tipo interno de relación:

| `fromCardinality` | `toCardinality` | Tipo interno |
|-------------------|-----------------|--------------|
| `many` | `one` | `muchos_a_uno` |
| `one` | `many` | `uno_a_muchos` |
| `one` | `one` | `uno_a_uno` |
| `many` | `many` | `muchos_a_muchos` |

La relación es dirigida de `fromColumn` a `toColumn`. Al construir el catálogo se añaden aristas en ambos sentidos para el BFS de joins; las cardinalidades determinan qué sentido multiplica filas (*fan-out*) y el resolvedor lo compensa. Ambas tablas y columnas deben existir en el modelo. Las relaciones cruzadas entre conexiones distintas fallan en tiempo de consulta (`JOIN_IMPOSSIBLE`: no hay federación cross-DB).

---

## 4. Ejemplo completo

```tmdl
// model.tmdl
model tienda
	description: Modelo de ejemplo

// connections.tmdl
connection local
	type: duckdb
	path: "../data/tienda.duckdb"
	csvDir: "../data"

// relationships.tmdl
relationship venta_producto
	fromColumn: venta.producto_id
	toColumn: producto.id
	fromCardinality: many
	toCardinality: one

// tables/producto.tmdl
table producto
	label: Producto
	description: Catálogo de productos
	source: local.main.productos

	column id
		dataType: int64
	column nombre
		dataType: string
	column precio
		dataType: double
		label: Precio de lista

	measure precio_promedio = AVG(precio)
		label: Precio promedio

// tables/venta.tmdl
table venta
	label: Venta
	source: local.main.ventas

	column id
		dataType: int64
	column fecha
		dataType: date
	column producto_id
		dataType: int64
	column cantidad
		dataType: double
	column total
		dataType: double

	measure gasto_total = SUM(total)
		label: Gasto total
	measure ticket_metrx = DIVIDE(SUM(venta[total]), COUNTROWS(venta))
		language: metrx
		label: Ticket promedio (Metrx)

	segment desde_2026 = fecha >= '2026-01-01'
```

---

## 5. Validación, errores y recarga

### 5.1. Errores de sintaxis y validación

Los errores de parseo tienen el formato:

```text
<archivo>:<línea>: TMDL inválido: <mensaje>
```

Los errores de validación se devuelven como un error `MODEL_INVALID` cuyo detalle es una lista de mensajes. Se valida:

- Conexiones: nombre válido, tipo soportado, `path` en locales, `host`/`dbname`/`user` en remotas y puerto entre 0 y 65535.
- Tablas: nombre válido, `source` presente y con formato válido, conexión existente si la fuente usa la forma de tres partes (`conexion.esquema.tabla`; las demás formas se resuelven al consultar), al menos una columna, columnas únicas, nombres y tipos válidos.
- Relaciones: origen existente, destino existente, columnas existentes y cardinalidades válidas.
- Medidas: nombres únicos y válidos, fórmula no vacía, lenguaje válido, sintaxis Metrx y referencias válidas cuando aplica, dependencias existentes y ausencia de ciclos.
- Segmentos: nombres únicos y válidos y condición no vacía.

Las tablas declaradas con el mismo nombre en dos archivos producen error (`entidad duplicada`). Las conexiones con el mismo nombre se sobrescriben: las inline del modelo sobre las retenidas (p. ej. en una recarga), y las del archivo externo sobre las inline (§1.2).

### 5.2. Recarga en caliente

- `Engine.Reload()` / `model.reload` sin `tmdl` relee `ModelsPath` y `ConnectionsPath` desde disco.
- `Engine.ReloadTMDL(texto)` / `model.reload` con `{"tmdl": "..."}` valida el documento como un único archivo virtual llamado `<editor>`. Conserva las conexiones actuales y usa como directorio base el primer directorio de modelo existente.
- En ambos casos la respuesta es `ReloadResult`: `{"ok": true, "entities": N}` o `{"ok": false, "error": "...", "errors": ["..."]}`. Un TMDL inválido **no** es un error JSON-RPC: devuelve `ok: false` y el catálogo anterior permanece intacto.
- Si la recarga es válida, se reconstruye el catálogo, se actualizan conexiones y se limpia la caché semántica.
- El editor TMDL de la app de escritorio concatena todos los `.tmdl` de `examples/recipes/models` en un único documento (separados por comentarios `// --- ruta ---`) y lo envía en `model.reload`.

---

## 6. Relación con Metrx

- Una medida `language: sql` se expande como SQL dentro de las consultas semánticas SQL y también puede usarse desde Metrx (`[medida]`, `CALCULATE`, etc.).
- Una medida `language: metrx` contiene una expresión Metrx y solo se usa desde consultas Metrx.
- Las consultas Metrx (`EVALUATE ...`) no se escriben en TMDL: se envían por la API, la CLI (`--metrx`) o `query.metrx`.

Consulta la referencia completa del lenguaje en **[METRX.md](./METRX.md)**.
