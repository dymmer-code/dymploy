Preparar un repositorio para dymploy
====================================

Esta guía lleva un repositorio desde cero hasta su primer despliegue con dymploy, gestionado desde [Dymmer](https://dymmer.com). Está escrita para la versión de dymploy con la que la lees: cada versión lleva su propia guía.

La referencia completa del fichero está en [dymploy.yaml: format reference](https://github.com/dymmer-code/dymploy/blob/main/docs/dymploy-yaml.md) (en inglés). Aquí encontrarás qué hacer, en orden, y qué significa cada mensaje.

## Cómo funciona
{: #how}

1. Haces push a la rama de la app (o pulsas **Deploy** en Dymmer).
2. dymploy, que se ejecuta en tu propia máquina, clona el repositorio y lee su `dymploy.yaml`.
3. Construye en Docker, empaqueta el resultado en un **artefacto** y lo entrega al **destino** (*target*) que nombra el fichero.
4. Dymmer muestra las construcciones, sus logs y el resultado de cada destino.

Tres cosas viven en tres sitios distintos, y un despliegue solo funciona cuando las tres coinciden:

| Dónde | Qué contiene |
|---|---|
| **El repositorio** (`dymploy.yaml`) | Cómo construir, qué empaquetar, qué ejecutar en el destino. Sin secretos, sin máquinas. |
| **El servidor donde corre dymploy** (su configuración) | Los destinos: máquina, usuario, clave y qué repositorios puede usar cada uno. |
| **Dymmer** (la app del proyecto) | Qué repositorio y rama, qué destinos, los parámetros de construcción, si despliega al hacer push. |

## Preparar el repositorio
{: #repository}

1. Crea `dymploy.yaml` en la raíz del repositorio (`version: 1` es obligatorio), o varios manifiestos en `dymploy.d/*.yaml` para monorepos.
2. Pruébalo en tu máquina antes de subir nada: mira [Pruébalo antes de subirlo](#try).
3. Súbelo a la rama que despliega la app.

El fichero es una entrada no fiable: las claves desconocidas son errores y nada puede salir del repositorio. Compruébalo cuando quieras:

```bash
dymploy validate
```

Elige el ejemplo más parecido a tu proyecto y ajústalo.

### Monorepos (`dymploy.d/*.yaml`)
{: #monorepo}

Si un repositorio contiene varios proyectos independientes (por ejemplo una aplicación web en `web/` y un blog estático en `blog/`), puedes crear un manifiesto por pipeline en `dymploy.d/*.yaml` y filtrar cuándo se ejecuta cada uno con `on`:

```yaml
version: 1

on:
  branches: [main]
  paths: ["blog/**"]

build:
  image: {from: "erlang:29"}
  steps:
    - run: echo "build blog"

artifact:
  paths: ["site/*"]

deploy:
  target: garage-kividex
  path: blog/
```

### Una release de Elixir
{: #elixir}

Se construye con Docker y se despliega como una release que sustituye a la anterior, con comprobación de salud. La release anterior se guarda al lado.

```yaml
version: 1

build:
  image:
    dockerfile: docker/Dockerfile.build   # erlang + elixir; vive en este repositorio
  env:
    MIX_ENV: prod
  cache:
    - {name: hex, path: /cache/hex}
    - {name: mix, path: /cache/mix}
  limits: {cpus: 2, memory: 2g, timeout: 20m, nofile: 65536}
  steps:
    - name: dependencies
      run: mix deps.get --only prod
    - name: release
      run: |
        mix compile
        mix release --overwrite

artifact:
  name: shop
  paths: [_build/prod/rel/shop]

deploy:
  target: production
  steps:
    - name: keep the previous release
      run: |
        rm -rf /srv/apps/shop.previous
        mv /srv/apps/shop /srv/apps/shop.previous
    - name: install
      run: |
        mkdir -p /srv/apps/shop
        tar -xzf "$DYMPLOY_ARTIFACT" -C /srv/apps/shop --strip-components=1
    - name: restart
      run: sudo systemctl restart shop
  check:
    run: curl -fsS http://127.0.0.1:4022/healthz
    attempts: 10
    interval: 3s
  steps_undo:
    - run: |
        rm -rf /srv/apps/shop
        mv /srv/apps/shop.previous /srv/apps/shop
        sudo systemctl restart shop
```

A tener en cuenta:

- Los paquetes (compiladores, git) se instalan **en el Dockerfile**, no en los pasos: los pasos se ejecutan sin privilegios.
- Las cachés van fuera de `/work`, en rutas como `/cache/...`.
- `nofile` importa para la VM de Erlang: sin él, algunos hosts dan al contenedor un límite tan alto que la VM gasta gigas solo en arrancar.
- `steps_undo` es **opcional y hay que pedirlo**: sin él, un despliegue fallido deja las cosas como están.

### Un sitio estático (Node, Vite)
{: #static}

Se construye con Node y se copia al servidor web. `VITE_API_URL` es un [parámetro de construcción](#params): se pone en Dymmer, no en el fichero.

```yaml
version: 1

build:
  image: {from: "node:22-bookworm"}
  cache:
    - {name: npm, path: /cache/npm}
  env:
    npm_config_cache: /cache/npm
  steps:
    - name: install
      run: npm ci
    - name: build
      run: npm run build

artifact:
  paths: [dist]

deploy:
  target: web
  steps:
    - name: publish
      run: |
        mkdir -p /srv/sites/example.org
        tar -xzf "$DYMPLOY_ARTIFACT" -C /srv/sites/example.org --strip-components=1
```

Cualquier variable que necesite la construcción y que **no** sea un secreto (la dirección de la API, un interruptor) va en los parámetros de construcción de la app.

Para otros tipos de proyecto (un bucket en lugar de un servidor, un contenedor, un trabajo que solo ejecuta los tests) hay un ejemplo en la [carpeta `examples/` del repositorio](https://github.com/dymmer-code/dymploy/tree/main/examples).

## El nombre del destino
{: #targets}

Lo habitual es **dejar el destino fuera** de `dymploy.yaml`: bajo `deploy:` no hay `target`, solo lo que hay que hacer. La app en Dymmer dice adónde va (su **destino**), así que el mismo fichero sirve para todos los entornos: la app de desarrollo despliega en el destino de desarrollo, la de producción en el de producción, y mezclar una rama en la otra no arrastra el destino de una a la otra.

```yaml
deploy:
  steps:
    - name: publish
      run: tar -xzf "$DYMPLOY_ARTIFACT" -C /srv/site --strip-components=1
```

Si prefieres que lo diga el fichero, `deploy.target` es solo un **nombre** (`target: production`), y debe ser uno de los destinos de la app. En cualquier caso, el nombre del destino debe existir en otros dos sitios además del fichero:

1. en la configuración del servidor donde corre dymploy (la máquina, el usuario y la clave que representa), con una regla `allow` que incluya tu repositorio y rama;
2. en el **destino** de la app en Dymmer (el bloque «dymploy» de la app), que es también el nombre que la persona acepta en el servidor.

Si uno dice algo distinto, el trabajo falla antes de construir nada, o la app se queda [pendiente de aceptación](#accept). Una ejecución que no es de una app con destinos (un push que solo permite la política, o [`dymploy try --deploy`](#try) sin `--target`) y cuyo fichero no nombra destino falla antes de construir, y lo dice. Es a propósito: quien puede subir al repositorio puede cambiar los comandos, pero no puede enviarlos a una máquina que el servidor no haya concedido. Un dymploy anterior rechaza un fichero sin destino: actualiza antes el servidor.

## Parámetros de construcción y secretos
{: #params}

|  | Parámetros de construcción | Secretos |
|---|---|---|
| Para | Valores que no son secretos: `VITE_API_URL`, un interruptor | URLs de bases de datos, claves, tokens |
| Se definen en | La app en Dymmer (un nombre y un valor por defecto) | La fuente de secretos del **destino**, en el servidor |
| Los ve | Cualquiera que vea la app | Solo el destino |
| En la construcción | Como variables de entorno | Nunca; solo en el despliegue, en `$DYMPLOY_SECRETS_FILE`, si el fichero dice `secrets: true` |

Sobre los parámetros:

- Un nombre es el de una variable (letras, dígitos y `_`, sin empezar por dígito). Los nombres que empiezan por `DYMPLOY_` están reservados.
- Al pulsar **Deploy**, Dymmer pregunta el valor de cada parámetro, con su valor por defecto. Un push (webhook) usa los valores por defecto.
- **Los nombres forman parte de lo que acepta el servidor** ([aceptación](#accept)): añadir o renombrar uno vuelve a preguntar. Cambiar un valor por defecto no.
- El historial guarda los nombres que recibió una ejecución, nunca los valores.

## Qué rama despliega y cómo
{: #refs}

- La app despliega **la rama que fijas en ella**. Un push a otra rama no hace nada; el botón **Deploy** también despliega esa rama.
- Un push la despliega por webhook. Si quieres que la app se ejecute **solo cuando alguien la lance**, marca **Desplegar solo cuando yo lo lance** en el bloque dymploy: los push se ignoran (la respuesta a GitHub sigue siendo un éxito y no se encola nada).
- Al pulsar **Deploy** aparece una ventana con los parámetros de construcción y se encola la ejecución. Puedes detenerla mientras está en cola o en marcha.

## Varios servidores
{: #servers}

Lista los destinos y se despliegan de uno en uno:

```yaml
deploy:
  targets: [api-1, api-2]
  max_parallel: 1
  steps:
    - {name: install, run: /opt/deploy/install-release}
  check: {run: /opt/deploy/check-health}
  after:
    steps:
      - {name: migrations, run_last: /opt/deploy/run-migrations}
  steps_undo:
    - run: /opt/deploy/restore-previous-release
    - run: /opt/deploy/check-health
```

- Cada paso se ejecuta en cada destino. `run_first` se ejecuta solo en el primer destino y `run_last` solo en el último, cuando el código nuevo ya está en todos. Valen en `steps` y `after`, con `max_parallel: 1`.
- **Una definición con `run_last` es un único despliegue de todos sus destinos.** Si no llega al final, los destinos ya desplegados vuelven atrás con `steps_undo`, el último primero. Para entonces su artefacto y sus secretos ya no están, así que un `steps_undo` que vuelve a la release anterior no debe necesitarlos.
- Sin `steps_undo`, no se deshace nada.
- `steps_undo` no puede revertir una migración de base de datos que ya se aplicó: escribe la migración para que la release anterior siga funcionando con el esquema nuevo.

Dymmer muestra el resultado de cada destino junto a la construcción.

## Pruébalo antes de subirlo
{: #try}

Sin webhook, sin clonar y sin el daemon, en el directorio del repositorio:

```bash
dymploy try
```

Construye en una copia desechable, con el mismo ejecutor que el daemon, y muestra el log según ocurre. Necesita Docker.

- Con parámetros: `dymploy try --params-file params.env`, un fichero de líneas `NOMBRE=VALOR`.
- Entregar también el artefacto: `dymploy try --deploy --config /etc/dymploy/config.yaml`. Se aplican las reglas `allow` del destino, con el repositorio dado por `--name` y la rama por `--ref`.

## Aceptar la app en el servidor
{: #accept}

Una app nueva **no hace nada hasta que alguien la acepta en la máquina donde corre dymploy**. Dymmer no puede hacerlo por ti, a propósito: es lo que impide que cualquiera con acceso a Dymmer despliegue en tus servidores.

Cuando la app está esperando, su página de construcciones muestra el comando exacto, listo para copiar:

```bash
dymploy apps accept APP_ID --repository github/acme/shop --branch main --environment prod --target production
```

Ejecútalo en el servidor. Lista lo que pide la app (repositorio, rama, entorno, destinos) y te pregunta por cada cosa; los flags indican lo que esperas, y se niega si algo difiere.

La app vuelve a preguntar cuando **cambia lo que puede hacer**: repositorio, rama, entorno, destinos o los **nombres** de los parámetros de construcción. Los valores por defecto y los valores no.

## Qué significa cada mensaje
{: #states}

| Ves | Qué significa | Qué hacer |
|---|---|---|
| **Pendiente de aceptación** | La app no está aceptada en el servidor, o cambió desde entonces. | Ejecuta el comando que muestra la página de construcciones. |
| **Desconectado** | Dymmer no puede llegar a dymploy. | Comprueba que el servicio está en marcha y tiene red hacia Dymmer. |
| **Los parámetros de construcción no son válidos.** | Un nombre está reservado, repetido o no permitido, o un valor es demasiado largo. | Corrige los parámetros de la app. |
| **Acceso denegado** | Tu usuario no puede desplegar esta app. | Pregunta al propietario del proyecto. |
| **La solicitud ha agotado el tiempo de espera** | dymploy no respondió a tiempo. | Inténtalo de nuevo; si sigue, mira el servidor. |
| Revisión cambiada (se muestra como pendiente) | La configuración cambió mientras aceptabas. | Acepta de nuevo. |

El resultado de cada destino:

| Estado | Significado |
|---|---|
| **Completado** | El destino se desplegó. |
| **Fallido** | Fallaron sus pasos o su comprobación. |
| **Omitido** | No se llegó a él: falló uno anterior. |
| **Abortado** | Alguien detuvo el trabajo. |
| **Deshecho** | Se desplegó, el despliegue en conjunto falló y `steps_undo` lo devolvió a como estaba. |
| **Deshacer fallido** | `steps_undo` también falló: este destino puede haber quedado a medias, mira el log. |

Si la construcción falla antes de desplegar, el log muestra el paso que falló. El código de salida indica dónde: 2 el fichero falta o no es válido, 4 el destino no existe o el repositorio no puede usarlo, 5 falló un paso del despliegue, 6 falló la comprobación de salud. La [referencia](https://github.com/dymmer-code/dymploy/blob/main/docs/dymploy-yaml.md) tiene la tabla completa.
