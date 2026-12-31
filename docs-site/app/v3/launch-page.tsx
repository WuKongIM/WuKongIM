'use client';

import Image from 'next/image';
import { useCallback, useEffect, useRef, useState } from 'react';

type Lang = 'zh' | 'en';
type Theme = 'dark' | 'light';
type GalleryKey = 'manager' | 'chat' | 'stream' | 'support' | 'agent';
type InstallKey = 'apt' | 'dnf' | 'docker' | 'demo';

interface LogRow {
  id: number;
  cls: 'tag-ok' | 'tag-ai' | 'tag-ha';
  tag: string;
  text: string;
}

interface Point {
  x: number;
  y: number;
}

interface EndpointNode extends Point {
  label: string;
  sub: string;
}

interface ClusterNode extends Point {
  name: string;
}

interface Pulse {
  from: Point;
  to: Point;
  t: number;
  speed: number;
  color: string;
  onDone?: () => void;
}

interface GalleryContent {
  url: string;
  img: string;
  title: string;
  desc: string;
  points: readonly string[];
}

const GALLERY_ITEMS: Record<GalleryKey, { num: string; zh: GalleryContent; en: GalleryContent }> = {
  manager: {
    num: 'CONSOLE · MANAGER',
    zh: {
      url: 'manager.githubim.com · 集群节点与实时监控',
      img: '/v3/assets/manager-nodes-cn.jpg',
      title: '内嵌 Manager 集群控制台',
      desc: '实时掌控集群节点存活、256 哈希槽分布、在线连接、频道消息、诊断闭环与集群备份任务。',
      points: [
        '单节点与多节点拓扑全局视图与 /readyz 状态',
        '内置 Prometheus 实时监控与队列压力可视化',
        '强制 JWT / RBAC 鉴权边界，默认监听回环地址',
      ],
    },
    en: {
      url: 'manager.githubim.com · Cluster Nodes & Monitor',
      img: '/v3/assets/manager-nodes-en.jpg',
      title: 'Embedded Manager Console',
      desc: 'Monitor cluster health, 256 hash slots, online connections, channel messages, diagnostics, and backups in one secure UI.',
      points: [
        'Unified single-node and multi-node topology visibility',
        'Bundled Prometheus metrics and live queue pressure charts',
        'Enforced JWT & RBAC authentication boundaries',
      ],
    },
  },
  chat: {
    num: 'DEMO 01 / 06',
    zh: {
      url: 'demo.githubim.com/chat · 即时聊天与多端同步',
      img: '/v3/assets/chat-demo.jpg',
      title: '单聊、群聊与断线历史补齐',
      desc: '基于 WuKongIMSDK 构建的完整双向聊天演示，展示鉴权登录、消息编辑、多设备同步与离线恢复。',
      points: [
        '频道内严格有序投递与 SENDACK 显式确认',
        '断线重连自动去重并精准拉取离线消息',
        '同步提供移动端响应式聊天界面',
      ],
    },
    en: {
      url: 'demo.githubim.com/chat · Direct & Group Chat',
      img: '/v3/assets/chat-demo-en.png',
      title: 'Direct & Group Chat with Offline Sync',
      desc: 'Complete two-way messaging on WuKongIMSDK covering authenticated login, edits, multi-device sessions, and offline recovery.',
      points: [
        'Per-channel ordered delivery with explicit SENDACK',
        'Automatic deduplication and catch-up after reconnect',
        'Responsive desktop and mobile chat layout',
      ],
    },
  },
  stream: {
    num: 'DEMO 02 / 06',
    zh: {
      url: 'demo.githubim.com/stream · AI 逐段流式回复',
      img: '/v3/assets/stream-demo.webp',
      title: 'AI 流式对话与中断控制',
      desc: '通过真实 WuKongIM 消息通道逐段推送模型输出，完整覆盖中途取消、异常边界与最终消息持久化。',
      points: [
        '默认内置模拟模型，无需 API Key 即可开箱验证',
        '原生支持生成中取消、断线恢复与历史回放',
        '基于 EasySDK 极简接入，适配任意大模型',
      ],
    },
    en: {
      url: 'demo.githubim.com/stream · Incremental AI Streaming',
      img: '/v3/assets/stream-demo.webp',
      title: 'AI Streaming Replies & Cancellation',
      desc: 'Push incremental LLM replies over real WuKongIM channels with clean cancellation, error boundaries, and durable history.',
      points: [
        'Ships with a built-in simulated model — zero API key needed',
        'Mid-stream cancellation, reconnect recovery, and durable persistence',
        'Built on EasySDK for quick integration with any model',
      ],
    },
  },
  support: {
    num: 'DEMO 03 / 06',
    zh: {
      url: 'demo.githubim.com/support · 在线客服工作台',
      img: '/v3/assets/support-demo.webp',
      title: 'AI 接待与人工坐席无缝接管',
      desc: '演示多访客并发接入、AI 自动接待与一键转接人工坐席，清晰划分业务后端与 WuKongIM 通信边界。',
      points: [
        '访客独立频道隔离与实时在线状态感知',
        'AI 到人工平滑交接，完整保留上下文历史',
        '企业客服、工单沟通与多角色协作参考范本',
      ],
    },
    en: {
      url: 'demo.githubim.com/support · AI + Human Support Desk',
      img: '/v3/assets/support-demo.webp',
      title: 'AI Reception & Human Takeover',
      desc: 'Multi-visitor support desk showcasing AI first response, seamless human hand-off, and clean backend boundaries.',
      points: [
        'Isolated visitor channels with real-time presence',
        'Context-preserving hand-off from AI to human agents',
        'Reference architecture for customer support desks',
      ],
    },
  },
  agent: {
    num: 'DEMO 04 / 06',
    zh: {
      url: 'demo.githubim.com/agent · Agent 工具调用与人机确认',
      img: '/v3/assets/agent-demo.webp',
      title: 'Agent 任务协作与人机确认流',
      desc: '在实时消息流中呈现工具调用轨迹、敏感操作待确认卡片、任务暂停与取消，打造可信 Agent 交互体验。',
      points: [
        '工具调用结果与人机审批状态多端实时同步',
        '随时暂停、恢复或取消正在执行的 Agent 任务',
        '完整执行轨迹持久化落盘可审计',
      ],
    },
    en: {
      url: 'demo.githubim.com/agent · Agent Tool Calls & Approvals',
      img: '/v3/assets/agent-demo.webp',
      title: 'Agent Tool Calling & Human Approval Gates',
      desc: 'Deliver live tool-call traces, explicit confirmation cards, pause, and cancel controls over durable real-time channels.',
      points: [
        'Real-time multi-device sync of tool progress & approvals',
        'Live pause, resume, and cancel task controls',
        'Durable audit trail of every Agent interaction',
      ],
    },
  },
};

const INSTALL_META: Record<
  InstallKey,
  { raw: string; noteZh: string; noteEn: string; docZh: string; docEn: string }
> = {
  apt: {
    raw: `curl -fsSL https://packages.githubim.com/repo | sudo sh\nsudo apt update && sudo apt install -y wukongim\nsudo wukongim init && sudo systemctl enable --now wukongim\ncurl --fail http://127.0.0.1:5001/readyz`,
    noteZh: '已公网实测通过 Ubuntu 24.04 与 Debian 13（amd64）；自动安装配套版本 wukongim 与 wkcli。',
    noteEn: 'Verified publicly on Ubuntu 24.04 & Debian 13 (amd64); installs matching wukongim and wkcli.',
    docZh: 'https://docs.githubim.com/zh/server/deployment/linux/',
    docEn: 'https://docs.githubim.com/en/server/deployment/linux/',
  },
  dnf: {
    raw: `curl -fsSL https://packages.githubim.com/repo | sudo sh\nsudo dnf -y --disablerepo='*' --enablerepo=wukongim-stable makecache --refresh\nsudo dnf install -y wukongim\nsudo wukongim init && sudo systemctl enable --now wukongim`,
    noteZh: '已公网实测通过 Rocky Linux 9 与 AlmaLinux 9（x86_64），同时兼容 RHEL 9。',
    noteEn: 'Verified publicly on Rocky Linux 9 & AlmaLinux 9 (x86_64); compatible with RHEL 9.',
    docZh: 'https://docs.githubim.com/zh/server/deployment/linux/',
    docEn: 'https://docs.githubim.com/en/server/deployment/linux/',
  },
  docker: {
    raw: `docker pull ghcr.io/wukongim/wukongim:3.0.0\n# 中国大陆推荐（同一规范摘要）：\ndocker pull registry.cn-shanghai.aliyuncs.com/wukongim/wukongim:3.0.0`,
    noteZh: '三仓 3.0.0 / 3.0 / 3 / latest 标签均指向同一规范摘要，非 root 用户运行，内置可选嵌入式 Prometheus。',
    noteEn: 'Tags 3.0.0, 3.0, 3, and latest share one canonical digest across all three registries with bundled Prometheus.',
    docZh: 'https://docs.githubim.com/zh/server/deployment/docker/',
    docEn: 'https://docs.githubim.com/en/server/deployment/docker/',
  },
  demo: {
    raw: `git clone https://github.com/WuKongIM/WuKongIM.git\ncd WuKongIM && node demo/start.mjs`,
    noteZh: '一条命令自动拉起 256 哈希槽单节点集群与全部 15 个交互 Demo 后端，就绪后自动打开浏览器。',
    noteEn: 'Boots a 256-slot single-node cluster and all fifteen demo backends on loopback automatically.',
    docZh: 'https://docs.githubim.com/zh/guide/quick-start/chat-demo/',
    docEn: 'https://docs.githubim.com/en/guide/quick-start/chat-demo/',
  },
};

const INITIAL_LOGS: LogRow[] = [
  { id: 3, cls: 'tag-ai', tag: 'STREAM', text: 'EasySDK AI streaming channel online · zero external deps' },
  { id: 2, cls: 'tag-ok', tag: 'QUORUM', text: 'Controller Raft stable · 3/3 nodes · leader=Node 1' },
  { id: 1, cls: 'tag-ok', tag: 'READY', text: 'GET /readyz -> 200 {"ready":true} · 256 hash slots active' },
];

function drawRoundRect(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  r: number,
) {
  ctx.beginPath();
  ctx.moveTo(x + r, y);
  ctx.arcTo(x + w, y, x + w, y + h, r);
  ctx.arcTo(x + w, y + h, x, y + h, r);
  ctx.arcTo(x, y + h, x, y, r);
  ctx.arcTo(x, y, x + w, y, r);
  ctx.closePath();
}

function renderInstallCode(iKey: InstallKey, lang: Lang) {
  if (iKey === 'apt') {
    return (
      <>
        <span className="c">
          {lang === 'zh'
            ? '# 1. 配置已签名 stable 软件源并安装 wukongim + wkcli'
            : '# 1. Configure signed stable repo & install wukongim + wkcli'}
        </span>
        {'\n'}
        <span className="k">curl</span> -fsSL <span className="s">https://packages.githubim.com/repo</span> | sudo sh
        {'\n'}sudo <span className="k">apt</span> update &amp;&amp; sudo <span className="k">apt</span> install -y wukongim
        {'\n\n'}
        <span className="c">
          {lang === 'zh'
            ? '# 2. 初始化安全配置、启动服务并检查就绪'
            : '# 2. Initialize config, start systemd service & verify readiness'}
        </span>
        {'\n'}sudo <span className="k">wukongim</span> init
        {'\n'}sudo <span className="k">systemctl</span> enable --now wukongim
        {'\n'}
        <span className="k">curl</span> --fail <span className="s">http://127.0.0.1:5001/readyz</span>
      </>
    );
  }
  if (iKey === 'dnf') {
    return (
      <>
        <span className="c">
          {lang === 'zh'
            ? '# 1. 配置已签名 stable 软件源并安装 wukongim + wkcli'
            : '# 1. Configure signed stable repo & install wukongim + wkcli'}
        </span>
        {'\n'}
        <span className="k">curl</span> -fsSL <span className="s">https://packages.githubim.com/repo</span> | sudo sh
        {'\n'}sudo <span className="k">dnf</span> -y --disablerepo=&apos;*&apos; --enablerepo=
        <span className="s">wukongim-stable</span> makecache --refresh
        {'\n'}sudo <span className="k">dnf</span> install -y wukongim
        {'\n\n'}
        <span className="c">
          {lang === 'zh' ? '# 2. 初始化安全配置并启动 systemd 服务' : '# 2. Initialize config & start systemd service'}
        </span>
        {'\n'}sudo <span className="k">wukongim</span> init &amp;&amp; sudo <span className="k">systemctl</span> enable --now wukongim
      </>
    );
  }
  if (iKey === 'docker') {
    if (lang === 'zh') {
      return (
        <>
          <span className="c"># GHCR（全球 · linux/amd64 &amp; linux/arm64）</span>
          {'\n'}
          <span className="k">docker</span> pull <span className="s">ghcr.io/wukongim/wukongim:3.0.0</span>
          {'\n\n'}
          <span className="c"># 阿里云容器镜像（中国大陆推荐 · 同一规范摘要）</span>
          {'\n'}
          <span className="k">docker</span> pull{' '}
          <span className="s">registry.cn-shanghai.aliyuncs.com/wukongim/wukongim:3.0.0</span>
          {'\n\n'}
          <span className="c"># Docker Hub（同一规范摘要）</span>
          {'\n'}
          <span className="k">docker</span> pull <span className="s">docker.io/wukongim/wukongim:3.0.0</span>
        </>
      );
    }
    return (
      <>
        <span className="c"># GHCR (Global · linux/amd64 &amp; linux/arm64)</span>
        {'\n'}
        <span className="k">docker</span> pull <span className="s">ghcr.io/wukongim/wukongim:3.0.0</span>
        {'\n\n'}
        <span className="c"># Docker Hub (Identical canonical digest)</span>
        {'\n'}
        <span className="k">docker</span> pull <span className="s">docker.io/wukongim/wukongim:3.0.0</span>
        {'\n\n'}
        <span className="c"># Alibaba Cloud Registry (Mainland China · Identical digest)</span>
        {'\n'}
        <span className="k">docker</span> pull{' '}
        <span className="s">registry.cn-shanghai.aliyuncs.com/wukongim/wukongim:3.0.0</span>
      </>
    );
  }
  return (
    <>
      <span className="c">
        {lang === 'zh'
          ? '# 需要 Go 1.26+、Node.js 22.12+（或 20.19+）与 npm，无需模型 API Key'
          : '# Requires Go 1.26+, Node.js 22.12+ (or 20.19+), and npm — no LLM API key needed'}
      </span>
      {'\n'}
      <span className="k">git</span> clone <span className="s">https://github.com/WuKongIM/WuKongIM.git</span>
      {'\n'}
      <span className="k">cd</span> WuKongIM &amp;&amp; <span className="k">node</span> demo/start.mjs
    </>
  );
}

export function V3LaunchPage() {
  const [lang, setLang] = useState<Lang>('zh');
  const [theme, setTheme] = useState<Theme>('dark');
  const [gKey, setGKey] = useState<GalleryKey>('manager');
  const [iKey, setIKey] = useState<InstallKey>('apt');
  const [toastMsg, setToastMsg] = useState<string>('');
  const [toastVisible, setToastVisible] = useState<boolean>(false);

  const [kpiSlot, setKpiSlot] = useState<string>('#142');
  const [kpiNodes, setKpiNodes] = useState<string>('3 / 3');
  const [kpiSeq, setKpiSeq] = useState<number>(10428);
  const [logs, setLogs] = useState<LogRow[]>(INITIAL_LOGS);

  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const toastTimerRef = useRef<number | null>(null);
  const nextLogIdRef = useRef<number>(4);
  const timersRef = useRef<number[]>([]);

  const simRef = useRef({
    seq: 10428,
    leader: 0,
    downNode: -1,
    activeSlots: new Set<number>([18, 42, 142, 198]),
    pulses: [] as Pulse[],
    clientsLeft: [
      { x: 78, y: 66, label: 'iOS / Web', sub: 'WKProto' },
      { x: 78, y: 142, label: 'AI Agent', sub: 'Stream' },
      { x: 78, y: 218, label: 'IoT / MQTT', sub: 'MQTT 5' },
    ] as EndpointNode[],
    clientsRight: [
      { x: 682, y: 66, label: 'Device A', sub: 'Online' },
      { x: 682, y: 142, label: 'Group 100k', sub: 'Fanout' },
      { x: 682, y: 218, label: 'Device B', sub: 'Offline Sync' },
    ] as EndpointNode[],
    clusterNodes: [
      { x: 380, y: 80, name: 'Node 1' },
      { x: 318, y: 184, name: 'Node 2' },
      { x: 442, y: 184, name: 'Node 3' },
    ] as ClusterNode[],
    geom: { W: 660, H: 292, cx: 330, cy: 138, ringR: 100, bw: 96, bh: 42, leaderR: 31, replicaR: 26 },
  });

  const pushLog = useCallback((cls: LogRow['cls'], tag: string, text: string) => {
    const id = nextLogIdRef.current++;
    setLogs((prev) => [{ id, cls, tag, text }, ...prev].slice(0, 6));
  }, []);

  const scheduleTimer = useCallback((fn: () => void, ms: number) => {
    const id = window.setTimeout(() => {
      timersRef.current = timersRef.current.filter((t) => t !== id);
      fn();
    }, ms);
    timersRef.current.push(id);
  }, []);

  const portOut = useCallback((c: EndpointNode): Point => {
    const geom = simRef.current.geom;
    return {
      get x() {
        return c.x + geom.bw / 2;
      },
      get y() {
        return c.y;
      },
    };
  }, []);

  const portIn = useCallback((c: EndpointNode): Point => {
    const geom = simRef.current.geom;
    return {
      get x() {
        return c.x - geom.bw / 2;
      },
      get y() {
        return c.y;
      },
    };
  }, []);

  const spawnPulse = useCallback((from: Point, to: Point, color: string, speed: number, onDone?: () => void) => {
    simRef.current.pulses.push({ from, to, t: 0, speed, color, onDone });
  }, []);

  useEffect(() => {
    document.documentElement.lang = lang === 'zh' ? 'zh-CN' : 'en';
    document.title =
      lang === 'zh'
        ? 'WuKongIM v3.0.0 正式发布 — 一个二进制，撑起整个实时通信底座'
        : 'WuKongIM v3.0.0 GA — One Binary. Your Entire Real-Time Core.';
  }, [lang]);

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
  }, [theme]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    const sim = simRef.current;

    const syncCanvasSize = () => {
      const rect = canvas.getBoundingClientRect();
      const W = Math.max(280, Math.round(rect.width || 660));
      const H = Math.max(240, Math.round(rect.height || 292));
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      const targetW = Math.round(W * dpr);
      const targetH = Math.round(H * dpr);
      if (canvas.width !== targetW || canvas.height !== targetH) {
        canvas.width = targetW;
        canvas.height = targetH;
      }
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);

      const tiny = W < 370;
      const compact = W < 470;
      const bw = tiny ? 70 : compact ? 78 : W < 560 ? 88 : 96;
      const bh = tiny ? 36 : compact ? 38 : 42;
      const padX = tiny ? 4 : compact ? 6 : 12;
      const cx = W / 2;
      const cy = H * 0.465;
      const availR = (W - bw * 2 - padX * 2 - (tiny ? 18 : compact ? 26 : 52)) / 2;
      const ringR = Math.max(52, Math.min(100, H * 0.345, availR));
      const leaderR = Math.max(20, Math.min(31, ringR * 0.315));
      const replicaR = Math.max(17, Math.min(26, ringR * 0.265));

      sim.geom.W = W;
      sim.geom.H = H;
      sim.geom.cx = cx;
      sim.geom.cy = cy;
      sim.geom.ringR = ringR;
      sim.geom.bw = bw;
      sim.geom.bh = bh;
      sim.geom.leaderR = leaderR;
      sim.geom.replicaR = replicaR;

      const leftX = padX + bw / 2;
      const rightX = W - padX - bw / 2;
      const ySpread = Math.min(76, H * 0.265);
      [cy - ySpread, cy, cy + ySpread].forEach((y, idx) => {
        sim.clientsLeft[idx].x = leftX;
        sim.clientsLeft[idx].y = y;
        sim.clientsRight[idx].x = rightX;
        sim.clientsRight[idx].y = y;
      });

      sim.clusterNodes[0].x = cx;
      sim.clusterNodes[0].y = cy - ringR * 0.56;
      sim.clusterNodes[1].x = cx - ringR * 0.56;
      sim.clusterNodes[1].y = cy + ringR * 0.42;
      sim.clusterNodes[2].x = cx + ringR * 0.56;
      sim.clusterNodes[2].y = cy + ringR * 0.42;
    };

    const observer = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(syncCanvasSize) : null;
    observer?.observe(canvas);
    window.addEventListener('resize', syncCanvasSize);
    syncCanvasSize();

    let rafId = 0;
    let frame = 0;

    const draw = () => {
      frame++;
      const { W, H, cx, cy, ringR, bw, bh, leaderR, replicaR } = sim.geom;
      ctx.clearRect(0, 0, W, H);

      const segs = 48;
      for (let i = 0; i < segs; i++) {
        const a0 = (i / segs) * Math.PI * 2 - Math.PI / 2;
        const a1 = a0 + ((Math.PI * 2) / segs) * 0.65;
        const isHot =
          (i + Math.floor(frame / 18)) % 11 === 0 || sim.activeSlots.has(Math.floor((i * 256) / segs));
        ctx.beginPath();
        ctx.arc(cx, cy, ringR, a0, a1);
        ctx.strokeStyle = isHot ? 'rgba(255, 126, 82, 0.85)' : 'rgba(255, 236, 222, 0.12)';
        ctx.lineWidth = isHot ? 3.8 : 2.2;
        ctx.stroke();
      }

      ctx.fillStyle = 'rgba(255, 224, 200, 0.45)';
      ctx.font = '600 10.5px ui-monospace, Menlo, monospace';
      ctx.textAlign = 'center';
      ctx.fillText('256 HASH SLOTS · RAFT CLUSTER', cx, Math.min(H - 12, cy + ringR + 24));

      ctx.lineWidth = 1.2;
      ctx.strokeStyle = 'rgba(255, 236, 222, 0.09)';
      const leaderNode = sim.clusterNodes[sim.leader];
      sim.clientsLeft.forEach((c) => {
        ctx.beginPath();
        ctx.moveTo(c.x + bw / 2, c.y);
        ctx.lineTo(leaderNode.x - leaderR, leaderNode.y);
        ctx.stroke();
      });
      sim.clientsRight.forEach((c) => {
        ctx.beginPath();
        ctx.moveTo(leaderNode.x + leaderR, leaderNode.y);
        ctx.lineTo(c.x - bw / 2, c.y);
        ctx.stroke();
      });

      for (let i = 0; i < 3; i++) {
        for (let j = i + 1; j < 3; j++) {
          const offline = i === sim.downNode || j === sim.downNode;
          ctx.beginPath();
          ctx.setLineDash(offline ? [4, 4] : []);
          ctx.moveTo(sim.clusterNodes[i].x, sim.clusterNodes[i].y);
          ctx.lineTo(sim.clusterNodes[j].x, sim.clusterNodes[j].y);
          ctx.strokeStyle = offline ? 'rgba(255, 95, 86, 0.25)' : 'rgba(255, 134, 92, 0.34)';
          ctx.lineWidth = 1.6;
          ctx.stroke();
          ctx.setLineDash([]);
        }
      }

      for (let i = sim.pulses.length - 1; i >= 0; i--) {
        const p = sim.pulses[i];
        p.t += p.speed;
        if (p.t >= 1) {
          sim.pulses.splice(i, 1);
          p.onDone?.();
          continue;
        }
        const x1 = p.from.x;
        const y1 = p.from.y;
        const x2 = p.to.x;
        const y2 = p.to.y;
        const x = x1 + (x2 - x1) * p.t;
        const y = y1 + (y2 - y1) * p.t;
        const tx = x1 + (x2 - x1) * Math.max(0, p.t - 0.16);
        const ty = y1 + (y2 - y1) * Math.max(0, p.t - 0.16);

        const grad = ctx.createLinearGradient(tx, ty, x, y);
        grad.addColorStop(0, 'rgba(255,126,82,0)');
        grad.addColorStop(1, p.color);
        ctx.strokeStyle = grad;
        ctx.lineWidth = 3;
        ctx.beginPath();
        ctx.moveTo(tx, ty);
        ctx.lineTo(x, y);
        ctx.stroke();

        ctx.beginPath();
        ctx.arc(x, y, 4.2, 0, Math.PI * 2);
        ctx.fillStyle = p.color;
        ctx.fill();
      }

      const compact = W < 470;
      const drawEndpoint = (item: EndpointNode) => {
        const bx = item.x - bw / 2;
        const by = item.y - bh / 2;
        drawRoundRect(ctx, bx, by, bw, bh, 10);
        ctx.fillStyle = 'rgba(28, 23, 20, 0.94)';
        ctx.fill();
        ctx.strokeStyle = 'rgba(255, 240, 228, 0.16)';
        ctx.lineWidth = 1;
        ctx.stroke();
        ctx.fillStyle = '#f6f0ea';
        ctx.font = `${compact ? '600 10.5px' : '600 11.5px'} -apple-system, sans-serif`;
        ctx.textAlign = 'center';
        ctx.fillText(item.label, item.x, item.y - 2);
        ctx.fillStyle = '#b4a79d';
        ctx.font = `${compact ? '500 9px' : '500 10px'} ui-monospace, Menlo, monospace`;
        ctx.fillText(item.sub, item.x, item.y + 12);
      };
      sim.clientsLeft.forEach(drawEndpoint);
      sim.clientsRight.forEach(drawEndpoint);

      sim.clusterNodes.forEach((n, idx) => {
        const isLeader = idx === sim.leader;
        const isDown = idx === sim.downNode;
        const r = isLeader ? leaderR : replicaR;

        if (isLeader) {
          const g = ctx.createRadialGradient(n.x, n.y, 5, n.x, n.y, r + 18);
          g.addColorStop(0, 'rgba(232, 83, 42, 0.44)');
          g.addColorStop(1, 'rgba(232, 83, 42, 0)');
          ctx.fillStyle = g;
          ctx.beginPath();
          ctx.arc(n.x, n.y, r + 18, 0, Math.PI * 2);
          ctx.fill();
        }

        ctx.beginPath();
        ctx.arc(n.x, n.y, r, 0, Math.PI * 2);
        ctx.fillStyle = isDown ? '#2a1616' : isLeader ? '#261510' : '#181412';
        ctx.fill();
        ctx.lineWidth = isLeader ? 2.4 : 1.5;
        ctx.strokeStyle = isDown ? '#ff5f56' : isLeader ? '#ff7e52' : 'rgba(255, 236, 222, 0.28)';
        ctx.stroke();

        ctx.fillStyle = isDown ? '#ff7b7b' : '#ffffff';
        ctx.font = `${compact ? '700 10px' : '700 11.5px'} ui-monospace, Menlo, monospace`;
        ctx.textAlign = 'center';
        ctx.fillText(n.name, n.x, n.y - 1);
        ctx.fillStyle = isDown ? '#ff5f56' : isLeader ? '#ff9f78' : '#a4978d';
        ctx.font = `${compact ? '600 8.5px' : '600 9.5px'} ui-monospace, Menlo, monospace`;
        ctx.fillText(isDown ? 'OFFLINE' : isLeader ? 'LEADER' : 'REPLICA', n.x, n.y + 11);
      });

      rafId = window.requestAnimationFrame(draw);
    };

    const ambientInterval = window.setInterval(() => {
      if (document.hidden) return;
      const leaderNode = sim.clusterNodes[sim.leader];
      const src = sim.clientsLeft[Math.floor(Math.random() * sim.clientsLeft.length)];
      const dst = sim.clientsRight[Math.floor(Math.random() * sim.clientsRight.length)];
      const col = src === sim.clientsLeft[1] ? '#ffbe78' : '#ff7e52';
      spawnPulse(portOut(src), leaderNode, col, 0.032, () => {
        spawnPulse(leaderNode, portIn(dst), col === '#ffbe78' ? '#ffbe78' : '#36d399', 0.036);
      });
    }, 2600);

    rafId = window.requestAnimationFrame(draw);

    return () => {
      window.cancelAnimationFrame(rafId);
      window.clearInterval(ambientInterval);
      window.removeEventListener('resize', syncCanvasSize);
      observer?.disconnect();
      timersRef.current.forEach((t) => window.clearTimeout(t));
      timersRef.current = [];
      if (toastTimerRef.current !== null) window.clearTimeout(toastTimerRef.current);
    };
  }, [portIn, portOut, spawnPulse]);

  const handleSendMessage = () => {
    const sim = simRef.current;
    const slot = Math.floor(Math.random() * 256);
    sim.activeSlots.add(slot);
    if (sim.activeSlots.size > 10) {
      const oldest = sim.activeSlots.values().next().value;
      if (oldest !== undefined) sim.activeSlots.delete(oldest);
    }
    const leaderNode = sim.clusterNodes[sim.leader];
    setKpiSlot(`#${slot}`);

    spawnPulse(portOut(sim.clientsLeft[0]), leaderNode, '#ff7e52', 0.045, () => {
      sim.seq += 1;
      setKpiSeq(sim.seq);
      sim.clusterNodes.forEach((n, idx) => {
        if (idx !== sim.leader && idx !== sim.downNode) {
          spawnPulse(leaderNode, n, '#ff7e52', 0.06);
        }
      });
      sim.clientsRight.forEach((dst, i) => {
        scheduleTimer(() => spawnPulse(leaderNode, portIn(dst), '#36d399', 0.048), i * 70);
      });
      pushLog('tag-ok', 'SENDACK', `slot=#${slot} leader=${leaderNode.name} seq=#${sim.seq} · Raft quorum committed`);
    });
  };

  const handleAIStream = () => {
    const sim = simRef.current;
    const slot = 204;
    sim.activeSlots.add(slot);
    setKpiSlot(`#${slot}`);
    const leaderNode = sim.clusterNodes[sim.leader];
    for (let k = 0; k < 4; k++) {
      scheduleTimer(() => {
        spawnPulse(portOut(sim.clientsLeft[1]), leaderNode, '#ffbe78', 0.055, () => {
          sim.seq += 1;
          setKpiSeq(sim.seq);
          spawnPulse(leaderNode, portIn(sim.clientsRight[0]), '#ffbe78', 0.055);
          if (k === 0) pushLog('tag-ai', 'STREAM', `chunk 1..4 -> slot=#${slot} · incremental AI frame persisted`);
          if (k === 3) pushLog('tag-ok', 'STREAM_END', `seq=#${sim.seq} · durable completion acked`);
        });
      }, k * 140);
    }
  };

  const handleFailover = () => {
    const sim = simRef.current;
    if (sim.downNode !== -1) return;
    const oldLeader = sim.leader;
    sim.downNode = oldLeader;
    sim.leader = (oldLeader + 1) % 3;
    setKpiNodes('2 / 3');
    pushLog(
      'tag-ha',
      'FAILOVER',
      `${sim.clusterNodes[oldLeader].name} offline -> elected ${sim.clusterNodes[sim.leader].name} (quorum kept)`,
    );
    const newL = sim.clusterNodes[sim.leader];
    const peer = sim.clusterNodes[(sim.leader + 1) % 3];
    spawnPulse(newL, peer, '#ff7e52', 0.05);
    scheduleTimer(() => {
      spawnPulse(portOut(sim.clientsLeft[0]), newL, '#36d399', 0.05, () => {
        spawnPulse(newL, portIn(sim.clientsRight[1]), '#36d399', 0.05);
        pushLog('tag-ok', 'RECOVERED', `traffic served by ${newL.name} · zero message loss`);
      });
    }, 350);
    scheduleTimer(() => {
      sim.downNode = -1;
      setKpiNodes('3 / 3');
      pushLog('tag-ok', 'REJOIN', `${sim.clusterNodes[oldLeader].name} caught up via Raft snapshot · 3/3 ready`);
    }, 4200);
  };

  const handleCopyInstall = () => {
    const raw = INSTALL_META[iKey].raw;
    const msg = lang === 'zh' ? '✓ 命令已复制到剪贴板' : '✓ Copied to clipboard';
    navigator.clipboard?.writeText(raw).then(() => {
      setToastMsg(msg);
      setToastVisible(true);
      if (toastTimerRef.current !== null) window.clearTimeout(toastTimerRef.current);
      toastTimerRef.current = window.setTimeout(() => setToastVisible(false), 1800);
    });
  };

  const isZh = lang === 'zh';
  const docsBase = isZh ? 'https://docs.githubim.com/zh' : 'https://docs.githubim.com/en';
  const activeGallery = GALLERY_ITEMS[gKey];
  const gData = activeGallery[lang];
  const installMeta = INSTALL_META[iKey];

  return (
    <div className="v3-root">
      <div className="stage-backdrop" aria-hidden="true">
        <div className="orb-1" />
        <div className="orb-2" />
        <div className="dot-matrix" />
      </div>

      <header className="nav">
        <div className="wrap nav-inner">
          <a className="brand" href="#top">
            <Image src="/v3/assets/logo.png" alt="WuKongIM Logo" width={30} height={30} />
            <span>WuKongIM</span>
            <span className="ver-badge">v3.0.0 GA</span>
          </a>
          <nav className="nav-menu" aria-label="Primary navigation">
            <a href="#why">{isZh ? '为什么是 v3' : 'Why v3'}</a>
            <a href="#architecture">{isZh ? '核心突破' : 'Architecture'}</a>
            <a href="#gallery">{isZh ? '产品实拍' : 'Showcase'}</a>
            <a href="#install">{isZh ? '30 秒部署' : 'Deploy'}</a>
            <a href="#ecosystem">{isZh ? '生态与迁移' : 'SDK & Migration'}</a>
          </nav>
          <div className="nav-right">
            <button
              className="pill-btn"
              type="button"
              onClick={() => setLang((prev) => (prev === 'zh' ? 'en' : 'zh'))}
            >
              {isZh ? 'EN' : '中文'}
            </button>
            <button
              className="pill-btn"
              type="button"
              onClick={() => setTheme((prev) => (prev === 'dark' ? 'light' : 'dark'))}
            >
              {isZh
                ? theme === 'dark'
                  ? '☀ 浅色'
                  : '☾ 深色'
                : theme === 'dark'
                  ? '☀ Light'
                  : '☾ Dark'}
            </button>
            <a className="nav-cta" href="#install">
              {isZh ? '立即安装' : 'Install v3'}
            </a>
          </div>
        </div>
      </header>

      <main id="top">
        {/* HERO */}
        <section className="hero">
          <div className="wrap">
            <div className="hero-top">
              <div className="launch-ribbon">
                <span className="live-dot" aria-hidden="true" />
                <span>{isZh ? 'WuKongIM v3.0.0 正式版发布' : 'WuKongIM v3.0.0 Is Generally Available'}</span>
                <span className="meta">2026-11-30 · GA</span>
              </div>

              <h1>
                <span>{isZh ? '一个二进制' : 'One binary.'}</span>
                <span className="grad">
                  {isZh ? '撑起整个实时通信底座' : 'Your entire real-time core.'}
                </span>
              </h1>

              <p className="hero-lead">
                {isZh ? (
                  <>
                    告别 MySQL + Redis + Kafka 复杂拼装，单节点起跑即可无缝扩展为生产集群。
                    <br />
                    WuKongIM v3 将<strong>长连接网关、内置存储、256 槽 Raft 集群与监控后台</strong>融于一体。
                  </>
                ) : (
                  <>
                    Stop duct-taping MySQL, Redis, and Kafka for real-time messaging. WuKongIM v3 fuses{' '}
                    <strong>gateway, durable storage, 256-slot Raft clustering, and observability</strong> into
                    one self-hosted engine.
                  </>
                )}
              </p>

              <div className="hero-cta-row">
                <a className="btn btn-primary" href="#install">
                  {isZh ? '30 秒部署 v3.0.0' : 'Deploy v3.0.0 in 30s'}
                </a>
                <a
                  className="btn btn-secondary"
                  href="https://demo.githubim.com/"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  {isZh ? '在线玩转 15 大 Demo ↗' : 'Try 15 Live Demos ↗'}
                </a>
                <a
                  className="btn btn-secondary"
                  href={`${docsBase}/`}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  {isZh ? '阅读文档 ↗' : 'Read Docs ↗'}
                </a>
              </div>
            </div>

            {/* LIVE INTERACTIVE CLUSTER STAGE */}
            <div className="live-stage" role="region" aria-label="Interactive WuKongIM v3 cluster visualization">
              <div className="stage-bar">
                <div className="stage-title-group">
                  <div className="traffic-dots" aria-hidden="true">
                    <i />
                    <i />
                    <i />
                  </div>
                  <span className="stage-label">
                    {isZh
                      ? 'wukongim v3.0.0 · 交互式实时集群演示（点击右侧按钮体验）'
                      : 'wukongim v3.0.0 · Interactive Live Cluster Stage (try the actions →)'}
                  </span>
                </div>
                <div className="stage-controls">
                  <button className="sim-btn" type="button" onClick={handleSendMessage}>
                    {isZh ? '⚡ 发送实时消息' : '⚡ Send Real-Time Message'}
                  </button>
                  <button className="sim-btn alt" type="button" onClick={handleAIStream}>
                    {isZh ? '✦ 触发 AI 流式回复' : '✦ Trigger AI Stream'}
                  </button>
                  <button className="sim-btn alt" type="button" onClick={handleFailover}>
                    {isZh ? '↻ 模拟节点故障切换' : '↻ Simulate Failover'}
                  </button>
                </div>
              </div>

              <div className="stage-grid">
                <div className="canvas-pane">
                  <canvas ref={canvasRef} className="cluster-canvas" width={660} height={292} />
                  <div className="canvas-legend">
                    <div className="legend-items">
                      <span className="legend-dot">
                        <i style={{ background: '#ff7e52' }} />
                        <span>{isZh ? 'Raft 复制与落盘' : 'Raft Replication & Log'}</span>
                      </span>
                      <span className="legend-dot">
                        <i style={{ background: '#36d399' }} />
                        <span>{isZh ? '在线投递 / SENDACK' : 'Online Delivery / SENDACK'}</span>
                      </span>
                      <span className="legend-dot">
                        <i style={{ background: '#ffbe78' }} />
                        <span>{isZh ? 'AI 流式分片帧' : 'AI Stream Chunks'}</span>
                      </span>
                    </div>
                    <span>{isZh ? '架构路径可视化' : 'Interactive architecture simulation'}</span>
                  </div>
                </div>

                <div className="telemetry-pane">
                  <div className="telemetry-kpis">
                    <div className="kpi">
                      <div className="kpi-v ember">{kpiSlot}</div>
                      <div className="kpi-k">{isZh ? '活跃 Hash Slot' : 'Active Hash Slot'}</div>
                    </div>
                    <div className="kpi">
                      <div className="kpi-v green">{kpiNodes}</div>
                      <div className="kpi-k">{isZh ? '在线集群节点' : 'Healthy Nodes'}</div>
                    </div>
                    <div className="kpi">
                      <div className="kpi-v">{kpiSeq.toLocaleString()}</div>
                      <div className="kpi-k">{isZh ? '已提交消息序号' : 'Committed Seq'}</div>
                    </div>
                  </div>

                  <div className="event-log" aria-live="polite">
                    <div className="event-log-head">
                      <span>CLUSTER EVENT STREAM</span>
                      <span>256 HASH SLOTS · RAFT QUORUM</span>
                    </div>
                    {logs.map((row) => (
                      <div className="log-row" key={row.id}>
                        <span className={row.cls}>[{row.tag}]</span>
                        <span>{row.text}</span>
                      </div>
                    ))}
                  </div>
                  <div className="stage-footnote">
                    {isZh
                      ? '点击上方按钮，体验消息投递、AI 流式输出或 Leader 自动切换'
                      : 'Click any action above to watch real-time routing, AI streaming, or Raft leader failover.'}
                  </div>
                </div>
              </div>
            </div>
          </div>
        </section>

        {/* WHY V3: BEFORE VS AFTER */}
        <section id="why" className="sec">
          <div className="wrap">
            <div className="sec-head center">
              <div className="kicker">ZERO EXTERNAL DEPENDENCIES</div>
              <h2>
                {isZh
                  ? '别再为一套实时消息，维护半个机房的中间件'
                  : 'Stop maintaining six middlewares just to deliver a message'}
              </h2>
              <p>
                {isZh
                  ? '传统自建实时通信系统需要把网关、关系库、缓存、消息队列和自研同步拼在一起。WuKongIM v3 将通信内核彻底收拢为一个开箱即用的集群引擎。'
                  : 'Traditional messaging stacks glue together gateways, databases, caches, queues, and custom sync workers. WuKongIM v3 collapses the entire core into one cohesive cluster binary.'}
              </p>
            </div>

            <div className="vs-grid">
              <div className="vs-card old">
                <span className="vs-tag">{isZh ? '传统自建实时方案' : 'DIY MESSAGING STACK'}</span>
                <h3>{isZh ? '6+ 套外部组件，层层胶水代码' : '6+ services stitched with fragile glue'}</h3>
                <div className="stack-pills">
                  <span className="stack-pill">Gateway</span>
                  <span className="stack-pill">MySQL / Sharding</span>
                  <span className="stack-pill">Redis Cluster</span>
                  <span className="stack-pill">Kafka / MQ</span>
                  <span className="stack-pill">Sync Worker</span>
                  <span className="stack-pill">Prometheus Stack</span>
                </div>
                <ul className="vs-list">
                  <li>
                    {isZh
                      ? '单机开发与线上多节点行为分裂，上线即踩坑'
                      : 'Dev standalone mode diverges from multi-node production behavior'}
                  </li>
                  <li>
                    {isZh
                      ? '跨数据库、缓存与队列的一致性难以保证，掉消息排查困难'
                      : 'Cross-DB/cache/MQ consistency bugs make lost messages painful to debug'}
                  </li>
                  <li>
                    {isZh
                      ? '十万人大群扩散、断线重连乱序与多端未读数极易失控'
                      : '100k-member group fanout, reconnect gaps, and unread counts drift easily'}
                  </li>
                  <li>
                    {isZh
                      ? '部署、升级、备份与故障演练链路冗长，运维成本高昂'
                      : 'Heavy deployment, upgrade, backup, and failover runbooks'}
                  </li>
                </ul>
              </div>

              <div className="vs-card new">
                <span className="vs-tag">{isZh ? 'WuKongIM v3.0.0 正式版' : 'WUKONGIM v3.0.0 GA'}</span>
                <h3>{isZh ? '1 个二进制，内置全部核心能力' : 'One binary. Everything built in.'}</h3>
                <div className="stack-pills">
                  <span className="stack-pill">wukongim · Single Binary</span>
                  <span className="stack-pill">Built-in Storage</span>
                  <span className="stack-pill">256-Slot Raft</span>
                  <span className="stack-pill">Embedded Manager</span>
                  <span className="stack-pill">wkcli</span>
                </div>
                <ul className="vs-list">
                  {isZh ? (
                    <>
                      <li>
                        <span>
                          <strong>单节点即单节点集群</strong>：1 节点开发与 3+ 节点生产跑在同一套集群路径上
                        </span>
                      </li>
                      <li>
                        <span>
                          <strong>消息、元数据与复制全内置</strong>：零外部数据库、缓存、MQ，备份恢复一步闭环
                        </span>
                      </li>
                      <li>
                        <span>
                          <strong>为十万级大群与高吞吐原生设计</strong>：有界队列、背压保护与持久化 Authority Promise
                        </span>
                      </li>
                      <li>
                        <span>
                          <strong>自带 Manager、Prometheus 与诊断闭环</strong>：上线即具备生产级可观测与安全边界
                        </span>
                      </li>
                    </>
                  ) : (
                    <>
                      <li>
                        <span>
                          <strong>One cluster model</strong>: a single node runs the exact same cluster path as 3+ nodes
                        </span>
                      </li>
                      <li>
                        <span>
                          <strong>Built-in storage &amp; Raft replication</strong>: zero external DB, cache, or MQ needed
                        </span>
                      </li>
                      <li>
                        <span>
                          <strong>Built for 100k-member groups</strong>: bounded queues, backpressure, durable Authority Promises
                        </span>
                      </li>
                      <li>
                        <span>
                          <strong>Embedded Manager &amp; Prometheus</strong>: diagnostics, backup, and enforced JWT/RBAC security
                        </span>
                      </li>
                    </>
                  )}
                </ul>
              </div>
            </div>
          </div>
        </section>

        {/* ASYMMETRIC BENTO: V3 BREAKTHROUGHS */}
        <section id="architecture" className="sec">
          <div className="wrap">
            <div className="sec-head">
              <div className="kicker">ENGINEERED FOR PRODUCTION</div>
              <h2>
                {isZh
                  ? 'v3 五大硬核进化，每一项都直击生产痛点'
                  : 'Five architectural leaps built for real workloads'}
              </h2>
              <p>
                {isZh
                  ? '不只是 IM 聊天室——它是面向聊天、客服、通知、直播弹幕、IoT 与 AI Agent 的通用实时消息基础设施。'
                  : 'More than chat — a general-purpose real-time messaging core for chat, support, notifications, live rooms, IoT, and AI Agents.'}
              </p>
            </div>

            <div className="bento-asym">
              <article className="card-b span-7">
                <div>
                  <h3>
                    {isZh
                      ? '256 哈希槽原生集群 · 为十万级大群而生'
                      : '256-Slot Native Cluster · 100k-Member Ready'}
                  </h3>
                  <p>
                    {isZh
                      ? 'Controller 统一协调集群拓扑与逻辑 Slot，每个频道严格有序持久化并通过 Raft 复制。针对十万人大群扩散、突发重连与高写入压力，内置有界队列、背压控制与持久化频道权威承诺（Authority Promise）。'
                      : 'A Raft Controller coordinates cluster topology and logical Slots while channels persist ordered logs with bounded queues, backpressure, and durable Channel Authority Promises.'}
                  </p>
                </div>
                <div className="mini-viz">
                  <div style={{ display: 'flex', justifyContent: 'space-between', color: '#9d9086', fontSize: 11 }}>
                    <span>HASH SLOTS PARTITION MAP (0 .. 255)</span>
                    <span style={{ color: '#36d399' }}>QUORUM HEALTHY</span>
                  </div>
                  <div className="slot-bars" aria-hidden="true">
                    <span />
                    <span className="hot" />
                    <span />
                    <span />
                    <span className="hot" />
                    <span />
                    <span />
                    <span />
                    <span className="hot" />
                    <span />
                    <span />
                    <span className="hot" />
                    <span />
                    <span />
                    <span className="hot" />
                    <span />
                  </div>
                </div>
              </article>

              <article className="card-b span-5">
                <div>
                  <h3>{isZh ? 'AI 原生：流式回复与 Agent 协作' : 'AI-Native Streaming & Agent Workflows'}</h3>
                  <p>
                    {isZh
                      ? '原生支持逐段流式消息推送、生成中断取消、失败边界处理与结构化工具调用确认流，让 AI 对话与传统 IM 共享同一套可靠通道。'
                      : 'First-class incremental token streaming, mid-flight cancellation, failure boundaries, and structured Agent tool confirmation cards over one reliable channel.'}
                  </p>
                </div>
                <div className="mini-viz stream-demo-box">
                  <div className="bubble u">
                    {isZh ? '帮我总结今天华东区订单异常' : "Summarize today's East-region order anomalies"}
                  </div>
                  <div className="bubble a">
                    <span>
                      {isZh
                        ? '正在调用订单检索工具并逐段流式推送结果…'
                        : 'Calling order lookup tool and streaming incremental results…'}
                    </span>
                    <span className="cursor-blink" aria-hidden="true" />
                  </div>
                </div>
              </article>

              <article className="card-b span-4">
                <div>
                  <h3>{isZh ? '全内置持久化与离线同步' : 'Built-In Storage & Offline Sync'}</h3>
                  <p>
                    {isZh
                      ? '消息顺序日志、会话索引、未读基线与多设备离线补偿开箱内置，断线重连精准去重不丢不重。'
                      : 'Ordered message logs, conversation projections, unread baselines, and multi-device reconnect recovery built right in.'}
                  </p>
                </div>
                <div className="mini-viz layer-stack">
                  <div className="layer-row">
                    <strong>Channel Log</strong>
                    <span>Ordered · Durable</span>
                  </div>
                  <div className="layer-row">
                    <strong>Conversation</strong>
                    <span>Unread · Cursor</span>
                  </div>
                  <div className="layer-row">
                    <strong>Raft Quorum</strong>
                    <span>Multi-Node HA</span>
                  </div>
                </div>
              </article>

              <article className="card-b span-4">
                <div>
                  <h3>{isZh ? '内嵌 Manager 与 Prometheus' : 'Embedded Manager & Prometheus'}</h3>
                  <p>
                    {isZh
                      ? '内置 Web 控制台、嵌入式 Prometheus、实时监控图表、热路径诊断与备份恢复，强制 JWT/RBAC 鉴权边界。'
                      : 'Ship with a Web Manager UI, bundled Prometheus metrics, diagnostics, backup/restore, and enforced JWT/RBAC security.'}
                  </p>
                </div>
                <div className="mini-viz">
                  <div style={{ color: '#36d399', marginBottom: 6 }}>{'GET /readyz → 200 {"ready":true}'}</div>
                  <div style={{ color: '#a79b91' }}>manager.auth_on = true</div>
                  <div style={{ color: '#ff9b74' }}>prometheus.enable = true (bundled)</div>
                </div>
              </article>

              <article className="card-b span-4">
                <div>
                  <h3>{isZh ? '统一运维工具 wkcli & 多协议' : 'Unified wkcli & Multi-Protocol'}</h3>
                  <p>
                    {isZh
                      ? '单一 CLI 集成 top、node、bench、db 与 migrate；服务端原生支持 WKProto、WebSocket、JSON-RPC、Webhook、.wkp 插件与 MQTT 5。'
                      : 'One CLI for top, node lifecycle, bench, db, and migrate — plus WKProto, WebSocket, JSON-RPC, Webhooks, .wkp plugins, and MQTT 5.'}
                  </p>
                </div>
                <div className="mini-viz">
                  <div>
                    <span style={{ color: '#ff8a61' }}>$</span> wkcli top · node diagnose
                  </div>
                  <div>
                    <span style={{ color: '#ff8a61' }}>$</span> wkcli bench · db · migrate
                  </div>
                  <div style={{ color: '#a79b91', marginTop: 4 }}>WKProto · WS · JSON-RPC · MQTT 5</div>
                </div>
              </article>
            </div>
          </div>
        </section>

        {/* CINEMATIC PRODUCT GALLERY */}
        <section id="gallery" className="sec">
          <div className="wrap">
            <div className="sec-head">
              <div className="kicker">SEE IT IN ACTION</div>
              <h2>{isZh ? '真实控制台与六大可运行场景' : 'Real operations UI and six runnable scenarios'}</h2>
              <p>
                {isZh
                  ? '点击标签查看真实界面实拍，或打开在线 Demo，在浏览器零配置体验全部 6 个完整场景。'
                  : 'Switch tabs below to inspect real captures, or open Demo Home to try all six end-to-end scenarios directly in your browser.'}
              </p>
            </div>

            <div className="gallery-nav" role="tablist">
              {(
                [
                  ['manager', isZh ? '控制台 · Manager' : 'Console · Manager'],
                  ['chat', isZh ? 'Demo 01 · 即时聊天' : 'Demo 01 · Chat'],
                  ['stream', isZh ? 'Demo 02 · AI 流式回复' : 'Demo 02 · AI Streaming'],
                  ['support', isZh ? 'Demo 03 · 智能客服' : 'Demo 03 · Support Desk'],
                  ['agent', isZh ? 'Demo 04 · Agent 助手' : 'Demo 04 · Agent Assistant'],
                ] as const
              ).map(([key, label]) => (
                <button
                  key={key}
                  className={`g-tab${gKey === key ? ' active' : ''}`}
                  type="button"
                  onClick={() => setGKey(key)}
                >
                  {label}
                </button>
              ))}
            </div>

            <div className="cinema-stage">
              <div className="cinema-top">
                <div className="traffic-dots" aria-hidden="true">
                  <i />
                  <i />
                  <i />
                </div>
                <div className="cinema-url">{gData.url}</div>
                <span style={{ fontSize: 12, color: 'var(--ember-bright)', fontWeight: 700 }}>
                  {isZh ? '真实运行实拍' : 'Real Product Capture'}
                </span>
              </div>
              <div className="cinema-grid">
                <div className="cinema-screen">
                  <Image src={gData.img} alt={gData.title} width={1440} height={900} />
                </div>
                <div className="cinema-copy">
                  <div className="cinema-num">{activeGallery.num}</div>
                  <h3>{gData.title}</h3>
                  <p>{gData.desc}</p>
                  <ul className="cinema-points">
                    {gData.points.map((pt) => (
                      <li key={pt}>{pt}</li>
                    ))}
                  </ul>
                  <div>
                    <a
                      className="btn btn-primary"
                      href="https://demo.githubim.com/"
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      {isZh ? '打开在线 Demo 立即体验 ↗' : 'Open Live Demo Home ↗'}
                    </a>
                  </div>
                </div>
              </div>
            </div>

            <div className="more-demos">
              <a
                className="mini-demo-card"
                href="https://demo.githubim.com/"
                target="_blank"
                rel="noopener noreferrer"
              >
                <div>
                  <h4>
                    {isZh
                      ? 'Demo 05 · MQTT 智能门店（IoT + IM 协同）'
                      : 'Demo 05 · MQTT Smart Store (IoT + IM Interop)'}
                  </h4>
                  <p>
                    {isZh
                      ? '冷柜异常告警、远程制冷控制、设备回执与门店 IM 协作闭环。'
                      : 'Freezer alarms, remote cooling commands, device receipts, and IM collaboration.'}
                  </p>
                </div>
                <div className="mini-demo-arrow">↗</div>
              </a>
              <a
                className="mini-demo-card"
                href="https://demo.githubim.com/"
                target="_blank"
                rel="noopener noreferrer"
              >
                <div>
                  <h4>
                    {isZh
                      ? 'Demo 06 · 直播新品发布会（高并发实时互动）'
                      : 'Demo 06 · Live Product Launch (High-Concurrency Room)'}
                  </h4>
                  <p>
                    {isZh
                      ? '实时弹幕、点赞爆发、置顶公告、房间禁言与断线重连恢复。'
                      : 'Live barrage, burst likes, pinned announcements, moderation, and reconnect recovery.'}
                  </p>
                </div>
                <div className="mini-demo-arrow">↗</div>
              </a>
            </div>
          </div>
        </section>

        {/* 30-SECOND INSTALL */}
        <section id="install" className="sec">
          <div className="wrap">
            <div className="sec-head center">
              <div className="kicker">DEPLOY IN 30 SECONDS</div>
              <h2>{isZh ? '复制粘贴，立即跑起你的 v3.0.0 集群' : 'Copy, paste, and launch v3.0.0 now'}</h2>
              <p>
                {isZh
                  ? '提供已签名 Linux 正式软件源、三仓一致多平台 Docker 镜像，以及一键体验 15 大 Demo。'
                  : 'Signed APT/DNF stable packages, identical multi-arch Docker images across three registries, and a one-command 15-demo local launcher.'}
              </p>
            </div>

            <div className="term-shell">
              <div className="term-header">
                <div className="term-tabs" role="tablist">
                  {(
                    [
                      ['apt', 'Ubuntu / Debian (APT)'],
                      ['dnf', 'Rocky / Alma / RHEL 9'],
                      ['docker', 'Docker (amd64 / arm64)'],
                      ['demo', isZh ? '本机 15 大 Demo' : 'Local 15-Demo Launcher'],
                    ] as const
                  ).map(([key, label]) => (
                    <button
                      key={key}
                      className={`t-tab${iKey === key ? ' active' : ''}`}
                      type="button"
                      onClick={() => setIKey(key)}
                    >
                      {label}
                    </button>
                  ))}
                </div>
                <button className="copy-pill" type="button" onClick={handleCopyInstall}>
                  {isZh ? '复制命令' : 'Copy Command'}
                </button>
              </div>
              <div className="term-body">
                <pre className="term-pre">{renderInstallCode(iKey, lang)}</pre>
              </div>
              <div className="term-foot">
                <span>{isZh ? installMeta.noteZh : installMeta.noteEn}</span>
                <a
                  href={isZh ? installMeta.docZh : installMeta.docEn}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  {isZh ? '完整部署文档 ↗' : 'Full Deployment Guide ↗'}
                </a>
              </div>
            </div>
          </div>
        </section>

        {/* ECOSYSTEM, SHOWCASE & MIGRATION */}
        <section id="ecosystem" className="sec">
          <div className="wrap">
            <div className="sec-head">
              <div className="kicker">ECOSYSTEM &amp; MIGRATION</div>
              <h2>
                {isZh
                  ? '全平台 SDK、真实落地案例与无痛迁移路径'
                  : 'Full SDK matrix, real-world adoption & safe migration'}
              </h2>
              <p>
                {isZh
                  ? '从新项目快速接入到老集群稳妥升级，每一环都有清晰的工具与官方指南。'
                  : 'Everything you need to ship a brand-new product or migrate cleanly from WuKongIM v2.'}
              </p>
            </div>

            <div className="two-col">
              <div className="sdk-box">
                <div className="sdk-head">
                  <h3>WuKongEasySDK</h3>
                  <span className="sdk-badge">
                    {isZh ? '推荐首选 · 薄封装通信层' : 'Recommended · Thin Transport'}
                  </span>
                </div>
                <p>
                  {isZh
                    ? '共享 100% 服务端能力（持久化、离线同步、会话未读、大群、推送、AI 流式），仅在客户端保持极薄封装、不侵入应用存储与状态管理。'
                    : 'Shares 100% of WuKongIM server capabilities (offline sync, chats, unread, 100k groups, push, AI streaming) with a thin client wrapper that leaves storage and state under your control.'}
                </p>
                <div className="plat-grid">
                  {['Web / JS', 'iOS', 'Android', 'Flutter', 'Python', 'Rust', 'C#', 'C++'].map((p) => (
                    <span className="plat" key={p}>
                      {p}
                    </span>
                  ))}
                </div>
                <div style={{ marginTop: 8 }}>
                  <a
                    className="btn btn-secondary"
                    href={`${docsBase}/sdk/easy/`}
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    {isZh ? '查看接入指南 ↗' : 'Explore SDK Docs ↗'}
                  </a>
                </div>
              </div>

              <div className="sdk-box">
                <div className="sdk-head">
                  <h3>WuKongIMSDK</h3>
                  <span className="sdk-badge">
                    {isZh ? '可选 · 全托管状态层' : 'Optional · Managed State'}
                  </span>
                </div>
                <p>
                  {isZh
                    ? '基于 WKProto 二进制协议，在长连接之上额外封装本地消息存储、会话列表与未读状态机，适合需要 SDK 托管客户端数据或 HarmonyOS 的场景。'
                    : 'Built on WKProto binary transport with SDK-managed local message storage, chat lists, and unread counters—ideal when you want the SDK to own client chat state or target HarmonyOS.'}
                </p>
                <div className="plat-grid">
                  {['Android', 'iOS', 'JavaScript / Web', 'Flutter', 'HarmonyOS'].map((p) => (
                    <span className="plat" key={p}>
                      {p}
                    </span>
                  ))}
                </div>
                <div style={{ marginTop: 8 }}>
                  <a
                    className="btn btn-secondary"
                    href={`${docsBase}/sdk/wukongim/`}
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    {isZh ? '查看接入指南 ↗' : 'Explore SDK Docs ↗'}
                  </a>
                </div>
              </div>
            </div>

            {/* Case Study */}
            <div className="case-banner">
              <div>
                <div className="kicker">BUILT WITH WUKONGIM</div>
                <h3>{isZh ? '唐僧叨叨 · TangSengDaoDao' : 'TangSengDaoDao · 唐僧叨叨'}</h3>
                <p>
                  {isZh
                    ? '基于 WuKongIM 构建的开源私有化即时通讯产品，覆盖 iOS、Android、Web、Windows、macOS 与 Linux。WuKongIM 承担底层长连接、投递与持久化存储，业务层专注社交与协作体验。'
                    : 'An open-source, self-hosted enterprise messaging product spanning iOS, Android, Web, Windows, macOS, and Linux — powered by WuKongIM as its real-time core.'}
                </p>
              </div>
              <div style={{ display: 'flex', gap: 10, flexWrap: 'wrap' }}>
                <a
                  className="btn btn-secondary"
                  href="https://tsdaodao.com/"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  {isZh ? '访问官网 ↗' : 'Website ↗'}
                </a>
                <a
                  className="btn btn-secondary"
                  href="https://github.com/TangSengDaoDao/TangSengDaoDaoServer"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  {isZh ? '查看源码 ↗' : 'Source Code ↗'}
                </a>
              </div>
            </div>

            {/* Migration */}
            <div style={{ marginTop: 46 }}>
              <div className="mig-steps">
                <div className="mig-card">
                  <div className="mig-step-no">STEP 01 · BACKUP</div>
                  <h4>{isZh ? '完整停机备份原 v2' : 'Stop & Back Up v2 Cleanly'}</h4>
                  <p>
                    {isZh
                      ? '不修改原版 v2 程序，也不原地覆盖旧目录，切流前随时可回退。'
                      : 'Keep your original v2 installation untouched; roll back anytime before traffic cutover.'}
                  </p>
                </div>
                <div className="mig-card">
                  <div className="mig-step-no">STEP 02 · CONVERT &amp; VERIFY</div>
                  <h4>{isZh ? 'wkcli migrate 离线转换核验' : 'Offline Convert & Verify via wkcli'}</h4>
                  <p>
                    {isZh
                      ? '执行 prepare → export → import → 独立 verify，将数据导入全新空 v3.0.0 集群。'
                      : 'Run prepare → export → import → independent verify into a clean empty v3.0.0 cluster.'}
                  </p>
                </div>
                <div className="mig-card">
                  <div className="mig-step-no">STEP 03 · CUTOVER</div>
                  <h4>{isZh ? '业务验收与安全切换' : 'Validate & Cut Over Safely'}</h4>
                  <p>
                    {isZh
                      ? '从 v3 beta 升级请先备份，并在调用 Manager API 与 /mcp 前开启账号与 JWT 鉴权。'
                      : 'Upgrading from v3 beta? Back up first and enable Manager users & JWT auth for Manager API and /mcp calls.'}
                  </p>
                </div>
              </div>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 12 }}>
                <a
                  className="btn btn-secondary"
                  href={`${docsBase}/server/operations/v2-to-v3-migration/`}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  {isZh ? 'v2 → v3 离线迁移手册 ↗' : 'v2 → v3 Migration Guide ↗'}
                </a>
                <a
                  className="btn btn-secondary"
                  href={`${docsBase}/server/operations/upgrade-and-migration/`}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  {isZh ? '升级与回滚指南 ↗' : 'Upgrade & Rollback Guide ↗'}
                </a>
                <a
                  className="btn btn-secondary"
                  href="https://github.com/WuKongIM/WuKongIM/blob/main/CHANGELOG.md"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  {isZh ? '完整 Changelog ↗' : 'Full Changelog ↗'}
                </a>
              </div>
            </div>

            {/* Supply-chain Trust Strip */}
            <div className="trust-strip">
              <div className="trust-cell">
                <strong>{isZh ? '三仓一致多平台镜像' : '3-Registry Multi-Arch Docker'}</strong>
                <span>
                  {isZh
                    ? 'GHCR / Docker Hub / 阿里云同摘要 · amd64 & arm64 · 附 SBOM'
                    : 'Identical digest on GHCR, Docker Hub & Aliyun (amd64/arm64 + SBOM)'}
                </span>
              </div>
              <div className="trust-cell">
                <strong>{isZh ? '离线签名 APT / RPM 正式源' : 'Offline-Signed APT & RPM Repo'}</strong>
                <span>
                  {isZh
                    ? 'Ubuntu 24.04 / Debian 13 / Rocky 9 / Alma 9 四发行版公网实测'
                    : 'Publicly verified on Ubuntu 24.04, Debian 13, Rocky 9 & AlmaLinux 9'}
                </span>
              </div>
              <div className="trust-cell">
                <strong>{isZh ? '不可变 Release 与溯源证明' : 'Immutable Release & Provenance'}</strong>
                <span>
                  {isZh
                    ? 'GitHub Immutable Release + 构建溯源证明 + SHA-256 校验和'
                    : 'Immutable GitHub Release + build provenance + SHA-256 checksums'}
                </span>
              </div>
              <div className="trust-cell">
                <strong>{isZh ? 'Apache 2.0 开源协议' : 'Apache License 2.0'}</strong>
                <span>
                  {isZh
                    ? '100% 自托管掌控数据与架构，商业友好'
                    : '100% open source and self-hosted — you own your data & roadmap'}
                </span>
              </div>
            </div>
            <div className="digest-pill">
              <span>
                <strong>Canonical Digest:</strong>{' '}
                sha256:8fb2c46c81206defb2e788b3fe92a59c0eada105a86b4e57a35d9527b7e0a4e2
              </span>
              <span>
                <strong>Tag:</strong> v3.0.0 (696ad0153)
              </span>
            </div>
          </div>
        </section>

        {/* FINAL CTA */}
        <section className="sec" style={{ paddingTop: 24, paddingBottom: 92, borderTop: 'none' }}>
          <div className="wrap">
            <div className="final-cta">
              <h2>{isZh ? '立即开启你的 WuKongIM v3 实时体验' : 'Ready to ship real-time features on v3?'}</h2>
              <p>
                {isZh
                  ? '开源、自托管、零外部依赖。三分钟打开在线 Demo，或用一行命令在自己的服务器上部署 v3.0.0 正式版。'
                  : 'Open source, self-hosted, zero external dependencies. Explore all six live demos or deploy v3.0.0 on your own server in 30 seconds.'}
              </p>
              <div className="hero-cta-row">
                <a className="btn btn-primary" href="#install">
                  {isZh ? '30 秒部署 v3.0.0' : 'Deploy v3.0.0 in 30s'}
                </a>
                <a
                  className="btn btn-secondary"
                  href="https://demo.githubim.com/"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  {isZh ? '在线玩转 15 大 Demo ↗' : 'Try 15 Live Demos ↗'}
                </a>
                <a
                  className="btn btn-secondary"
                  href="https://github.com/WuKongIM/WuKongIM"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  GitHub Star ★
                </a>
              </div>
            </div>
          </div>
        </section>
      </main>

      <footer>
        <div className="wrap foot-row">
          <div>
            © 2026 WuKongIM · Apache License 2.0 ·{' '}
            <span>{isZh ? '开源自托管实时通信基础设施' : 'Open-Source Self-Hosted Real-Time Messaging'}</span>
          </div>
          <div className="foot-links">
            <a href={`${docsBase}/`} target="_blank" rel="noopener noreferrer">
              {isZh ? '开发者文档' : 'Docs'}
            </a>
            <a href="https://demo.githubim.com/" target="_blank" rel="noopener noreferrer">
              Demo
            </a>
            <a href="https://github.com/WuKongIM/WuKongIM" target="_blank" rel="noopener noreferrer">
              GitHub
            </a>
            <a
              href="https://github.com/WuKongIM/WuKongIM/releases/tag/v3.0.0"
              target="_blank"
              rel="noopener noreferrer"
            >
              v3.0.0 Release
            </a>
            <a href="https://githubim.com" target="_blank" rel="noopener noreferrer">
              {isZh ? '官网' : 'Website'}
            </a>
          </div>
        </div>
      </footer>

      <div className={`toast${toastVisible ? ' show' : ''}`} role="status" aria-live="polite">
        {toastMsg}
      </div>
    </div>
  );
}
