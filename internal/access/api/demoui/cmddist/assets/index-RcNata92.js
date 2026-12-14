(function(){let e=document.createElement(`link`).relList;if(e&&e.supports&&e.supports(`modulepreload`))return;for(let e of document.querySelectorAll(`link[rel="modulepreload"]`))n(e);new MutationObserver(e=>{for(let t of e)if(t.type===`childList`)for(let e of t.addedNodes)e.tagName===`LINK`&&e.rel===`modulepreload`&&n(e)}).observe(document,{childList:!0,subtree:!0});function t(e){let t={};return e.integrity&&(t.integrity=e.integrity),e.referrerPolicy&&(t.referrerPolicy=e.referrerPolicy),t.credentials=e.crossOrigin===`use-credentials`?`include`:e.crossOrigin===`anonymous`?`omit`:`same-origin`,t}function n(e){if(e.ep)return;e.ep=!0;let n=t(e);fetch(e.href,n)}})();function e(e=!1){let t=e=>{if(e)try{let t=new URL(e,location.origin);return![`http:`,`https:`].includes(t.protocol)||t.username||t.password||t.search||t.hash||![`/demos`,`/demos/`].includes(t.pathname)?void 0:(t.pathname=`/demos/`,t)}catch{return}},n=t(new URLSearchParams(location.search).get(`home`));return n&&(n.origin===location.origin||[`127.0.0.1`,`localhost`,`[::1]`].includes(n.hostname))?n.href:t(document.querySelector(`meta[name="wk-demo-home"]`)?.content)?.href||new URL(`/demos/`,e?`http://127.0.0.1:5001`:location.origin).href}function t(e){if(e&&typeof e==`object`)return e;if(typeof e==`string`)try{let t=atob(e),n=Uint8Array.from(t,e=>e.charCodeAt(0)),r=new TextDecoder().decode(n),i=JSON.parse(r);return i&&typeof i==`object`?i:{content:r}}catch{return{content:e}}return{}}function n(e,t,n){if(!e)return!1;let r=e[t]??e[n];return r===!0||r===1}var r=class{opts;ws=null;seq=0;pending=new Map;pingTimer=null;closed=!1;constructor(e){this.opts=e}async connect(){this.closed=!1,this.opts.onStatus(`connecting`),await new Promise((e,t)=>{let n=new WebSocket(this.opts.wsUrl);this.ws=n;let r=window.setTimeout(()=>{n.close(),t(Error(`WebSocket 连接超时`))},6e3);n.onopen=()=>{window.clearTimeout(r),e()},n.onerror=()=>{window.clearTimeout(r),t(Error(`WebSocket 连接失败`))},n.onmessage=e=>this.handleMessage(String(e.data)),n.onclose=()=>{this.opts.onStatus(`disconnected`),this.failPending(Error(`WebSocket 已断开`)),this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null)}});let e=await this.call(`connect`,{uid:this.opts.uid,token:this.opts.token,deviceId:this.opts.deviceId,deviceFlag:this.opts.deviceFlag,clientTimestamp:Date.now()});if(e.error){let t=e.error;throw Error(`鉴权失败 (${t.code}): ${t.message||`unknown`}`)}this.opts.onStatus(`connected`),this.pingTimer=window.setInterval(()=>{!this.closed&&this.ws?.readyState===WebSocket.OPEN&&this.call(`ping`,{}).catch(()=>{})},25e3)}close(){if(this.closed=!0,this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null),this.failPending(Error(`连接关闭`)),this.ws){try{this.ws.close()}catch{}this.ws=null}}call(e,t){if(!this.ws||this.ws.readyState!==WebSocket.OPEN)return Promise.reject(Error(`WebSocket 未连接`));let n=`cmd-${++this.seq}`;return new Promise((r,i)=>{let a=window.setTimeout(()=>{this.pending.delete(n),i(Error(`${e} 请求超时`))},1e4);this.pending.set(n,{resolve:e=>{window.clearTimeout(a),r(e)},reject:e=>{window.clearTimeout(a),i(e)}}),this.ws.send(JSON.stringify({jsonrpc:`2.0`,id:n,method:e,params:t}))})}failPending(e){for(let[t,n]of this.pending.entries())this.pending.delete(t),n.reject(e)}handleMessage(e){let t;try{t=JSON.parse(e)}catch{return}if(t.id!==void 0&&t.id!==null&&!t.method){let e=this.pending.get(String(t.id));e&&(this.pending.delete(String(t.id)),e.resolve(t))}else if(t.method===`recv`&&t.params){let e=t.params;this.ws?.readyState===WebSocket.OPEN&&this.ws.send(JSON.stringify({jsonrpc:`2.0`,method:`recvack`,params:{messageId:String(e.messageId||``),messageSeq:Number(e.messageSeq||0)}})),this.opts.onRecv(e)}}},i=[`已下单`,`已支付`,`已发货`,`已签收`],a=document.getElementById(`app`),o=document.querySelector(`meta[name="wk-cmd-backend"]`)?.content===`same-origin`?``:(new URLSearchParams(location.search).get(`backend`)||``).replace(/\/+$/,``),s=e(!1),c=null,l=null,u=`disconnected`,d=!1,f=0,p=!1,m=``,h=``,g=new Set,_=[],v=[],y=[],b={sysUid:``,cmdChannelId:``,ackedSeq:0,pendingCommands:[],pendingCount:0,pendingMaxSeq:0,conversations:[],cmdPollutedCount:0,chatUnreadCount:0,chatHistory:[]},x={order:!1,theme:!1,offline:!1,chat:!1};function S(e){return String(e??``).replace(/&/g,`&amp;`).replace(/</g,`&lt;`).replace(/>/g,`&gt;`).replace(/"/g,`&quot;`)}function C(){return new Date().toLocaleTimeString(`zh-CN`,{hour12:!1})}a.innerHTML=`
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" href="${S(s)}"><span aria-hidden="true">←</span>返回首页</a>
        <div class="brand-pill"><span class="brand-badge">W</span>业务指令与静默同步</div>
        <span class="chip" id="top-status">连接中…</span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart">重新开始</button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text">正在注册 System UID、绑定 CMD 指令通道并接入用户 App…</p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-order">① 推订单状态（看卡片跳变且不污染聊天）</button>
        <button type="button" class="quick-btn" id="q-theme">② 远程换肤 &amp; 发横幅（配置热更新）</button>
        <button type="button" class="quick-btn" id="q-offline">③ 断网囤 3 条指令再上线追平</button>
        <button type="button" class="quick-btn" id="q-chat">④ 对比发一条普通聊天消息（红点 +1）</button>
      </div>
    </section>

    <section class="pipeline-grid">
      <!-- Column 1: Business Backend -->
      <article class="stage-card">
        <div class="card-head">
          <span class="card-title">🏢 业务后台（发指令）</span>
          <span class="chip blue">System UID</span>
        </div>
        <div class="card-sub">对比发送 3 种消息：可靠静默指令、仅在线瞬时脉冲、普通持久聊天</div>

        <div class="action-stack">
          <div class="action-card">
            <div class="action-card-title">
              <span>⚡ 可靠业务指令（sync_once = 1）</span>
              <span class="chip blue">离线不丢 · 不进聊天</span>
            </div>
            <div class="action-btn-row">
              <button type="button" class="btn btn-sm btn-primary" id="btn-cmd-order">推进订单状态</button>
              <button type="button" class="btn btn-sm btn-blue" id="btn-cmd-theme">远程切换夜间皮肤</button>
            </div>
            <form class="compose" id="form-banner">
              <input class="text-input" id="input-banner" value="🎉 限时满 200 减 50 优惠券已到账！" placeholder="输入要推送给 App 的横幅指令…">
              <button class="btn btn-sm" id="btn-cmd-banner" type="submit">推横幅</button>
            </form>
          </div>

          <div class="action-card">
            <div class="action-card-title">
              <span>💨 仅在线瞬时脉冲（no_persist = 1）</span>
              <span class="chip warn">离线不回放</span>
            </div>
            <div class="action-btn-row">
              <button type="button" class="btn btn-sm btn-warn" id="btn-transient-pulse">发瞬时热度脉冲（不入库）</button>
            </div>
          </div>

          <div class="action-card">
            <div class="action-card-title">
              <span>💬 普通聊天消息（对照参考）</span>
              <span class="chip ok">进会话列表 · 红点 +1</span>
            </div>
            <form class="compose" id="form-chat">
              <input class="text-input" id="input-chat" value="好友小王：中午一起吃饭吗？" placeholder="以好友身份发一条普通聊天消息…">
              <button class="btn btn-sm" id="btn-send-chat" type="submit">发聊天</button>
            </form>
          </div>
        </div>
      </article>

      <div class="flow-arrow" aria-hidden="true">➜</div>

      <!-- Column 2: WuKongIM CMD Channel -->
      <article class="stage-card channel">
        <div class="card-head">
          <span class="card-title">⚙️ CMD 指令通道</span>
          <span class="chip ok" id="isolation-chip">会话列表污染: 0 ✓</span>
        </div>
        <div class="gauge-grid">
          <div class="gauge">
            <div class="gauge-val blue" id="g-pending">0</div>
            <div class="gauge-lbl">待消费指令</div>
          </div>
          <div class="gauge">
            <div class="gauge-val ok" id="g-acked">0</div>
            <div class="gauge-lbl">已 ACK 游标</div>
          </div>
          <div class="gauge">
            <div class="gauge-val warn" id="g-unread">0</div>
            <div class="gauge-lbl">聊天未读红点</div>
          </div>
        </div>
        <div class="card-sub">下方实时展示后端发出的指令/脉冲/聊天流向与队列状态：</div>
        <div class="queue-feed" id="queue-feed">
          <div class="empty-hint">点左侧按钮或上方快捷体验，观察三种消息通道的区别</div>
        </div>
      </article>

      <div class="flow-arrow" aria-hidden="true">➜</div>

      <!-- Column 3: User App UI -->
      <article class="stage-card app-online" id="card-app">
        <div class="card-head">
          <span class="card-title">📱 用户 App 界面</span>
          <div style="display:flex;align-items:center;gap:6px">
            <span class="chip ok" id="app-status">在线 ●</span>
            <button type="button" class="btn btn-xs btn-warn" id="btn-app-offline">模拟断网</button>
            <button type="button" class="btn btn-xs btn-primary hidden" id="btn-app-online">恢复上线同步</button>
          </div>
        </div>

        <div class="app-preview" id="app-preview">
          <div style="display:flex;align-items:center;justify-content:space-between;gap:6px">
            <strong style="font-size:13px">🛍️ 我的订单 #WK-2026</strong>
            <span class="chip" id="theme-chip">明亮皮肤</span>
          </div>
          <div class="promo-banner hidden" id="promo-banner"></div>
          <div class="pulse-toast hidden" id="pulse-toast"></div>
          <div class="order-card">
            <div style="font-size:12px" class="stepper-label">订单状态由 SyncOnce 指令静默驱动：</div>
            <div class="stepper" id="order-stepper"></div>
          </div>
        </div>

        <div class="chat-inbox">
          <div style="display:flex;align-items:center;justify-content:space-between;gap:6px">
            <strong style="font-size:12.5px">💬 普通聊天收件箱（不含 CMD 指令）</strong>
            <div style="display:flex;align-items:center;gap:6px">
              <span class="chip" id="chat-unread-chip">未读 0</span>
              <button type="button" class="btn btn-xs" id="btn-clear-unread" disabled>已读</button>
            </div>
          </div>
          <div class="chat-list" id="chat-list">
            <div class="empty-hint" style="padding:8px">聊天列表干净无污染（发再多业务指令也不会出现在这里）</div>
          </div>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span>🛠️ 开发者视角 · /message/cmd/bind、/message/sync、/message/syncack 与 /conversation/list 核验实录（点击展开）</span>
        <span class="chip" id="dev-log-count">0 条记录</span>
      </summary>
      <div class="drawer-body">
        <div class="dev-row">
          <span class="chip mono" id="dev-sysuid">System UID: -</span>
          <span class="chip mono" id="dev-cmd-ch">CMD Channel: -</span>
          <span class="chip mono" id="dev-convs">/conversation/list: []</span>
        </div>
        <div class="log-list" id="log-list">
          <div class="empty-hint">暂无协议记录</div>
        </div>
      </div>
    </details>
  </div>
`;var w=e=>document.getElementById(e);function T(e,t){let n=w(`narrator-text`);n.className=`narrator-text ${e}`,n.textContent=t}function E(e){let t=w(`error-bar`);t.classList.toggle(`hidden`,!e),t.textContent=e}function D(e,t){y.unshift({time:C(),tone:e,text:t}),y.length>60&&(y.length=60),k()}function O(e,t,n){v.unshift({kind:e,time:C(),badge:t,text:n}),v.length>30&&(v.length=30)}function k(){w(`dev-log-count`).textContent=`${y.length} 条记录`;let e=w(`log-list`);e.innerHTML=y.length===0?`<div class="empty-hint">暂无协议记录</div>`:y.map(e=>`<div class="log-row ${e.tone}"><span class="mono" style="color:var(--muted);margin-right:6px">${S(e.time)}</span>${S(e.text)}</div>`).join(``)}async function A(e,t={}){let n={};t.body!==void 0&&(n[`Content-Type`]=`application/json`),t.auth&&c&&(n.Authorization=`Bearer ${c.sessionToken}`);let r=await fetch(`${o}${e}`,{method:t.method||`GET`,headers:n,body:t.body===void 0?void 0:JSON.stringify(t.body)}),i=await r.json().catch(()=>({}));if(!r.ok)throw Error(i.error||`HTTP ${r.status}`);return i}function j(e,t,n){if(e&&g.has(e))return!1;e&&g.add(e);let r=String(t.cmdType||``);if(r===`order_progress`){let e=t.step===void 0?Math.min(f+1,i.length-1):Number(t.step);f=Math.max(0,Math.min(i.length-1,e))}else r===`toggle_theme`?p=t.theme===`dark`||t.theme!==`light`&&!p:r===`flash_banner`&&(m=String(t.detail||t.title||``));return D(n===`sync`?`blue`:`ok`,`[App 执行指令 · ${n===`sync`?`离线追平`:`在线实时`}] ${r}: ${String(t.title||t.detail||``)}`),!0}function M(e,t,n,r){_.some(n=>n.id===e||t>0&&n.messageSeq===t)||(_.push({id:e,messageSeq:t,content:n,source:r}),_.sort((e,t)=>e.messageSeq-t.messageSeq),_.length>30&&_.shift())}function N(){let e=u===`connected`;w(`top-status`).className=e?`chip ok`:`chip warn`,w(`top-status`).textContent=d?`准备中…`:e?`App 在线监听中 ●`:`App 已断网（指令积压中）`,w(`btn-restart`).disabled=d,w(`q-order`).classList.toggle(`done`,x.order),w(`q-theme`).classList.toggle(`done`,x.theme),w(`q-offline`).classList.toggle(`done`,x.offline),w(`q-chat`).classList.toggle(`done`,x.chat),w(`g-pending`).textContent=String(b.pendingCount),w(`g-acked`).textContent=String(b.ackedSeq),w(`g-unread`).textContent=String(b.chatUnreadCount),w(`isolation-chip`).className=b.cmdPollutedCount===0?`chip ok`:`chip err`,w(`isolation-chip`).textContent=`会话列表污染: ${b.cmdPollutedCount} ✓`;let t=w(`queue-feed`);t.innerHTML=v.length===0?`<div class="empty-hint">点左侧按钮或上方快捷体验，观察三种消息通道的区别</div>`:v.map(e=>`
      <div class="queue-item ${e.kind}">
        <div style="display:flex;justify-content:space-between;gap:6px;margin-bottom:2px">
          <strong>${S(e.badge)}</strong>
          <span class="mono" style="color:var(--muted)">${S(e.time)}</span>
        </div>
        <div>${S(e.text)}</div>
      </div>
    `).join(``),w(`card-app`).className=`stage-card ${e?`app-online`:`app-offline`}`,w(`app-status`).className=e?`chip ok`:`chip warn`,w(`app-status`).textContent=e?`在线 ●`:`已断网`,w(`btn-app-offline`).classList.toggle(`hidden`,!e),w(`btn-app-online`).classList.toggle(`hidden`,e),w(`app-preview`).className=`app-preview ${p?`dark`:``}`,w(`theme-chip`).textContent=p?`🌙 夜间皮肤`:`☀️ 明亮皮肤`;let n=w(`promo-banner`);n.classList.toggle(`hidden`,!m),n.textContent=m;let r=w(`pulse-toast`);r.classList.toggle(`hidden`,!h),r.textContent=h?`💨 瞬时脉冲（不落库）：${h}`:``,w(`order-stepper`).innerHTML=i.map((e,t)=>`<div class="step-node ${t<f?`done`:t===f?`active`:``}">${S(e)}</div>`).join(``),w(`chat-unread-chip`).textContent=`未读 ${b.chatUnreadCount}`,w(`chat-unread-chip`).className=b.chatUnreadCount>0?`chip warn`:`chip`,w(`btn-clear-unread`).disabled=b.chatUnreadCount===0;let a=w(`chat-list`);_.length===0?a.innerHTML=`<div class="empty-hint" style="padding:8px">聊天列表干净无污染（发再多业务指令也不会出现在这里）</div>`:(a.innerHTML=_.map(e=>`
      <div class="chat-row">
        <span style="font-size:11px;color:var(--muted);margin-right:6px">${e.source===`recovered`?`[离线补齐]`:`[实时]`}</span>${S(e.content)}
      </div>
    `).join(``),a.scrollTop=a.scrollHeight),c&&(w(`dev-sysuid`).textContent=`System UID: ${c.sysUid}`,w(`dev-cmd-ch`).textContent=`CMD Channel: ${c.cmdChannelId}`,w(`dev-convs`).textContent=`/conversation/list: ${JSON.stringify(b.conversations)}`)}async function P(){if(!c)return null;try{return b=await A(`/cmddemo/api/sessions/${c.sessionId}/inspect`,{auth:!0}),N(),b}catch{return null}}async function F(e){if(!c)return 0;let t=await A(`/cmddemo/api/sessions/${c.sessionId}/sync-cmd`,{method:`POST`,auth:!0,body:{}}),n=0;for(let r of t.commands||[])j(r.clientMsgNo||r.messageId||String(r.messageSeq),r.payload,e)&&(n+=1);if(t.maxSeq>0){let e=await A(`/cmddemo/api/sessions/${c.sessionId}/ack-cmd`,{method:`POST`,auth:!0,body:{lastMessageSeq:t.maxSeq}});D(`ok`,`POST /message/syncack (last_message_seq=${t.maxSeq}) -> 已清空 CMD 队列 (acked=${e.ackedSeq})`)}return await P(),n}async function I(e=!1){if(c&&(l?.close(),l=null,l=new r({wsUrl:c.wsUrl,uid:c.user.uid,token:c.user.token,deviceId:c.user.deviceId,deviceFlag:c.user.deviceFlag,onStatus:e=>{u=e,N()},onRecv:e=>{let r=t(e.payload),i=n(e.header,`syncOnce`,`sync_once`),a=n(e.header,`noPersist`,`no_persist`);if(i||r.kind===`cmd`){j(e.clientMsgNo||String(e.messageId||e.messageSeq),r,`live`),F(`live`),N();return}if(a||r.kind===`transient_pulse`){h=String(r.text||`瞬时脉冲`),D(`warn`,`[App 收到瞬时信号 no_persist=1] ${h}`),N();return}let o=typeof r.content==`string`?r.content:JSON.stringify(r);M(`${e.messageId}-${e.clientMsgNo}`,e.messageSeq,o,`live`),P(),N()}}),await l.connect(),e)){let e=await F(`sync`),t=await P();for(let e of t?.chatHistory||[])M(`${e.messageId}-${e.clientMsgNo}`,e.messageSeq,e.content,`recovered`);T(`ok`,e>0?`✅ App 恢复上线！自动从 /message/sync 按序追平并执行了 ${e} 条离线积压指令，随后调用 /message/syncack 清空队列（且 0 污染聊天列表）！`:`✅ App 已恢复上线，当前指令队列已是最新。`),N()}}function L(){l?.close(),l=null,u=`disconnected`,h=``,T(`warn`,`🌙 用户 App 已断网离线。现在从左侧发几条业务指令，可以看到中间「待消费指令」积压计数 +1；恢复上线后立即按序追平！`),D(`warn`,`[App] 主动断网（模拟离线）`),N()}async function R(){if(!c)return;let e=(f+1)%i.length,t=i[e],n=await A(`/cmddemo/api/sessions/${c.sessionId}/push-cmd`,{method:`POST`,auth:!0,body:{cmdType:`order_progress`,step:e,title:`订单状态更新 -> ${t}`}});O(`cmd`,`SyncOnce 指令 #${n.messageSeq}`,`订单状态推进至「${t}」（不入聊天列表）`),x.order=!0,u===`connected`?T(`ok`,`⚡ 已发送 SyncOnce 订单指令！右侧订单进度条立即跳到「${t}」，而聊天收件箱和红点完全不受影响。`):T(`blue`,`📦 App 离线中：订单指令 #${n.messageSeq}（「${t}」）已可靠存入 CMD 队列，等待上线追平。`),await P()}async function z(){if(!c)return;let e=p?`light`:`dark`;O(`cmd`,`SyncOnce 指令 #${(await A(`/cmddemo/api/sessions/${c.sessionId}/push-cmd`,{method:`POST`,auth:!0,body:{cmdType:`toggle_theme`,theme:e,title:`切换皮肤 -> ${e===`dark`?`夜间`:`明亮`}`}})).messageSeq}`,`远程配置热更新：切换为${e===`dark`?`夜间皮肤`:`明亮皮肤`}`),x.theme=!0,u===`connected`&&T(`ok`,`🎨 远程换肤指令已生效！用 WuKongIM CMD 通道可以毫秒级下发配置热更新，不产生任何聊天噪音。`),await P()}async function B(e){if(!c)return;let t=w(`input-banner`),n=(e??t.value).trim();n&&(O(`cmd`,`SyncOnce 指令 #${(await A(`/cmddemo/api/sessions/${c.sessionId}/push-cmd`,{method:`POST`,auth:!0,body:{cmdType:`flash_banner`,title:`横幅推送`,detail:n}})).messageSeq}`,`下发应用内横幅：「${n}」`),x.theme=!0,await P())}async function V(){if(!c)return;let e=`当前 1,280 人正在抢购 (${C()})`;await A(`/cmddemo/api/sessions/${c.sessionId}/push-transient`,{method:`POST`,auth:!0,body:{text:e}}),O(`transient`,`瞬时脉冲 no_persist=1`,`${e}（不落盘、离线不补发）`),u===`connected`?T(`warn`,`💨 瞬时脉冲已即时到达在线 App，但不会落盘也不会占用 CMD 队列。`):T(`warn`,`💨 已发送瞬时脉冲（no_persist=1）：因为 App 离线且不落库，它不会进入 CMD 队列，上线后也不会回放！`),await P()}async function H(e){if(!c)return;let t=w(`input-chat`),n=(e??t.value).trim();n&&(e===void 0&&(t.value=``),O(`chat`,`普通持久消息 #${(await A(`/cmddemo/api/sessions/${c.sessionId}/push-chat`,{method:`POST`,auth:!0,body:{text:n}})).messageSeq}`,`好友发来：「${n}」（进入会话列表 + 未读红点 +1）`),x.chat=!0,T(`ok`,`💬 对比看右侧：普通聊天消息会进入「普通聊天收件箱」并让未读红点 +1，而刚才的业务指令完全与会话列表隔离！`),window.setTimeout(()=>void P(),250))}async function U(){c&&(await A(`/cmddemo/api/sessions/${c.sessionId}/clear-unread`,{method:`POST`,auth:!0,body:{}}),await P())}function W(){l?.close(),l=null,u=`disconnected`}async function G(){d=!0,E(``),W(),c&&A(`/cmddemo/api/sessions/${c.sessionId}`,{method:`DELETE`,auth:!0}).catch(()=>{}),c=null,f=0,p=!1,m=``,h=``,g.clear(),_=[],v=[],y=[],x.order=!1,x.theme=!1,x.offline=!1,x.chat=!1,T(``,`正在注册 System UID、绑定 CMD 指令通道并接入用户 App…`),N();try{c=await A(`/cmddemo/api/sessions`,{method:`POST`,body:{}}),D(`ok`,`POST /user/systemuids_add (${c.sysUid}) + POST /message/cmd/bind (${c.cmdChannelId})`),await I(!1),await P(),T(``,`👇 从左到右看：业务后台发指令 → 经 SyncOnce 静默通道 → 实时驱动右侧 App 界面且 0 污染聊天列表。点 ①→②→③→④ 试试看：`)}catch(e){E(`启动失败：${e instanceof Error?e.message:String(e)}`),T(`err`,`连接演示服务失败，请点击右上角「重新开始」重试。`)}finally{d=!1,N()}}w(`btn-restart`).onclick=()=>void G(),w(`btn-cmd-order`).onclick=()=>void R(),w(`btn-cmd-theme`).onclick=()=>void z(),w(`form-banner`).onsubmit=e=>{e.preventDefault(),B()},w(`btn-transient-pulse`).onclick=()=>void V(),w(`form-chat`).onsubmit=e=>{e.preventDefault(),H()},w(`btn-app-offline`).onclick=()=>L(),w(`btn-app-online`).onclick=()=>void I(!0),w(`btn-clear-unread`).onclick=()=>void U(),w(`q-order`).onclick=()=>void R(),w(`q-theme`).onclick=async()=>{await z(),await B(`🎉 双十二专属 8 折券已静默下发到账户！`)},w(`q-offline`).onclick=async()=>{u===`connected`&&(L(),await new Promise(e=>setTimeout(e,350))),await A(`/cmddemo/api/sessions/${c.sessionId}/push-cmd`,{method:`POST`,auth:!0,body:{cmdType:`order_progress`,step:1,title:`离线指令 #1：订单已支付`}}),await A(`/cmddemo/api/sessions/${c.sessionId}/push-cmd`,{method:`POST`,auth:!0,body:{cmdType:`order_progress`,step:2,title:`离线指令 #2：顺丰已揽件发货`}}),await A(`/cmddemo/api/sessions/${c.sessionId}/push-cmd`,{method:`POST`,auth:!0,body:{cmdType:`flash_banner`,title:`离线指令 #3：物流横幅`,detail:`📦 离线期间囤积的 3 条指令已全部按序追平！`}}),await V(),O(`cmd`,`离线囤积 3 条 SyncOnce`,`支付 -> 发货 -> 物流横幅（+1 条不入库的瞬时脉冲）`),x.offline=!0,await P(),T(`blue`,`📦 App 离线期间后台连续发了 3 条可靠指令（+1 条不落库瞬时脉冲）。请看中间待消费计数，现在点右侧「恢复上线同步」验证按序追平与 ACK 清空！`)},w(`q-chat`).onclick=()=>void H(`好友小王：今晚七点老地方聚餐别忘了 (${C()})`),G();