<p align="center">
  <a href="https://demo.githubim.com/?lang=es">
    <img src="../../resources/readme/wukongim-hero.webp" alt="WuKongIM — Un solo binario. Todo tu núcleo de mensajería en tiempo real." width="100%">
  </a>
</p>

<h2 align="center">Un solo binario. Todo tu núcleo de mensajería en tiempo real.</h2>

<p align="center">
  Motor de mensajería en tiempo real de código abierto y autoalojado para <strong>chat, streaming de IA, flujos de agentes, soporte al cliente, salas en vivo e IoT</strong>.<br>
  Almacenamiento Pebble integrado, clúster Raft de 256 slots y observabilidad embebida — <strong>sin necesidad de MySQL, Redis, Kafka ni Etcd.</strong>
</p>

<p align="center">
  <a href="https://github.com/WuKongIM/WuKongIM/releases/tag/v3.4.6"><img src="https://img.shields.io/badge/release-v3.4.6-2EA44F?style=flat-square" alt="v3.4.6"></a>
  <a href="https://github.com/WuKongIM/WuKongIM/stargazers"><img src="https://img.shields.io/github/stars/WuKongIM/WuKongIM?style=flat-square&color=FF7E52&logo=github" alt="GitHub Stars"></a>
  <a href="../../go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+"></a>
  <a href="https://pkg.go.dev/github.com/WuKongIM/WuKongIM"><img src="https://pkg.go.dev/badge/github.com/WuKongIM/WuKongIM.svg" alt="Go Reference"></a>
  <a href="https://goreportcard.com/report/github.com/WuKongIM/WuKongIM"><img src="https://goreportcard.com/badge/github.com/WuKongIM/WuKongIM?style=flat-square" alt="Go Report Card"></a>
  <a href="https://app.codecov.io/gh/WuKongIM/WuKongIM"><img src="https://codecov.io/gh/WuKongIM/WuKongIM/graph/badge.svg?style=flat-square" alt="Codecov"></a>
  <a href="https://docs.githubim.com/en/server/deployment/docker/"><img src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?style=flat-square&logo=docker&logoColor=white" alt="Docker multiarquitectura"></a>
  <a href="../../LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue?style=flat-square" alt="Apache 2.0"></a>
  <a href="https://demo.githubim.com/?lang=es"><img src="https://img.shields.io/badge/Live%20Demo-15%20Scenarios-FF6B42?style=flat-square" alt="15 demos en vivo"></a>
  <a href="https://docs.githubim.com/en/server/benchmarks/"><img src="https://img.shields.io/badge/Benchmarks-v3.4.5%20Audited-0E8A16?style=flat-square" alt="v3.4.5 Audited Benchmarks"></a>
</p>

<p align="center">
  <a href="https://demo.githubim.com/?lang=es"><strong>Probar 15 demos en vivo ↗</strong></a> ·
  <a href="https://docs.githubim.com/en/server/benchmarks/"><strong>Benchmarks (v3.4.5) ↗</strong></a> ·
  <a href="#inicio-rápido-en-30-segundos">Inicio rápido</a> ·
  <a href="#por-qué-wukongim">Arquitectura</a> ·
  <a href="https://docs.githubim.com/en/">Documentación</a> ·
  <a href="https://docs.githubim.com/v3">Lanzamiento v3.0.0</a>
</p>

<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="../../README_CN.md">简体中文</a> ·
  <a href="./README.zh-TW.md">繁體中文</a> ·
  <a href="./README.ja.md">日本語</a> ·
  <a href="./README.ko.md">한국어</a> ·
  <strong>Español</strong> ·
  <a href="./README.pt-BR.md">Português</a> ·
  <a href="./README.ru.md">Русский</a>
</p>

> [!TIP]
> - **¿Desarrollas con agentes de IA (Claude Code, Codex, Cursor)?** Instala la Skill oficial (`npx skills add WuKongIM/WuKongIM --skill wukongim-dev`), inicia un clúster de un solo nodo de 256 slots con `wukongim dev`, o apunta tu agente a [`llms.txt`](https://docs.githubim.com/llms.txt) y a la [guía de integración con IA](https://docs.githubim.com/en/guide/integration/ai-agents/).
> - **WuKongIM v3.0.0 ya está disponible de forma general (GA).** ¿Actualizas desde v2 o una beta anterior de v3? Consulta la [guía de actualización y migración offline](https://docs.githubim.com/en/server/operations/upgrade-and-migration/) (`wkcli migrate`).

---

## Míralo en acción

Explora **quince escenarios completos de extremo a extremo** ejecutándose en un clúster real de WuKongIM en **[demo.githubim.com](https://demo.githubim.com/?lang=es)** — sin instalación y sin clave de API de LLM. Haz clic en cualquier vista previa para probarlo directamente en tu navegador.

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/streamdemo/?lang=es"><img src="../../resources/readme/stream-demo.webp" alt="Demo de respuestas de IA en streaming" width="100%"></a><br>
      <strong>Respuestas de IA en streaming</strong> · <a href="https://demo.githubim.com/streamdemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/streamdemo/README.md">Código fuente</a><br>
      Salida incremental de LLM sobre canales duraderos con cancelación en curso, límites de error y recuperación tras reconexión.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/agentdemo/?lang=es"><img src="../../resources/readme/agent-demo.webp" alt="Demo de asistente de tareas con Agent y aprobación humana" width="100%"></a><br>
      <strong>Asistente de tareas Agent</strong> · <a href="https://demo.githubim.com/agentdemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/agentdemo/README.md">Código fuente</a><br>
      Trazas en vivo de llamadas a herramientas, tarjetas de aprobación human-in-the-loop, pausa y cancelación — sincronizadas entre dispositivos y auditadas de forma duradera.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/supportdemo/?lang=es"><img src="../../resources/readme/support-demo.webp" alt="Demo de mesa de soporte con IA y transferencia a humano" width="100%"></a><br>
      <strong>Mesa de soporte al cliente</strong> · <a href="https://demo.githubim.com/supportdemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/supportdemo/README.md">Código fuente</a><br>
      Primera respuesta con IA y transferencia fluida a agentes humanos, conservando todo el contexto del visitante en canales aislados.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/livedemo/?lang=es"><img src="../../resources/readme/live-demo.webp" alt="Demo de sala en vivo y comentarios flotantes" width="100%"></a><br>
      <strong>Sala en vivo y comentarios en directo</strong> · <a href="https://demo.githubim.com/livedemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/livedemo/README.md">Código fuente</a><br>
      Comentarios transitorios en tiempo real, ráfagas de «me gusta», avisos fijados del anfitrión, silenciamiento por sala y recuperación de instantáneas al reconectar.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/mqttdemo/?lang=es"><img src="../../resources/readme/mqtt-demo.webp" alt="Demo de tienda inteligente MQTT 5 IoT e IM" width="100%"></a><br>
      <strong>Tienda inteligente MQTT 5 (IoT × IM)</strong> · <a href="https://demo.githubim.com/mqttdemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/mqttdemo/README.md">Código fuente</a><br>
      Alertas de congeladores, comandos remotos, acuses QoS 1, cola de sesiones offline y colaboración IM directa entre colegas en un mismo clúster.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/demo/?lang=es"><img src="../../resources/readme/chat-demo-en.png" alt="Demo de chat directo y grupal" width="100%"></a><br>
      <strong>Chat directo y grupal</strong> · <a href="https://demo.githubim.com/demo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/chatdemo/README.md">Código fuente</a><br>
      Entrega ordenada, edición de mensajes, sesiones multidispositivo y recuperación de historial offline (también adaptable a <a href="../../resources/readme/chat-demo-mobile-cn.webp">móvil</a>).
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/swarmdemo/?lang=es"><img src="../../resources/readme/swarm-demo.webp" alt="Demo de coordinación Multi-Agent Swarm" width="100%"></a><br>
      <strong>Multi-Agent Swarm</strong> · <a href="https://demo.githubim.com/swarmdemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/swarmdemo/README.md">Código fuente</a><br>
      Coordinación grupal multiagente (<code>ChannelType 12</code>) con activación selectiva, relevo <code>stream.finish</code>, hilos derivados (Threads) y protección contra bucles.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/multidevicedemo/?lang=es"><img src="../../resources/readme/multidevice-demo.webp" alt="Demo de sincronización multidispositivo y expulsión" width="100%"></a><br>
      <strong>Sincronización multidispositivo y expulsión</strong> · <a href="https://demo.githubim.com/multidevicedemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/multidevicedemo/README.md">Código fuente</a><br>
      Sincronización entre móvil, PC y múltiples pestañas Web Slave, expulsión entre Master del mismo tipo, revocación por sesión/dispositivo y puesta al día offline.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/webhookdemo/?lang=es"><img src="../../resources/readme/webhook-demo.webp" alt="Demo de moderación con Webhook y push offline" width="100%"></a><br>
      <strong>Moderación con Webhook y push offline</strong> · <a href="https://demo.githubim.com/webhookdemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/webhookdemo/README.md">Código fuente</a><br>
      <code>msg.before_send</code> verificado con HMAC para permitir, censurar/reescribir o rechazar con código propio, más push idempotente <code>msg.offline</code> y eventos de estado de sesión.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/collabdemo/?lang=es"><img src="../../resources/readme/collab-demo.webp" alt="Demo de colaboración en equipo y evolución de mensajes" width="100%"></a><br>
      <strong>Colaboración en equipo y evolución de mensajes</strong> · <a href="https://demo.githubim.com/collabdemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/collabdemo/README.md">Código fuente</a><br>
      Edición de mensajes in situ con bloqueo optimista <code>409</code>, hilos derivados <code>t1/2</code> y reacciones y tarjetas de aprobación en tiempo real mediante Event Lane.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/groupguarddemo/?lang=es"><img src="../../resources/readme/groupguard-demo.webp" alt="Demo de gobernanza de grupos y límites de privacidad" width="100%"></a><br>
      <strong>Gobernanza de grupos y privacidad</strong> · <a href="https://demo.githubim.com/groupguarddemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/groupguarddemo/README.md">Código fuente</a><br>
      Aislamiento del historial previo al ingreso con <code>JoinSeq</code>, borrado irreversible con <code>DeletedToSeq</code>, lista blanca de anuncios, silencio, lista negra y bloqueos.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/cmddemo/?lang=es"><img src="../../resources/readme/cmd-demo.webp" alt="Demo de comandos SyncOnce CMD y push silencioso" width="100%"></a><br>
      <strong>SyncOnce CMD y push silencioso</strong> · <a href="https://demo.githubim.com/cmddemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/cmddemo/README.md">Código fuente</a><br>
      Comandos fiables <code>sync_once=1</code> con System UID, reproducción ordenada offline y ACK, contraste transitorio <code>no_persist=1</code> y cero contaminación de la bandeja de chat.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/whiteboarddemo/?lang=es"><img src="../../resources/readme/whiteboard-demo.webp" alt="Demo de pizarra colaborativa en tiempo real" width="100%"></a><br>
      <strong>Pizarra colaborativa en tiempo real</strong> · <a href="https://demo.githubim.com/whiteboarddemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/whiteboarddemo/README.md">Código fuente</a><br>
      Colaboración en tiempo real de doble capa: cursores y vistas previas transitorias con <code>no_persist=1</code> (0 persistidos) más trazos vectoriales duraderos ordenados por <code>message_seq</code> y recuperación offline.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/calldemo/?lang=es"><img src="../../resources/readme/call-demo.webp" alt="Demo de señalización de llamadas de audio y video" width="100%"></a><br>
      <strong>Señalización de llamadas de audio/video</strong> · <a href="https://demo.githubim.com/calldemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/calldemo/README.md">Código fuente</a><br>
      Señalización WebRTC/VoIP de producción: sondeo <code>/user/onlinestatus</code>, timbrado simultáneo en móvil + PC (<code>no_persist=1</code>), detención instantánea entre dispositivos (<code>sync_once=1</code>) y tarjetas duraderas de llamada.
    </td>
  </tr>
  <tr>
    <td colspan="2" valign="top">
      <a href="https://demo.githubim.com/tracedemo/?lang=es"><img src="../../resources/readme/trace-demo.webp" alt="Demo de rayos X de traza de mensajes y diagnósticos" width="100%"></a><br>
      <strong>Rayos X de traza de mensajes y diagnósticos</strong> · <a href="https://demo.githubim.com/tracedemo/?lang=es">Demo en vivo ↗</a> · <a href="../../demo/tracedemo/README.md">Código fuente</a><br>
      Inyecta encabezados hexadecimales de 32 caracteres <code>X-WK-Trace-ID</code> para inspeccionar líneas de tiempo en microsegundos de Pebble WAL y quórum (<code>/debug/diagnostics/trace</code>), agrupación Group-Commit, prueba de rechazo previo al almacenamiento por lista negra (<code>reason=4</code>), búsqueda inversa por <code>client_msg_no</code>, topología Raft de 256 slots y telemetría en vivo de <code>/top/v1/snapshot</code>.
    </td>
  </tr>
</table>

---

## ¿Por qué WuKongIM?

La mayoría de los equipos terminan pagando facturas recurrentes por MAU en SaaS con dependencia de proveedor, o ensamblando MySQL, Redis, Kafka, Etcd, workers de sincronización propios y stacks de monitorización solo para ofrecer mensajería fiable.

**WuKongIM concentra todo el núcleo de mensajería en un único binario de Go autoalojado.**

<p align="center">
  <img src="../../resources/readme/architecture-en.svg" alt="Arquitectura de binario único de WuKongIM v3 — cero dependencias externas" width="100%">
</p>

### Diseñado para escala de producción

| Pilar | Qué obtienes listo para usar |
| --- | --- |
| **Cero middleware externo** | Almacenamiento de mensajes y metadatos con Pebble integrado, replicación Raft y respaldo/restauración en línea. Sin base de datos, caché ni cola de mensajes que operar. |
| **Modelo único de clúster (1 → N)** | Un **clúster de un solo nodo** ejecuta exactamente la misma ruta Raft de 256 hash slots que un clúster multinodo. Añade o drena nodos en línea sin reescribir la lógica de negocio. |
| **Listo para grupos de 100k miembros** | Gateway multinúcleo `gnet`, colas acotadas con contrapresión, Channel Authority Promises duraderas y entrega ordenada por canal con sincronización offline. |
| **Nativo para IA y multiprotocolo** | WKProto binario (TCP / WS / WSS), JSON-RPC, streams incrementales de IA duraderos (`POST /message/event`), MQTT 5 (vista previa), HTTP API y Webhooks síncronos `before_send`. |
| **Extensible y observable** | Plugins `.wkp` en sandbox con recarga en caliente, Web Manager embebido, Prometheus incluido, CLI unificada `wkcli` (`top`, `bench`, `db`, `migrate`) y Operations MCP de solo lectura. |
| **100% de propiedad** | Licencia Apache 2.0. Tu aplicación conserva el control total sobre la interfaz, cuentas, permisos y datos. |

### Rendimiento en la nube auditado en vivo (`v3.4.5`)

<p align="center">
  <a href="https://docs.githubim.com/en/server/benchmarks/">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="../images/benchmarks/benchmark-overview-en-dark.svg">
      <source media="(prefers-color-scheme: light)" srcset="../images/benchmarks/benchmark-overview-en-light.svg">
      <img src="../images/benchmarks/benchmark-overview-en-dark.svg" alt="WuKongIM v3.4.5 Audited Alibaba Cloud Cluster Benchmark" width="100%">
    </picture>
  </a>
</p>

<p align="center">
  <a href="https://docs.githubim.com/en/server/benchmarks/">
    <img src="../images/benchmarks/shot-1m-connections.webp" alt="WuKongIM v3.4.5 Live Web Manager & Benchmark Terminal (1,000,000 Live Connections)" width="100%">
  </a><br>
  <sub>▶ Captura real en Alibaba Cloud (3 × 16 vCPU / 62 GiB / 1024 GiB ESSD PL2 + 4 nodos de carga dedicados). Haz clic para ver el video en vivo del clúster y la tabla de servidores por DAU.</sub>
</p>

| Métrica clave de decisión | Resultado real en Alibaba Cloud (`v3.4.5`) |
| --- | --- |
| **Conexiones simultáneas reales** | **`1,000,000` TCP** (`333,333`/nodo · `6.2%` CPU de heartbeat) y **`300,000` WebSocket** — `0` errores |
| **Rendimiento sostenido del clúster** | **`35,000.0 msg/s`** (3 réplicas Raft `fsync`, 1 KiB alta entropía; pico `42,444.8/s`) · **`94,557.9 msg/s`** (`no_persist=1` señalización) |
| **Latencia de entrega extremo a extremo** | **`11.0 ms` `RECV P99`** — entrega directa tras confirmación Raft con **0 mensajes perdidos** |
| **Aislamiento de grupo 100k y Multi-Agent** | Fanout en grupo de 100k miembros (**`12,220.0 RECV/s`**) mueve el P99 del chat 1v1 en solo **`+18.9 ms`**; `AgentGroup` reduce el fanout en **`98.0%`** |
| **Failover `kill -9` y ahorro de nube** | Recuperación ante `SIGKILL` del líder en **`4.6s`** (**0 pérdidas**); un solo binario ahorra **más del 55% en servidores** frente a MySQL + Redis + Kafka |

> Mira el **video en vivo del clúster**, consulta la **Tabla de servidores por DAU** o reprodúcelo en 30 minutos (~$3.50): [Benchmarks y dimensionamiento](https://docs.githubim.com/en/server/benchmarks/) · [Gráficos y capturas](https://docs.githubim.com/en/server/benchmarks/results/) · [Reproducir en 30 min](https://docs.githubim.com/en/server/benchmarks/reproduce/) · [Evidencia auditada (`.tar.zst`)](https://docs.githubim.com/benchmarks/public-bench-v3.4.5.tar.zst)

---

## Inicio rápido en 30 segundos

Elige la forma más rápida de levantar un **clúster de un solo nodo** (incluye 256 hash slots, Manager embebido y Chat Demo):

### Opción 1: Paquete Linux (APT / DNF)

Repositorios estables firmados para **Ubuntu 24.04**, **Debian 13**, **Rocky Linux 9**, **AlmaLinux 9** y **RHEL 9** (`amd64/x86_64`). No requiere instalar Go.

```bash
# Ubuntu / Debian (ver abajo para Rocky / Alma / RHEL 9)
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo apt update && sudo apt install -y wukongim

# Inicializar configuración segura (guarda la contraseña de Manager mostrada), iniciar y verificar
sudo wukongim init
sudo systemctl enable --now wukongim
curl --fail http://127.0.0.1:5001/readyz
```

Una vez devuelto `{"ready":true}`, abre **Chat Demo** en `http://127.0.0.1:5001/demo/?lang=en` y **Manager** en `http://127.0.0.1:5301`.

<details>
<summary><strong>Comandos para Rocky / Alma / RHEL 9 y túnel SSH remoto</strong></summary>

```bash
# Rocky Linux / AlmaLinux / RHEL 9
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo dnf -y --disablerepo='*' --enablerepo=wukongim-stable makecache --refresh
sudo dnf install -y wukongim
sudo wukongim init && sudo systemctl enable --now wukongim
```

La configuración predeterminada escucha en loopback (`127.0.0.1`). Para acceder desde tu equipo mediante SSH:

```bash
ssh -N -L 5001:127.0.0.1:5001 -L 5200:127.0.0.1:5200 -L 5301:127.0.0.1:5301 user@server-ip
```

Consulta la [guía de despliegue en Linux](https://docs.githubim.com/en/server/deployment/linux/) y la [guía de clúster multinodo](https://docs.githubim.com/en/server/deployment/multi-node/).

</details>

### Opción 2: Docker (`linux/amd64` y `linux/arm64`)

Digest canónico idéntico publicado en **GHCR**, **Docker Hub** y **Alibaba Cloud Registry**, con Prometheus incluido.

```bash
cat > wukongim.toml <<'EOF'
[node]
id = 1
data_dir = "/var/lib/wukongim"
[api]
listen_addr = "0.0.0.0:5001"
[manager]
listen_addr = "0.0.0.0:5301"
auth_on = true
jwt_secret = "replace-with-a-random-64-character-secret-before-production-use!"
users = [{ username = "admin", password = "change-me-now", permissions = [{ resource = "*", actions = ["*"] }] }]
EOF

docker run -d --name wukongim --restart unless-stopped \
  -p 127.0.0.1:5001:5001 -p 5100:5100 -p 5200:5200 -p 127.0.0.1:5301:5301 \
  -v "$PWD/wukongim.toml:/etc/wukongim/wukongim.toml:ro" \
  -v wukongim-data:/var/lib/wukongim \
  ghcr.io/wukongim/wukongim:3.0.0
```

> Réplica para China continental (mismo digest): `registry.cn-shanghai.aliyuncs.com/wukongim/wukongim:3.0.0`. Configuración completa y notas para Linux sin root (`10001:10001`) en la [guía de Docker](https://docs.githubim.com/en/server/deployment/docker/).

<details>
<summary><strong>Opción 3: Ejecutar las 15 demos interactivas localmente desde el código fuente</strong></summary>

Requiere **Go 1.26+**, **Node.js 22.12+ (o 20.19+)** y **npm** (usa un modelo simulado integrado — sin necesidad de clave de API):

```bash
git clone https://github.com/WuKongIM/WuKongIM.git
cd WuKongIM
node demo/start.mjs
```

Inicia un clúster local de un solo nodo con 256 slots junto con los quince backends de demo en loopback y abre automáticamente el inicio de demos. Pasa `--no-open` para entornos sin navegador; pulsa `Ctrl+C` para detener. Consulta la [guía del lanzador](../../demo/README.md).

</details>

---

## 10 líneas para tu primer mensaje en tiempo real

WuKongIM permanece limpiamente desacoplado de tu lógica de negocio: tu backend autentica usuarios y llama a la **API HTTP de WuKongIM**; tus clientes se conectan directamente al **Gateway de WuKongIM** mediante nuestros SDKs.

**1. Conectar y escuchar en el cliente (`easyjssdk`)**

```ts
import { WKIM, WKIMChannelType, WKIMEvent } from 'easyjssdk';

// Obtén { uid, token, websocketUrl } desde tu propio backend autenticado
const im = WKIM.init(bootstrap.websocketUrl, {
  uid: bootstrap.uid,
  token: bootstrap.token,
  deviceFlag: 1,
});

im.on(WKIMEvent.Message, (msg) => console.log('Message:', msg.payload));
im.on(WKIMEvent.CustomEvent, (ev) => console.log('AI stream chunk:', ev));

await im.connect();
await im.send('bob', WKIMChannelType.Person, { type: 1, content: 'Hello from WuKongIM!' });
```

**2. Enviar desde tu backend de confianza (`HTTP API`)**

```bash
# Registrar el token de un cliente (solo desde backend de confianza)
curl -fsS -X POST http://127.0.0.1:5001/user/token \
  -H 'Content-Type: application/json' \
  -d '{"uid":"bob","token":"bob-token","device_flag":1,"device_level":1}'

# Entregar un mensaje duradero en tiempo real (payload en base64: {"type":1,"content":"Hello from WuKongIM!"})
curl -fsS -X POST http://127.0.0.1:5001/message/send \
  -H 'Content-Type: application/json' \
  -d '{"from_uid":"alice","channel_id":"bob","channel_type":1,"payload":"eyJ0eXBlIjoxLCJjb250ZW50IjoiSGVsbG8gZnJvbSBXdUtvbmdJTSEifQ=="}'
```

> [!IMPORTANT]
> Mantén siempre la API HTTP de WuKongIM detrás de tu backend de confianza o de un API gateway autenticado — delega intencionadamente la identidad de usuario y la autorización de negocio a tu aplicación. Consulta la guía completa de historial offline, conversaciones y push en [Capacidades completas de WuKongEasySDK](https://docs.githubim.com/en/sdk/easy/full-capabilities/).

### SDKs oficiales de cliente

> Ambas familias de SDK se conectan al mismo clúster WuKongIM y **comparten el 100% de las capacidades del servidor** (persistencia, sincronización offline, conversaciones y no leídos, grupos de 100k, multidispositivo, Webhooks push y streaming de IA). Solo difieren en cuánto estado gestiona el cliente — **para proyectos nuevos recomendamos `WuKongEasySDK` por defecto**.

| SDK | Alcance del cliente | Plataformas compatibles |
| --- | --- | --- |
| [**WuKongEasySDK**](https://docs.githubim.com/en/sdk/easy/) (**Recomendado**) | Capa de transporte ligera: gestiona conexión, mensajería y eventos en tiempo real sin imponer base de datos local; combínalo con la API HTTP para todas las funciones del servidor | Web · iOS · Android · Flutter · Python · Rust · C# · C++ |
| [**WuKongIMSDK**](https://docs.githubim.com/en/sdk/wukongim/) (Opcional) | Capa de estado gestionada (WKProto): añade almacenamiento local, lista de chats, contadores sin leer y hooks de sincronización sobre la conexión | Android · iOS · JavaScript / Web · Flutter · HarmonyOS |

---

## Opera con visibilidad completa

Cada binario de `wukongim` incluye la **consola de operaciones Manager** (protegida con JWT / RBAC), métricas de Prometheus integradas, diagnósticos de ruta crítica, migración de slots en vivo y respaldo/restauración en línea.

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="../../resources/readme/manager-cluster-en.webp"><img src="../../resources/readme/manager-cluster-en.webp" alt="WuKongIM Manager mostrando un clúster Raft saludable de 3 nodos" width="100%"></a><br>
      <strong>Salud y ciclo de vida del clúster de 3 nodos</strong> — Estado en vivo de nodos, líder y seguidores del Raft Controller y drenaje de slots en línea.
    </td>
    <td width="50%" valign="top">
      <a href="../../resources/readme/manager-slots-en.webp"><img src="../../resources/readme/manager-slots-en.webp" alt="WuKongIM Manager mostrando 256 hash slots distribuidos en 3 réplicas Raft" width="100%"></a><br>
      <strong>256 hash slots y quórum Raft</strong> — Distribución de réplicas por slot, estado del quórum, balanceo de líderes y alturas de commit/apply.
    </td>
  </tr>
</table>

[Seguridad y acceso](https://docs.githubim.com/en/server/configuration/security/) · [Respaldo y restauración](https://docs.githubim.com/en/server/operations/backup-and-restore/) · [Arquitectura](https://docs.githubim.com/en/server/architecture/) · [Operaciones y `wkcli`](https://docs.githubim.com/en/server/tools/) · [Guía de rendimiento](../../docs/development/PERF_TRIAGE.md)

---

## Construido con WuKongIM

### TangSengDaoDao · 唐僧叨叨

Un producto de mensajería empresarial de código abierto y autoalojado con clientes nativos para **iOS, Android, Web, Windows, macOS y Ubuntu Linux**. WuKongIM impulsa sus conexiones persistentes, el enrutamiento de mensajes y el almacenamiento, mientras que TangSengDaoDao ofrece la interfaz de chat completa, contactos, grupos y funciones empresariales.

[Sitio web ↗](https://tsdaodao.com/) · [Código fuente y arquitectura ↗](https://github.com/TangSengDaoDao/TangSengDaoDaoServer)

---

## Compilar y contribuir

El repositorio fija la versión **Go 1.26.12**. Consulta la [guía de configuración](https://docs.githubim.com/en/server/configuration/), las [convenciones del repositorio](../../AGENTS.md) y la [guía de CI](../../docs/development/CI.md).

```bash
GOWORK=off go build ./cmd/wukongim ./cmd/wkcli
GOWORK=off go test ./cmd/... ./internal/... ./pkg/... ./scripts/... ./docker/... -count=1
```

El frontend reside en [`web/`](../../web/README.md) (Manager) y [`demo/`](../../demo/README.md) (15 demos embebidas); recompila y confirma los activos embebidos tras cambios en la UI.

## Comunidad y soporte

- **Incidencias y solicitudes de funciones**: [GitHub Issues](https://github.com/WuKongIM/WuKongIM/issues)
- **Versiones y registro de cambios**: [GitHub Releases](https://github.com/WuKongIM/WuKongIM/releases) · [CHANGELOG.md](../../CHANGELOG.md)
- **Comunidad en WeChat (chino)**: Agrega **`wukongimgo`** en WeChat con la nota `WuKongIM`

## Agradecimientos

WuKongIM se apoya en extraordinarios proyectos de código abierto. Agradecimiento especial a:

- **Almacenamiento y consenso**: [CockroachDB Pebble](https://github.com/cockroachdb/pebble) · [etcd/raft](https://github.com/etcd-io/raft)
- **Redes, HTTP y concurrencia**: [gnet](https://github.com/panjf2000/gnet) · [ants](https://github.com/panjf2000/ants) · [Gin](https://github.com/gin-gonic/gin) · [Zap](https://github.com/uber-go/zap) · [Cobra](https://github.com/spf13/cobra)
- **Observabilidad y protocolos**: [Prometheus](https://github.com/prometheus/prometheus) · [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) · [Eclipse Paho](https://github.com/eclipse-paho/paho.golang)
- **Consola Manager y documentación**: [React](https://github.com/facebook/react) · [Vite](https://github.com/vitejs/vite) · [Tailwind CSS](https://github.com/tailwindlabs/tailwindcss) · [shadcn/ui](https://github.com/shadcn-ui/ui) · [Recharts](https://github.com/recharts/recharts) · [Fumadocs](https://github.com/fuma-nama/fumadocs)

Y gracias a cada colaborador y miembro de la comunidad que reporta incidencias, realiza pruebas de rendimiento en clústeres y ayuda a mejorar WuKongIM.

---

<p align="center">
  Si WuKongIM te ahorra construir y operar una compleja pila de mensajería,<br>
  <strong>dale una ⭐ en GitHub</strong> — ¡ayuda a que más desarrolladores descubran el proyecto!
</p>

<p align="center">
  <a href="https://githubim.com">Sitio web</a> ·
  <a href="https://docs.githubim.com/en/">Documentación</a> ·
  <a href="https://demo.githubim.com/?lang=es">Demos en vivo</a><br>
  <a href="../../README.md">English</a> ·
  <a href="../../README_CN.md">简体中文</a> ·
  <a href="./README.zh-TW.md">繁體中文</a> ·
  <a href="./README.ja.md">日本語</a> ·
  <a href="./README.ko.md">한국어</a> ·
  <strong>Español</strong> ·
  <a href="./README.pt-BR.md">Português</a> ·
  <a href="./README.ru.md">Русский</a><br>
  Licenciado bajo <a href="../../LICENSE">Apache License 2.0</a>.
</p>
