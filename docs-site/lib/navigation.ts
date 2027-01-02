import { easySdkReleases } from './easy-sdk-version';
import {
  productHTTPOpenAPIReferenceGroups,
  productHTTPOpenAPIReferenceOperations,
  type ProductHTTPOpenAPIMethod,
} from './product-http-openapi';

export const locales = ['zh', 'en'] as const;

export type Locale = (typeof locales)[number];
export type PublicationStatus = 'published' | 'planned';
export type NavigationHTTPMethod = Uppercase<ProductHTTPOpenAPIMethod>;

export interface LocalizedText {
  zh: string;
  en: string;
}

export interface NavigationPage {
  /** Relative route path below its parent; nested pages use slash-separated segments. */
  slug: string;
  label: LocalizedText;
  description: LocalizedText;
  status: PublicationStatus;
  /** HTTP method shown beside one OpenAPI operation in the sidebar. */
  method?: NavigationHTTPMethod;
}

export interface NavigationGroup extends NavigationPage {
  children: NavigationNode[];
  /** Keeps direct child routes at the domain root while grouping them in the sidebar. */
  childrenAtDomainRoot?: boolean;
}

export type NavigationNode = NavigationPage | NavigationGroup;

export interface DocumentationDomain extends Omit<NavigationPage, 'slug'> {
  key: 'guide' | 'server' | 'sdk' | 'api';
  pages: NavigationPage[];
  groups: NavigationGroup[];
}

/** Localized, addressable menu entry consumed by routing and publishing outputs. */
export interface NavigationEntry {
  locale: Locale;
  domain: DocumentationDomain['key'];
  slugs: string[];
  url: string;
  label: string;
  description: string;
  status: PublicationStatus;
  kind: 'domain' | 'page' | 'group';
}

function text(zh: string, en: string): LocalizedText {
  return { zh, en };
}

function navigationPage(
  status: PublicationStatus,
  slug: string,
  zhLabel: string,
  enLabel: string,
  zhDescription: string,
  enDescription: string,
): NavigationPage {
  return {
    slug,
    label: text(zhLabel, enLabel),
    description: text(zhDescription, enDescription),
    status,
  };
}

function plannedPage(
  slug: string,
  zhLabel: string,
  enLabel: string,
  zhDescription: string,
  enDescription: string,
): NavigationPage {
  return navigationPage(
    'planned',
    slug,
    zhLabel,
    enLabel,
    zhDescription,
    enDescription,
  );
}

function publishedPage(
  slug: string,
  zhLabel: string,
  enLabel: string,
  zhDescription: string,
  enDescription: string,
): NavigationPage {
  return navigationPage(
    'published',
    slug,
    zhLabel,
    enLabel,
    zhDescription,
    enDescription,
  );
}

function navigationGroup(
  status: PublicationStatus,
  slug: string,
  zhLabel: string,
  enLabel: string,
  zhDescription: string,
  enDescription: string,
  children: NavigationNode[],
): NavigationGroup {
  return {
    ...navigationPage(status, slug, zhLabel, enLabel, zhDescription, enDescription),
    children,
  };
}

function plannedGroup(
  slug: string,
  zhLabel: string,
  enLabel: string,
  zhDescription: string,
  enDescription: string,
  children: NavigationNode[],
): NavigationGroup {
  return navigationGroup(
    'planned',
    slug,
    zhLabel,
    enLabel,
    zhDescription,
    enDescription,
    children,
  );
}

function publishedGroup(
  slug: string,
  zhLabel: string,
  enLabel: string,
  zhDescription: string,
  enDescription: string,
  children: NavigationNode[],
): NavigationGroup {
  return navigationGroup(
    'published',
    slug,
    zhLabel,
    enLabel,
    zhDescription,
    enDescription,
    children,
  );
}

interface FullSDKAdvancedPage {
  slug: string;
  label: LocalizedText;
  description: LocalizedText;
}

export interface FullSDKPlatform {
  slug: 'android' | 'ios' | 'javascript' | 'flutter' | 'harmonyos';
  label: string;
  packageName: string;
  version: string;
  language: string;
  advanced: FullSDKAdvancedPage[];
}

function advancedPage(
  slug: string,
  zhLabel: string,
  enLabel: string,
  zhDescription: string,
  enDescription: string,
): FullSDKAdvancedPage {
  return {
    slug,
    label: text(zhLabel, enLabel),
    description: text(zhDescription, enDescription),
  };
}

function publishedFullSDKPlatformGroup(platform: FullSDKPlatform): NavigationGroup {
  const identity = `${platform.packageName} ${platform.version}`;
  return publishedGroup(
    platform.slug,
    platform.label,
    platform.label,
    `从快速开始到常用管理器，使用 ${identity} 完成清晰、可查找的 ${platform.label} 接入。`,
    `Integrate ${identity} on ${platform.label} through a clear quickstart and task-based manager guides.`,
    [
      publishedPage(
        'quickstart',
        '快速开始',
        'Quickstart',
        `安装 ${identity}，连接一个用户，并用 ${platform.language} 完成第一条在线文本消息。`,
        `Install ${identity}, connect one user, and exchange the first online text message in ${platform.language}.`,
      ),
      publishedPage(
        'connection',
        '连接管理',
        'Connection',
        '配置 UID、Token 与连接地址，监听连接状态，并正确处理断开和退出。',
        'Configure the UID, token, and endpoint; observe connection state; and disconnect or log out correctly.',
      ),
      publishedPage(
        'messages',
        '消息管理',
        'Messages',
        '发送、接收和查询消息，并理解发送中、发送成功与发送失败。',
        'Send, receive, and query messages while understanding sending, success, and failure states.',
      ),
      publishedPage(
        'conversations',
        '会话管理',
        'Conversations',
        '读取聊天列表、监听会话变化，并管理未读数。',
        'Read the chat list, observe conversation changes, and manage unread counts.',
      ),
      publishedPage(
        'channels',
        '频道管理',
        'Channels',
        '获取单聊或群聊资料，监听资料变化，并连接业务数据源。',
        'Load direct or group chat profiles, observe changes, and connect product data providers.',
      ),
      publishedGroup(
        'advanced',
        '高级功能',
        'Advanced',
        '按当前平台确实提供的 API 学习自定义消息、媒体和离线能力。',
        'Use only the custom-content, media, and offline APIs actually provided by this platform.',
        platform.advanced.map((item) =>
          publishedPage(
            item.slug,
            item.label.zh,
            item.label.en,
            item.description.zh,
            item.description.en,
          ),
        ),
      ),
      publishedPage(
        'api-reference',
        'API 参考',
        'API Reference',
        '按管理器查找常用入口、监听器、Provider、模型和状态。',
        'Find common manager entry points, listeners, providers, models, and states.',
      ),
    ],
  );
}

export const fullSdkPlatforms: readonly FullSDKPlatform[] = [
  {
    slug: 'android',
    label: 'Android',
    packageName: 'WuKongIMAndroidSDK',
    version: '1.5.5',
    language: 'Java',
    advanced: [
      advancedPage(
        'custom-messages',
        '自定义消息',
        'Custom Messages',
        '定义、注册并发送自己的业务消息类型。',
        'Define, register, and send product-specific message content.',
      ),
      advancedPage(
        'media-and-history',
        '媒体与历史消息',
        'Media & History',
        '接入媒体上传，并在本地消息不足时补齐历史消息。',
        'Connect media upload and fill message history when local data is incomplete.',
      ),
    ],
  },
  {
    slug: 'ios',
    label: 'iOS',
    packageName: 'WuKongIMSDK',
    version: '1.1.1',
    language: 'Objective-C',
    advanced: [
      advancedPage(
        'custom-messages',
        '自定义消息',
        'Custom Messages',
        '继承消息正文、注册类型并发送自己的业务消息。',
        'Subclass message content, register its type, and send product-specific messages.',
      ),
      advancedPage(
        'media-and-history',
        '媒体与历史消息',
        'Media & History',
        '接入图片和语音上传，并在本地消息不足时同步历史消息。',
        'Connect image and voice upload and synchronize history when local messages are incomplete.',
      ),
    ],
  },
  {
    slug: 'javascript',
    label: 'JavaScript / Web',
    packageName: 'wukongimjssdk',
    version: '1.3.5',
    language: 'TypeScript',
    advanced: [
      advancedPage(
        'custom-messages',
        '自定义消息',
        'Custom Messages',
        '定义、注册并发送浏览器业务需要的消息正文。',
        'Define, register, and send message content required by the browser product.',
      ),
      advancedPage(
        'offline-and-uniapp',
        '离线恢复与 UniApp 迁移',
        'Offline Recovery & UniApp Migration',
        '接入离线消息同步，并把旧 UniApp SDK 迁移到 JavaScript SDK。',
        'Connect offline synchronization and migrate the retired UniApp SDK to the JavaScript SDK.',
      ),
    ],
  },
  {
    slug: 'flutter',
    label: 'Flutter',
    packageName: 'wukongimfluttersdk',
    version: '1.7.9',
    language: 'Dart',
    advanced: [
      advancedPage(
        'custom-messages',
        '自定义消息',
        'Custom Messages',
        '定义、注册并发送 Flutter 业务消息类型。',
        'Define, register, and send product-specific Flutter message content.',
      ),
      advancedPage(
        'media-and-history',
        '媒体与历史消息',
        'Media & History',
        '接入媒体上传，并在本地消息不足时补齐历史消息。',
        'Connect media upload and fill message history when local data is incomplete.',
      ),
    ],
  },
  {
    slug: 'harmonyos',
    label: 'HarmonyOS',
    packageName: '@wukong/wkim',
    version: '1.1.7',
    language: 'ArkTS',
    advanced: [
      advancedPage(
        'custom-messages',
        '自定义消息',
        'Custom Messages',
        '定义、注册并发送 HarmonyOS 业务消息类型。',
        'Define, register, and send product-specific HarmonyOS message content.',
      ),
      advancedPage(
        'media-and-history',
        '媒体与历史消息',
        'Media & History',
        '接入图片或语音消息，并在本地数据不足时补齐历史消息。',
        'Connect image or voice messages and fill history when local data is incomplete.',
      ),
    ],
  },
];

function publishedEasySDKGroup(): NavigationGroup {
  return publishedGroup(
    'easy',
    'WuKongEasySDK',
    'WuKongEasySDK',
    '默认推荐的薄封装通信层 SDK（共享 100% 服务端能力）：支持九大平台，使用固定版本的 SDK 完成实时收发并与 HTTP API 组合落地完整 IM。',
    'Recommended thin transport SDK (100% shared server capabilities): choose a nine-platform quickstart with pinned SDK versions and pair with HTTP API for complete IM.',
    [
      publishedPage(
        'examples',
        '运行官方示例',
        'Run Official Examples',
        '准备开发集群和两个账号，运行九个平台的示例并检查双向收发与退出清理。',
        'Prepare a development cluster and two accounts, run examples for nine platforms, and check messaging and cleanup.',
      ),
      publishedPage(
        'full-capabilities',
        '完整能力接入（离线、会话与推送）',
        'Full Capabilities (Sync, Chats & Push)',
        '使用 EasySDK 搭配受信后端与 WuKongIM HTTP API，实现离线历史恢复、会话列表、未读数、多端同步与离线推送。',
        'Pair EasySDK with your trusted backend and WuKongIM HTTP API for offline history recovery, conversations, unread counts, multi-device sync, and push.',
      ),
      publishedPage(
        'ios/getting-started',
        'iOS 快速接入',
        'iOS quickstart',
        `精确安装 v${easySdkReleases.ios.version}，完成单聊收发、监听清理和 Alice/Bob 双向消息。`,
        `Install exactly v${easySdkReleases.ios.version} for person messaging, listener cleanup, and Alice/Bob messaging.`,
      ),
      publishedPage(
        'ios/streaming',
        'iOS 流消息',
        'iOS Streaming Messages',
        `使用 v${easySdkReleases.ios.version} 接收实时流事件、发送基础消息并恢复历史快照。`,
        `Use v${easySdkReleases.ios.version} for live stream events, parent messages, and history recovery.`,
      ),
      publishedPage(
        'android/getting-started',
        'Android 快速接入',
        'Android quickstart',
        `精确安装 v${easySdkReleases.android.version}，选择连接实例，完成单聊收发、清理和 Alice/Bob 双向消息。`,
        `Install exactly v${easySdkReleases.android.version} for connection ownership, person messaging, cleanup, and Alice/Bob messaging.`,
      ),
      publishedPage(
        'android/streaming',
        'Android 流消息',
        'Android Streaming Messages',
        `使用 v${easySdkReleases.android.version} 接收实时流事件、发送基础消息并恢复历史快照。`,
        `Use v${easySdkReleases.android.version} for live stream events, parent messages, and history recovery.`,
      ),
      publishedPage(
        'flutter/getting-started',
        'Flutter 快速接入',
        'Flutter quickstart',
        `精确安装并运行已验证的 v${easySdkReleases.flutter.version} example，完成单聊收发、dispose 清理和 Alice/Bob 验收。`,
        `Install and run the verified v${easySdkReleases.flutter.version} example for person messaging, dispose cleanup, and Alice/Bob acceptance.`,
      ),
      publishedPage(
        'flutter/streaming',
        'Flutter 流消息',
        'Flutter Streaming',
        `使用 v${easySdkReleases.flutter.version} 的独立连接、流消息设置和自定义事件，完成逐段回复、终态快照与重连恢复。`,
        `Use v${easySdkReleases.flutter.version} independent peers, stream settings, custom events, terminal snapshots and reconnect recovery.`,
      ),
      publishedPage(
        'harmonyos/getting-started',
        'HarmonyOS 快速接入',
        'HarmonyOS quickstart',
        `安装 @wukongim/easysdk v${easySdkReleases.harmonyos.version}，完成单聊收发、监听清理和 Alice/Bob 双向消息。`,
        `Install @wukongim/easysdk v${easySdkReleases.harmonyos.version} for person messaging, listener cleanup, and Alice/Bob messaging.`,
      ),
      publishedPage(
        'harmonyos/streaming',
        'HarmonyOS 流消息',
        'HarmonyOS Streaming Messages',
        `使用 v${easySdkReleases.harmonyos.version} 接收实时流事件、发送基础消息并恢复历史快照。`,
        `Use v${easySdkReleases.harmonyos.version} for live stream events, parent messages, and history recovery.`,
      ),
      publishedPage(
        'javascript/getting-started',
        'Web 快速接入',
        'Web quickstart',
        `精确安装 easyjssdk v${easySdkReleases.javascript.version}，在浏览器中通过业务后端完成 Alice/Bob 在线消息。`,
        `Install exactly easyjssdk v${easySdkReleases.javascript.version} for Alice/Bob browser messaging with credentials from your backend.`,
      ),
      publishedPage(
        'agent-streaming',
        'Agent 流式回复',
        'Agent Streaming Replies',
        '使用 EasySDK 与真实模型实现逐段回复、取消、失败和离线恢复。',
        'Build incremental replies with EasySDK and a real model, including cancellation, failures, and offline recovery.',
      ),
      publishedPage(
        'rust/getting-started',
        'Rust 快速接入',
        'Rust quickstart',
        `安装 WuKongEasySDK-Rust ${easySdkReleases.rust.version} 正式包，使用 Tokio 完成在线消息、有限重连和清理。`,
        `Install WuKongEasySDK-Rust ${easySdkReleases.rust.version} for Tokio online messaging, bounded reconnect, and cleanup.`,
      ),
      publishedPage(
        'csharp/getting-started',
        'C# 快速接入',
        'C# quickstart',
        `安装 NuGet ${easySdkReleases.csharp.version} 正式包接入 .NET 8，完成异步连接、消息收发、重连和释放。`,
        `Install NuGet ${easySdkReleases.csharp.version} with .NET 8 for async connections, messaging, reconnect, and cleanup.`,
      ),
      publishedPage(
        'cpp/getting-started',
        'C++ 快速接入',
        'C++ quickstart',
        '通过预编译包或 vcpkg 引入 SDK，以 C++17 和 CMake 完成在线收发与线程管理。',
        'Use prebuilt archives or vcpkg with C++17 and CMake for messaging and thread management.',
      ),
      publishedPage(
        'python/getting-started',
        'Python 快速接入',
        'Python quickstart',
        `安装 PyPI ${easySdkReleases.python.version} 正式包，用 asyncio 完成在线收发、重连和异步资源清理。`,
        `Install PyPI ${easySdkReleases.python.version} and use asyncio for online messaging, reconnect, and async cleanup.`,
      ),
    ],
  );
}

function publishedWuKongIMSDKGroup(): NavigationGroup {
  return {
    ...publishedGroup(
      'wukongim',
      'WuKongIMSDK',
      'WuKongIMSDK',
      '可选的全托管状态层 SDK（WKProto）：在长连接之上额外封装本地消息存储、会话列表、未读数与离线同步钩子。',
      'Optional managed-state client SDKs (WKProto) that add local message storage, conversations, unread counts, and offline sync hooks on top of connections.',
      [
        publishedPage(
          'wukongim/concepts',
          '核心概念',
          'Core Concepts',
          '用简单语言理解 UID、Token、频道、消息状态、会话和 Provider。',
          'Understand UIDs, tokens, Channels, message states, Conversations, and providers in plain language.',
        ),
        ...fullSdkPlatforms.map(publishedFullSDKPlatformGroup),
        publishedPage(
          'wukongim/upgrade',
          '升级 SDK',
          'Upgrade SDKs',
          '用一套简洁流程升级依赖、检查数据兼容并准备回滚。',
          'Upgrade dependencies, check data compatibility, and prepare rollback with one concise workflow.',
        ),
      ],
    ),
    childrenAtDomainRoot: true,
  };
}

function publishedProductHTTPGroup(): NavigationGroup {
  return publishedGroup(
    'product-http',
    'WuKongIM HTTP API',
    'WuKongIM HTTP API',
    `浏览当前源码注册的全部 ${productHTTPOpenAPIReferenceOperations.length} 条 WuKongIM HTTP API 操作。`,
    `Browse all ${productHTTPOpenAPIReferenceOperations.length} WuKongIM HTTP API operations registered by the current source.`,
    [
      ...productHTTPOpenAPIReferenceGroups.map((group) =>
        publishedGroup(
          group.slug,
          group.title.zh,
          group.title.en,
          group.description.zh,
          group.description.en,
          group.operations.map((operation) => ({
            ...publishedPage(
              operation.slug,
              operation.title.zh,
              operation.title.en,
              operation.description.zh,
              operation.description.en,
            ),
            method: operation.method === 'get' ? 'GET' : 'POST',
          })),
        ),
      ),
      publishedPage(
        'errors',
        '错误响应',
        'Error Responses',
        '解释 HTTP 状态、业务状态和 Reason Code 的关系。',
        'Relates HTTP status, business status, and protocol reason codes.',
      ),
    ],
  );
}

/** Distinguishes folders from leaf pages in the recursive navigation tree. */
export function isNavigationGroup(node: NavigationNode): node is NavigationGroup {
  return 'children' in node;
}

export const domains: DocumentationDomain[] = [
  {
    key: 'guide',
    label: text('指南', 'Guides'),
    description: text(
      '从认识 WuKongIM 到完成第一个业务集成。',
      'Learn WuKongIM and complete your first product integration.',
    ),
    status: 'published',
    pages: [],
    groups: [
      publishedGroup(
        'product-overview',
        '产品概览',
        'Product Overview',
        '判断 WuKongIM 是什么、是否适合你的产品，以及下一步如何验证。',
        'Decide what WuKongIM is, whether it fits your product, and how to validate it.',
        [
          publishedPage(
            'capabilities',
            '核心能力',
            'Core Capabilities',
            '从产品结果理解实时接入、可靠消息、多设备、集群和运维能力。',
            'Explains real-time access, reliable messaging, multi-device, cluster, and operations outcomes.',
          ),
          publishedPage(
            'use-cases',
            '适用场景',
            'Use Cases',
            '判断聊天、通知、客服及扩展场景如何使用 WuKongIM。',
            'Maps chat, notifications, customer service, and extended scenarios to WuKongIM.',
          ),
          publishedPage(
            'comparison',
            '技术选型对比',
            'Technology Comparison',
            '对比裸 SSE / WebSocket、Socket.IO、Centrifugo、Supabase Realtime 与多组件 IM 栈的工程边界。',
            'Compares WuKongIM with raw SSE/WebSocket, Socket.IO, Centrifugo, Supabase Realtime, and multi-service IM stacks.',
          ),
          publishedPage(
            'vs-openim',
            '对比 OpenIM 与多服务 IM',
            'vs OpenIM & Multi-Service IM',
            '对比单二进制零外部中间件引擎与 MongoDB + Redis + Kafka 微服务 IM 套件的运维账单、账号解耦与 AI 能力。',
            'Compares WuKongIM single-binary Pebble + Multi-Raft with OpenIM and MongoDB/Redis/Kafka microservice IM suites.',
          ),
          publishedPage(
            'vs-centrifugo',
            '对比 Centrifugo 与 Socket.IO',
            'vs Centrifugo & Socket.IO',
            '对比内置频道持久化日志、会话未读与双模信令引擎与瞬态 Pub/Sub 网关的适用边界。',
            'Compares built-in durable channel logs, conversation unread state, and dual-mode signaling with ephemeral pub/sub gateways.',
          ),
          publishedPage(
            'durable-ai-streaming',
            '持久化 AI 流式 vs 裸 SSE',
            'Durable AI Streaming vs SSE',
            '解决大模型流式回复在刷新页面、手机切后台、多端同步、工具审批与多 Agent 死循环下的生产瓶颈。',
            'Solves interrupted LLM streams on refresh and mobile backgrounding, multi-device sync, HITL approvals, and multi-agent reply loops.',
          ),
        ],
      ),
      publishedGroup(
        'quick-start',
        '快速开始',
        'Quick Start',
        '用 Docker 启动单节点集群，通过 Demo 验证消息，再选择 SDK。',
        'Start a single-node cluster with Docker, exchange messages in the Demo, then choose an SDK.',
        [
          publishedPage(
            'prerequisites',
            '环境准备',
            'Prerequisites',
            '准备 Docker、浏览器与本机端口；Linux 安装作为可选路径。',
            'Prepare Docker, a browser, and local ports, with Linux installation as an alternative.',
          ),
          publishedPage(
            'single-node-cluster',
            'Linux 安装（可选）',
            'Linux Installation (Optional)',
            '安装软件包并通过 systemd 启动单节点集群。',
            'Installs the package and starts a single-node cluster with systemd.',
          ),
          publishedPage(
            'first-message',
            '发送第一条消息',
            'Send the First Message',
            '创建测试身份并完成一次最小消息收发。',
            'Creates test identities and completes a minimal message exchange.',
          ),
          publishedPage(
            'chat-demo',
            '体验 15 大 Demo',
            'Try All 15 Live Demos',
            '在线或一键启动全部 15 个交互式场景，覆盖聊天、AI、协同、风控、信令与诊断。',
            'Explore all 15 live interactive scenarios online or locally with node demo/start.mjs.',
          ),
          publishedPage(
            'next-steps',
            '下一步',
            'Next Steps',
            '按接入、部署、运维和参考需求引导后续阅读。',
            'Routes readers to integration, deployment, operations, and reference material.',
          ),
        ],
      ),
      publishedGroup(
        'core-concepts',
        '核心概念',
        'Core Concepts',
        '用消息、频道、用户、设备和会话理解 WuKongIM 如何组织即时通信。',
        'Explains how WuKongIM organizes communication through messages, channels, users, devices, and conversations.',
        [
          publishedPage(
            'messages',
            '消息',
            'Message',
            '消息是什么、如何找到接收范围，以及发送成功、送达和已读的区别。',
            'Explains what a message is, how it finds recipients, and why sent, delivered, and read are different outcomes.',
          ),
          publishedPage(
            'channels',
            '频道',
            'Channel',
            '频道如何表示单聊、群聊等消息目标，并组织参与者和消息历史。',
            'Explains how a Channel represents direct and group targets and organizes participants and message history.',
          ),
          publishedPage(
            'users',
            '用户',
            'User',
            '用户如何通过稳定 UID 接入，以及 WuKongIM 与业务账号系统的职责边界。',
            'Explains how a stable UID enters WuKongIM and what remains the responsibility of the product account system.',
          ),
          publishedPage(
            'devices',
            '设备',
            'Device',
            '设备、连接与多端在线的区别，以及哪些状态会跨设备共享。',
            'Separates devices from connections and explains multi-endpoint presence and shared state.',
          ),
          publishedPage(
            'conversations',
            '会话',
            'Conversation',
            '会话如何把频道呈现为聊天列表，并管理未读和个人可见状态。',
            'Explains how a Conversation presents a Channel in a chat list with unread and personal visibility state.',
          ),
        ],
      ),
      publishedGroup(
        'integration',
        '集成指南',
        'Integration',
        '从业务系统视角完成 WuKongIM 接入。',
        'Integrates WuKongIM from the perspective of an existing product system.',
        [
          publishedPage(
            'architecture',
            '集成架构',
            'Integration Architecture',
            '说明业务服务、WuKongIM 服务端和客户端 SDK 的职责与数据流。',
            'Defines responsibilities and data flow across the business service, WuKongIM server, and client SDK.',
          ),
          publishedPage(
            'authentication',
            '身份认证',
            'Authentication',
            '说明身份、Token、设备标识、连接鉴权和撤销策略。',
            'Covers identities, tokens, device identifiers, connection authentication, and revocation.',
          ),
          publishedPage(
            'messaging',
            '消息收发',
            'Messaging',
            '串联连接、发送、接收、确认、重连和离线补偿。',
            'Connects sending, receiving, acknowledgements, reconnects, and offline recovery.',
          ),
          publishedPage(
            'webhooks',
            'Webhook',
            'Webhooks',
            '介绍事件回调、签名、重试、幂等和失败处理。',
            'Introduces event callbacks, signatures, retries, idempotency, and failure handling.',
          ),
          publishedPage(
            'plugins',
            '插件扩展',
            'Plugin Extensions',
            '说明插件的适用问题、生命周期和安全边界。',
            'Explains suitable plugin use cases, lifecycle, and security boundaries.',
          ),
          publishedPage(
            'ai-agents',
            'AI 编程接入指南',
            'Build with AI Coding Agents',
            '为 AI 编程代理配置零依赖单节点集群沙盒、官方 Skill、OpenAPI 契约与 v3 防幻觉规则。',
            'Configure zero-config single-node cluster sandboxes, the official Skill, OpenAPI contracts, and v3 guardrails for AI coding agents.',
          ),
          publishedPage(
            'acceptance',
            '上线检查',
            'Release Checks',
            '发布前检查身份、连接、消息、离线恢复、安全、容量和回滚。',
            'Checks identity, connection, messaging, offline recovery, security, capacity, and rollback before release.',
          ),
        ],
      ),
      publishedGroup(
        'tutorials',
        '场景教程',
        'Tutorials',
        '提供面向典型业务场景的端到端方案。',
        'Provides end-to-end solutions for representative product scenarios.',
        [
          publishedPage(
            'direct-chat',
            '单聊',
            'Direct Chat',
            '实现用户、单聊频道、消息、未读数和多设备同步。',
            'Implements users, direct channels, messages, unread counts, and multi-device sync.',
          ),
          publishedPage(
            'large-groups',
            '群聊与超大群',
            'Groups & Large Groups',
            '实现群成员维护和群消息，并说明十万级成员约束。',
            'Implements group membership and messaging with constraints for 100,000-member groups.',
          ),
          publishedPage(
            'push',
            '消息推送',
            'Message Push',
            '实现通知、系统消息、离线设备处理和失败恢复。',
            'Implements notifications, system messages, offline-device handling, and recovery.',
          ),
          publishedPage(
            'ai-and-iot',
            'AI 与 IoT 通信',
            'AI & IoT Communication',
            '展示流式 AI 回复、设备上报和服务端指令。',
            'Demonstrates streaming AI replies, device telemetry, and server commands.',
          ),
          publishedPage(
            'agent-groups',
            '多 Agent 协作',
            'Multi-Agent Groups',
            '使用 AgentGroup（12）实现正交属性、选择性唤醒、流式接力、讨论串隔离与防循环护栏。',
            'Build multi-agent rooms with AgentGroup (12) orthogonal attributes, selective wakeup, streaming handoff, threads, and anti-loop guards.',
          ),
          publishedPage(
            'vercel-ai-sdk',
            'Vercel AI SDK（Next.js）',
            'Vercel AI SDK (Next.js)',
            '用 WuKongIM v3 替代易断连的原生 SSE，为 Next.js App Router + streamText 提供刷新续传与中途停止生成。',
            'Replace fragile raw SSE in Next.js App Router + Vercel AI SDK streamText with WuKongIM v3 durable streaming, reload recovery, and Stop Generating.',
          ),
          publishedPage(
            'fastapi-langgraph',
            'FastAPI + LangGraph',
            'FastAPI + LangGraph',
            '通过零依赖 Python 桥接将 LangGraph 与 OpenAI Agents 流式输出写入 WuKongIM v3，实现刷新恢复与中途取消。',
            'Bridge LangGraph and OpenAI Agents SDK token streams from FastAPI into WuKongIM v3 durable channels with reload recovery and cancellation.',
          ),
          publishedPage(
            'mqtt',
            'MQTT 快速开始',
            'MQTT Quickstart',
            '用 Node.js 和 MQTT.js 完成认证、订阅和双向消息验证。',
            'Authenticates, subscribes and verifies a two-way exchange using Node.js and MQTT.js.',
          ),
        ],
      ),
    ],
  },
  {
    key: 'server',
    label: text('服务端', 'Server'),
    description: text(
      '部署、配置、运维和理解 WuKongIM 集群。',
      'Deploy, configure, operate, and understand a WuKongIM cluster.',
    ),
    status: 'published',
    pages: [],
    groups: [
      publishedGroup(
        'deployment',
        '部署',
        'Deployment',
        '从 Docker、Linux 或多节点路径完成服务端部署。',
        'Deploy the server through the Docker, Linux, or multi-node path.',
        [
          publishedPage(
            'docker',
            'Docker 部署',
            'Docker',
            '使用固定的官方镜像、显式配置和持久卷运行节点。',
            'Runs a node with a pinned official image, explicit configuration, and persistent storage.',
          ),
          publishedPage(
            'linux',
            'Linux 部署',
            'Linux',
            '从签名 APT/DNF 正式软件源安装，并用安全配置和 systemd 运行服务。',
            'Installs from the signed APT/DNF stable repository and runs the service with secure configuration and systemd.',
          ),
          publishedPage(
            'multi-node',
            '多节点集群',
            'Multi-node Cluster',
            '规划成员、副本、故障域并验证集群就绪。',
            'Plans membership, replicas, failure domains, and cluster readiness.',
          ),
        ],
      ),
      publishedGroup(
        'configuration',
        '配置',
        'Configuration',
        '解释配置来源、覆盖规则和各领域配置。',
        'Explains configuration sources, override rules, and domain settings.',
        [
          publishedPage(
            'common-configurations',
            '常用配置',
            'Common Configurations',
            '以表格解释高频配置项及其关键边界。',
            'Explains frequently used settings and their key boundaries in a table.',
          ),
          publishedPage(
            'cluster',
            '节点与集群',
            'Nodes & Cluster',
            '节点身份、集群地址、Slot、副本和节点发现配置。',
            'Node identity, cluster addresses, slots, replicas, and discovery settings.',
          ),
          publishedPage(
            'networking',
            '网络与客户端接入',
            'Networking & Client Access',
            'TCP、WebSocket、HTTP、Manager 和节点通信监听配置。',
            'Listener settings for TCP, WebSocket, HTTP, Manager, and inter-node traffic.',
          ),
          publishedPage(
            'storage',
            '消息与存储',
            'Messages & Storage',
            '消息保留、存储路径、队列、批处理和性能配置。',
            'Message retention, storage paths, queues, batching, and performance settings.',
          ),
          publishedPage(
            'security',
            '安全与权限',
            'Security & Access',
            '认证、接口访问、Token、TLS 和敏感配置建议。',
            'Authentication, API access, tokens, TLS, and sensitive-setting guidance.',
          ),
          publishedPage(
            'observability',
            '日志与可观测性',
            'Logs & Observability',
            '日志、指标、Prometheus、Top 和诊断接口配置。',
            'Logging, metrics, Prometheus, Top, and diagnostic endpoint settings.',
          ),
          publishedPage(
            'reference',
            '配置参考',
            'Configuration Reference',
            '逐项说明全部公开 TOML、环境变量、关键默认值、约束和迁移方式。',
            'Explains every public TOML field, environment override, key default, constraint, and migration.',
          ),
        ],
      ),
      publishedGroup(
        'operations',
        '运维',
        'Operations',
        '从日常检查开始，安全地监控、备份、扩缩容和升级集群。',
        'Start with daily checks, then monitor, back up, scale, and upgrade the cluster safely.',
        [
          publishedPage(
            'manager',
            'Manager 管理后台',
            'Manager',
            '登录管理后台，看懂主要页面并安全执行操作。',
            'Sign in, understand the main pages, and perform administrative actions safely.',
          ),
          publishedPage(
            'health-and-monitoring',
            '健康检查与监控',
            'Health & Monitoring',
            '判断进程是否存活、节点能否接流量，以及何时需要告警。',
            'Tell whether the process is alive, the node can accept traffic, and an alert is needed.',
          ),
          publishedPage(
            'scaling',
            '扩容与缩容',
            'Scaling',
            '逐步增加节点，或安全排空并移除节点。',
            'Add a node step by step, or safely drain and remove one.',
          ),
          publishedPage(
            'backup-and-restore',
            '备份与恢复',
            'Backup & Restore',
            '创建、测试和验证备份，并在维护窗口中恢复。',
            'Create, test, and verify backups, then restore during maintenance.',
          ),
          publishedPage(
            'upgrade-and-migration',
            '升级与迁移',
            'Upgrade & Migration',
            '根据发布说明选择滚动升级或停机升级。',
            'Use release notes to choose a rolling or stopped upgrade.',
          ),
          publishedPage(
            'v2-to-v3-migration',
            'v2 → v3 离线迁移',
            'v2 → v3 Offline Migration',
            '跟着单节点集群实例完成备份、迁移、启动和验收。',
            'Follow a single-node cluster example through backup, migration, startup, and acceptance.',
          ),
          publishedPage(
            'v2-to-v3-migration-reference',
            'v2 → v3 迁移参考',
            'v2 → v3 Migration Reference',
            '按需查阅多节点计划、插件、兼容性策略与故障处理。',
            'Look up multi-node plans, plugins, compatibility policies, and troubleshooting.',
          ),
          publishedPage(
            'troubleshooting',
            '故障排查',
            'Troubleshooting',
            '从故障现象开始，用低风险检查逐步定位问题。',
            'Start from the symptom and narrow the problem with low-risk checks.',
          ),
        ],
      ),
      publishedGroup(
        'tools',
        '工具',
        'Tools',
        '使用官方工具观察、验证和评估集群。',
        'Use official tools to inspect, verify, and evaluate clusters.',
        [
          publishedPage(
            'wkcli',
            'wkcli',
            'wkcli',
            '查看集群状态并执行受控运维操作。',
            'Inspects cluster state and performs controlled operations.',
          ),
          publishedPage(
            'wkdb',
            'wkcli db',
            'wkcli db',
            '执行本地只读存储诊断和离线导入导出。',
            'Performs node-local read-only storage diagnostics and offline import/export.',
          ),
          publishedPage(
            'wkbench',
            'wkcli bench',
            'wkcli bench',
            '执行黑盒压力测试、容量评估和回归验证。',
            'Runs black-box load tests, capacity evaluations, and regression checks.',
          ),
          publishedPage(
            'diagnostics',
            '诊断能力',
            'Diagnostics',
            '选择日志、指标、Top、pprof 和只读 Operations MCP。',
            'Selects among logs, metrics, Top, pprof, and the read-only Operations MCP.',
          ),
          publishedPage(
            'wkagentmcp',
            'wkagentmcp',
            'wkagentmcp',
            '通过 stdio 或 Streamable HTTP 将外部 AI Agent 接入 AgentGroup（12）。',
            'Bridges external AI agents into AgentGroup (12) rooms over stdio or Streamable HTTP.',
          ),
        ],
      ),
      publishedGroup(
        'benchmarks',
        '性能基准',
        'Benchmarks',
        '查看阿里云真实集群百万长连接与高吞吐实测、按日活服务器采购清单及 30 分钟复现指南。',
        'Review live Alibaba Cloud 1M-connection & throughput benchmarks, DAU server sizing, and 30-minute reproduction steps.',
        [
          publishedPage(
            'methodology',
            '测试方法与防伪规则',
            'Methodology & Anti-Cheat Rules',
            '一页看清物理隔离云压测拓扑、云盘裸测底线与 6 项机器防作弊硬门禁。',
            'One-page overview of physically isolated cloud topology, fio bare-hardware baselines, and 6 automated anti-cheat gates.',
          ),
          publishedPage(
            'results',
            '分场景实测图表与截图',
            'Scenario Charts & Live Screenshots',
            '直观查阅 3 副本落盘吞吐曲线、百万长连接内存实测、十万人大群隔离度、AI 流式与 kill -9 故障自愈截图。',
            'Visual throughput-latency curves, 1M-connection RAM bars, 100k-member group isolation, AI streaming, and kill -9 failover screenshots.',
          ),
          publishedPage(
            'reproduce',
            '30 分钟自行复现指南',
            'Reproduce in 30 Minutes',
            '用 4 台按量云服务器在 30 分钟内一键复现官方性能报告，或下载历次版本原始防伪证据包。',
            'Reproduce the official cloud benchmark in 30 minutes on 4 pay-as-you-go VMs, or download archived raw Evidence Bundles.',
          ),
        ],
      ),
      publishedGroup(
        'architecture',
        '架构',
        'Architecture',
        '从控制、元数据、消息和网络层理解系统。',
        'Understand the system through control, metadata, messaging, and network layers.',
        [
          publishedPage(
            'controller',
            'Controller 控制层',
            'Controller Layer',
            '解释集群元数据、节点管理、任务和一致性控制。',
            'Explains cluster metadata, node management, tasks, and consistency control.',
          ),
          publishedPage(
            'slots',
            'Slot 元数据层',
            'Slot Metadata Layer',
            '解释默认 256 个 Hash Slot、归属、副本和 Leader 路由。',
            'Explains the default 256 hash slots, ownership, replicas, and leader routing.',
          ),
          publishedPage(
            'channels',
            'Channel 消息层',
            'Channel Messaging Layer',
            '解释频道副本、消息日志、Leader 和故障切换。',
            'Explains channel replicas, message logs, leaders, and failover.',
          ),
          publishedPage(
            'transport',
            'Transport 网络层',
            'Transport Layer',
            '解释节点连接、RPC、消息传输和背压。',
            'Explains node connections, RPC, message transport, and backpressure.',
          ),
          publishedPage(
            'message-flow',
            '消息发送链路',
            'Message Send Flow',
            '跟踪消息进入、复制、持久化和投递的完整过程。',
            'Traces message ingress, replication, persistence, and delivery.',
          ),
          publishedPage(
            'user-routing',
            '用户连接路由',
            'User Connection Routing',
            '解释在线状态、连接归属和跨节点投递。',
            'Explains presence, connection ownership, and cross-node delivery.',
          ),
        ],
      ),
    ],
  },
  {
    key: 'sdk',
    label: text('SDK', 'SDK'),
    description: text(
      '在不同客户端平台接入 WuKongIM，默认推荐 WuKongEasySDK。',
      'Integrate WuKongIM across client platforms, starting with WuKongEasySDK.',
    ),
    status: 'published',
    pages: [],
    groups: [publishedEasySDKGroup(), publishedWuKongIMSDKGroup()],
  },
  {
    key: 'api',
    label: text('API 与协议', 'API & Protocols'),
    description: text(
      '查阅源码校准的 HTTP、Webhook、客户端协议与私有接口边界。',
      'Reference source-aligned HTTP, webhook, client-protocol, and private-interface boundaries.',
    ),
    status: 'published',
    pages: [
      publishedPage(
        'conventions',
        '通用约定',
        'Conventions',
        'WuKongIM HTTP API 的地址、格式、标识和重试规则。',
        'WuKongIM HTTP API addressing, formats, identifiers, and retry rules.',
      ),
      publishedPage(
        'authentication',
        '认证与安全',
        'Authentication & Security',
        'WuKongIM HTTP API 与 Gateway 的鉴权边界。',
        'Authentication boundaries for WuKongIM HTTP API and Gateway.',
      ),
      publishedPage(
        'compatibility',
        '版本与兼容性',
        'Versions & Compatibility',
        '查看构建快照和接口覆盖状态。',
        'View the build snapshot and API coverage status.',
      ),
      publishedPage(
        'interface-inventory',
        '接口清单与信任边界',
        'Interface Inventory & Trust Boundaries',
        '盘点 Manager、Node transport、MCP、插件与 Agent 私有合同。',
        'Inventories Manager, node transport, MCP, plugin, and agent-private contracts.',
      ),
    ],
    groups: [
      publishedProductHTTPGroup(),
      publishedGroup(
        'operations-http',
        '运维 HTTP API',
        'Operations HTTP API',
        '发布四个运维观测接口，并逐项标明稳定性。',
        'Publishes four operations observation endpoints with per-operation stability.',
        [
          publishedPage(
            'health-and-readiness',
            '健康与就绪',
            'Health & Readiness',
            '说明健康检查、就绪检查和负载均衡使用方式。',
            'Covers health checks, readiness checks, and load-balancer usage.',
          ),
          publishedPage(
            'metrics',
            'Metrics',
            'Metrics',
            '说明 Prometheus 指标入口、访问控制和抓取建议。',
            'Explains the Prometheus endpoint, access control, and scrape guidance.',
          ),
          publishedPage(
            'read-only',
            '只读运维接口',
            'Read-only Operations',
            '记录节点本地 Top 快照以及条件启用的 Debug、Bench 清单。',
            'Documents node-local Top snapshots and conditional Debug and Bench inventories.',
          ),
          publishedPage(
            'stability',
            '接口稳定性',
            'API Stability',
            '标明稳定、实验性和条件启用的运维接口。',
            'Marks stable, experimental, and conditionally enabled operations endpoints.',
          ),
        ],
      ),
      publishedGroup(
        'webhooks',
        'Webhook',
        'Webhooks',
        '说明服务端向业务系统投递事件的契约。',
        'Defines how the server delivers events to business systems.',
        [
          publishedPage(
            'events',
            '事件类型',
            'Event Types',
            '列出消息、在线状态和其他受支持事件。',
            'Lists messages, presence, and other supported events.',
          ),
          publishedPage(
            'payloads',
            '请求结构',
            'Payloads',
            '定义三种事件负载，并明确请求体没有通用信封。',
            'Defines the three event payloads and the absence of a common envelope.',
          ),
          publishedPage(
            'reliability-and-security',
            '安全与可靠性',
            'Security & Reliability',
            '说明签名、重试、顺序、幂等和失败处理。',
            'Covers signatures, retries, ordering, idempotency, and failure handling.',
          ),
        ],
      ),
      publishedGroup(
        'client-protocols',
        '客户端协议',
        'Client Protocols',
        '说明 WKProto、JSON-RPC 和 MQTT 开发预览的接入契约。',
        'Documents WKProto, JSON-RPC and MQTT development-preview entry contracts.',
        [
          publishedPage(
            'connection-lifecycle',
            '连接生命周期',
            'Connection Lifecycle',
            '说明 CONNECT 认证、CONNACK、心跳、关闭和恢复边界。',
            'Covers CONNECT authentication, CONNACK, heartbeat, close, and recovery boundaries.',
          ),
          publishedPage(
            'packet-types',
            '数据包类型',
            'Packet Types',
            '列出当前 Frame Type、方向、支持范围和版本差异。',
            'Lists current Frame Types, directions, support scope, and version differences.',
          ),
          publishedPage(
            'tcp-binary',
            'TCP 二进制协议',
            'TCP Binary Protocol',
            '定义帧格式、编码、标志位和包边界。',
            'Defines frame format, encoding, flags, and packet boundaries.',
          ),
          publishedPage(
            'json-rpc',
            'WebSocket JSON-RPC',
            'WebSocket JSON-RPC',
            '定义方法、参数、结果、通知和请求关联。',
            'Defines methods, parameters, results, notifications, and request correlation.',
          ),
          publishedPage(
            'encryption',
            '加密与安全',
            'Encryption & Security',
            '说明握手密钥、负载保护和协议安全约束。',
            'Covers handshake keys, payload protection, and protocol security constraints.',
          ),
          publishedGroup(
            'mqtt',
            'MQTT',
            'MQTT',
            'MQTT 5 TCP 开发预览：认证、消息、会话、遗嘱和互通。',
            'MQTT 5 TCP development preview: authentication, messages, sessions, Wills and interop.',
            [
              publishedPage(
                'authentication-and-topics',
                '认证与 Topic',
                'Authentication and Topics',
                '配置 UID、Token、设备标识与精确 Topic。',
                'Configures UIDs, tokens, device flags and exact topics.',
              ),
              publishedPage(
                'messages',
                '消息契约',
                'Message Contract',
                '说明原始 payload、幂等、消息属性与提交确认。',
                'Defines raw payloads, idempotency, message properties and commit acknowledgements.',
              ),
              publishedPage(
                'sessions-and-qos',
                '持久会话与 QoS',
                'Persistent Sessions and QoS',
                '核对会话恢复、QoS、重复和背压。',
                'Checks session recovery, QoS, duplicates and backpressure.',
              ),
              publishedPage(
                'will',
                '遗嘱消息',
                'Will Messages',
                '说明 Will 配置、触发、取消和当前授权。',
                'Explains Will setup, triggering, cancellation and current authorization.',
              ),
              publishedPage(
                'interop',
                'HTTP / SDK 互通',
                'HTTP / SDK Interoperability',
                '共用 IM 消息，区分 Topic 与 payload 的编码。',
                'Shares IM messages and distinguishes topic from payload encoding.',
              ),
              publishedPage(
                'operations-and-troubleshooting',
                '部署与排障',
                'Operations and Troubleshooting',
                '核对集群配置、逻辑配额和公开诊断信号。',
                'Checks cluster configuration, logical quotas and public diagnostic signals.',
              ),
            ],
          ),
        ],
      ),
      publishedGroup(
        'dictionaries',
        '公共数据字典',
        'Shared Dictionaries',
        '发布源码校准的 Channel、设备、消息标志与 Reason Code 字典。',
        'Publishes source-aligned Channel, device, message-flag, and Reason Code dictionaries.',
        [
          publishedPage(
            'channel-types',
            'Channel Type',
            'Channel Type',
            '列出当前 1–13 Channel Type，并标注基础、专用和旧类型边界。',
            'Lists current Channel Types 1–13 with baseline, specialized, and legacy boundaries.',
          ),
          publishedPage(
            'device-flags',
            'Device Flag',
            'Device Flag',
            '列出 APP、WEB、PC、SYSTEM 与 Device Level 冲突策略。',
            'Lists APP, WEB, PC, SYSTEM, and Device Level conflict policies.',
          ),
          publishedPage(
            'message-flags',
            'Message Flags',
            'Message Flags',
            '列出固定 Header 与 Setting 位，并解释持久化、红点、命令、回执和流语义。',
            'Lists fixed-header and Setting bits for persistence, red dots, commands, receipts, and streams.',
          ),
          publishedPage(
            'reason-codes',
            'Reason Code',
            'Reason Code',
            '完整列出当前 0–31 协议枚举并标注使用阶段、重试和可达性。',
            'Lists the complete current 0–31 protocol enum with stage, retry, and reachability guidance.',
          ),
        ],
      ),
      publishedGroup(
        'specifications',
        '规范下载',
        'Specifications',
        '提供校准后、可机器读取的接口与协议规范。',
        'Provides aligned, machine-readable API and protocol specifications.',
        [
          publishedPage(
            'openapi',
            'OpenAPI',
            'OpenAPI',
            '在线浏览并下载校准后的 v3 HTTP API 规范。',
            'Browse and download the aligned v3 HTTP API specification.',
          ),
          publishedPage(
            'json-rpc-schema',
            'JSON-RPC Schema',
            'JSON-RPC Schema',
            '浏览并下载 WebSocket JSON-RPC Schema。',
            'Browse and download the WebSocket JSON-RPC schema.',
          ),
          publishedPage(
            'protocol-changelog',
            '协议变更记录',
            'Protocol Changelog',
            '记录破坏性变化、兼容范围和迁移方式。',
            'Records breaking changes, compatibility ranges, and migrations.',
          ),
        ],
      ),
    ],
  },
];

/** Parses a route or content locale without widening it to an arbitrary string. */
export function parseLocale(value: string): Locale | undefined {
  return locales.find((locale) => locale === value);
}

function entryFromPage(
  locale: Locale,
  domain: DocumentationDomain,
  page: Omit<NavigationPage, 'slug'>,
  slugs: string[],
  kind: NavigationEntry['kind'],
): NavigationEntry {
  return {
    locale,
    domain: domain.key,
    slugs,
    url: `/${[locale, domain.key, ...slugs].join('/')}`,
    label: page.label[locale],
    description: page.description[locale],
    status: page.status,
    kind,
  };
}

/** Converts one validated relative navigation path into Next.js route segments. */
export function navigationPathSegments(slug: string): string[] {
  const segments = slug.split('/');
  if (segments.some((segment) => segment.length === 0 || segment === '.' || segment === '..')) {
    throw new Error(`invalid navigation path: ${slug}`);
  }
  return segments;
}

/** Resolves the route base for a group's children independently from sidebar nesting. */
export function navigationChildParentSlugs(
  group: NavigationGroup,
  groupSlugs: string[],
): string[] {
  return group.childrenAtDomainRoot ? [] : groupSlugs;
}

/** Returns every domain, folder index, and leaf page in display order. */
export function getAllNavigationEntries(locale: Locale): NavigationEntry[] {
  return domains.flatMap((domain) => {
    const entries = [entryFromPage(locale, domain, domain, [], 'domain')];

    function appendNodes(nodes: NavigationNode[], parentSlugs: string[]) {
      for (const node of nodes) {
        const slugs = [...parentSlugs, ...navigationPathSegments(node.slug)];
        entries.push(
          entryFromPage(
            locale,
            domain,
            node,
            slugs,
            isNavigationGroup(node) ? 'group' : 'page',
          ),
        );
        if (isNavigationGroup(node)) {
          appendNodes(node.children, navigationChildParentSlugs(node, slugs));
        }
      }
    }

    for (const page of domain.pages) {
      entries.push(entryFromPage(locale, domain, page, navigationPathSegments(page.slug), 'page'));
    }

    appendNodes(domain.groups, []);

    return entries;
  });
}

/** Returns only content that is allowed into search, SEO, sitemap, and LLM outputs. */
export function getIndexedNavigationEntries(locale: Locale): NavigationEntry[] {
  return getAllNavigationEntries(locale).filter((entry) => entry.status === 'published');
}

/** Resolves the canonical route registry entry for a locale and domain path. */
export function getNavigationEntry(
  locale: Locale,
  domain: DocumentationDomain['key'],
  slugs: string[],
): NavigationEntry | undefined {
  return getAllNavigationEntries(locale).find(
    (entry) => entry.domain === domain && entry.slugs.join('/') === slugs.join('/'),
  );
}

/**
 * Resolves a Fumadocs MDX path against the navigation publication registry.
 * Unknown paths fail closed so adding content cannot publish it accidentally.
 */
export function isPublishedContentPath(filePath: string): boolean {
  const extensionless = filePath.replace(/\.mdx?$/, '');
  if (extensionless === filePath) return false;

  const localeSuffix = extensionless.match(/\.(zh|en)$/);
  const locale = parseLocale(localeSuffix?.[1] ?? 'zh');
  if (!locale) return false;

  const routePath = localeSuffix ? extensionless.slice(0, -localeSuffix[0].length) : extensionless;
  const segments = routePath.split('/').filter(Boolean);
  if (segments.at(-1) === 'index') segments.pop();

  const [domainKey, ...slugs] = segments;
  const domain = domains.find((candidate) => candidate.key === domainKey);
  if (!domain) return false;

  return getNavigationEntry(locale, domain.key, slugs)?.status === 'published';
}
