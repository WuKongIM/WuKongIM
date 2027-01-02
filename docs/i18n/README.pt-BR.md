<p align="center">
  <a href="https://demo.githubim.com/?lang=pt-BR">
    <img src="../../resources/readme/wukongim-hero.webp" alt="WuKongIM — Um único binário. Todo o seu núcleo de mensageria em tempo real." width="100%">
  </a>
</p>

<h2 align="center">Um único binário. Todo o seu núcleo de mensageria em tempo real.</h2>

<p align="center">
  Motor de mensageria em tempo real de código aberto e auto-hospedado para <strong>chat, streaming de IA, fluxos de agentes, suporte ao cliente, salas ao vivo e IoT</strong>.<br>
  Armazenamento Pebble integrado, cluster Raft de 256 slots e observabilidade embutida — <strong>sem precisar de MySQL, Redis, Kafka ou Etcd.</strong>
</p>

<p align="center">
  <a href="https://github.com/WuKongIM/WuKongIM/releases/tag/v3.4.6"><img src="https://img.shields.io/badge/release-v3.4.6-2EA44F?style=flat-square" alt="v3.4.6"></a>
  <a href="https://github.com/WuKongIM/WuKongIM/stargazers"><img src="https://img.shields.io/github/stars/WuKongIM/WuKongIM?style=flat-square&color=FF7E52&logo=github" alt="GitHub Stars"></a>
  <a href="../../go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+"></a>
  <a href="https://pkg.go.dev/github.com/WuKongIM/WuKongIM"><img src="https://pkg.go.dev/badge/github.com/WuKongIM/WuKongIM.svg" alt="Go Reference"></a>
  <a href="https://goreportcard.com/report/github.com/WuKongIM/WuKongIM"><img src="https://goreportcard.com/badge/github.com/WuKongIM/WuKongIM?style=flat-square" alt="Go Report Card"></a>
  <a href="https://app.codecov.io/gh/WuKongIM/WuKongIM"><img src="https://codecov.io/gh/WuKongIM/WuKongIM/graph/badge.svg?style=flat-square" alt="Codecov"></a>
  <a href="https://docs.githubim.com/en/server/deployment/docker/"><img src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?style=flat-square&logo=docker&logoColor=white" alt="Docker multiarquitetura"></a>
  <a href="../../LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue?style=flat-square" alt="Apache 2.0"></a>
  <a href="https://demo.githubim.com/?lang=pt-BR"><img src="https://img.shields.io/badge/Live%20Demo-15%20Scenarios-FF6B42?style=flat-square" alt="15 demos ao vivo"></a>
  <a href="https://docs.githubim.com/en/server/benchmarks/"><img src="https://img.shields.io/badge/Benchmarks-v3.4.5%20Audited-0E8A16?style=flat-square" alt="v3.4.5 Audited Benchmarks"></a>
</p>

<p align="center">
  <a href="https://demo.githubim.com/?lang=pt-BR"><strong>Testar 15 demos ao vivo ↗</strong></a> ·
  <a href="https://docs.githubim.com/en/server/benchmarks/"><strong>Benchmarks (v3.4.5) ↗</strong></a> ·
  <a href="#início-rápido-em-30-segundos">Início rápido</a> ·
  <a href="#por-que-wukongim">Arquitetura</a> ·
  <a href="https://docs.githubim.com/en/">Documentação</a> ·
  <a href="https://docs.githubim.com/v3">Lançamento v3.0.0</a>
</p>

<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="../../README_CN.md">简体中文</a> ·
  <a href="./README.zh-TW.md">繁體中文</a> ·
  <a href="./README.ja.md">日本語</a> ·
  <a href="./README.ko.md">한국어</a> ·
  <a href="./README.es.md">Español</a> ·
  <strong>Português</strong> ·
  <a href="./README.ru.md">Русский</a>
</p>

> [!TIP]
> - **Desenvolvendo com agentes de IA (Claude Code, Codex, Cursor)?** Instale a Skill oficial (`npx skills add WuKongIM/WuKongIM --skill wukongim-dev`), inicie um sandbox de cluster de nó único com 256 slots usando `wukongim dev`, ou aponte seu agente para [`llms.txt`](https://docs.githubim.com/llms.txt) e o [guia de integração com IA](https://docs.githubim.com/en/guide/integration/ai-agents/).
> - **O WuKongIM v3.0.0 já está disponível para uso geral (GA).** Atualizando da v2 ou de uma versão beta anterior da v3? Leia o [guia de atualização e migração offline](https://docs.githubim.com/en/server/operations/upgrade-and-migration/) (`wkcli migrate`).

---

## Veja na prática

Explore **quinze cenários completos de ponta a ponta** rodando em um cluster real do WuKongIM em **[demo.githubim.com](https://demo.githubim.com/?lang=pt-BR)** — sem instalação e sem chave de API de LLM. Clique em qualquer prévia para testar direto no navegador.

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/streamdemo/?lang=pt-BR"><img src="../../resources/readme/stream-demo.webp" alt="Demo de respostas de IA em streaming" width="100%"></a><br>
      <strong>Respostas de IA em streaming</strong> · <a href="https://demo.githubim.com/streamdemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/streamdemo/README.md">Código-fonte</a><br>
      Saída incremental de LLM em canais duráveis com cancelamento no meio do stream, tratamento de falhas e recuperação após reconexão.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/agentdemo/?lang=pt-BR"><img src="../../resources/readme/agent-demo.webp" alt="Demo de assistente de tarefas Agent com aprovação humana" width="100%"></a><br>
      <strong>Assistente de tarefas Agent</strong> · <a href="https://demo.githubim.com/agentdemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/agentdemo/README.md">Código-fonte</a><br>
      Rastros ao vivo de chamadas de ferramentas, cartões de aprovação human-in-the-loop, pausa e cancelamento — sincronizados entre dispositivos com auditoria durável.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/supportdemo/?lang=pt-BR"><img src="../../resources/readme/support-demo.webp" alt="Demo de central de atendimento com IA e transferência para humano" width="100%"></a><br>
      <strong>Central de atendimento ao cliente</strong> · <a href="https://demo.githubim.com/supportdemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/supportdemo/README.md">Código-fonte</a><br>
      Primeiro atendimento com IA e transferência contínua para atendentes humanos, preservando todo o contexto do visitante em canais isolados.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/livedemo/?lang=pt-BR"><img src="../../resources/readme/live-demo.webp" alt="Demo de sala ao vivo e comentários em tempo real" width="100%"></a><br>
      <strong>Sala ao vivo e comentários flutuantes</strong> · <a href="https://demo.githubim.com/livedemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/livedemo/README.md">Código-fonte</a><br>
      Comentários efêmeros em tempo real, rajadas de curtidas, avisos fixados do apresentador, moderação por silenciamento na sala e recuperação por snapshot na reconexão.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/mqttdemo/?lang=pt-BR"><img src="../../resources/readme/mqtt-demo.webp" alt="Demo de loja inteligente MQTT 5 IoT e IM" width="100%"></a><br>
      <strong>Loja inteligente MQTT 5 (IoT × IM)</strong> · <a href="https://demo.githubim.com/mqttdemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/mqttdemo/README.md">Código-fonte</a><br>
      Alertas de freezer, comandos remotos, confirmações QoS 1, fila de sessões offline e colaboração direta via IM entre colegas no mesmo cluster.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/demo/?lang=pt-BR"><img src="../../resources/readme/chat-demo-en.png" alt="Demo de chat direto e em grupo" width="100%"></a><br>
      <strong>Chat direto e em grupo</strong> · <a href="https://demo.githubim.com/demo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/chatdemo/README.md">Código-fonte</a><br>
      Entrega ordenada, edição de mensagens, sessões multidispositivo e recuperação de histórico offline (também responsivo em <a href="../../resources/readme/chat-demo-mobile-cn.webp">dispositivos móveis</a>).
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/swarmdemo/?lang=pt-BR"><img src="../../resources/readme/swarm-demo.webp" alt="Demo de coordenação Multi-Agent Swarm" width="100%"></a><br>
      <strong>Multi-Agent Swarm</strong> · <a href="https://demo.githubim.com/swarmdemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/swarmdemo/README.md">Código-fonte</a><br>
      Coordenação em grupo de múltiplos agentes (<code>ChannelType 12</code>) com acionamento seletivo, repasse via <code>stream.finish</code>, Threads derivados e proteção contra loops.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/multidevicedemo/?lang=pt-BR"><img src="../../resources/readme/multidevice-demo.webp" alt="Demo de sincronização multidispositivo e desconexão" width="100%"></a><br>
      <strong>Sincronização multidispositivo e desconexão</strong> · <a href="https://demo.githubim.com/multidevicedemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/multidevicedemo/README.md">Código-fonte</a><br>
      Sincronização entre celular, PC e múltiplas abas Web Slave, desconexão entre Master do mesmo tipo, revogação por sessão/dispositivo e atualização offline.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/webhookdemo/?lang=pt-BR"><img src="../../resources/readme/webhook-demo.webp" alt="Demo de moderação via Webhook e push offline" width="100%"></a><br>
      <strong>Moderação via Webhook e push offline</strong> · <a href="https://demo.githubim.com/webhookdemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/webhookdemo/README.md">Código-fonte</a><br>
      <code>msg.before_send</code> verificado por HMAC para liberar, mascarar/reescrever ou rejeitar com código customizado, além de push idempotente <code>msg.offline</code> e eventos de status de sessão.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/collabdemo/?lang=pt-BR"><img src="../../resources/readme/collab-demo.webp" alt="Demo de colaboração em equipe e evolução de mensagens" width="100%"></a><br>
      <strong>Colaboração em equipe e evolução de mensagens</strong> · <a href="https://demo.githubim.com/collabdemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/collabdemo/README.md">Código-fonte</a><br>
      Edição de mensagens no local com bloqueio otimista <code>409</code>, Threads derivados <code>t1/2</code> e reações e cartões de aprovação em tempo real via Event Lane.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/groupguarddemo/?lang=pt-BR"><img src="../../resources/readme/groupguard-demo.webp" alt="Demo de governança de grupos e limites de privacidade" width="100%"></a><br>
      <strong>Governança de grupos e privacidade</strong> · <a href="https://demo.githubim.com/groupguarddemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/groupguarddemo/README.md">Código-fonte</a><br>
      Isolamento do histórico anterior à entrada com <code>JoinSeq</code>, limpeza definitiva com <code>DeletedToSeq</code>, lista de permissão para anúncios, silenciamento, lista de bloqueio e banimento.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/cmddemo/?lang=pt-BR"><img src="../../resources/readme/cmd-demo.webp" alt="Demo de comandos SyncOnce CMD e push silencioso" width="100%"></a><br>
      <strong>SyncOnce CMD e push silencioso</strong> · <a href="https://demo.githubim.com/cmddemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/cmddemo/README.md">Código-fonte</a><br>
      Comandos confiáveis <code>sync_once=1</code> via System UID com replay ordenado offline e ACK, contraste efêmero <code>no_persist=1</code> e zero poluição na caixa de entrada do chat.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/whiteboarddemo/?lang=pt-BR"><img src="../../resources/readme/whiteboard-demo.webp" alt="Demo de quadro branco colaborativo em tempo real" width="100%"></a><br>
      <strong>Quadro branco colaborativo em tempo real</strong> · <a href="https://demo.githubim.com/whiteboarddemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/whiteboarddemo/README.md">Código-fonte</a><br>
      Colaboração em tempo real em duas camadas: cursores e prévias efêmeras com <code>no_persist=1</code> (0 persistidos) mais traços vetoriais duráveis ordenados por <code>message_seq</code> e sincronização offline.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/calldemo/?lang=pt-BR"><img src="../../resources/readme/call-demo.webp" alt="Demo de sinalização de chamadas de áudio e vídeo" width="100%"></a><br>
      <strong>Sinalização de chamadas de áudio/vídeo</strong> · <a href="https://demo.githubim.com/calldemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/calldemo/README.md">Código-fonte</a><br>
      Sinalização WebRTC/VoIP pronta para produção: verificação <code>/user/onlinestatus</code>, toque simultâneo no celular + PC (<code>no_persist=1</code>), parada instantânea entre dispositivos (<code>sync_once=1</code>) e cartões duráveis de chamada.
    </td>
  </tr>
  <tr>
    <td colspan="2" valign="top">
      <a href="https://demo.githubim.com/tracedemo/?lang=pt-BR"><img src="../../resources/readme/trace-demo.webp" alt="Demo de raio-X de rastreamento de mensagens e diagnósticos" width="100%"></a><br>
      <strong>Raio-X de rastreamento de mensagens e diagnósticos</strong> · <a href="https://demo.githubim.com/tracedemo/?lang=pt-BR">Demo ao vivo ↗</a> · <a href="../../demo/tracedemo/README.md">Código-fonte</a><br>
      Injete cabeçalhos hexadecimais de 32 dígitos <code>X-WK-Trace-ID</code> para inspecionar linhas do tempo em microssegundos de Pebble WAL e quórum (<code>/debug/diagnostics/trace</code>), agrupamento Group-Commit, prova de bloqueio pré-armazenamento por lista negra (<code>reason=4</code>), busca reversa por <code>client_msg_no</code>, topologia Raft de 256 slots e telemetria ao vivo em <code>/top/v1/snapshot</code>.
    </td>
  </tr>
</table>

---

## Por que WuKongIM?

A maioria das equipes acaba pagando faturas recorrentes por MAU em serviços SaaS com aprisionamento tecnológico, ou integrando MySQL, Redis, Kafka, Etcd, workers customizados de sincronização e pilhas de monitoramento apenas para entregar mensageria confiável.

**O WuKongIM reúne todo o núcleo de mensageria em um único binário Go auto-hospedado.**

<p align="center">
  <img src="../../resources/readme/architecture-en.svg" alt="Arquitetura de binário único do WuKongIM v3 — zero dependências externas" width="100%">
</p>

### Construído para escala de produção

| Pilar | O que você recebe pronto para uso |
| --- | --- |
| **Zero middleware externo** | Armazenamento de mensagens e metadados em Pebble embutido, replicação Raft e backup/restauração online. Nenhum banco de dados, cache ou fila de mensagens para operar. |
| **Modelo único de cluster (1 → N)** | Um **cluster de nó único** executa exatamente o mesmo caminho Raft de 256 slots de hash que um cluster multinó. Adicione ou drene nós online sem reescrever a lógica de negócio. |
| **Pronto para grupos de 100 mil membros** | Gateway multicore `gnet`, filas limitadas com backpressure, Channel Authority Promises duráveis e entrega ordenada por canal com sincronização offline. |
| **Nativo para IA e multiprotocolo** | WKProto binário (TCP / WS / WSS), JSON-RPC, streams incrementais de IA duráveis (`POST /message/event`), MQTT 5 (prévia), API HTTP e Webhooks síncronos `before_send`. |
| **Extensível e observável** | Plugins `.wkp` em sandbox com hot-reload, Web Manager embutido, Prometheus integrado, CLI unificada `wkcli` (`top`, `bench`, `db`, `migrate`) e Operations MCP somente leitura. |
| **100% de propriedade** | Licença Apache 2.0. Sua aplicação mantém controle total sobre interface, contas, permissões e dados. |

### Desempenho em nuvem auditado ao vivo (`v3.4.5`)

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
  <sub>▶ Captura real na Alibaba Cloud (3 × 16 vCPU / 62 GiB / 1024 GiB ESSD PL2 + 4 nós dedicados de carga). Clique para assistir ao vídeo ao vivo do cluster e ver a tabela de servidores por DAU.</sub>
</p>

| Métrica essencial de decisão | Resultado real na Alibaba Cloud (`v3.4.5`) |
| --- | --- |
| **Conexões simultâneas ativas** | **`1,000,000` TCP** (`333,333`/nó · `6.2%` CPU de heartbeat) e **`300,000` WebSocket** — `0` erros |
| **Throughput sustentado do cluster** | **`35,000.0 msg/s`** (3 réplicas Raft `fsync`, 1 KiB alta entropia; pico `42,444.8/s`) · **`94,557.9 msg/s`** (`no_persist=1` sinalização) |
| **Latência de entrega ponta a ponta** | **`11.0 ms` `RECV P99`** — push direto ao socket após quórum Raft com **0 mensagens perdidas** |
| **Isolamento de grupo 100k e Multi-Agent** | Fanout em grupo de 100k membros (**`12,220.0 RECV/s`**) altera o P99 do chat 1v1 em apenas **`+18.9 ms`**; `AgentGroup` corta **`98.0%`** de fanout |
| **Failover `kill -9` e economia de nuvem** | Recuperação após `SIGKILL` do líder em **`4.6s`** (**0 perdas**); binário único economiza **55%+ em servidores** vs. MySQL + Redis + Kafka |

> Assista ao **vídeo ao vivo do cluster**, consulte a **Tabela de servidores por DAU** ou reproduza em 30 minutos (~$3.50): [Benchmarks e dimensionamento](https://docs.githubim.com/en/server/benchmarks/) · [Gráficos e capturas](https://docs.githubim.com/en/server/benchmarks/results/) · [Reproduzir em 30 min](https://docs.githubim.com/en/server/benchmarks/reproduce/) · [Pacote de evidências (`.tar.zst`)](https://docs.githubim.com/benchmarks/public-bench-v3.4.5.tar.zst)

---

## Início rápido em 30 segundos

Escolha a maneira mais rápida de subir um **cluster de nó único** (com 256 slots de hash, Manager embutido e Chat Demo incluídos):

### Opção 1: Pacote Linux (APT / DNF)

Repositórios estáveis assinados para **Ubuntu 24.04**, **Debian 13**, **Rocky Linux 9**, **AlmaLinux 9** e **RHEL 9** (`amd64/x86_64`). Não requer Go instalado.

```bash
# Ubuntu / Debian (veja abaixo para Rocky / Alma / RHEL 9)
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo apt update && sudo apt install -y wukongim

# Inicializar configuração segura (salve a senha do Manager exibida), iniciar e verificar
sudo wukongim init
sudo systemctl enable --now wukongim
curl --fail http://127.0.0.1:5001/readyz
```

Assim que `{"ready":true}` for retornado, abra o **Chat Demo** em `http://127.0.0.1:5001/demo/?lang=en` e o **Manager** em `http://127.0.0.1:5301`.

<details>
<summary><strong>Comandos para Rocky / Alma / RHEL 9 e túnel SSH remoto</strong></summary>

```bash
# Rocky Linux / AlmaLinux / RHEL 9
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo dnf -y --disablerepo='*' --enablerepo=wukongim-stable makecache --refresh
sudo dnf install -y wukongim
sudo wukongim init && sudo systemctl enable --now wukongim
```

A configuração padrão escuta apenas em loopback (`127.0.0.1`). Para acessar a partir do seu computador via SSH:

```bash
ssh -N -L 5001:127.0.0.1:5001 -L 5200:127.0.0.1:5200 -L 5301:127.0.0.1:5301 user@server-ip
```

Veja o [guia de implantação em Linux](https://docs.githubim.com/en/server/deployment/linux/) e o [guia de cluster multinó](https://docs.githubim.com/en/server/deployment/multi-node/).

</details>

### Opção 2: Docker (`linux/amd64` e `linux/arm64`)

Digest canônico idêntico publicado no **GHCR**, **Docker Hub** e **Alibaba Cloud Registry**, com Prometheus integrado.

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

> Espelho para a China continental (mesmo digest): `registry.cn-shanghai.aliyuncs.com/wukongim/wukongim:3.0.0`. Configuração completa e notas de permissão não-root no Linux (`10001:10001`) no [guia de Docker](https://docs.githubim.com/en/server/deployment/docker/).

<details>
<summary><strong>Opção 3: Executar todas as 15 demos interativas localmente a partir do código-fonte</strong></summary>

Requer **Go 1.26+**, **Node.js 22.12+ (ou 20.19+)** e **npm** (usa um modelo simulado embutido — nenhuma chave de API é necessária):

```bash
git clone https://github.com/WuKongIM/WuKongIM.git
cd WuKongIM
node demo/start.mjs
```

Inicia um cluster local de nó único com 256 slots junto com os quinze backends de demo em loopback e abre automaticamente a página inicial de demos. Passe `--no-open` para uso sem navegador; pressione `Ctrl+C` para encerrar. Consulte o [guia do inicializador](../../demo/README.md).

</details>

---

## 10 linhas para sua primeira mensagem em tempo real

O WuKongIM permanece desacoplado da sua lógica de negócio: seu backend autentica usuários e chama a **API HTTP do WuKongIM**; seus clientes conectam-se diretamente ao **Gateway do WuKongIM** por meio dos nossos SDKs.

**1. Conectar e ouvir no cliente (`easyjssdk`)**

```ts
import { WKIM, WKIMChannelType, WKIMEvent } from 'easyjssdk';

// Obtenha { uid, token, websocketUrl } do seu próprio backend autenticado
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

**2. Enviar a partir do seu backend confiável (`HTTP API`)**

```bash
# Registrar um token de cliente (apenas backend confiável)
curl -fsS -X POST http://127.0.0.1:5001/user/token \
  -H 'Content-Type: application/json' \
  -d '{"uid":"bob","token":"bob-token","device_flag":1,"device_level":1}'

# Entregar uma mensagem durável em tempo real (payload em base64: {"type":1,"content":"Hello from WuKongIM!"})
curl -fsS -X POST http://127.0.0.1:5001/message/send \
  -H 'Content-Type: application/json' \
  -d '{"from_uid":"alice","channel_id":"bob","channel_type":1,"payload":"eyJ0eXBlIjoxLCJjb250ZW50IjoiSGVsbG8gZnJvbSBXdUtvbmdJTSEifQ=="}'
```

> [!IMPORTANT]
> Mantenha sempre a API HTTP do WuKongIM atrás do seu backend confiável ou de um API gateway autenticado — ela delega intencionalmente a identidade de usuário e a autorização de negócio à sua aplicação. Veja o guia de histórico offline, conversas e push em [Recursos completos com WuKongEasySDK](https://docs.githubim.com/en/sdk/easy/full-capabilities/).

### SDKs oficiais de cliente

> Ambas as famílias de SDK conectam-se ao mesmo cluster WuKongIM e **compartilham 100% dos recursos do servidor** (persistência, sincronização offline, conversas e não lidas, grupos de 100k, multidispositivo, push via Webhook e streaming de IA). Elas diferem apenas na camada de estado no cliente — **comece novos projetos com `WuKongEasySDK` por padrão**.

| SDK | Camada no cliente | Plataformas suportadas |
| --- | --- | --- |
| [**WuKongEasySDK**](https://docs.githubim.com/en/sdk/easy/) (**Recomendado**) | Camada fina de transporte: cuida de conexão, mensageria e eventos em tempo real sem impor banco local; combine com a API HTTP para todos os recursos do servidor | Web · iOS · Android · Flutter · Python · Rust · C# · C++ |
| [**WuKongIMSDK**](https://docs.githubim.com/en/sdk/wukongim/) (Opcional) | Camada de estado gerenciada (WKProto): adiciona armazenamento local, lista de conversas, contagem de não lidas e callbacks de sincronização | Android · iOS · JavaScript / Web · Flutter · HarmonyOS |

---

## Opere com visibilidade total

Todo binário `wukongim` traz embutido o **console operacional Manager** (protegido por JWT / RBAC), métricas Prometheus integradas, diagnósticos de caminho crítico, migração de slots ao vivo e backup/restauração online.

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="../../resources/readme/manager-cluster-en.webp"><img src="../../resources/readme/manager-cluster-en.webp" alt="WuKongIM Manager exibindo um cluster Raft saudável de 3 nós" width="100%"></a><br>
      <strong>Saúde e ciclo de vida do cluster de 3 nós</strong> — Prontidão dos nós ao vivo, líder/seguidores do Raft Controller e drenagem de slots online.
    </td>
    <td width="50%" valign="top">
      <a href="../../resources/readme/manager-slots-en.webp"><img src="../../resources/readme/manager-slots-en.webp" alt="WuKongIM Manager exibindo 256 slots de hash distribuídos em 3 réplicas Raft" width="100%"></a><br>
      <strong>256 slots de hash e quórum Raft</strong> — Alocação de réplicas por slot, status do quórum, equilíbrio de líderes e alturas de commit/apply.
    </td>
  </tr>
</table>

[Segurança e acesso](https://docs.githubim.com/en/server/configuration/security/) · [Backup e restauração](https://docs.githubim.com/en/server/operations/backup-and-restore/) · [Arquitetura](https://docs.githubim.com/en/server/architecture/) · [Operações e `wkcli`](https://docs.githubim.com/en/server/tools/) · [Manual de desempenho](../../docs/development/PERF_TRIAGE.md)

---

## Construído com WuKongIM

### TangSengDaoDao · 唐僧叨叨

Um produto de mensageria corporativa de código aberto e auto-hospedado com clientes nativos para **iOS, Android, Web, Windows, macOS e Ubuntu Linux**. O WuKongIM sustenta suas conexões persistentes, roteamento de mensagens e armazenamento, enquanto o TangSengDaoDao oferece a interface completa de chat, contatos, grupos e recursos corporativos.

[Site oficial ↗](https://tsdaodao.com/) · [Código-fonte e arquitetura ↗](https://github.com/TangSengDaoDao/TangSengDaoDaoServer)

---

## Compilar e contribuir

O repositório fixa a versão **Go 1.26.12**. Consulte o [guia de configuração](https://docs.githubim.com/en/server/configuration/), as [convenções do repositório](../../AGENTS.md) e o [guia de CI](../../docs/development/CI.md).

```bash
GOWORK=off go build ./cmd/wukongim ./cmd/wkcli
GOWORK=off go test ./cmd/... ./internal/... ./pkg/... ./scripts/... ./docker/... -count=1
```

O código de frontend fica em [`web/`](../../web/README.md) (Manager) e [`demo/`](../../demo/README.md) (15 demos embutidas); recompile e faça commit dos ativos embutidos após alterações na interface.

## Comunidade e suporte

- **Problemas e sugestões de recursos**: [GitHub Issues](https://github.com/WuKongIM/WuKongIM/issues)
- **Versões e histórico de alterações**: [GitHub Releases](https://github.com/WuKongIM/WuKongIM/releases) · [CHANGELOG.md](../../CHANGELOG.md)
- **Comunidade no WeChat (chinês)**: Adicione **`wukongimgo`** no WeChat com a observação `WuKongIM`

## Agradecimentos

O WuKongIM se apoia em projetos de código aberto extraordinários. Agradecimento especial a:

- **Armazenamento e consenso**: [CockroachDB Pebble](https://github.com/cockroachdb/pebble) · [etcd/raft](https://github.com/etcd-io/raft)
- **Rede, HTTP e concorrência**: [gnet](https://github.com/panjf2000/gnet) · [ants](https://github.com/panjf2000/ants) · [Gin](https://github.com/gin-gonic/gin) · [Zap](https://github.com/uber-go/zap) · [Cobra](https://github.com/spf13/cobra)
- **Observabilidade e protocolos**: [Prometheus](https://github.com/prometheus/prometheus) · [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) · [Eclipse Paho](https://github.com/eclipse-paho/paho.golang)
- **Console Manager e documentação**: [React](https://github.com/facebook/react) · [Vite](https://github.com/vitejs/vite) · [Tailwind CSS](https://github.com/tailwindlabs/tailwindcss) · [shadcn/ui](https://github.com/shadcn-ui/ui) · [Recharts](https://github.com/recharts/recharts) · [Fumadocs](https://github.com/fuma-nama/fumadocs)

E obrigado a cada colaborador e membro da comunidade que reporta problemas, faz benchmarks em clusters e ajuda a melhorar o WuKongIM.

---

<p align="center">
  Se o WuKongIM poupa você de construir e operar uma pilha complexa de mensageria,<br>
  <strong>dê uma ⭐ no GitHub</strong> — isso ajuda mais desenvolvedores a descobrirem o projeto!
</p>

<p align="center">
  <a href="https://githubim.com">Site oficial</a> ·
  <a href="https://docs.githubim.com/en/">Documentação</a> ·
  <a href="https://demo.githubim.com/?lang=pt-BR">Demos ao vivo</a><br>
  <a href="../../README.md">English</a> ·
  <a href="../../README_CN.md">简体中文</a> ·
  <a href="./README.zh-TW.md">繁體中文</a> ·
  <a href="./README.ja.md">日本語</a> ·
  <a href="./README.ko.md">한국어</a> ·
  <a href="./README.es.md">Español</a> ·
  <strong>Português</strong> ·
  <a href="./README.ru.md">Русский</a><br>
  Licenciado sob a <a href="../../LICENSE">Apache License 2.0</a>.
</p>
