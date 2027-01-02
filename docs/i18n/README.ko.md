<p align="center">
  <a href="https://demo.githubim.com/?lang=ko">
    <img src="../../resources/readme/wukongim-hero.webp" alt="WuKongIM — 하나의 바이너리로 완성하는 실시간 메시징 코어." width="100%">
  </a>
</p>

<h2 align="center">하나의 바이너리로 완성하는 실시간 메시징 코어.</h2>

<p align="center">
  <strong>채팅, AI 스트리밍, Agent 워크플로, 고객 상담, 라이브 방송, IoT</strong>를 위한 오픈소스 셀프호스팅 실시간 메시징 엔진.<br>
  내장 Pebble 스토리지, 256-슬롯 Raft 클러스터링, 통합 관측성 기본 탑재 — <strong>MySQL, Redis, Kafka, Etcd가 필요 없습니다.</strong>
</p>

<p align="center">
  <a href="https://github.com/WuKongIM/WuKongIM/releases/tag/v3.4.6"><img src="https://img.shields.io/badge/release-v3.4.6-2EA44F?style=flat-square" alt="v3.4.6"></a>
  <a href="https://github.com/WuKongIM/WuKongIM/stargazers"><img src="https://img.shields.io/github/stars/WuKongIM/WuKongIM?style=flat-square&color=FF7E52&logo=github" alt="GitHub Stars"></a>
  <a href="../../go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+"></a>
  <a href="https://pkg.go.dev/github.com/WuKongIM/WuKongIM"><img src="https://pkg.go.dev/badge/github.com/WuKongIM/WuKongIM.svg" alt="Go Reference"></a>
  <a href="https://goreportcard.com/report/github.com/WuKongIM/WuKongIM"><img src="https://goreportcard.com/badge/github.com/WuKongIM/WuKongIM?style=flat-square" alt="Go Report Card"></a>
  <a href="https://app.codecov.io/gh/WuKongIM/WuKongIM"><img src="https://codecov.io/gh/WuKongIM/WuKongIM/graph/badge.svg?style=flat-square" alt="Codecov"></a>
  <a href="https://docs.githubim.com/en/server/deployment/docker/"><img src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?style=flat-square&logo=docker&logoColor=white" alt="Docker 멀티 아키텍처"></a>
  <a href="../../LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue?style=flat-square" alt="Apache 2.0"></a>
  <a href="https://demo.githubim.com/?lang=ko"><img src="https://img.shields.io/badge/Live%20Demo-15%20Scenarios-FF6B42?style=flat-square" alt="15개 라이브 데모"></a>
  <a href="https://docs.githubim.com/en/server/benchmarks/"><img src="https://img.shields.io/badge/Benchmarks-v3.4.5%20Audited-0E8A16?style=flat-square" alt="v3.4.5 Audited Benchmarks"></a>
</p>

<p align="center">
  <a href="https://demo.githubim.com/?lang=ko"><strong>15개 라이브 데모 체험 ↗</strong></a> ·
  <a href="https://docs.githubim.com/en/server/benchmarks/"><strong>성능 벤치마크 (v3.4.5) ↗</strong></a> ·
  <a href="#30초-빠른-시작">빠른 시작</a> ·
  <a href="#왜-wukongim인가요">아키텍처</a> ·
  <a href="https://docs.githubim.com/en/">문서</a> ·
  <a href="https://docs.githubim.com/v3">v3.0.0 출시</a>
</p>

<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="../../README_CN.md">简体中文</a> ·
  <a href="./README.zh-TW.md">繁體中文</a> ·
  <a href="./README.ja.md">日本語</a> ·
  <strong>한국어</strong> ·
  <a href="./README.es.md">Español</a> ·
  <a href="./README.pt-BR.md">Português</a> ·
  <a href="./README.ru.md">Русский</a>
</p>

> [!TIP]
> - **AI 코딩 에이전트(Claude Code, Codex, Cursor)로 개발 중이신가요?** 공식 Skill을 설치(`npx skills add WuKongIM/WuKongIM --skill wukongim-dev`)하고 `wukongim dev`로 256 슬롯 단일 노드 클러스터 샌드박스를 즉시 실행하거나, 에이전트에 [`llms.txt`](https://docs.githubim.com/llms.txt) 및 [AI 통합 가이드](https://docs.githubim.com/en/guide/integration/ai-agents/)를 연결하세요.
> - **WuKongIM v3.0.0 정식 버전(GA)이 출시되었습니다.** v2 또는 이전 v3 베타에서 업그레이드하시나요? [업그레이드 및 오프라인 마이그레이션 가이드](https://docs.githubim.com/en/server/operations/upgrade-and-migration/)(`wkcli migrate`)를 먼저 확인하세요.

---

## 직접 체험해 보기

실제 WuKongIM 클러스터에서 구동되는 **15가지 엔드투엔드 시나리오**를 **[demo.githubim.com](https://demo.githubim.com/?lang=ko)**에서 설치 없이, LLM API 키 없이 바로 체험할 수 있습니다. 원하는 미리보기를 클릭해 브라우저에서 즉시 실행해 보세요.

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/streamdemo/?lang=ko"><img src="../../resources/readme/stream-demo.webp" alt="AI 스트리밍 응답 데모" width="100%"></a><br>
      <strong>AI 스트리밍 응답</strong> · <a href="https://demo.githubim.com/streamdemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/streamdemo/README.md">소스 코드</a><br>
      영속 채널을 통한 LLM 증분 스트리밍 출력. 스트림 도중 취소, 오류 경계 처리, 재연결 복구를 지원합니다.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/agentdemo/?lang=ko"><img src="../../resources/readme/agent-demo.webp" alt="Agent 도구 호출 및 승인 데모" width="100%"></a><br>
      <strong>Agent 작업 어시스턴트</strong> · <a href="https://demo.githubim.com/agentdemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/agentdemo/README.md">소스 코드</a><br>
      실시간 도구 호출 트레이스, Human-in-the-Loop 승인 카드, 일시 중지 및 취소 — 멀티 디바이스 동기화와 영구 감사 로그를 제공합니다.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/supportdemo/?lang=ko"><img src="../../resources/readme/support-demo.webp" alt="고객 상담 AI 및 상담원 인계 데모" width="100%"></a><br>
      <strong>고객 상담 데스크</strong> · <a href="https://demo.githubim.com/supportdemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/supportdemo/README.md">소스 코드</a><br>
      AI 1차 응대에서 전문 상담원으로의 매끄러운 인계. 격리된 채널 전반에서 방문자 대화 맥락을 온전히 유지합니다.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/livedemo/?lang=ko"><img src="../../resources/readme/live-demo.webp" alt="라이브 룸 및 실시간 탄막 데모" width="100%"></a><br>
      <strong>라이브 룸 및 실시간 탄막</strong> · <a href="https://demo.githubim.com/livedemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/livedemo/README.md">소스 코드</a><br>
      비영속 실시간 탄막, 대량 좋아요 버스트, 호스트 고정 공지, 룸별 음소거 관리 및 재연결 스냅샷 복구.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/mqttdemo/?lang=ko"><img src="../../resources/readme/mqtt-demo.webp" alt="MQTT 5 스마트 스토어 IoT 및 IM 데모" width="100%"></a><br>
      <strong>MQTT 5 스마트 스토어 (IoT × IM)</strong> · <a href="https://demo.githubim.com/mqttdemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/mqttdemo/README.md">소스 코드</a><br>
      냉동고 경보, 원격 제어 명령, QoS 1 수신 확인, 오프라인 세션 적체 복구 및 매장 직원 간 IM 협업을 단일 클러스터에서 처리합니다.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/demo/?lang=ko"><img src="../../resources/readme/chat-demo-en.png" alt="1:1 및 그룹 채팅 데모" width="100%"></a><br>
      <strong>1:1 및 그룹 채팅</strong> · <a href="https://demo.githubim.com/demo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/chatdemo/README.md">소스 코드</a><br>
      순서 보장 전달, 메시지 수정, 멀티 디바이스 세션 및 오프라인 히스토리 복구(<a href="../../resources/readme/chat-demo-mobile-cn.webp">모바일 반응형 UI</a> 지원).
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/swarmdemo/?lang=ko"><img src="../../resources/readme/swarm-demo.webp" alt="Multi-Agent Swarm 협업 데모" width="100%"></a><br>
      <strong>Multi-Agent Swarm</strong> · <a href="https://demo.githubim.com/swarmdemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/swarmdemo/README.md">소스 코드</a><br>
      다중 에이전트 그룹 협업(<code>ChannelType 12</code>): 선택적 호출(Wakeup), <code>stream.finish</code> 핸드오프, 파생 스레드(Thread) 및 무한 루프 가드.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/multidevicedemo/?lang=ko"><img src="../../resources/readme/multidevice-demo.webp" alt="멀티 디바이스 동기화 및 강제 로그아웃 데모" width="100%"></a><br>
      <strong>멀티 디바이스 동기화 및 강제 로그아웃</strong> · <a href="https://demo.githubim.com/multidevicedemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/multidevicedemo/README.md">소스 코드</a><br>
      모바일, PC, 멀티탭 Web Slave 간 크로스 플랫폼 동기화, 동일 유형 Master 중복 로그인 차단, 세션/디바이스 단위 해지 및 오프라인 따라잡기.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/webhookdemo/?lang=ko"><img src="../../resources/readme/webhook-demo.webp" alt="Webhook 모더레이션 및 오프라인 푸시 데모" width="100%"></a><br>
      <strong>Webhook 모더레이션 및 오프라인 푸시</strong> · <a href="https://demo.githubim.com/webhookdemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/webhookdemo/README.md">소스 코드</a><br>
      HMAC 서명 검증 기반 <code>msg.before_send</code> 허용·마스킹 치환·사용자 정의 차단, 멱등 <code>msg.offline</code> 잠금화면 푸시 및 세션 상태 이벤트.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/collabdemo/?lang=ko"><img src="../../resources/readme/collab-demo.webp" alt="팀 협업 및 메시지 진화 데모" width="100%"></a><br>
      <strong>팀 협업 및 메시지 진화</strong> · <a href="https://demo.githubim.com/collabdemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/collabdemo/README.md">소스 코드</a><br>
      <code>409</code> 낙관적 잠금 기반 인플레이스 메시지 수정, 파생 <code>t1/2</code> 스레드, 실시간 Event Lane 리액션 및 승인 카드.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/groupguarddemo/?lang=ko"><img src="../../resources/readme/groupguard-demo.webp" alt="그룹 거버넌스 및 프라이버시 경계 데모" width="100%"></a><br>
      <strong>그룹 거버넌스 및 프라이버시 경계</strong> · <a href="https://demo.githubim.com/groupguarddemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/groupguarddemo/README.md">소스 코드</a><br>
      <code>JoinSeq</code> 가입 전 대화 내역 격리, <code>DeletedToSeq</code> 삭제 후 재노출 방지, 공지 화이트리스트, 음소거, 차단 목록 및 밴 제어.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/cmddemo/?lang=ko"><img src="../../resources/readme/cmd-demo.webp" alt="SyncOnce CMD 및 사일런트 푸시 데모" width="100%"></a><br>
      <strong>SyncOnce CMD 및 사일런트 푸시</strong> · <a href="https://demo.githubim.com/cmddemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/cmddemo/README.md">소스 코드</a><br>
      System UID <code>sync_once=1</code> 신뢰성 명령(오프라인 순서 재전송 및 ACK), <code>no_persist=1</code> 일시 신호 비교, 채팅 목록 오염 제로.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/whiteboarddemo/?lang=ko"><img src="../../resources/readme/whiteboard-demo.webp" alt="실시간 협업 화이트보드 데모" width="100%"></a><br>
      <strong>실시간 협업 화이트보드</strong> · <a href="https://demo.githubim.com/whiteboarddemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/whiteboarddemo/README.md">소스 코드</a><br>
      이중 레이어 실시간 협업: <code>no_persist=1</code> 일시 커서 및 드로잉 미리보기(저장 0건) + <code>message_seq</code> 순서 보장 영구 벡터 리플레이 및 오프라인 복구.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/calldemo/?lang=ko"><img src="../../resources/readme/call-demo.webp" alt="음성 및 영상 통화 시그널링 데모" width="100%"></a><br>
      <strong>음성/영상 통화 시그널링</strong> · <a href="https://demo.githubim.com/calldemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/calldemo/README.md">소스 코드</a><br>
      프로덕션 WebRTC/VoIP 시그널링: <code>/user/onlinestatus</code> 온라인 확인, 모바일+PC 동시 벨 울림(<code>no_persist=1</code>), 타 기기 즉시 울림 중지(<code>sync_once=1</code>), 영구 통화 기록 카드.
    </td>
  </tr>
  <tr>
    <td colspan="2" valign="top">
      <a href="https://demo.githubim.com/tracedemo/?lang=ko"><img src="../../resources/readme/trace-demo.webp" alt="메시지 트레이스 X-Ray 및 진단 데모" width="100%"></a><br>
      <strong>메시지 트레이스 X-Ray 및 진단</strong> · <a href="https://demo.githubim.com/tracedemo/?lang=ko">라이브 데모 ↗</a> · <a href="../../demo/tracedemo/README.md">소스 코드</a><br>
      32자리 16진수 <code>X-WK-Trace-ID</code> 헤더를 주입해 <code>/debug/diagnostics/trace</code>에서 마이크로초 단위 Pebble WAL 및 Quorum 플레임 타임라인, Group-Commit 배칭, 저장 전 차단 목록 거절 증명(<code>reason=4</code>), <code>client_msg_no</code> 역추적, 256-슬롯 Raft 토폴로지, 실시간 <code>/top/v1/snapshot</code> 텔레메트리를 확인하세요.
    </td>
  </tr>
</table>

---

## 왜 WuKongIM인가요?

대부분의 팀은 벤더 종속성이 있는 MAU 기반 SaaS 요금을 계속 지불하거나, 안정적인 메시징 하나를 구현하기 위해 MySQL, Redis, Kafka, Etcd, 커스텀 동기화 워커, 모니터링 스택까지 직접 엮어 운영해야 합니다.

**WuKongIM은 전체 메시징 코어를 단 하나의 셀프호스팅 Go 바이너리로 통합했습니다.**

<p align="center">
  <img src="../../resources/readme/architecture-en.svg" alt="WuKongIM v3 단일 바이너리 아키텍처 — 외부 의존성 제로" width="100%">
</p>

### 프로덕션 규모를 위한 설계

| 핵심 축 | 기본 제공 기능 |
| --- | --- |
| **외부 미들웨어 제로** | Pebble 기반 메시지/메타데이터 스토리지, Raft 복제, 온라인 백업/복구를 내장해 별도의 DB, 캐시, MQ를 운영할 필요가 없습니다. |
| **단일 클러스터 모델 (1 → N)** | **단일 노드 클러스터**도 멀티 노드 클러스터와 완전히 동일한 256 해시 슬롯 Raft 경로로 동작합니다. 비즈니스 로직 수정 없이 온라인으로 노드를 추가하거나 드레인할 수 있습니다. |
| **10만 명 대규모 그룹 지원** | 멀티코어 `gnet` 게이트웨이, 유한 백프레셔 큐, 영구 Channel Authority Promises로 채널별 순서 보장 전달과 오프라인 동기화를 제공합니다. |
| **AI 및 멀티 프로토콜 네이티브** | 바이너리 WKProto(TCP / WS / WSS), JSON-RPC, 영구 증분 AI 스트림(`POST /message/event`), MQTT 5(프리뷰), HTTP API, 동기 `before_send` Webhook을 지원합니다. |
| **확장성과 관측성** | 핫 리로드 샌드박스 `.wkp` 플러그인, 내장 Web Manager, 번들 Prometheus, 통합 CLI `wkcli`(`top`, `bench`, `db`, `migrate`), 읽기 전용 Operations MCP를 제공합니다. |
| **100% 소유권** | Apache 2.0 라이선스. UI, 계정, 권한, 데이터의 완전한 소유권을 애플리케이션이 유지합니다. |

### 검증된 클라우드 실측 벤치마크 (`v3.4.5`)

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
    <img src="../images/benchmarks/shot-1m-connections.webp" alt="WuKongIM v3.4.5 Web Manager & Benchmark Terminal (1,000,000 Live Connections)" width="100%">
  </a><br>
  <sub>▶ Alibaba Cloud 실제 클러스터 촬영 (3 × 16 vCPU / 62 GiB / 1024 GiB ESSD PL2 + 전용 부하 호스트 4대). 클릭하여 라이브 분할 화면 영상과 DAU별 서버 산정표를 확인하세요.</sub>
</p>

| 핵심 의사결정 지표 | Alibaba Cloud 실측 결과 (`v3.4.5`) |
| --- | --- |
| **실시간 동시 연결** | **`1,000,000` TCP** (`333,333`/노드 · 하트비트 CPU `6.2%`) & **`300,000` WebSocket** — 오류 `0` |
| **지속 메시지 처리량** | **`35,000.0 msg/s`** (3복제본 Raft `fsync`, 1 KiB 고엔트로피; 피크 `42,444.8/s`) · **`94,557.9 msg/s`** (`no_persist=1` 실시간 시그널링) |
| **종단간 전달 지연 시간** | **`11.0 ms` `RECV P99`** — Raft 커밋 직후 소켓 푸시, **메시지 유실 0** |
| **10만 명 그룹 & Agent 격리** | 10만 명 대형 그룹 팬아웃(**`12,220.0 RECV/s`**) 중에도 1:1 채팅 P99 편차는 단 **`+18.9 ms`**; `AgentGroup` 불필요 팬아웃 **`98.0%` 절감** |
| **`kill -9` 자동 복구 & 비용 절감** | 리더 강제 종료 후 **`4.6초`** 만에 자동 선출 복구(**유실 0**); 단일 바이너리로 MySQL/Redis/Kafka 제거, 서버 비용 **55%+ 절감** |

> **실제 클러스터 라이브 영상**, **DAU별 서버 구매 가이드**, 30분 재현 방법: [벤치마크 & 서버 산정](https://docs.githubim.com/en/server/benchmarks/) · [차트 & 실제 스크린샷](https://docs.githubim.com/en/server/benchmarks/results/) · [30분 재현 가이드](https://docs.githubim.com/en/server/benchmarks/reproduce/) · [원본 증거 번들(`.tar.zst`)](https://docs.githubim.com/benchmarks/public-bench-v3.4.5.tar.zst)

---

## 30초 빠른 시작

가장 빠른 방법으로 **단일 노드 클러스터**(256 해시 슬롯, 내장 Manager, 채팅 데모 포함)를 바로 실행해 보세요.

### 방법 1: Linux 패키지 (APT / DNF)

**Ubuntu 24.04**, **Debian 13**, **Rocky Linux 9**, **AlmaLinux 9**, **RHEL 9**(`amd64/x86_64`)용 서명된 안정 리포지토리를 제공합니다. Go 설치가 필요 없습니다.

```bash
# Ubuntu / Debian (Rocky / Alma / RHEL 9는 아래 펼치기 참조)
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo apt update && sudo apt install -y wukongim

# 보안 설정 초기화(출력되는 Manager 비밀번호를 보관하세요), 서비스 시작 및 준비 상태 확인
sudo wukongim init
sudo systemctl enable --now wukongim
curl --fail http://127.0.0.1:5001/readyz
```

`{"ready":true}` 응답이 확인되면 **Chat Demo**(`http://127.0.0.1:5001/demo/?lang=en`)와 **Manager**(`http://127.0.0.1:5301`)에 접속할 수 있습니다.

<details>
<summary><strong>Rocky / Alma / RHEL 9 명령어 및 원격 SSH 터널</strong></summary>

```bash
# Rocky Linux / AlmaLinux / RHEL 9
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo dnf -y --disablerepo='*' --enablerepo=wukongim-stable makecache --refresh
sudo dnf install -y wukongim
sudo wukongim init && sudo systemctl enable --now wukongim
```

기본 설정은 루프백(`127.0.0.1`)에 바인딩됩니다. 로컬 PC에서 SSH 터널로 접속하려면 다음 명령을 실행하세요.

```bash
ssh -N -L 5001:127.0.0.1:5001 -L 5200:127.0.0.1:5200 -L 5301:127.0.0.1:5301 user@server-ip
```

자세한 내용은 [Linux 배포 가이드](https://docs.githubim.com/en/server/deployment/linux/)와 [멀티 노드 클러스터 가이드](https://docs.githubim.com/en/server/deployment/multi-node/)를 참고하세요.

</details>

### 방법 2: Docker (`linux/amd64` & `linux/arm64`)

**GHCR**, **Docker Hub**, **Alibaba Cloud Registry**에 동일한 다이제스트로 배포되며 Prometheus가 기본 번들되어 있습니다.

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

> 중국 본토 미러(동일 다이제스트): `registry.cn-shanghai.aliyuncs.com/wukongim/wukongim:3.0.0`. 전체 설정과 Linux 비루트(`10001:10001`) 권한 안내는 [Docker 가이드](https://docs.githubim.com/en/server/deployment/docker/)를 확인하세요.

<details>
<summary><strong>방법 3: 소스에서 15개 인터랙티브 데모 전체를 로컬 실행</strong></summary>

**Go 1.26+**, **Node.js 22.12+(또는 20.19+)**, **npm**이 필요합니다(내장 시뮬레이션 모델을 사용하므로 API 키 불필요).

```bash
git clone https://github.com/WuKongIM/WuKongIM.git
cd WuKongIM
node demo/start.mjs
```

로컬 루프백에서 256-슬롯 단일 노드 클러스터와 15개 데모 백엔드를 모두 구동하고 Demo 홈을 자동으로 엽니다. 헤드리스 환경에서는 `--no-open`을 전달하고, `Ctrl+C`로 종료할 수 있습니다. 자세한 내용은 [런처 가이드](../../demo/README.md)를 참조하세요.

</details>

---

## 10줄의 코드로 첫 실시간 메시지 주고받기

WuKongIM은 비즈니스 로직과 깔끔하게 분리되어 있습니다. 여러분의 백엔드가 사용자 인증을 수행하고 **WuKongIM HTTP API**를 호출하며, 클라이언트는 공식 SDK를 통해 **WuKongIM 게이트웨이**에 직접 연결합니다.

**1. 클라이언트에서 연결 및 수신 (`easyjssdk`)**

```ts
import { WKIM, WKIMChannelType, WKIMEvent } from 'easyjssdk';

// 인증된 자체 백엔드에서 { uid, token, websocketUrl } 발급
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

**2. 신뢰할 수 있는 백엔드에서 푸시 (`HTTP API`)**

```bash
# 클라이언트 토큰 등록 (신뢰할 수 있는 백엔드 전용)
curl -fsS -X POST http://127.0.0.1:5001/user/token \
  -H 'Content-Type: application/json' \
  -d '{"uid":"bob","token":"bob-token","device_flag":1,"device_level":1}'

# 영구 실시간 메시지 전송 (base64 payload: {"type":1,"content":"Hello from WuKongIM!"})
curl -fsS -X POST http://127.0.0.1:5001/message/send \
  -H 'Content-Type: application/json' \
  -d '{"from_uid":"alice","channel_id":"bob","channel_type":1,"payload":"eyJ0eXBlIjoxLCJjb250ZW50IjoiSGVsbG8gZnJvbSBXdUtvbmdJTSEifQ=="}'
```

> [!IMPORTANT]
> WuKongIM HTTP API는 항상 신뢰할 수 있는 백엔드나 인증된 API 게이트웨이 뒤에만 배치하세요. 사용자 신원 확인과 비즈니스 권한 부여는 의도적으로 애플리케이션에 위임되어 있습니다. 오프라인 복구, 대화 목록, 푸시 연동 가이드는 [WuKongEasySDK 전체 기능 통합](https://docs.githubim.com/en/sdk/easy/full-capabilities/)을 참고하세요.

### 공식 클라이언트 SDK

> 두 SDK는 동일한 WuKongIM 클러스터에 연결되며 **서버 측 기능은 100% 동일**합니다(영속 저장, 오프라인 동기화, 대화·읽지 않음 관리, 10만 명 그룹, 멀티 디바이스 동기화, Webhook 푸시, AI 스트리밍). 차이는 클라이언트 상태 래핑 범위뿐이며 **신규 프로젝트는 `WuKongEasySDK`를 기본 권장**합니다.

| SDK | 클라이언트 래핑 범위 | 지원 플랫폼 |
| --- | --- | --- |
| [**WuKongEasySDK**](https://docs.githubim.com/en/sdk/easy/) (**권장**) | 얇은 전송 계층 SDK: 연결·메시지·실시간 이벤트만 담당하며 앱의 저장소/상태 관리를 강제하지 않고 HTTP API와 결합해 모든 서버 기능 활용 | Web · iOS · Android · Flutter · Python · Rust · C# · C++ |
| [**WuKongIMSDK**](https://docs.githubim.com/en/sdk/wukongim/) (선택) | 관리형 상태 계층 SDK (WKProto): 연결 위에 로컬 저장소, 대화 목록, 읽지 않음 카운트 및 동기화 콜백을 내장 | Android · iOS · JavaScript / Web · Flutter · HarmonyOS |

---

## 완벽한 가시성으로 운영하는 클러스터

모든 `wukongim` 바이너리에는 **Manager 운영 콘솔**(JWT / RBAC 보호), 내장 Prometheus 메트릭, 핫패스 진단, 라이브 슬롯 마이그레이션, 온라인 백업/복구가 기본 포함되어 있습니다.

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="../../resources/readme/manager-cluster-en.webp"><img src="../../resources/readme/manager-cluster-en.webp" alt="정상 동작 중인 3노드 Raft 클러스터를 보여주는 WuKongIM Manager" width="100%"></a><br>
      <strong>3노드 클러스터 상태 및 라이프사이클</strong> — 실시간 노드 준비 상태, Raft Controller Leader/Follower 역할, 온라인 슬롯 드레인.
    </td>
    <td width="50%" valign="top">
      <a href="../../resources/readme/manager-slots-en.webp"><img src="../../resources/readme/manager-slots-en.webp" alt="3개 복제본에 분산된 256 해시 슬롯을 보여주는 WuKongIM Manager" width="100%"></a><br>
      <strong>256 해시 슬롯 및 Raft 쿼럼</strong> — 슬롯별 복제본 배치, 쿼럼 상태, 리더 균형, 커밋/적용 높이를 한눈에 확인.
    </td>
  </tr>
</table>

[보안 및 접근 제어](https://docs.githubim.com/en/server/configuration/security/) · [백업 및 복구](https://docs.githubim.com/en/server/operations/backup-and-restore/) · [아키텍처](https://docs.githubim.com/en/server/architecture/) · [운영 및 `wkcli`](https://docs.githubim.com/en/server/tools/) · [성능 진단 런북](../../docs/development/PERF_TRIAGE.md)

---

## WuKongIM으로 구축된 사례

### TangSengDaoDao · 唐僧叨叨

**iOS, Android, Web, Windows, macOS, Ubuntu Linux** 네이티브 클라이언트를 갖춘 오픈소스 셀프호스팅 엔터프라이즈 메시징 제품입니다. WuKongIM이 영구 연결, 메시지 라우팅 및 저장소를 담당하고, TangSengDaoDao가 완전한 채팅 UI, 연락처, 그룹 및 기업 기능을 제공합니다.

[웹사이트 ↗](https://tsdaodao.com/) · [소스 코드 및 아키텍처 ↗](https://github.com/TangSengDaoDao/TangSengDaoDaoServer)

---

## 빌드 및 기여하기

이 저장소는 **Go 1.26.12** 버전을 사용합니다. [설정 가이드](https://docs.githubim.com/en/server/configuration/), [저장소 컨벤션](../../AGENTS.md), [CI 가이드](../../docs/development/CI.md)를 참고해 주세요.

```bash
GOWORK=off go build ./cmd/wukongim ./cmd/wkcli
GOWORK=off go test ./cmd/... ./internal/... ./pkg/... ./scripts/... ./docker/... -count=1
```

프론트엔드 소스는 [`web/`](../../web/README.md)(Manager)와 [`demo/`](../../demo/README.md)(15개 내장 데모)에 위치합니다. UI 변경 후에는 임베디드 에셋을 다시 빌드하여 함께 커밋해 주세요.

## 커뮤니티 및 지원

- **이슈 및 기능 요청**: [GitHub Issues](https://github.com/WuKongIM/WuKongIM/issues)
- **릴리스 및 변경 이력**: [GitHub Releases](https://github.com/WuKongIM/WuKongIM/releases) · [CHANGELOG.md](../../CHANGELOG.md)
- **WeChat 커뮤니티(중국어)**: WeChat에서 **`wukongimgo`** 추가 (메모에 `WuKongIM` 기재)

## 감사의 말

WuKongIM은 뛰어난 오픈소스 프로젝트들의 기반 위에 세워졌습니다. 특히 다음 프로젝트들에 깊이 감사드립니다:

- **스토리지 및 분산 합의**: [CockroachDB Pebble](https://github.com/cockroachdb/pebble) · [etcd/raft](https://github.com/etcd-io/raft)
- **네트워킹, HTTP 및 동시성**: [gnet](https://github.com/panjf2000/gnet) · [ants](https://github.com/panjf2000/ants) · [Gin](https://github.com/gin-gonic/gin) · [Zap](https://github.com/uber-go/zap) · [Cobra](https://github.com/spf13/cobra)
- **관측성 및 프로토콜**: [Prometheus](https://github.com/prometheus/prometheus) · [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) · [Eclipse Paho](https://github.com/eclipse-paho/paho.golang)
- **Manager 콘솔 및 문서**: [React](https://github.com/facebook/react) · [Vite](https://github.com/vitejs/vite) · [Tailwind CSS](https://github.com/tailwindlabs/tailwindcss) · [shadcn/ui](https://github.com/shadcn-ui/ui) · [Recharts](https://github.com/recharts/recharts) · [Fumadocs](https://github.com/fuma-nama/fumadocs)

그리고 이슈 제보, 클러스터 벤치마킹, 코드 개선에 참여해 주신 모든 기여자와 커뮤니티 멤버 여러분께 감사드립니다.

---

<p align="center">
  WuKongIM이 복잡한 메시징 스택을 직접 구축하고 운영하는 수고를 덜어주었다면,<br>
  <strong>GitHub에서 ⭐ Star를 눌러주세요</strong> — 더 많은 개발자가 프로젝트를 발견하는 데 큰 힘이 됩니다!
</p>

<p align="center">
  <a href="https://githubim.com">웹사이트</a> ·
  <a href="https://docs.githubim.com/en/">문서</a> ·
  <a href="https://demo.githubim.com/?lang=ko">라이브 데모</a><br>
  <a href="../../README.md">English</a> ·
  <a href="../../README_CN.md">简体中文</a> ·
  <a href="./README.zh-TW.md">繁體中文</a> ·
  <a href="./README.ja.md">日本語</a> ·
  <strong>한국어</strong> ·
  <a href="./README.es.md">Español</a> ·
  <a href="./README.pt-BR.md">Português</a> ·
  <a href="./README.ru.md">Русский</a><br>
  <a href="../../LICENSE">Apache License 2.0</a> 라이선스로 배포됩니다.
</p>
