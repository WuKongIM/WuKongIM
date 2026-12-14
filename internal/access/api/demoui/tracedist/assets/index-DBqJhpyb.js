(function(){let e=document.createElement(`link`).relList;if(e&&e.supports&&e.supports(`modulepreload`))return;for(let e of document.querySelectorAll(`link[rel="modulepreload"]`))n(e);new MutationObserver(e=>{for(let t of e)if(t.type===`childList`)for(let e of t.addedNodes)e.tagName===`LINK`&&e.rel===`modulepreload`&&n(e)}).observe(document,{childList:!0,subtree:!0});function t(e){let t={};return e.integrity&&(t.integrity=e.integrity),e.referrerPolicy&&(t.referrerPolicy=e.referrerPolicy),t.credentials=e.crossOrigin===`use-credentials`?`include`:e.crossOrigin===`anonymous`?`omit`:`same-origin`,t}function n(e){if(e.ep)return;e.ep=!0;let n=t(e);fetch(e.href,n)}})();function e(e=!1){let t=e=>{if(e)try{let t=new URL(e,location.origin);return![`http:`,`https:`].includes(t.protocol)||t.username||t.password||t.search||t.hash||![`/demos`,`/demos/`].includes(t.pathname)?void 0:(t.pathname=`/demos/`,t)}catch{return}},n=t(new URLSearchParams(location.search).get(`home`));return n&&(n.origin===location.origin||[`127.0.0.1`,`localhost`,`[::1]`].includes(n.hostname))?n.href:t(document.querySelector(`meta[name="wk-demo-home"]`)?.content)?.href||new URL(`/demos/`,e?`http://127.0.0.1:5001`:location.origin).href}var t=class{opts;ws=null;seq=0;pending=new Map;pingTimer=null;closed=!1;constructor(e){this.opts=e}async connect(){this.closed=!1,this.opts.onStatus(`connecting`),await new Promise((e,t)=>{let n=new WebSocket(this.opts.wsUrl);this.ws=n;let r=window.setTimeout(()=>{n.close(),t(Error(`WebSocket 连接超时`))},6e3);n.onopen=()=>{window.clearTimeout(r),e()},n.onerror=()=>{window.clearTimeout(r),t(Error(`WebSocket 连接失败`))},n.onmessage=e=>this.handleMessage(String(e.data)),n.onclose=()=>{this.opts.onStatus(`disconnected`),this.failPending(Error(`WebSocket 已断开`)),this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null)}});let e=await this.call(`connect`,{uid:this.opts.uid,token:this.opts.token,deviceId:this.opts.deviceId,deviceFlag:this.opts.deviceFlag,clientTimestamp:Date.now()});if(e.error){let t=e.error;throw Error(`鉴权失败 (${t.code}): ${t.message||`unknown`}`)}this.opts.onStatus(`connected`),this.pingTimer=window.setInterval(()=>{!this.closed&&this.ws?.readyState===WebSocket.OPEN&&this.call(`ping`,{}).catch(()=>{})},25e3)}close(){if(this.closed=!0,this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null),this.failPending(Error(`连接关闭`)),this.ws){try{this.ws.close()}catch{}this.ws=null}}call(e,t){if(!this.ws||this.ws.readyState!==WebSocket.OPEN)return Promise.reject(Error(`WebSocket 未连接`));let n=`tr-${++this.seq}`;return new Promise((r,i)=>{let a=window.setTimeout(()=>{this.pending.delete(n),i(Error(`${e} 请求超时`))},1e4);this.pending.set(n,{resolve:e=>{window.clearTimeout(a),r(e)},reject:e=>{window.clearTimeout(a),i(e)}}),this.ws.send(JSON.stringify({jsonrpc:`2.0`,id:n,method:e,params:t}))})}failPending(e){for(let[t,n]of this.pending.entries())this.pending.delete(t),n.reject(e)}handleMessage(e){let t;try{t=JSON.parse(e)}catch{return}if(t.id!==void 0&&t.id!==null&&!t.method){let e=this.pending.get(String(t.id));e&&(this.pending.delete(String(t.id)),e.resolve(t))}else if(t.method===`recv`&&t.params){let e=t.params;this.ws?.readyState===WebSocket.OPEN&&this.ws.send(JSON.stringify({jsonrpc:`2.0`,method:`recvack`,params:{messageId:String(e.messageId||``),messageSeq:Number(e.messageSeq||0)}})),this.opts.onRecv(e)}}},n={"replica.leader.queue_wait":`副本 Leader 队列等待`,"replica.leader.local_durable":`Pebble WAL 本地落盘持久化`,"replica.leader.quorum_wait":`Raft 法定人数复制确认`,"channel.append.local":`频道顺序日志提交定序`,"message.send_durable":`持久发送全链路总耗时`,"rpc.client":`跨节点 RPC 客户端调用`,"rpc.server":`跨节点 RPC 服务端处理`},r={session:null,busy:!1,draftText:`订单 #2026-XRAY 支付成功通知`,draftMode:`normal`,guideTip:`点击上方 ①–④ 一键发起带 X-WK-Trace-ID 的真实消息，直接透视 WuKongIM 内核微秒级阶段耗时与 Raft Slot 提交进度！`,bobWs:null,bobStatus:`disconnected`,bobReceivedCount:0,traces:[],selectedIndex:0,changedSlotMap:new Map,lookupNotice:``,cluster:null,top:null,routeBatch:[]};function i(e){return e.replace(/&/g,`&amp;`).replace(/</g,`&lt;`).replace(/>/g,`&gt;`)}function a(e){let t=Number(e||0);return t<=0?`< 0.01 ms`:t<1e3?`${t} ns`:t<1e6?`${(t/1e3).toFixed(1)} µs`:`${(t/1e6).toFixed(2)} ms`}function o(e){return e?`${(e/1048576).toFixed(0)} MB`:`—`}async function s(e,t,n=!0){let i={"Content-Type":`application/json`};n&&r.session&&(i[`X-WK-Demo-Token`]=r.session.sessionToken);let a=await fetch(e,{method:`POST`,headers:i,body:JSON.stringify(t)}),o=await a.json().catch(()=>({}));if(!a.ok)throw Error(String(o.error||`HTTP ${a.status}`));return o}function c(e){r.changedSlotMap.clear();for(let t of e||[])r.changedSlotMap.set(Number(t.slotId),Number(t.delta))}async function l(){r.session&&(r.bobWs?.close(),r.bobWs=new t({wsUrl:r.session.wsUrl,...r.session.bob,onStatus:e=>{r.bobStatus=e,g()},onRecv:()=>{r.bobReceivedCount+=1,g()}}),await r.bobWs.connect())}async function u(e,t){if(!r.busy&&r.session){r.busy=!0,r.lookupNotice=``,g();try{let n=(t??r.draftText).trim()||`Hello WuKongIM X-Ray`,i=await s(`/tracedemo/api/trace/send`,{sessionId:r.session.sessionId,content:n,mode:e});if(r.traces.unshift(i),r.traces.length>12&&(r.traces.length=12),r.selectedIndex=0,r.cluster=i.cluster,r.top=i.top,c(i.changedSlots),i.accepted){let e=i.trace?.events?.length||0,t=i.changedSlots?.length?` · 命中 Slot #${i.changedSlots.map(e=>e.slotId).join(`,`)}`:``;r.guideTip=`已追踪 TraceID=${i.traceId.slice(0,12)}…：采集到 ${e} 个真实内核阶段（seq #${i.messageSeq}，端到端 ${i.rttMs} ms${t}）！`}else r.guideTip=`黑名单前置拦截已验证：返回 ${i.reasonName} (reason=${i.reason})，Trace 诊断事件数为 0——证明消息在进入 Raft/Pebble 存储前即被快速拒收！`}catch(e){r.guideTip=`发送失败：${e instanceof Error?e.message:String(e)}`}finally{r.busy=!1,g()}}}async function d(){if(!r.busy&&r.session){r.busy=!0,r.lookupNotice=``,g();try{let e=await s(`/tracedemo/api/trace/burst`,{sessionId:r.session.sessionId,count:5,prefix:`并发 Group-Commit 追踪消息`});for(let t of[...e.items].reverse())r.traces.unshift({...t,changedSlots:e.changedSlots});r.traces.length>12&&(r.traces.length=12),r.selectedIndex=0,r.cluster=e.cluster,r.top=e.top,c(e.changedSlots),r.guideTip=`并发连发 ${e.count} 条总耗时 ${e.totalMs} ms（单批最大合批 record_count=${e.maxRecordCount}）！点击下方 Trace 切换标签可逐条比对微秒级火焰条。`}catch(e){r.guideTip=`并发发送失败：${e instanceof Error?e.message:String(e)}`}finally{r.busy=!1,g()}}}async function f(){if(r.busy||!r.session)return;let e=r.traces[r.selectedIndex];e&&e.accepted||await u(`normal`,`用于 ClientMsgNo 精确反查的测试消息`);let t=r.traces[r.selectedIndex];if(t&&r.session){r.busy=!0,g();try{let e=await s(`/tracedemo/api/trace/lookup`,{sessionId:r.session.sessionId,clientMsgNo:t.clientMsgNo}),n=e.result?.events?.length||0;r.lookupNotice=`✓ GET /debug/diagnostics/message?${e.selector} -> status=${e.result?.status||`ok`} · 命中 ${n} 个内核阶段（无需 TraceID 即可精准反查！）`,r.guideTip=`按 client_msg_no 反查成功：定位到 channel_key=${e.result?.channel_key||`—`} · seq #${e.result?.message_seq||t.messageSeq} 的全部 ${n} 个内核阶段。`}catch(e){r.lookupNotice=`反查失败：${e instanceof Error?e.message:String(e)}`}finally{r.busy=!1,g()}}}async function p(){if(r.session)try{let e=await s(`/tracedemo/api/telemetry`,{sessionId:r.session.sessionId});r.routeBatch=e.routeBatch||[],r.cluster=e.cluster,r.top=e.top,g()}catch{}}async function m(){r.busy=!0,r.bobWs?.close(),r.traces=[],r.selectedIndex=0,r.bobReceivedCount=0,r.lookupNotice=``,r.changedSlotMap.clear(),r.guideTip=`正在创建 X 光诊断演示频道、拉取 256 哈希槽拓扑并发送首条预热追踪消息…`,g();try{let e=await s(`/tracedemo/api/session`,{},!1);r.session=e,r.routeBatch=e.routeBatch||[],r.cluster=e.cluster,r.top=e.top,await l(),r.busy=!1,await u(`normal`,`首条消息全链路 X 光采样（Hello WuKongIM v3）`)}catch(e){r.guideTip=`初始化失败：${e instanceof Error?e.message:String(e)}`,r.busy=!1,g()}}function h(e){if(!e)return`<div style="font-size:13px;color:var(--muted)">点击上方按钮发送消息后，此处将呈现真实内核微秒级时间轴。</div>`;let t=e.trace?.events||[],r=Math.max(1,...t.map(e=>Number(e.duration||0))),o=`
    <div class="trace-summary ${e.accepted?``:`blocked`}">
      <div class="trace-id-row">
        <span>X-WK-Trace-ID: <strong>${i(e.traceId)}</strong></span>
        <span>${e.accepted?`✅ 持久落盘并投递`:`🚫 ${i(e.reasonName)} (reason=${e.reason})`}</span>
      </div>
      <div class="trace-meta-grid">
        <div class="trace-meta-item">
          <div class="trace-meta-lbl">端到端 RTT</div>
          <div class="trace-meta-val ${e.accepted?`good`:`bad`}">${e.rttMs} ms</div>
        </div>
        <div class="trace-meta-item">
          <div class="trace-meta-lbl">MessageSeq</div>
          <div class="trace-meta-val">${e.messageSeq>0?`#${e.messageSeq}`:`0（未落盘）`}</div>
        </div>
        <div class="trace-meta-item">
          <div class="trace-meta-lbl">采集内核阶段</div>
          <div class="trace-meta-val">${t.length} 步</div>
        </div>
        <div class="trace-meta-item">
          <div class="trace-meta-lbl">最慢阶段</div>
          <div class="trace-meta-val">${e.trace?.summary?.slowest_stage?i(e.trace.summary.slowest_stage.split(`.`).slice(-1)[0]):`前置拦截`}</div>
        </div>
      </div>
    </div>
  `;return e.accepted?e.trace?.available===!1?`
      ${o}
      <div class="blocked-explain">
        <strong>⚠️ 未开启本地 Debug 诊断接口</strong>
        <span>${i(e.trace?.error||`请在 wukongim.toml 开启 observability.debug_api_enable = true 与 diagnostics.enable = true`)}</span>
      </div>
    `:`${o}<div class="timeline">${t.map(t=>{let o=Number(t.duration||0),s=Math.max(4,Math.min(100,Math.round(o/r*100))),c=n[t.stage]||t.stage,l=e.trace?.summary?.slowest_stage===t.stage&&o>0,u=t.result===`ok`?l?`slow`:``:`err`;return`
        <div class="stage-row">
          <div class="stage-top">
            <div>
              <span class="stage-name">${i(c)}</span>
              <span class="stage-code">${i(t.stage)}</span>
            </div>
            <span class="stage-dur">${a(o)}</span>
          </div>
          <div class="bar-track"><div class="bar-fill ${u}" style="width:${s}%"></div></div>
          <div class="stage-foot">
            <span>result=${i(t.result)}</span>
            ${t.record_count?`<span>record_count=${t.record_count}</span>`:``}
            ${t.attempt?`<span>attempt=${t.attempt}</span>`:``}
            ${t.message_seq?`<span>seq=#${t.message_seq}</span>`:``}
            ${t.channel_key?`<span>key=${i(t.channel_key)}</span>`:``}
          </div>
        </div>
      `}).join(``)}</div>`:`
      ${o}
      <div class="blocked-explain">
        <strong>🛡️ 前置权限闸门快速拦截（零存储开销证明）</strong>
        <span>1. 内核在权限校验阶段直接拒绝了该发送请求，返回 <code>reason=${e.reason} (${i(e.reasonName)})</code>，<code>message_seq=0</code>。</span>
        <span>2. 反查 <code>GET /debug/diagnostics/trace/${i(e.traceId)}</code> 返回 <code>status="${i(e.trace?.status||`not_found`)}"</code>、<code>events: []</code>，直接证明被拦截消息未进入 Raft 队列、0 字节写入 Pebble 磁盘。</span>
      </div>
    `}function g(){let t=document.getElementById(`app`);if(!t)return;let n=document.activeElement,a=n?.id===`trace-input`,s=a?n.selectionStart:null,_=r.traces[r.selectedIndex],v=r.cluster?.slots||[],y=r.top,b=y?.available?String(y.verdict?.level||`ok`).toUpperCase():y?.warmingUp?`WARMING`:`READY`,x=y?.node?.hash_slot_count||256,S=r.routeBatch[0];t.innerHTML=`
    <div class="page">
      <header class="topbar">
        <div class="topbar-left">
          <a class="demo-home-link" href="${e()}"><span>←</span>返回首页</a>
          <div class="brand-pill">
            <span class="brand-badge">W</span>
            <span>消息全链路 X 光透视台</span>
          </div>
          <span class="chip ok">节点 #${r.cluster?.node_id||1} · ${x} Hash Slots · ${i(b)}</span>
          <span class="chip ${r.bobStatus===`connected`?`ok`:`warn`}">接收端 Bob: ${r.bobStatus===`connected`?`WS 在线（收 ${r.bobReceivedCount} 条）`:`已离线`}</span>
        </div>
        <div class="topbar-right">
          <button class="btn sm" id="btn-toggle-bob">${r.bobStatus===`connected`?`断开 Bob`:`重连 Bob`}</button>
          <button class="btn" id="btn-reset">新建会话</button>
        </div>
      </header>

      <section class="guide-bar">
        <div class="guide-tip">${i(r.guideTip)}</div>
        <div class="guide-actions">
          <button class="guide-btn" data-guide="normal" ${r.busy?`disabled`:``}>① 单条消息全链路 X 光</button>
          <button class="guide-btn blue" data-guide="burst" ${r.busy?`disabled`:``}>② 并发连发 5 条（观察批处理落盘）</button>
          <button class="guide-btn danger" data-guide="denylist" ${r.busy?`disabled`:``}>③ 黑名单前置拦截（零落盘证明）</button>
          <button class="guide-btn warn" data-guide="lookup" ${r.busy?`disabled`:``}>④ 按 ClientMsgNo 精确反查（无需 TraceID）</button>
        </div>
      </section>

      <main class="main-grid">
        <section class="panel xray">
          <div class="panel-head">
            <div class="panel-title">🔬 消息内核阶段火焰时间轴</div>
            <span class="chip blue">/debug/diagnostics/trace</span>
          </div>

          <form class="compose-row" id="trace-form">
            <input id="trace-input" type="text" value="${i(r.draftText)}" placeholder="输入任意消息内容，自动注入 32 位十六进制 X-WK-Trace-ID…" />
            <select id="trace-mode">
              <option value="normal" ${r.draftMode===`normal`?`selected`:``}>正常持久投递</option>
              <option value="denylist" ${r.draftMode===`denylist`?`selected`:``}>黑名单拦截 (reason=4)</option>
            </select>
            <button class="btn primary" type="submit" ${r.busy?`disabled`:``}>发送并透视</button>
          </form>

          ${r.lookupNotice?`<div class="lookup-banner">${i(r.lookupNotice)}</div>`:``}
          ${h(_)}

          ${r.traces.length>0?`<div class="history-strip">
                  <div style="font-size:12px;font-weight:700;color:var(--muted)">本会话追踪记录（点击切换对比）</div>
                  <div class="history-pills">
                    ${r.traces.map((e,t)=>`<button class="trace-pill ${t===r.selectedIndex?`active`:``} ${e.accepted?``:`denied`}" data-select-trace="${t}">${e.accepted?`#${e.messageSeq}`:`拦截 r=4`} · ${e.rttMs}ms · ${e.traceId.slice(0,6)}</button>`).join(``)}
                  </div>
                </div>`:``}
        </section>

        <section class="panel telemetry">
          <div class="panel-head">
            <div class="panel-title">🧭 256 哈希槽 · 逻辑 Raft Slot 与引擎脉搏</div>
            <button class="btn sm" id="btn-refresh-tel">刷新快照</button>
          </div>

          <div>
            <div style="font-size:12px;font-weight:700;color:var(--muted);margin-bottom:6px">
              元数据 Raft Slots（/debug/cluster · revision=${r.cluster?.state_revision||0}；会话激活/黑名单变更时高亮 +N）
            </div>
            <div class="slots-grid">
              ${v.length===0?`<div style="grid-column:1/-1;font-size:12px;color:var(--muted)">暂无 Slot 快照</div>`:v.map(e=>{let t=r.changedSlotMap.get(e.slot_id)||0;return`
                          <div class="slot-tile ${t>0?`hit`:``}">
                            <div class="slot-id">
                              <span>Slot #${e.slot_id}</span>
                              ${t>0?`<span class="slot-delta">+${t}</span>`:`<span style="color:var(--muted);font-size:10.5px">T${e.term}</span>`}
                            </div>
                            <div class="slot-meta">commit=${e.commit_index} · L=${e.leader_id}</div>
                          </div>
                        `}).join(``)}
            </div>
          </div>

          <div>
            <div style="font-size:12px;font-weight:700;color:var(--muted);margin-bottom:6px">引擎实时指标（/top/v1/snapshot）</div>
            <div class="kpi-grid">
              <div class="kpi-box">
                <div class="kpi-lbl">写入 P99</div>
                <div class="kpi-val accent">${y?.traffic?.append_p99_ms?`${y.traffic.append_p99_ms.toFixed(2)} ms`:`—`}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">在线 WS 连接</div>
                <div class="kpi-val blue">${y?.clients?.connections??`—`}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">写入速率</div>
                <div class="kpi-val">${y?.traffic?.append_per_sec===void 0?`—`:`${y.traffic.append_per_sec.toFixed(1)}/s`}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">进程内存 RSS</div>
                <div class="kpi-val">${o(y?.resources?.memory_rss_bytes)}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">CPU 占用</div>
                <div class="kpi-val">${y?.resources?.cpu_percent===void 0?`—`:`${y.resources.cpu_percent.toFixed(1)}%`}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">Goroutines</div>
                <div class="kpi-val">${y?.resources?.goroutines??`—`}</div>
              </div>
            </div>
          </div>

          <div class="route-box">
            <div style="font-weight:700;color:var(--ink)">网关路由发现（POST /route/batch）</div>
            <div>channel_id = ${i(r.session?.channelId||`—`)} (type=2)</div>
            <div>ws_addr = ${i(S?.ws_addr||r.session?.wsUrl||`—`)}</div>
            <div>uids = ${i((S?.uids||[]).join(`, `)||`—`)}</div>
          </div>
        </section>
      </main>

      <details class="dev-drawer">
        <summary>
          <span>🛠️ 开发者视角 · 当前选中 Trace 原始 /debug/diagnostics/trace JSON（点击展开）</span>
          <span class="chip">${_?i(_.traceId.slice(0,12)+`…`):`无`}</span>
        </summary>
        <pre class="json-pre">${i(JSON.stringify(_?.trace||{},null,2))}</pre>
      </details>
    </div>
  `;let C=document.getElementById(`trace-input`);C?.addEventListener(`input`,()=>{r.draftText=C.value}),a&&C&&(C.focus(),s!==null&&C.setSelectionRange(s,s));let w=document.getElementById(`trace-mode`);w?.addEventListener(`change`,()=>{r.draftMode=w.value===`denylist`?`denylist`:`normal`}),document.getElementById(`trace-form`)?.addEventListener(`submit`,e=>{e.preventDefault(),u(r.draftMode)}),document.getElementById(`btn-reset`)?.addEventListener(`click`,()=>void m()),document.getElementById(`btn-refresh-tel`)?.addEventListener(`click`,()=>void p()),document.getElementById(`btn-toggle-bob`)?.addEventListener(`click`,()=>{r.bobStatus===`connected`?r.bobWs?.close():l()}),document.querySelector(`[data-guide="normal"]`)?.addEventListener(`click`,()=>void u(`normal`,`单条全链路 X 光诊断采样消息`)),document.querySelector(`[data-guide="burst"]`)?.addEventListener(`click`,()=>void d()),document.querySelector(`[data-guide="denylist"]`)?.addEventListener(`click`,()=>void u(`denylist`,`触发黑名单拦截的前置校验测试消息`)),document.querySelector(`[data-guide="lookup"]`)?.addEventListener(`click`,()=>void f());for(let e of document.querySelectorAll(`[data-select-trace]`))e.addEventListener(`click`,()=>{r.selectedIndex=Number(e.getAttribute(`data-select-trace`)||0),c(r.traces[r.selectedIndex]?.changedSlots),g()})}m();