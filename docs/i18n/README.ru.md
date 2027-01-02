<p align="center">
  <a href="https://demo.githubim.com/?lang=ru">
    <img src="../../resources/readme/wukongim-hero.webp" alt="WuKongIM — Один бинарный файл. Всё ядро обмена сообщениями в реальном времени." width="100%">
  </a>
</p>

<h2 align="center">Один бинарный файл. Всё ядро обмена сообщениями в реальном времени.</h2>

<p align="center">
  Движок обмена сообщениями в реальном времени с открытым исходным кодом для самостоятельного развёртывания: <strong>чаты, AI-стриминг, агентные рабочие процессы, служба поддержки, прямые эфиры и IoT</strong>.<br>
  Встроенное хранилище Pebble, Raft-кластеризация на 256 слотов и встроенная наблюдаемость — <strong>без MySQL, Redis, Kafka и Etcd.</strong>
</p>

<p align="center">
  <a href="https://github.com/WuKongIM/WuKongIM/releases/tag/v3.4.6"><img src="https://img.shields.io/badge/release-v3.4.6-2EA44F?style=flat-square" alt="v3.4.6"></a>
  <a href="https://github.com/WuKongIM/WuKongIM/stargazers"><img src="https://img.shields.io/github/stars/WuKongIM/WuKongIM?style=flat-square&color=FF7E52&logo=github" alt="GitHub Stars"></a>
  <a href="../../go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+"></a>
  <a href="https://pkg.go.dev/github.com/WuKongIM/WuKongIM"><img src="https://pkg.go.dev/badge/github.com/WuKongIM/WuKongIM.svg" alt="Go Reference"></a>
  <a href="https://goreportcard.com/report/github.com/WuKongIM/WuKongIM"><img src="https://goreportcard.com/badge/github.com/WuKongIM/WuKongIM?style=flat-square" alt="Go Report Card"></a>
  <a href="https://app.codecov.io/gh/WuKongIM/WuKongIM"><img src="https://codecov.io/gh/WuKongIM/WuKongIM/graph/badge.svg?style=flat-square" alt="Codecov"></a>
  <a href="https://docs.githubim.com/en/server/deployment/docker/"><img src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?style=flat-square&logo=docker&logoColor=white" alt="Docker multi-arch"></a>
  <a href="../../LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue?style=flat-square" alt="Apache 2.0"></a>
  <a href="https://demo.githubim.com/?lang=ru"><img src="https://img.shields.io/badge/Live%20Demo-15%20Scenarios-FF6B42?style=flat-square" alt="15 живых демо"></a>
  <a href="https://docs.githubim.com/en/server/benchmarks/"><img src="https://img.shields.io/badge/Benchmarks-v3.4.5%20Audited-0E8A16?style=flat-square" alt="v3.4.5 Audited Benchmarks"></a>
</p>

<p align="center">
  <a href="https://demo.githubim.com/?lang=ru"><strong>Попробовать 15 живых демо ↗</strong></a> ·
  <a href="https://docs.githubim.com/en/server/benchmarks/"><strong>Бенчмарки (v3.4.5) ↗</strong></a> ·
  <a href="#быстрый-старт-за-30-секунд">Быстрый старт</a> ·
  <a href="#почему-wukongim">Архитектура</a> ·
  <a href="https://docs.githubim.com/en/">Документация</a> ·
  <a href="https://docs.githubim.com/v3">Релиз v3.0.0</a>
</p>

<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="../../README_CN.md">简体中文</a> ·
  <a href="./README.zh-TW.md">繁體中文</a> ·
  <a href="./README.ja.md">日本語</a> ·
  <a href="./README.ko.md">한국어</a> ·
  <a href="./README.es.md">Español</a> ·
  <a href="./README.pt-BR.md">Português</a> ·
  <strong>Русский</strong>
</p>

> [!TIP]
> - **Разрабатываете с ИИ-агентами (Claude Code, Codex, Cursor)?** Установите официальный Skill (`npx skills add WuKongIM/WuKongIM --skill wukongim-dev`), запустите песочницу одноузлового кластера на 256 слотов командой `wukongim dev` или передайте агенту [`llms.txt`](https://docs.githubim.com/llms.txt) и [руководство по интеграции с ИИ](https://docs.githubim.com/en/guide/integration/ai-agents/).
> - **WuKongIM v3.0.0 теперь доступен в стабильной версии (GA).** Обновляетесь с v2 или ранней бета-версии v3? Ознакомьтесь с [руководством по обновлению и офлайн-миграции](https://docs.githubim.com/en/server/operations/upgrade-and-migration/) (`wkcli migrate`).

---

## Посмотрите в действии

Испытайте **пятнадцать полноценных сквозных сценариев**, работающих на реальном кластере WuKongIM по адресу **[demo.githubim.com](https://demo.githubim.com/?lang=ru)** — без установки и без API-ключей LLM. Нажмите на любое превью, чтобы открыть демо прямо в браузере.

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/streamdemo/?lang=ru"><img src="../../resources/readme/stream-demo.webp" alt="Демо потоковых ответов ИИ" width="100%"></a><br>
      <strong>Потоковые ответы ИИ</strong> · <a href="https://demo.githubim.com/streamdemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/streamdemo/README.md">Исходный код</a><br>
      Инкрементальный вывод LLM через надёжные каналы с отменой в процессе генерации, обработкой ошибок и восстановлением после переподключения.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/agentdemo/?lang=ru"><img src="../../resources/readme/agent-demo.webp" alt="Демо агентного ассистента с вызовом инструментов и подтверждением" width="100%"></a><br>
      <strong>Агентный ассистент задач</strong> · <a href="https://demo.githubim.com/agentdemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/agentdemo/README.md">Исходный код</a><br>
      Трассировка вызовов инструментов в реальном времени, карточки подтверждения human-in-the-loop, пауза и отмена — с синхронизацией между устройствами и надёжным аудитом.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/supportdemo/?lang=ru"><img src="../../resources/readme/support-demo.webp" alt="Демо службы поддержки с ИИ и передачей оператору" width="100%"></a><br>
      <strong>Служба поддержки клиентов</strong> · <a href="https://demo.githubim.com/supportdemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/supportdemo/README.md">Исходный код</a><br>
      Первичные ответы ИИ с бесшовной передачей живому оператору и полным сохранением контекста посетителя в изолированных каналах.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/livedemo/?lang=ru"><img src="../../resources/readme/live-demo.webp" alt="Демо прямого эфира и потоковых комментариев" width="100%"></a><br>
      <strong>Прямой эфир и поток комментариев</strong> · <a href="https://demo.githubim.com/livedemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/livedemo/README.md">Исходный код</a><br>
      Эфемерные комментарии в реальном времени, всплески лайков, закреплённые объявления ведущего, модерация (мут по комнате) и восстановление снимка при переподключении.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/mqttdemo/?lang=ru"><img src="../../resources/readme/mqtt-demo.webp" alt="Демо умного магазина MQTT 5 IoT и IM" width="100%"></a><br>
      <strong>Умный магазин MQTT 5 (IoT × IM)</strong> · <a href="https://demo.githubim.com/mqttdemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/mqttdemo/README.md">Исходный код</a><br>
      Оповещения холодильников, удалённые команды, подтверждения QoS 1, очередь офлайн-сессий и прямой IM-чат между сотрудниками в одном кластере.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/demo/?lang=ru"><img src="../../resources/readme/chat-demo-en.png" alt="Демо личных и групповых чатов" width="100%"></a><br>
      <strong>Личные и групповые чаты</strong> · <a href="https://demo.githubim.com/demo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/chatdemo/README.md">Исходный код</a><br>
      Упорядоченная доставка, редактирование сообщений, мультиустройственные сессии и загрузка офлайн-истории (также адаптировано под <a href="../../resources/readme/chat-demo-mobile-cn.webp">мобильные устройства</a>).
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/swarmdemo/?lang=ru"><img src="../../resources/readme/swarm-demo.webp" alt="Демо координации Multi-Agent Swarm" width="100%"></a><br>
      <strong>Multi-Agent Swarm</strong> · <a href="https://demo.githubim.com/swarmdemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/swarmdemo/README.md">Исходный код</a><br>
      Групповая координация нескольких агентов (<code>ChannelType 12</code>) с избирательным пробуждением, передачей по <code>stream.finish</code>, производными ветками (Threads) и защитой от зацикливания.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/multidevicedemo/?lang=ru"><img src="../../resources/readme/multidevice-demo.webp" alt="Демо синхронизации устройств и принудительного отключения" width="100%"></a><br>
      <strong>Синхронизация устройств и кик</strong> · <a href="https://demo.githubim.com/multidevicedemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/multidevicedemo/README.md">Исходный код</a><br>
      Кроссплатформенная синхронизация между телефоном, ПК и несколькими вкладками Web Slave, вытеснение однотипного Master, отзыв по сессии/устройству и догрузка в офлайне.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/webhookdemo/?lang=ru"><img src="../../resources/readme/webhook-demo.webp" alt="Демо модерации через Webhook и офлайн-пушей" width="100%"></a><br>
      <strong>Модерация Webhook и офлайн-пуши</strong> · <a href="https://demo.githubim.com/webhookdemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/webhookdemo/README.md">Исходный код</a><br>
      Проверка подписи HMAC для <code>msg.before_send</code> (пропуск, маскировка и кастомное отклонение), идемпотентные офлайн-уведомления <code>msg.offline</code> и события статуса сессии.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/collabdemo/?lang=ru"><img src="../../resources/readme/collab-demo.webp" alt="Демо командной работы и эволюции сообщений" width="100%"></a><br>
      <strong>Командная работа и эволюция сообщений</strong> · <a href="https://demo.githubim.com/collabdemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/collabdemo/README.md">Исходный код</a><br>
      Редактирование сообщений на месте с оптимистичной блокировкой <code>409</code>, производные ветки <code>t1/2</code> (Threads), а также реакции и карточки согласования в реальном времени через Event Lane.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/groupguarddemo/?lang=ru"><img src="../../resources/readme/groupguard-demo.webp" alt="Демо управления группами и границ приватности" width="100%"></a><br>
      <strong>Управление группами и приватность</strong> · <a href="https://demo.githubim.com/groupguarddemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/groupguarddemo/README.md">Исходный код</a><br>
      Изоляция истории до вступления (<code>JoinSeq</code>), необратимая очистка (<code>DeletedToSeq</code>), белый список для объявлений, мут, чёрный список и блокировка группы.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/cmddemo/?lang=ru"><img src="../../resources/readme/cmd-demo.webp" alt="Демо команд SyncOnce CMD и тихих пушей" width="100%"></a><br>
      <strong>SyncOnce CMD и тихие пуши</strong> · <a href="https://demo.githubim.com/cmddemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/cmddemo/README.md">Исходный код</a><br>
      Надёжные команды <code>sync_once=1</code> от System UID с упорядоченной офлайн-доставкой и ACK, контраст с эфемерными <code>no_persist=1</code> и нулевое засорение списка чатов.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/whiteboarddemo/?lang=ru"><img src="../../resources/readme/whiteboard-demo.webp" alt="Демо совместной интерактивной доски в реальном времени" width="100%"></a><br>
      <strong>Совместная доска в реальном времени</strong> · <a href="https://demo.githubim.com/whiteboarddemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/whiteboarddemo/README.md">Исходный код</a><br>
      Двухуровневая совместная работа: эфемерные курсоры и предпросмотр через <code>no_persist=1</code> (0 записей на диск) плюс долговечные векторные штрихи по порядку <code>message_seq</code> и догрузка после переподключения.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/calldemo/?lang=ru"><img src="../../resources/readme/call-demo.webp" alt="Демо сигнализации аудио- и видеозвонков" width="100%"></a><br>
      <strong>Сигнализация аудио/видеозвонков</strong> · <a href="https://demo.githubim.com/calldemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/calldemo/README.md">Исходный код</a><br>
      Продакшен-сигнализация WebRTC/VoIP: проверка присутствия <code>/user/onlinestatus</code>, одновременный вызов на телефон и ПК (<code>no_persist=1</code>), мгновенная остановка звонка на других устройствах (<code>sync_once=1</code>) и сохранённые карточки звонков.
    </td>
  </tr>
  <tr>
    <td colspan="2" valign="top">
      <a href="https://demo.githubim.com/tracedemo/?lang=ru"><img src="../../resources/readme/trace-demo.webp" alt="Демо рентгена трассировки сообщений и диагностики" width="100%"></a><br>
      <strong>Рентген трассировки сообщений и диагностика</strong> · <a href="https://demo.githubim.com/tracedemo/?lang=ru">Живое демо ↗</a> · <a href="../../demo/tracedemo/README.md">Исходный код</a><br>
      Передавайте 32-символьный hex-заголовок <code>X-WK-Trace-ID</code>, чтобы изучать микросекундные временные шкалы Pebble WAL и кворума (<code>/debug/diagnostics/trace</code>), пакетную запись Group-Commit, доказательство отклонения по чёрному списку до записи в хранилище (<code>reason=4</code>), обратный поиск по <code>client_msg_no</code>, топологию Raft из 256 слотов и живую телеметрию <code>/top/v1/snapshot</code>.
    </td>
  </tr>
</table>

---

## Почему WuKongIM?

Большинство команд либо ежемесячно платят за SaaS по модели MAU с привязкой к вендору, либо собирают и сопровождают связку из MySQL, Redis, Kafka, Etcd, самописных воркеров синхронизации и систем мониторинга ради одного лишь надёжного обмена сообщениями.

**WuKongIM объединяет всё ядро обмена сообщениями в один автономный Go-бинарник для самостоятельного хостинга.**

<p align="center">
  <img src="../../resources/readme/architecture-en.svg" alt="Архитектура WuKongIM v3 в одном бинарном файле — ноль внешних зависимостей" width="100%">
</p>

### Спроектирован для промышленных нагрузок

| Основа | Что вы получаете из коробки |
| --- | --- |
| **Без внешнего промежуточного ПО** | Встроенное хранилище сообщений и метаданных на Pebble, репликация Raft и онлайн-резервное копирование/восстановление. Не нужно администрировать БД, кэш или брокер очередей. |
| **Единая кластерная модель (1 → N)** | **Одноузловой кластер** проходит точно тот же путь Raft с 256 хеш-слотами, что и многоузловой кластер. Добавляйте или выводите узлы онлайн без переписывания бизнес-логики. |
| **Готов к группам на 100 тыс. участников** | Многоядерный шлюз `gnet`, ограниченные очереди с противодавлением (backpressure), долговечные Channel Authority Promises и упорядоченная доставка по каналам с офлайн-синхронизацией. |
| **Нативная поддержка ИИ и мультипротокольность** | Бинарный WKProto (TCP / WS / WSS), JSON-RPC, долговечные инкрементальные AI-потоки (`POST /message/event`), MQTT 5 (превью), HTTP API и синхронные вебхуки `before_send`. |
| **Расширяемость и наблюдаемость** | Песочница `.wkp`-плагинов с горячей перезагрузкой, встроенный Web Manager, комплектный Prometheus, единый CLI `wkcli` (`top`, `bench`, `db`, `migrate`) и Operations MCP в режиме только чтения. |
| **100% владение инфраструктурой** | Лицензия Apache 2.0. Ваше приложение полностью контролирует интерфейс, учётные записи, права доступа и данные. |

### Подтверждённые облачные бенчмарки (`v3.4.5`)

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
  <sub>▶ Реальная съёмка кластера Alibaba Cloud (3 × 16 vCPU / 62 GiB / 1024 GiB ESSD PL2 + 4 выделенных узла нагрузки). Нажмите, чтобы посмотреть живую запись кластера и таблицу подбора серверов по DAU.</sub>
</p>

| Ключевая метрика для CTO | Реальный результат в Alibaba Cloud (`v3.4.5`) |
| --- | --- |
| **Одновременные живые соединения** | **`1,000,000` TCP** (`333,333`/узел · `6.2%` CPU на heartbeat) и **`300,000` WebSocket** — `0` ошибок |
| **Устойчивая пропускная способность** | **`35,000.0 msg/s`** (3 реплики Raft `fsync`, 1 KiB высокая энтропия; пик `42,444.8/s`) · **`94,557.9 msg/s`** (`no_persist=1` сигналинг) |
| **Сквозная задержка доставки** | **`11.0 мс` `RECV P99`** — прямая отправка в сокет после Raft-кворума, **0 потерь сообщений** |
| **Изоляция группы 100k и Multi-Agent** | Фан-аут в группе на 100 000 участников (**`12,220.0 RECV/s`**) сдвигает P99 личных чатов 1v1 всего на **`+18.9 мс`**; `AgentGroup` снижает рассылку на **`98.0%`** |
| **Отказоустойчивость `kill -9` и TCO** | Восстановление после `SIGKILL` лидера за **`4.6 с`** (**0 потерь**); единый бинарник экономит **55%+ бюджета облака** без MySQL, Redis и Kafka |

> Смотрите **живую запись кластера**, **таблицу серверов по DAU** и гид воспроизведения за 30 минут (~$3.50): [Бенчмарки и сайзинг](https://docs.githubim.com/en/server/benchmarks/) · [Графики и скриншоты](https://docs.githubim.com/en/server/benchmarks/results/) · [Воспроизвести за 30 мин](https://docs.githubim.com/en/server/benchmarks/reproduce/) · [Пакет доказательств (`.tar.zst`)](https://docs.githubim.com/benchmarks/public-bench-v3.4.5.tar.zst)

---

## Быстрый старт за 30 секунд

Выберите самый удобный способ развернуть **одноузловой кластер** (включает 256 хеш-слотов, встроенный Manager и Chat Demo):

### Вариант 1: Linux-пакет (APT / DNF)

Подписанные стабильные репозитории для **Ubuntu 24.04**, **Debian 13**, **Rocky Linux 9**, **AlmaLinux 9** и **RHEL 9** (`amd64/x86_64`). Установка Go не требуется.

```bash
# Ubuntu / Debian (для Rocky / Alma / RHEL 9 разверните блок ниже)
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo apt update && sudo apt install -y wukongim

# Инициализация защищённой конфигурации (сохраните выведенный пароль Manager), запуск и проверка
sudo wukongim init
sudo systemctl enable --now wukongim
curl --fail http://127.0.0.1:5001/readyz
```

После ответа `{"ready":true}` откройте **Chat Demo** по адресу `http://127.0.0.1:5001/demo/?lang=en` и **Manager** по адресу `http://127.0.0.1:5301`.

<details>
<summary><strong>Команды для Rocky / Alma / RHEL 9 и удалённый SSH-туннель</strong></summary>

```bash
# Rocky Linux / AlmaLinux / RHEL 9
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo dnf -y --disablerepo='*' --enablerepo=wukongim-stable makecache --refresh
sudo dnf install -y wukongim
sudo wukongim init && sudo systemctl enable --now wukongim
```

По умолчанию конфигурация привязывается к loopback (`127.0.0.1`). Доступ с локального ноутбука через SSH:

```bash
ssh -N -L 5001:127.0.0.1:5001 -L 5200:127.0.0.1:5200 -L 5301:127.0.0.1:5301 user@server-ip
```

Подробности смотрите в [руководстве по развёртыванию на Linux](https://docs.githubim.com/en/server/deployment/linux/) и [руководстве по многоузловому кластеру](https://docs.githubim.com/en/server/deployment/multi-node/).

</details>

### Вариант 2: Docker (`linux/amd64` и `linux/arm64`)

Идентичный канонический дайджест публикуется в **GHCR**, **Docker Hub** и **Alibaba Cloud Registry**, со встроенным Prometheus.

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

> Зеркало для материкового Китая (идентичный дайджест): `registry.cn-shanghai.aliyuncs.com/wukongim/wukongim:3.0.0`. Полная настройка и примечания по запуску без root в Linux (`10001:10001`) приведены в [руководстве по Docker](https://docs.githubim.com/en/server/deployment/docker/).

<details>
<summary><strong>Вариант 3: Локальный запуск всех 15 интерактивных демо из исходного кода</strong></summary>

Потребуются **Go 1.26+**, **Node.js 22.12+ (или 20.19+)** и **npm** (используется встроенная имитационная модель — API-ключ не нужен):

```bash
git clone https://github.com/WuKongIM/WuKongIM.git
cd WuKongIM
node demo/start.mjs
```

Запускает локальный одноузловой кластер на 256 слотов вместе со всеми пятнадцатью демо-бэкендами на loopback и автоматически открывает главную страницу демо. Для запуска без браузера передайте `--no-open`; для остановки нажмите `Ctrl+C`. Подробнее в [руководстве по лаунчеру](../../demo/README.md).

</details>

---

## 10 строк до первого сообщения в реальном времени

WuKongIM чётко отделён от вашей бизнес-логики: ваш бэкенд аутентифицирует пользователей и обращается к **WuKongIM HTTP API**, а клиенты подключаются напрямую к **шлюзу WuKongIM** через официальные SDK.

**1. Подключение и прослушивание на клиенте (`easyjssdk`)**

```ts
import { WKIM, WKIMChannelType, WKIMEvent } from 'easyjssdk';

// Получите { uid, token, websocketUrl } от собственного аутентифицированного бэкенда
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

**2. Отправка с доверенного бэкенда (`HTTP API`)**

```bash
# Регистрация токена клиента (только с доверенного бэкенда)
curl -fsS -X POST http://127.0.0.1:5001/user/token \
  -H 'Content-Type: application/json' \
  -d '{"uid":"bob","token":"bob-token","device_flag":1,"device_level":1}'

# Доставка долговечного сообщения в реальном времени (base64 payload: {"type":1,"content":"Hello from WuKongIM!"})
curl -fsS -X POST http://127.0.0.1:5001/message/send \
  -H 'Content-Type: application/json' \
  -d '{"from_uid":"alice","channel_id":"bob","channel_type":1,"payload":"eyJ0eXBlIjoxLCJjb250ZW50IjoiSGVsbG8gZnJvbSBXdUtvbmdJTSEifQ=="}'
```

> [!IMPORTANT]
> Всегда размещайте WuKongIM HTTP API за доверенным бэкендом или аутентифицированным API-шлюзом — он намеренно делегирует идентификацию пользователей и бизнес-авторизацию вашему приложению. Подробности по офлайн-истории, диалогам и push-уведомлениям смотрите в [полном руководстве WuKongEasySDK](https://docs.githubim.com/en/sdk/easy/full-capabilities/).

### Официальные клиентские SDK

> Обе линейки SDK работают с одним кластером WuKongIM и **разделяют 100% серверных возможностей** (персистентность, офлайн-синхронизация, диалоги и непрочитанные, группы на 100k, мультиустройства, Webhook-push и AI-стриминг). Отличие лишь в толщине клиентской обёртки — **для новых проектов по умолчанию рекомендуем `WuKongEasySDK`**.

| SDK | Слой на клиенте | Поддерживаемые платформы |
| --- | --- | --- |
| [**WuKongEasySDK**](https://docs.githubim.com/en/sdk/easy/) (**Рекомендуется**) | Тонкий транспортный SDK: соединение, обмен сообщениями и события в реальном времени без навязывания локальной БД; в связке с HTTP API доступны все серверные функции | Web · iOS · Android · Flutter · Python · Rust · C# · C++ |
| [**WuKongIMSDK**](https://docs.githubim.com/en/sdk/wukongim/) (Опционально) | SDK с управляемым состоянием (WKProto): добавляет локальное хранилище, список диалогов, счётчики непрочитанных и хуки синхронизации | Android · iOS · JavaScript / Web · Flutter · HarmonyOS |

---

## Эксплуатация с полной наблюдаемостью

Каждый бинарник `wukongim` содержит встроенную **консоль управления Manager** (защищённую JWT / RBAC), встроенные метрики Prometheus, диагностику горячего пути, живую миграцию слотов и онлайн-резервное копирование/восстановление.

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="../../resources/readme/manager-cluster-en.webp"><img src="../../resources/readme/manager-cluster-en.webp" alt="WuKongIM Manager отображает здоровый 3-узловой Raft-кластер" width="100%"></a><br>
      <strong>Состояние и жизненный цикл 3-узлового кластера</strong> — Готовность узлов в реальном времени, Leader/Followers контроллера Raft и онлайн-вывод слотов.
    </td>
    <td width="50%" valign="top">
      <a href="../../resources/readme/manager-slots-en.webp"><img src="../../resources/readme/manager-slots-en.webp" alt="WuKongIM Manager отображает 256 хеш-слотов, распределённых по 3 репликам Raft" width="100%"></a><br>
      <strong>256 хеш-слотов и кворум Raft</strong> — Размещение реплик по слотам, состояние кворума, баланс лидеров и высоты commit/apply.
    </td>
  </tr>
</table>

[Безопасность и доступ](https://docs.githubim.com/en/server/configuration/security/) · [Резервное копирование и восстановление](https://docs.githubim.com/en/server/operations/backup-and-restore/) · [Архитектура](https://docs.githubim.com/en/server/architecture/) · [Эксплуатация и `wkcli`](https://docs.githubim.com/en/server/tools/) · [Справочник по диагностике производительности](../../docs/development/PERF_TRIAGE.md)

---

## Построено на WuKongIM

### TangSengDaoDao · 唐僧叨叨

Корпоративный мессенджер с открытым исходным кодом для самостоятельного хостинга с нативными клиентами для **iOS, Android, Web, Windows, macOS и Ubuntu Linux**. WuKongIM обеспечивает постоянные соединения, маршрутизацию и хранение сообщений, а TangSengDaoDao отвечает за полноценный чат-интерфейс, контакты, группы и корпоративные функции.

[Веб-сайт ↗](https://tsdaodao.com/) · [Исходный код и архитектура ↗](https://github.com/TangSengDaoDao/TangSengDaoDaoServer)

---

## Сборка и участие в разработке

Репозиторий закреплён на версии **Go 1.26.12**. Ознакомьтесь с [руководством по конфигурации](https://docs.githubim.com/en/server/configuration/), [соглашениями репозитория](../../AGENTS.md) и [руководством по CI](../../docs/development/CI.md).

```bash
GOWORK=off go build ./cmd/wukongim ./cmd/wkcli
GOWORK=off go test ./cmd/... ./internal/... ./pkg/... ./scripts/... ./docker/... -count=1
```

Исходный код фронтенда находится в [`web/`](../../web/README.md) (Manager) и [`demo/`](../../demo/README.md) (15 встроенных демо); после изменения UI пересоберите и закоммитьте встроенные статические ресурсы.

## Сообщество и поддержка

- **Ошибки и предложения по функциям**: [GitHub Issues](https://github.com/WuKongIM/WuKongIM/issues)
- **Релизы и список изменений**: [GitHub Releases](https://github.com/WuKongIM/WuKongIM/releases) · [CHANGELOG.md](../../CHANGELOG.md)
- **Сообщество в WeChat (на китайском)**: добавьте **`wukongimgo`** в WeChat с пометкой `WuKongIM`

## Благодарности

WuKongIM опирается на выдающиеся проекты с открытым исходным кодом. Особая благодарность:

- **Хранилище и консенсус**: [CockroachDB Pebble](https://github.com/cockroachdb/pebble) · [etcd/raft](https://github.com/etcd-io/raft)
- **Сеть, HTTP и конкурентность**: [gnet](https://github.com/panjf2000/gnet) · [ants](https://github.com/panjf2000/ants) · [Gin](https://github.com/gin-gonic/gin) · [Zap](https://github.com/uber-go/zap) · [Cobra](https://github.com/spf13/cobra)
- **Наблюдаемость и протоколы**: [Prometheus](https://github.com/prometheus/prometheus) · [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) · [Eclipse Paho](https://github.com/eclipse-paho/paho.golang)
- **Консоль Manager и документация**: [React](https://github.com/facebook/react) · [Vite](https://github.com/vitejs/vite) · [Tailwind CSS](https://github.com/tailwindlabs/tailwindcss) · [shadcn/ui](https://github.com/shadcn-ui/ui) · [Recharts](https://github.com/recharts/recharts) · [Fumadocs](https://github.com/fuma-nama/fumadocs)

А также благодарим каждого контрибьютора и участника сообщества, который сообщает об ошибках, проводит нагрузочное тестирование кластеров и помогает улучшать WuKongIM.

---

<p align="center">
  Если WuKongIM избавляет вас от создания и поддержки сложного стека обмена сообщениями,<br>
  <strong>поставьте ⭐ на GitHub</strong> — это поможет большему числу разработчиков узнать о проекте!
</p>

<p align="center">
  <a href="https://githubim.com">Веб-сайт</a> ·
  <a href="https://docs.githubim.com/en/">Документация</a> ·
  <a href="https://demo.githubim.com/?lang=ru">Живые демо</a><br>
  <a href="../../README.md">English</a> ·
  <a href="../../README_CN.md">简体中文</a> ·
  <a href="./README.zh-TW.md">繁體中文</a> ·
  <a href="./README.ja.md">日本語</a> ·
  <a href="./README.ko.md">한국어</a> ·
  <a href="./README.es.md">Español</a> ·
  <a href="./README.pt-BR.md">Português</a> ·
  <strong>Русский</strong><br>
  Распространяется под лицензией <a href="../../LICENSE">Apache License 2.0</a>.
</p>
