'use client';

import { useRef, useState } from 'react';

function parseNum(raw: string | number | undefined): number {
  if (typeof raw === 'number') return Number.isFinite(raw) ? raw : 0;
  if (!raw) return 0;
  const cleaned = String(raw).replace(/,/g, '').replace(/[^0-9.+-]/g, '');
  const n = Number.parseFloat(cleaned);
  return Number.isFinite(n) ? n : 0;
}

export interface BenchmarkHeroCardsProps {
  locale?: 'zh' | 'en';
  connectionsTotal: string;
  connectionsPerNode: string;
  connectionsCpuPct: string;
  sustained3rQps: string;
  noPersistQps: string;
  recvP99Ms: string;
  failoverRtoSec: string;
}

export function BenchmarkHeroCards({
  locale = 'zh',
  connectionsTotal,
  connectionsPerNode,
  connectionsCpuPct,
  sustained3rQps,
  noPersistQps,
  recvP99Ms,
  failoverRtoSec,
}: BenchmarkHeroCardsProps) {
  const zh = locale === 'zh';
  const cards = [
    {
      eyebrow: zh ? '真实并发长连接' : 'Live Concurrent Connections',
      value: connectionsTotal,
      unit: zh ? 'TCP 在线' : 'TCP Live',
      sub: zh
        ? `单机 ${connectionsPerNode} · 心跳 CPU 仅 ${connectionsCpuPct}%`
        : `${connectionsPerNode} / node · ${connectionsCpuPct}% heartbeat CPU`,
      accent: 'from-sky-500/15 to-cyan-500/5 border-sky-500/30',
      badgeColor: 'text-sky-600 dark:text-sky-400',
    },
    {
      eyebrow: zh ? '集群峰值消息吞吐' : 'Peak Cluster Throughput',
      value: `${sustained3rQps}/s`,
      unit: zh ? '3 副本强一致落盘' : '3-Replica Raft fsync',
      sub: zh
        ? `纯内存信令 (no_persist=1) 达 ${noPersistQps}/s`
        : `Transient signaling (no_persist=1): ${noPersistQps}/s`,
      accent: 'from-emerald-500/15 to-teal-500/5 border-emerald-500/30',
      badgeColor: 'text-emerald-600 dark:text-emerald-400',
    },
    {
      eyebrow: zh ? '端到端投递延迟 (P99)' : 'End-to-End Delivery P99',
      value: `${recvP99Ms} ms`,
      unit: 'RECV P99',
      sub: zh
        ? `kill -9 节点暴毙 ${failoverRtoSec}s 自愈 · 0 丢消息`
        : `kill -9 leader failover in ${failoverRtoSec}s · 0 message loss`,
      accent: 'from-amber-500/15 to-orange-500/5 border-amber-500/30',
      badgeColor: 'text-amber-600 dark:text-amber-400',
    },
    {
      eyebrow: zh ? '50 万日活服务器成本' : '500k-DAU Server Bill',
      value: '-55%',
      unit: zh ? '零外部中间件' : 'Zero Middleware',
      sub: zh
        ? '单二进制内置 Raft + Pebble，省去 MySQL/Redis/Kafka'
        : 'Single binary with Raft + Pebble; no MySQL/Redis/Kafka',
      accent: 'from-orange-500/15 to-rose-500/5 border-orange-500/30',
      badgeColor: 'text-[var(--color-fd-primary)]',
    },
  ];

  return (
    <div className="not-prose my-6 grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-4">
      {cards.map((card, i) => (
        <div
          key={i}
          className={`rounded-xl border bg-gradient-to-br p-4 shadow-xs transition-colors ${card.accent} bg-[var(--color-fd-card)]`}
        >
          <div className="text-xs font-semibold tracking-wide text-[var(--color-fd-muted-foreground)] uppercase">
            {card.eyebrow}
          </div>
          <div className="mt-2 flex items-baseline gap-2">
            <span className="font-mono text-2xl font-extrabold tracking-tight text-[var(--color-fd-foreground)]">
              {card.value}
            </span>
          </div>
          <div className={`mt-0.5 text-xs font-semibold ${card.badgeColor}`}>{card.unit}</div>
          <div className="mt-2 border-t border-[var(--color-fd-border)]/60 pt-2 text-xs leading-relaxed text-[var(--color-fd-muted-foreground)]">
            {card.sub}
          </div>
        </div>
      ))}
    </div>
  );
}

export interface BenchmarkLiveVideoProps {
  locale?: 'zh' | 'en';
  src?: string;
  poster?: string;
  hardwareLabel?: string;
}

export function BenchmarkLiveVideo({
  locale = 'zh',
  src = '/benchmarks/media/live-cluster-benchmark.mp4',
  poster = '/benchmarks/media/live-poster.webp',
  hardwareLabel,
}: BenchmarkLiveVideoProps) {
  const zh = locale === 'zh';
  const videoRef = useRef<HTMLVideoElement | null>(null);
  const [activeChapter, setActiveChapter] = useState(0);

  const chapters = [
    {
      time: 0,
      stamp: '00:00',
      title: zh ? '百万真实长连接并发' : '1,000,000 Live Connections',
      desc: zh ? 'Web Manager 节点在线监控 + 终端实时连接/内存探针' : 'Web Manager live nodes + real-time socket & RSS probe',
    },
    {
      time: 6,
      stamp: '00:06',
      title: zh ? 'kill -9 节点暴毙秒级自愈' : 'kill -9 Leader Failover & Auto-Rejoin',
      desc: zh ? '强杀 Node 2 → 4.6s 自动选主 (0 丢消息) → 重启归队' : 'SIGKILL Node 2 → 4.6s election (0 loss) → automatic rejoin',
    },
  ];

  const jumpTo = (idx: number, sec: number) => {
    setActiveChapter(idx);
    const el = videoRef.current;
    if (!el) return;
    el.currentTime = sec;
    void el.play().catch(() => {});
  };

  return (
    <div className="not-prose my-6 overflow-hidden rounded-xl border border-[var(--color-fd-border)] bg-[var(--color-fd-card)] shadow-sm">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--color-fd-border)] bg-[var(--color-fd-accent)]/50 px-4 py-2.5">
        <div className="flex items-center gap-2 text-xs font-semibold text-[var(--color-fd-foreground)]">
          <span className="inline-block h-2.5 w-2.5 rounded-full bg-emerald-500 shadow-[0_0_8px_#10b981]" />
          <span>
            {zh
              ? '阿里云真实集群分屏实录（左：内置 Web Manager 运维台 · 右：SSH 压测终端）'
              : 'Live Alibaba Cloud Split-Screen Capture (Left: Web Manager · Right: SSH Benchmark Terminal)'}
          </span>
        </div>
        {hardwareLabel ? (
          <span className="rounded-md border border-[var(--color-fd-border)] bg-[var(--color-fd-card)] px-2 py-0.5 font-mono text-[11px] text-[var(--color-fd-muted-foreground)]">
            {hardwareLabel}
          </span>
        ) : null}
      </div>

      <div className="bg-black">
        <video
          ref={videoRef}
          className="block aspect-video w-full"
          controls
          playsInline
          preload="metadata"
          poster={poster}
          onTimeUpdate={(e) => {
            const t = e.currentTarget.currentTime;
            if (t >= 5.8) setActiveChapter(1);
            else setActiveChapter(0);
          }}
        >
          <source src={src} type="video/mp4" />
        </video>
      </div>

      <div className="grid grid-cols-1 divide-y divide-[var(--color-fd-border)] sm:grid-cols-2 sm:divide-x sm:divide-y-0">
        {chapters.map((ch, idx) => {
          const active = activeChapter === idx;
          return (
            <button
              key={ch.stamp}
              type="button"
              onClick={() => jumpTo(idx, ch.time)}
              className={`flex flex-col items-start px-4 py-3 text-left transition-colors hover:bg-[var(--color-fd-accent)]/60 ${
                active ? 'bg-[var(--color-fd-accent)]/80' : ''
              }`}
            >
              <div className="flex items-center gap-2">
                <span
                  className={`rounded px-1.5 py-0.5 font-mono text-[11px] font-bold ${
                    active
                      ? 'bg-[var(--color-fd-primary)] text-[var(--color-fd-primary-foreground)]'
                      : 'bg-[var(--color-fd-accent)] text-[var(--color-fd-muted-foreground)]'
                  }`}
                >
                  ▶ {ch.stamp}
                </span>
                <span className="text-xs font-bold text-[var(--color-fd-foreground)]">{ch.title}</span>
              </div>
              <span className="mt-1 text-[11px] text-[var(--color-fd-muted-foreground)]">{ch.desc}</span>
            </button>
          );
        })}
      </div>
    </div>
  );
}

export interface ThroughputStepPoint {
  offered: string;
  done: string;
  recvP99: string;
  ackP99: string;
  cpu?: string;
}

export interface ThroughputLatencyChartProps {
  locale?: 'zh' | 'en';
  steps: ThroughputStepPoint[];
  singleReplicaQps?: string;
  noPersistQps?: string;
}

export function ThroughputLatencyChart({
  locale = 'zh',
  steps,
  singleReplicaQps,
  noPersistQps,
}: ThroughputLatencyChartProps) {
  const zh = locale === 'zh';
  const parsed = steps.map((s) => ({
    label: s.offered,
    doneStr: s.done,
    done: parseNum(s.done),
    recvP99: parseNum(s.recvP99),
    ackP99: parseNum(s.ackP99),
    recvStr: s.recvP99,
    ackStr: s.ackP99,
  }));

  const maxQps = Math.max(1000, ...parsed.map((p) => p.done)) * 1.16;
  const maxLat = Math.max(25, ...parsed.map((p) => Math.max(p.recvP99, p.ackP99))) * 1.18;

  const W = 760;
  const H = 290;
  const padL = 62;
  const padR = 62;
  const padT = 34;
  const padB = 50;
  const plotW = W - padL - padR;
  const plotH = H - padT - padB;
  const count = Math.max(1, parsed.length);
  const slotW = plotW / count;

  const xAt = (i: number) => padL + slotW * i + slotW / 2;
  const yQps = (v: number) => padT + plotH - Math.min(1, v / maxQps) * plotH;
  const yLat = (v: number) => padT + plotH - Math.min(1, v / maxLat) * plotH;

  const recvPoints = parsed.map((p, i) => `${xAt(i).toFixed(1)},${yLat(p.recvP99).toFixed(1)}`).join(' ');
  const ackPoints = parsed.map((p, i) => `${xAt(i).toFixed(1)},${yLat(p.ackP99).toFixed(1)}`).join(' ');

  return (
    <div className="not-prose my-6 rounded-xl border border-[var(--color-fd-border)] bg-[var(--color-fd-card)] p-4 shadow-xs">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div>
          <div className="text-sm font-bold text-[var(--color-fd-foreground)]">
            {zh
              ? '3 副本强一致落盘：吞吐量 vs P99 延迟阶梯曲线'
              : '3-Replica Durable Raft (fsync): Throughput vs. P99 Latency Curve'}
          </div>
          <div className="text-xs text-[var(--color-fd-muted-foreground)]">
            {zh
              ? '1 KiB 不可压缩高熵载荷 · Token 鉴权开启 · 全量接收端字节摘要校验'
              : '1 KiB high-entropy payload · Token auth enabled · Full receiver digest verification'}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-3 text-xs">
          <span className="flex items-center gap-1.5 text-[var(--color-fd-muted-foreground)]">
            <span className="inline-block h-2.5 w-2.5 rounded-xs bg-sky-500/80" />
            {zh ? '实测完成吞吐 (msg/s)' : 'Completed QPS'}
          </span>
          <span className="flex items-center gap-1.5 text-[var(--color-fd-muted-foreground)]">
            <span className="inline-block h-2.5 w-2.5 rounded-full bg-emerald-500" />
            {zh ? '投递 RECV P99 (ms)' : 'Delivery RECV P99'}
          </span>
          <span className="flex items-center gap-1.5 text-[var(--color-fd-muted-foreground)]">
            <span className="inline-block h-2.5 w-2.5 rounded-full bg-amber-500" />
            {zh ? '多数派落盘 SENDACK P99 (ms)' : 'Quorum SENDACK P99'}
          </span>
        </div>
      </div>

      <svg viewBox={`0 0 ${W} ${H}`} className="h-auto w-full overflow-visible" role="img">
        {[0, 0.25, 0.5, 0.75, 1].map((t) => {
          const y = padT + plotH * (1 - t);
          const qVal = Math.round((maxQps * t) / 100) * 100;
          const lVal = Math.round(maxLat * t);
          return (
            <g key={t}>
              <line
                x1={padL}
                y1={y}
                x2={W - padR}
                y2={y}
                stroke="currentColor"
                className="text-[var(--color-fd-border)]"
                strokeDasharray={t === 0 ? undefined : '4 4'}
              />
              <text
                x={padL - 8}
                y={y + 4}
                textAnchor="end"
                className="fill-[var(--color-fd-muted-foreground)] font-mono text-[10px]"
              >
                {qVal.toLocaleString()}
              </text>
              <text
                x={W - padR + 8}
                y={y + 4}
                textAnchor="start"
                className="fill-[var(--color-fd-muted-foreground)] font-mono text-[10px]"
              >
                {lVal}ms
              </text>
            </g>
          );
        })}

        {parsed.map((p, i) => {
          const cx = xAt(i);
          const bw = Math.min(58, slotW * 0.48);
          const by = yQps(p.done);
          const bh = Math.max(2, padT + plotH - by);
          return (
            <g key={p.label + i}>
              <rect
                x={cx - bw / 2}
                y={by}
                width={bw}
                height={bh}
                rx={5}
                className="fill-sky-500/25 stroke-sky-500/70"
                strokeWidth={1.2}
              />
              <text
                x={cx}
                y={padT + plotH + 18}
                textAnchor="middle"
                className="fill-[var(--color-fd-foreground)] font-mono text-[11px] font-semibold"
              >
                {p.label}/s
              </text>
              <text
                x={cx}
                y={padT + plotH + 33}
                textAnchor="middle"
                className="fill-[var(--color-fd-muted-foreground)] font-mono text-[9.5px]"
              >
                {zh ? `投递 ${p.recvStr}ms` : `RECV ${p.recvStr}ms`}
              </text>
            </g>
          );
        })}

        <polyline
          fill="none"
          stroke="#f59e0b"
          strokeWidth={2.2}
          strokeDasharray="5 3"
          points={ackPoints}
        />
        <polyline fill="none" stroke="#10b981" strokeWidth={2.6} points={recvPoints} />

        {parsed.map((p, i) => {
          const cx = xAt(i);
          const by = yQps(p.done);
          const yAck = yLat(p.ackP99);
          const yRecv = yLat(p.recvP99);
          let labelY = by - 8;
          if (Math.abs(labelY - yAck) < 16 || Math.abs(labelY - yRecv) < 16 || (yAck < by && by - yAck < 22)) {
            labelY = Math.min(by, yAck, yRecv) - 12;
          }
          labelY = Math.max(14, labelY);
          return (
            <g key={`dots-${i}`}>
              <circle cx={cx} cy={yAck} r={4} fill="#f59e0b" />
              <circle cx={cx} cy={yRecv} r={4.5} fill="#10b981" />
              <text
                x={cx}
                y={labelY}
                textAnchor="middle"
                paintOrder="stroke"
                stroke="var(--color-fd-card)"
                strokeWidth={4}
                strokeLinejoin="round"
                className="fill-[var(--color-fd-foreground)] font-mono text-[10.5px] font-bold"
              >
                {p.doneStr}
              </text>
            </g>
          );
        })}
      </svg>

      {(singleReplicaQps || noPersistQps) && (
        <div className="mt-3 grid grid-cols-1 gap-2 border-t border-[var(--color-fd-border)] pt-3 text-xs sm:grid-cols-2">
          {singleReplicaQps ? (
            <div className="flex items-center justify-between rounded-lg bg-[var(--color-fd-accent)]/60 px-3 py-2">
              <span className="text-[var(--color-fd-muted-foreground)]">
                {zh ? '单节点单副本持久化对照 (slot_replica_n=1)' : 'Single-Replica Durable (slot_replica_n=1)'}
              </span>
              <span className="font-mono font-bold text-[var(--color-fd-foreground)]">{singleReplicaQps} msg/s</span>
            </div>
          ) : null}
          {noPersistQps ? (
            <div className="flex items-center justify-between rounded-lg bg-emerald-500/10 px-3 py-2">
              <span className="text-[var(--color-fd-muted-foreground)]">
                {zh ? '纯内存实时信令 / 弹幕 (no_persist=1)' : 'In-Memory Signaling / Live Room (no_persist=1)'}
              </span>
              <span className="font-mono font-bold text-emerald-600 dark:text-emerald-400">{noPersistQps} msg/s</span>
            </div>
          ) : null}
        </div>
      )}
    </div>
  );
}

export interface ConnectionStepPoint {
  label: string;
  perNode: string;
  rssMib: string;
  cpuPct: string;
}

export interface ConnectionDensityChartProps {
  locale?: 'zh' | 'en';
  hostRamGib: string;
  steps: ConnectionStepPoint[];
  wsTotal?: string;
  wsRssMib?: string;
  wsCpuPct?: string;
}

export function ConnectionDensityChart({
  locale = 'zh',
  hostRamGib,
  steps,
  wsTotal,
  wsRssMib,
  wsCpuPct,
}: ConnectionDensityChartProps) {
  const zh = locale === 'zh';
  const ramCapMib = Math.max(4096, parseNum(hostRamGib) * 1024);
  const parsed = steps.map((s) => ({
    ...s,
    rss: parseNum(s.rssMib),
    cpu: parseNum(s.cpuPct),
  }));
  const maxRss = Math.max(2048, ...parsed.map((p) => p.rss)) * 1.25;

  return (
    <div className="not-prose my-6 rounded-xl border border-[var(--color-fd-border)] bg-[var(--color-fd-card)] p-4 shadow-xs">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div>
          <div className="text-sm font-bold text-[var(--color-fd-foreground)]">
            {zh
              ? '百万并发长连接：单节点内存占用与心跳 CPU 实测'
              : 'Connection Density Ladder: Per-Node RAM & Heartbeat CPU'}
          </div>
          <div className="text-xs text-[var(--color-fd-muted-foreground)]">
            {zh
              ? `单节点物理内存上限 ${hostRamGib} GiB · 30s 真实心跳保活 · Token 鉴权全开`
              : `${hostRamGib} GiB RAM per node · 30s active PING/PONG keepalive · Token auth enabled`}
          </div>
        </div>
      </div>

      <div className="space-y-3">
        {parsed.map((p, idx) => {
          const barPct = Math.min(100, Math.max(3, (p.rss / maxRss) * 100));
          const hostPct = ((p.rss / ramCapMib) * 100).toFixed(1);
          const gib = (p.rss / 1024).toFixed(2);
          return (
            <div key={idx} className="rounded-lg border border-[var(--color-fd-border)]/70 bg-[var(--color-fd-accent)]/35 p-3">
              <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                <div className="flex items-center gap-2">
                  <span className="font-mono text-sm font-extrabold text-[var(--color-fd-foreground)]">
                    {p.label}
                  </span>
                  <span className="text-[var(--color-fd-muted-foreground)]">
                    ({zh ? `单机 ${p.perNode}` : `${p.perNode} / node`})
                  </span>
                </div>
                <div className="flex items-center gap-3 font-mono text-xs">
                  <span className="font-semibold text-sky-600 dark:text-sky-400">
                    {gib} GiB RAM ({zh ? `仅占整机 ${hostPct}%` : `${hostPct}% of ${hostRamGib} GiB`})
                  </span>
                  <span className="rounded bg-emerald-500/15 px-2 py-0.5 font-bold text-emerald-600 dark:text-emerald-400">
                    CPU {p.cpuPct}%
                  </span>
                </div>
              </div>
              <div className="mt-2 h-2.5 w-full overflow-hidden rounded-full bg-[var(--color-fd-border)]/60">
                <div
                  className="h-full rounded-full bg-gradient-to-r from-sky-500 to-emerald-500"
                  style={{ width: `${barPct}%` }}
                />
              </div>
            </div>
          );
        })}
      </div>

      {wsTotal ? (
        <div className="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-sky-500/25 bg-sky-500/10 px-3.5 py-2 text-xs">
          <span className="font-semibold text-[var(--color-fd-foreground)]">
            {zh
              ? `🌐 WebSocket (WSMUX) 浏览器/小程序长连接实测：集群 ${wsTotal} 在线`
              : `🌐 WebSocket (WSMUX) Browser/Mini-App Ladder: ${wsTotal} Live Cluster Connections`}
          </span>
          <span className="font-mono text-[var(--color-fd-muted-foreground)]">
            RSS {(parseNum(wsRssMib) / 1024).toFixed(2)} GiB / node · CPU {wsCpuPct}%
          </span>
        </div>
      ) : null}
    </div>
  );
}

export function ArchitectureTcoComparison({ locale = 'zh' }: { locale?: 'zh' | 'en' }) {
  const zh = locale === 'zh';
  return (
    <div className="not-prose my-6 grid grid-cols-1 gap-4 md:grid-cols-2">
      <div className="rounded-xl border border-[var(--color-fd-border)] bg-[var(--color-fd-card)] p-5">
        <div className="flex items-center justify-between gap-2">
          <span className="text-xs font-bold tracking-wide text-[var(--color-fd-muted-foreground)] uppercase">
            {zh ? '传统微服务 IM 架构（50 万日活）' : 'Traditional Distributed IM Stack (500k DAU)'}
          </span>
          <span className="shrink-0 whitespace-nowrap rounded bg-rose-500/15 px-2 py-0.5 font-mono text-xs font-bold text-rose-600 dark:text-rose-400">
            {zh ? '10~11 台云服务器' : '10–11 Cloud VMs'}
          </span>
        </div>
        <div className="mt-3 flex flex-wrap gap-1.5 text-xs">
          {['2× Gateway', '2× IM Logic', '2× MySQL HA', '2× Redis Sentinel', '3× Kafka / Etcd'].map((item) => (
            <span
              key={item}
              className="rounded-md border border-[var(--color-fd-border)] bg-[var(--color-fd-accent)] px-2.5 py-1 font-mono text-[11px] text-[var(--color-fd-muted-foreground)]"
            >
              {item}
            </span>
          ))}
        </div>
        <ul className="mt-4 space-y-1.5 text-xs text-[var(--color-fd-muted-foreground)]">
          <li>• {zh ? '需专职运维 4 套外部存储与消息队列集群' : 'Requires operating 4 external DB, cache & MQ clusters'}</li>
          <li>• {zh ? '消息发收需经网关 → 逻辑层 → Kafka → MySQL 多跳序列化' : 'Multi-hop serialization across Gateway → Logic → Kafka → MySQL'}</li>
          <li>• {zh ? '参考云账单：约 ¥11,500 / 月（$1,600 / mo）' : 'Typical cloud bill: ~$1,600 / mo (¥11,500 / mo)'}</li>
        </ul>
      </div>

      <div className="rounded-xl border-2 border-emerald-500/50 bg-gradient-to-br from-emerald-500/10 via-[var(--color-fd-card)] to-sky-500/5 p-5 shadow-xs">
        <div className="flex items-center justify-between gap-2">
          <span className="text-xs font-bold tracking-wide text-emerald-600 uppercase dark:text-emerald-400">
            {zh ? 'WuKongIM 单二进制集群（50 万日活）' : 'WuKongIM Single-Binary Cluster (500k DAU)'}
          </span>
          <span className="shrink-0 whitespace-nowrap rounded bg-emerald-500 px-2.5 py-0.5 font-mono text-xs font-bold text-white">
            {zh ? '3~4 台搞定 · 省 55%+' : '3–4 VMs · Save 55%+'}
          </span>
        </div>
        <div className="mt-3 flex flex-wrap gap-1.5 text-xs">
          {[
            zh ? '3~4× WuKongIM 对等节点' : '3–4× Symmetric WuKongIM Nodes',
            zh ? '内置 Multi-Raft 一致性' : 'Built-in Multi-Raft',
            zh ? '内置 Pebble 高性能引擎' : 'Built-in Pebble KV',
            zh ? '内置 Web Manager 运维台' : 'Built-in Web Manager',
          ].map((item) => (
            <span
              key={item}
              className="rounded-md border border-emerald-500/35 bg-emerald-500/10 px-2.5 py-1 font-mono text-[11px] font-semibold text-[var(--color-fd-foreground)]"
            >
              {item}
            </span>
          ))}
        </div>
        <ul className="mt-4 space-y-1.5 text-xs text-[var(--color-fd-foreground)]">
          <li>✓ {zh ? '零外部数据库、零 Redis、零 Kafka，单个二进制 5 分钟拉起集群' : 'Zero external DB, Redis, or Kafka — deploy 1 binary in 5 minutes'}</li>
          <li>✓ {zh ? '3 台即可满载承载（推荐 4 台留 1 台滚动维护冗余），端到端投递 P99 ~11 ms' : '3 nodes carry full load (4 recommended for rolling upgrades), ~11 ms RECV P99'}</li>
          <li>✓ {zh ? '参考云账单：约 ¥4,900 / 月（$680 / mo，直省一半以上机器与运维人力）' : 'Typical cloud bill: ~$680 / mo (¥4,900 / mo — >55% lower TCO)'}</li>
        </ul>
      </div>
    </div>
  );
}
