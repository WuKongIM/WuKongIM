(function(){let e=document.createElement(`link`).relList;if(e&&e.supports&&e.supports(`modulepreload`))return;for(let e of document.querySelectorAll(`link[rel="modulepreload"]`))n(e);new MutationObserver(e=>{for(let t of e)if(t.type===`childList`)for(let e of t.addedNodes)e.tagName===`LINK`&&e.rel===`modulepreload`&&n(e)}).observe(document,{childList:!0,subtree:!0});function t(e){let t={};return e.integrity&&(t.integrity=e.integrity),e.referrerPolicy&&(t.referrerPolicy=e.referrerPolicy),t.credentials=e.crossOrigin===`use-credentials`?`include`:e.crossOrigin===`anonymous`?`omit`:`same-origin`,t}function n(e){if(e.ep)return;e.ep=!0;let n=t(e);fetch(e.href,n)}})();function e(e=!1){let t=e=>{if(e)try{let t=new URL(e,location.origin);return![`http:`,`https:`].includes(t.protocol)||t.username||t.password||t.search||t.hash||![`/demos`,`/demos/`].includes(t.pathname)?void 0:(t.pathname=`/demos/`,t)}catch{return}},n=t(new URLSearchParams(location.search).get(`home`));return n&&(n.origin===location.origin||[`127.0.0.1`,`localhost`,`[::1]`].includes(n.hostname))?n.href:t(document.querySelector(`meta[name="wk-demo-home"]`)?.content)?.href||new URL(`/demos/`,e?`http://127.0.0.1:5001`:location.origin).href}function t(e){if(e&&typeof e==`object`){let t=e;return typeof t.content==`string`?t.content:JSON.stringify(t)}if(typeof e==`string`)try{let t=atob(e),n=Uint8Array.from(t,e=>e.charCodeAt(0)),r=new TextDecoder().decode(n),i=JSON.parse(r);return i&&typeof i==`object`&&typeof i.content==`string`?String(i.content):r}catch{return e}return``}function n(e){switch(e){case 1:return`ReasonSuccess`;case 2:return`ReasonAuthFail`;case 11:return`ReasonNotAllowSend`;case 12:return`ReasonConnectKick`;case 20:return`ReasonBan`;case 25:return`ReasonSendBan`;default:return`Reason(${e})`}}var r=class{opts;ws=null;seq=0;pending=new Map;pingTimer=null;closed=!1;constructor(e){this.opts=e}async connect(){this.closed=!1;let e=!1;this.opts.onStatus(`connecting`);try{await new Promise((t,n)=>{let r=new WebSocket(this.opts.wsUrl);this.ws=r;let i=window.setTimeout(()=>{r.close(),n(Error(`WebSocket 连接超时`))},6e3);r.onopen=()=>{window.clearTimeout(i),t()},r.onerror=()=>{window.clearTimeout(i),n(Error(`WebSocket 连接失败`))},r.onmessage=t=>{this.handleMessage(String(t.data))&&(e=!0)},r.onclose=()=>{this.failPending(Error(`WebSocket 已断开`)),this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null),!e&&!this.closed&&this.opts.onStatus(`disconnected`)}});let t=await this.call(`connect`,{uid:this.opts.uid,token:this.opts.token,deviceId:this.opts.deviceId,deviceFlag:this.opts.deviceFlag,clientTimestamp:Date.now()});if(t.error){let e=t.error,r=Number(e.code??2),i=String(e.message||n(r));return this.closed=!0,this.ws?.close(),this.opts.onStatus(`auth_failed`,`${n(r)} (${r}): ${i}`),{ok:!1,errorCode:r,errorMessage:i}}return this.opts.onStatus(`connected`),this.pingTimer=window.setInterval(()=>{!this.closed&&this.ws?.readyState===WebSocket.OPEN&&this.call(`ping`,{}).catch(()=>{})},25e3),{ok:!0}}catch(e){return this.opts.onStatus(`disconnected`,e instanceof Error?e.message:String(e)),{ok:!1,errorMessage:e instanceof Error?e.message:String(e)}}}async send(e,t,r){let i=`md-${this.opts.deviceId.slice(0,8)}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2,6)}`,a=await this.call(`send`,{channelId:e,channelType:t,header:{redDot:!0},clientMsgNo:i,payload:{type:1,content:r}});if(a.error){let e=a.error,t=Number(e.code||0);return{accepted:!1,reasonCode:t,reasonText:String(e.message||n(t)),clientMsgNo:i}}let o=a.result||{},s=Number(o.reasonCode??1);return{accepted:s===1,reasonCode:s,reasonText:n(s),messageId:String(o.messageId||``),messageSeq:Number(o.messageSeq||0),clientMsgNo:i}}close(){if(this.closed=!0,this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null),this.failPending(Error(`主动断开连接`)),this.ws){try{this.ws.close()}catch{}this.ws=null}this.opts.onStatus(`disconnected`)}call(e,t){if(!this.ws||this.ws.readyState!==WebSocket.OPEN)return Promise.reject(Error(`WebSocket 未连接`));let n=`d-${++this.seq}`,r=JSON.stringify({jsonrpc:`2.0`,id:n,method:e,params:t});return new Promise((t,i)=>{let a=window.setTimeout(()=>{this.pending.delete(n),i(Error(`${e} 请求超时`))},1e4);this.pending.set(n,{resolve:e=>{window.clearTimeout(a),t(e)},reject:e=>{window.clearTimeout(a),i(e)}}),this.ws.send(r)})}failPending(e){for(let[t,n]of this.pending.entries())this.pending.delete(t),n.reject(e)}handleMessage(e){let t;try{t=JSON.parse(e)}catch{return!1}if(t.id!==void 0&&t.id!==null&&!t.method){let e=this.pending.get(String(t.id));return e&&(this.pending.delete(String(t.id)),e.resolve(t)),!1}if(t.method===`recv`&&t.params){let e=t.params;return this.ws?.readyState===WebSocket.OPEN&&this.ws.send(JSON.stringify({jsonrpc:`2.0`,method:`recvack`,params:{messageId:String(e.messageId||``),messageSeq:Number(e.messageSeq||0),...e.header?{header:e.header}:{}}})),this.opts.onRecv(e),!1}if(t.method===`disconnect`&&t.params){let e=t.params,r={reasonCode:Number(e.reasonCode??12),reason:String(e.reason||``)};return this.opts.onStatus(`kicked`,`${n(r.reasonCode)} (${r.reasonCode}): ${r.reason||`kicked`}`),this.opts.onDisconnect(r),!0}return!1}},i=document.getElementById(`app`),a=document.querySelector(`meta[name="wk-multidevice-backend"]`)?.content===`same-origin`?``:(new URLSearchParams(location.search).get(`backend`)||``).replace(/\/+$/,``),o=e(!1),s=null,c=null,l=`disconnected`,u=new Map,d=`app1`,f=`web1`,p=[],m=0,h=0,g=`0`,_=[],v=!1,y=null,b={sync:!1,kickPhone:!1,revokePc:!1,ban:!1};function x(e){return String(e??``).replace(/&/g,`&amp;`).replace(/</g,`&lt;`).replace(/>/g,`&gt;`).replace(/"/g,`&quot;`)}function S(){return new Date().toLocaleTimeString(`zh-CN`,{hour12:!1})}function C(e){return e===0?`手机 APP`:e===1?`网页 WEB`:e===2?`电脑 PC`:`FLAG(${e})`}i.innerHTML=`
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" href="${x(o)}"><span aria-hidden="true">←</span>返回首页</a>
        <div class="brand-pill"><span class="brand-badge">W</span>多端同步与互踢</div>
        <span class="chip" id="top-online">连接中…</span>
        <span class="chip err hidden" id="top-ban">账号已禁言</span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart">重新开始</button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text">正在为你的体验账号连接手机、电脑与网页端…</p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-sync">① 好友发消息（看三端同步）</button>
        <button type="button" class="quick-btn" id="q-phone-kick">② 换新手机登录（看旧手机被顶下线）</button>
        <button type="button" class="quick-btn" id="q-revoke-pc">③ 远程踢掉电脑（模拟设备丢失）</button>
        <button type="button" class="quick-btn" id="q-ban">④ 临时禁言我（禁发但能收）</button>
      </div>
    </section>

    <section class="peer-bar">
      <div class="peer-left">
        <strong>👤 好友 Bob</strong>
        <span class="unread-pill" id="unread-badge">未读 0</span>
        <button type="button" class="btn btn-sm" id="btn-clear-unread" disabled>标为已读（全端同步清零）</button>
      </div>
      <form class="peer-form" id="peer-form">
        <input class="text-input" id="peer-input" value="下午三点一起评审新版本方案" placeholder="输入好友发来的消息…">
        <button class="btn btn-primary" id="btn-peer-send" type="submit">发给我所有设备</button>
      </form>
    </section>

    <section class="device-grid">
      <!-- Column 1: Phone (old vs new, single-active Master) -->
      <article class="device-card" id="card-phone">
        <div class="device-head">
          <div class="device-row">
            <span class="device-title">📱 手机端</span>
            <span class="chip" id="status-phone">连接中…</span>
          </div>
          <div class="device-rule">同一账号只允许 1 台手机在线，换新手机会立刻挤掉旧手机</div>
        </div>
        <div class="tab-strip">
          <button type="button" class="tab-btn active" id="tab-app1">旧手机 · iPhone <span id="dot-app1">○</span></button>
          <button type="button" class="tab-btn" id="tab-app2">新手机 · Pixel <span id="dot-app2">○</span></button>
        </div>
        <div class="alert-box hidden" id="banner-phone"></div>
        <div class="feed" id="feed-phone"><div class="empty-hint">等待消息… 可以在下方直接打字回复好友</div></div>
        <form class="compose" id="form-phone">
          <input class="text-input" id="input-phone" placeholder="用手机回复 Bob（电脑和网页会同步看到）…">
          <button class="btn btn-sm btn-primary" id="send-phone" type="submit">发送</button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-sm btn-primary hidden" id="btn-phone-connect">重新上线（同步历史）</button>
          <button type="button" class="btn btn-sm hidden" id="btn-phone-offline">模拟离线</button>
          <button type="button" class="btn btn-sm btn-warn" id="btn-phone-switch">换新手机顶号</button>
          <button type="button" class="btn btn-sm hidden" id="btn-phone-reissue">恢复授权</button>
        </div>
      </article>

      <!-- Column 2: PC (cross-platform coexistence + device revocation) -->
      <article class="device-card" id="card-pc">
        <div class="device-head">
          <div class="device-row">
            <span class="device-title">💻 电脑端</span>
            <span class="chip" id="status-pc">连接中…</span>
          </div>
          <div class="device-rule">和手机、网页互不冲突，可随时远程取消这台电脑的登录授权</div>
        </div>
        <div class="alert-box hidden" id="banner-pc"></div>
        <div class="feed" id="feed-pc"><div class="empty-hint">等待消息… 可以在下方直接打字回复好友</div></div>
        <form class="compose" id="form-pc">
          <input class="text-input" id="input-pc" placeholder="用电脑回复 Bob（手机和网页会同步看到）…">
          <button class="btn btn-sm btn-primary" id="send-pc" type="submit">发送</button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-sm btn-primary hidden" id="btn-pc-connect">重新上线（同步历史）</button>
          <button type="button" class="btn btn-sm hidden" id="btn-pc-offline">模拟离线</button>
          <button type="button" class="btn btn-sm btn-danger" id="btn-pc-revoke">取消授权并踢出</button>
          <button type="button" class="btn btn-sm hidden" id="btn-pc-reissue">重新授权</button>
        </div>
      </article>

      <!-- Column 3: Web (Slave multi-tab coexistence + session kick) -->
      <article class="device-card" id="card-web">
        <div class="device-head">
          <div class="device-row">
            <span class="device-title">🌐 网页端（多标签）</span>
            <span class="chip" id="status-web">连接中…</span>
          </div>
          <div class="device-rule">网页支持同时开多个标签页互不顶号，也可只断开其中一个</div>
        </div>
        <div class="tab-strip">
          <button type="button" class="tab-btn active" id="tab-web1">网页标签 1 <span id="dot-web1">○</span></button>
          <button type="button" class="tab-btn" id="tab-web2">网页标签 2 <span id="dot-web2">○</span></button>
        </div>
        <div class="alert-box hidden" id="banner-web"></div>
        <div class="feed" id="feed-web"><div class="empty-hint">等待消息… 可以在下方直接打字回复好友</div></div>
        <form class="compose" id="form-web">
          <input class="text-input" id="input-web" placeholder="用网页回复 Bob（手机和电脑会同步看到）…">
          <button class="btn btn-sm btn-primary" id="send-web" type="submit">发送</button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-sm btn-primary hidden" id="btn-web-connect">重新上线（同步历史）</button>
          <button type="button" class="btn btn-sm hidden" id="btn-web-offline">模拟离线</button>
          <button type="button" class="btn btn-sm btn-warn hidden" id="btn-web-kick-session">仅踢此标签</button>
          <button type="button" class="btn btn-sm hidden" id="btn-web-reissue">恢复授权</button>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span>🛠️ 开发者视角 · 底层协议、在线路由与高级安全操作（点击展开）</span>
        <span class="chip" id="dev-route-summary">0 条在线路由</span>
      </summary>
      <div class="drawer-body">
        <div class="dev-row">
          <span class="chip mono" id="dev-uid">UID: -</span>
          <span class="chip mono" id="dev-ban-ver">send_ban_version: 0</span>
          <button type="button" class="btn btn-sm btn-danger" id="btn-kick-all">修改密码式全端强退 (device_flag = -1)</button>
          <button type="button" class="btn btn-sm" id="btn-reissue-all">一键恢复全部设备授权</button>
        </div>
        <div class="dev-row">
          <label style="font-size:12px;color:var(--muted)">自定义踢出码 (0–255)</label>
          <input class="text-input" style="max-width:84px;flex:none" type="number" min="0" max="255" id="input-reason-code" value="130">
          <input class="text-input" id="input-reason-text" value="安全中心检测到异常登录" placeholder="自定义 DISCONNECT 原因文本">
          <button type="button" class="btn btn-sm" id="btn-refresh-routes">刷新在线路由</button>
        </div>
        <div class="route-grid" id="route-grid"></div>
        <div class="log-list" id="log-list"></div>
      </div>
    </details>
  </div>
`;var w=e=>document.getElementById(e);function T(e,t){let n=w(`narrator-text`);n.className=`narrator-text ${e}`,n.textContent=t}function E(e){let t=w(`error-bar`);t.classList.toggle(`hidden`,!e),t.textContent=e}function D(e,t){_.unshift({time:S(),tone:e,text:t}),_.length>60&&(_.length=60),O()}function O(){let e=w(`log-list`);e.innerHTML=_.length===0?`<div class="empty-hint">暂无协议日志</div>`:_.map(e=>`<div class="log-row ${e.tone}"><span class="mono" style="color:var(--muted);margin-right:6px">${x(e.time)}</span>${x(e.text)}</div>`).join(``)}function k(){w(`dev-route-summary`).textContent=`${p.length} 条在线路由`;let e=w(`route-grid`);p.length===0?e.innerHTML=`<div class="empty-hint">当前无在线路由</div>`:(e.innerHTML=p.map(e=>`
    <div class="route-card">
      <div>
        <div><strong>${C(e.device_flag)}</strong> · <span class="mono">${x(e.device_id)}</span></div>
        <div class="mono" style="font-size:11px;color:var(--muted)">session_id = ${x(e.session_id)}</div>
      </div>
      <button type="button" class="btn btn-sm btn-warn" data-route-kick="${x(e.session_id)}" data-route-label="${x(e.device_id)}">踢会话</button>
    </div>
  `).join(``),e.querySelectorAll(`[data-route-kick]`).forEach(e=>{e.onclick=()=>{e.dataset.routeKick&&G(e.dataset.routeKick,e.dataset.routeLabel||e.dataset.routeKick)}}))}function A(e,t){return e.length===0?`<div class="empty-hint">${t}</div>`:e.map(e=>`
    <div class="bubble ${e.kind}">
      <div class="bubble-meta">${x(e.sender)} · ${x(e.meta)}</div>
      <div>${x(e.content)}</div>
    </div>
  `).join(``)}function j(){let e=u.get(`app1`),t=u.get(`app2`),n=u.get(d);if(!e||!t||!n)return;w(`tab-app1`).className=`tab-btn ${d===`app1`?`active`:``} ${e.status===`kicked`?`kicked`:``}`,w(`tab-app2`).className=`tab-btn ${d===`app2`?`active`:``} ${t.status===`kicked`?`kicked`:``}`,w(`dot-app1`).textContent=e.status===`connected`?`●`:e.status===`kicked`?`已被顶`:`○`,w(`dot-app2`).textContent=t.status===`connected`?`●`:t.status===`kicked`?`已被顶`:`○`;let r=n.status===`connected`;w(`card-phone`).className=`device-card ${r?`online`:n.status===`kicked`?`kicked`:n.status===`auth_failed`?`warn`:``}`;let i=w(`status-phone`);i.className=r?`chip ok`:n.status===`kicked`?`chip err`:`chip`,i.textContent=r?`${d===`app1`?`旧手机`:`新手机`}在线 ●`:n.status===`kicked`?`已被挤下线`:`未登录`;let a=w(`banner-phone`);a.className=n.banner?`alert-box ${n.status===`auth_failed`?`warn`:``}`:`alert-box hidden`,a.textContent=n.banner;let o=w(`feed-phone`);o.innerHTML=A(n.messages,r?`等待消息… 可以在下方直接打字回复好友`:`当前手机未登录，点击下方按钮登录`),o.scrollTop=o.scrollHeight;let s=w(`input-phone`);s.disabled=!r,s.placeholder=r?`用手机回复 Bob（电脑和网页会同步看到）…`:`当前手机未登录`,w(`send-phone`).disabled=!r;let c=d===`app1`?`app2`:`app1`;w(`btn-phone-connect`).classList.toggle(`hidden`,r),w(`btn-phone-connect`).textContent=n.status===`kicked`?`重新上线（顶掉另一台）`:`上线（同步历史）`,w(`btn-phone-offline`).classList.toggle(`hidden`,!r),w(`btn-phone-switch`).textContent=c===`app2`?`换新手机顶号`:`换旧手机反踢`,w(`btn-phone-reissue`).classList.toggle(`hidden`,!n.info.revoked)}function M(){let e=u.get(`pc1`);if(!e)return;let t=e.status===`connected`;w(`card-pc`).className=`device-card ${t?`online`:e.status===`kicked`?`kicked`:e.status===`auth_failed`?`warn`:``}`;let n=w(`status-pc`);n.className=t?`chip ok`:e.info.revoked?`chip err`:`chip`,n.textContent=t?`在线 ●`:e.info.revoked?`已取消授权`:`离线`;let r=w(`banner-pc`);r.className=e.banner?`alert-box ${e.status===`auth_failed`?`warn`:``}`:`alert-box hidden`,r.textContent=e.banner;let i=w(`feed-pc`);i.innerHTML=A(e.messages,t?`等待消息… 可以在下方直接打字回复好友`:`电脑端已离线`),i.scrollTop=i.scrollHeight;let a=w(`input-pc`);a.disabled=!t,a.placeholder=t?`用电脑回复 Bob（手机和网页会同步看到）…`:`电脑端离线，点击下方按钮重新上线`,w(`send-pc`).disabled=!t,w(`btn-pc-connect`).classList.toggle(`hidden`,t),w(`btn-pc-connect`).textContent=e.info.revoked?`试试直接重连（会被拒）`:`重新上线（同步历史）`,w(`btn-pc-offline`).classList.toggle(`hidden`,!t),w(`btn-pc-revoke`).classList.toggle(`hidden`,!t),w(`btn-pc-reissue`).classList.toggle(`hidden`,!e.info.revoked)}function N(){let e=u.get(`web1`),t=u.get(`web2`),n=u.get(f);if(!e||!t||!n)return;let r=[e,t].filter(e=>e.status===`connected`).length;w(`tab-web1`).className=`tab-btn ${f===`web1`?`active`:``}`,w(`tab-web2`).className=`tab-btn ${f===`web2`?`active`:``}`,w(`dot-web1`).textContent=e.status===`connected`?`●`:`○`,w(`dot-web2`).textContent=t.status===`connected`?`●`:`○`;let i=n.status===`connected`,a=p.find(e=>e.device_id===n.info.deviceId);w(`card-web`).className=`device-card ${i?`online`:n.status===`kicked`?`kicked`:n.status===`auth_failed`?`warn`:``}`;let o=w(`status-web`);o.className=r>0?`chip blue`:`chip`,o.textContent=r>0?`${r} 个标签同时在线`:`全部离线`;let s=w(`banner-web`);s.className=n.banner?`alert-box ${n.status===`auth_failed`?`warn`:``}`:`alert-box hidden`,s.textContent=n.banner;let c=w(`feed-web`);c.innerHTML=A(n.messages,i?`等待消息… 两个标签页都会同步收到`:`当前标签已断开，可直接点「重新上线」`),c.scrollTop=c.scrollHeight;let l=w(`input-web`);l.disabled=!i,l.placeholder=i?`用网页标签 ${f===`web1`?`1`:`2`} 回复 Bob…`:`当前标签离线，点击「重新上线」自动补齐历史`,w(`send-web`).disabled=!i,w(`btn-web-connect`).classList.toggle(`hidden`,i),w(`btn-web-offline`).classList.toggle(`hidden`,!i),w(`btn-web-kick-session`).classList.toggle(`hidden`,!i||!a),w(`btn-web-reissue`).classList.toggle(`hidden`,!n.info.revoked)}function P(){let e=[...u.values()].filter(e=>e.status===`connected`).length;w(`top-online`).className=e>0?`chip ok`:`chip`,w(`top-online`).textContent=v?`准备中…`:e>0?`${e} 台设备在线`:`全部离线`,w(`top-ban`).classList.toggle(`hidden`,h!==1),w(`btn-restart`).disabled=v,w(`unread-badge`).textContent=`未读 ${m}`,w(`unread-badge`).classList.toggle(`has`,m>0),w(`btn-clear-unread`).disabled=m===0,w(`btn-peer-send`).disabled=l!==`connected`,w(`q-sync`).classList.toggle(`done`,b.sync),w(`q-phone-kick`).classList.toggle(`done`,b.kickPhone),w(`q-revoke-pc`).classList.toggle(`done`,b.revokePc),w(`q-ban`).classList.toggle(`done`,b.ban),w(`q-ban`).textContent=h===1?`④ 解除禁言（恢复发言）`:`④ 临时禁言我（禁发但能收）`,s&&(w(`dev-uid`).textContent=`UID: ${s.aliceUid}`,w(`dev-ban-ver`).textContent=`send_ban_version: ${g}`),j(),M(),N(),k(),O()}async function F(e,t={}){let n={};t.body!==void 0&&(n[`Content-Type`]=`application/json`),t.auth&&s&&(n.Authorization=`Bearer ${s.sessionToken}`);let r=await fetch(`${a}${e}`,{method:t.method||`GET`,headers:n,body:t.body===void 0?void 0:JSON.stringify(t.body)}),i=await r.json().catch(()=>({}));if(!r.ok)throw Error(i.error||`HTTP ${r.status}`);return i}async function I(){if(s)try{let e=await F(`/multidevicedemo/api/sessions/${s.sessionId}/status`,{auth:!0});p=e.online||[],m=e.unreadCount||0,h=e.sendBan||0,g=e.sendBanVersion||`0`;for(let t of e.devices||[]){let e=u.get(t.key);e&&(e.info.revoked=t.revoked)}P()}catch{}}function L(e,t){return!e.messages.some(e=>e.id===t.id||t.messageId&&e.messageId&&e.messageId===t.messageId||t.clientMsgNo&&e.clientMsgNo&&e.clientMsgNo===t.clientMsgNo||t.messageSeq>0&&t.messageSeq<2**53-1&&e.messageSeq===t.messageSeq)&&(e.messages.push(t),e.messages.sort((e,t)=>e.messageSeq>0&&t.messageSeq>0&&e.messageSeq!==t.messageSeq?e.messageSeq-t.messageSeq:0),e.messages.length>100&&e.messages.shift(),!0)}function R(e){let t=u.get(e);t&&(t.client&&=(t.client.close(),null),t.status=`disconnected`,t.banner=`已模拟断网离线。现在让好友或其他设备发条消息，再点「重新上线」就能看到自动补齐离线历史消息。`,T(`warn`,`🌙 「${t.info.label}」已离线。趁它离线让好友或其他设备发几条消息，再点它下方的「重新上线（同步历史）」试试看！`),D(`info`,`[${t.info.label}] 主动断开连接（模拟离线）`),window.setTimeout(()=>void I(),250),P())}async function z(e){if(!s)return 0;try{let t=await F(`/multidevicedemo/api/sessions/${s.sessionId}/history`,{auth:!0}),n=0;for(let r of t.messages||[]){let t=r.fromUid===s.aliceUid;L(e,{id:`${r.messageId}-${r.clientMsgNo}`,messageId:r.messageId,clientMsgNo:r.clientMsgNo,messageSeq:r.messageSeq,kind:t?`echo`:`peer`,sender:t?`我（历史记录）`:`好友 Bob`,content:r.content,meta:`上线自动补齐`})&&(n+=1)}return n>0&&D(`ok`,`[${e.info.label}] 上线同步 /channel/messagesync，自动补齐 ${n} 条历史消息`),n}catch{return 0}}async function B(e){if(!s)return;let n=u.get(e);if(!n)return;n.client&&=(n.client.close(),null),n.banner=``;let i=new r({wsUrl:s.wsUrl,uid:s.aliceUid,token:n.info.token,deviceId:n.info.deviceId,deviceFlag:n.info.deviceFlag,onStatus:(e,t)=>{n.status=e,t&&!n.banner&&(n.banner=t),P()},onRecv:e=>{let r=t(e.payload),i=e.fromUid===s?.aliceUid;L(n,{id:`${e.messageId}-${e.clientMsgNo}`,messageId:e.messageId,clientMsgNo:e.clientMsgNo,messageSeq:e.messageSeq,kind:i?`echo`:`peer`,sender:i?`我（其他设备发送）`:`好友 Bob`,content:r,meta:i?`已多端同步`:`实时收到`}),b.sync=!0,D(`info`,`[${n.info.label}] 收到${i?`他端回显`:` Bob 消息`} (seq=${e.messageSeq})`),I(),P()},onDisconnect:e=>{e.reasonCode===12&&e.reason===`presence_conflict`?(n.banner=`你的账号刚刚在另一台手机登录，这台手机已被自动挤下线。`,b.kickPhone=!0,T(`warn`,`⚡ 手机顶号成功！因为同一账号只允许登录一台手机，旧手机已被立刻挤下线；电脑和网页端完全不受影响。`)):n.banner=n.info.revoked?`这台设备的授权已被远程取消并强制下线。直接点重连会被拒绝，必须先「重新授权」。`:`这台设备已被临时踢下线，但登录凭证仍然有效——直接点「重新连接」即可恢复。`,D(`kick`,`[${n.info.label}] 收到 DISCONNECT (code=${e.reasonCode}, reason="${e.reason||`-`}")`),window.setTimeout(()=>void I(),300),P()}});n.client=i,P();let a=e===`app1`?`app2`:e===`app2`?`app1`:``,o=!!(a&&u.get(a)?.status===`connected`),c=await i.connect();if(c.ok){D(`ok`,`[${n.info.label}] 连接成功 (${C(n.info.deviceFlag)})`);let e=await z(n);v||(o?T(`warn`,e>0?`⚡ 手机顶号成功！旧手机已被挤下线，${n.info.label} 已自动拉取并补齐 ${e} 条历史消息；电脑和网页端不受影响。`:`⚡ 手机顶号成功！因为同一账号只允许登录一台手机，旧手机已被立刻挤下线；电脑和网页端完全不受影响。`):e>0?T(`ok`,`✅ ${n.info.label} 上线成功！已自动从服务器拉取并补齐 ${e} 条离线历史消息。`):T(`ok`,`✅ ${n.info.label} 已重新上线，当前消息已是最新。`))}else n.banner=`登录被服务器拒绝（授权已取消）！请点击下方「重新授权」后再登录。`,T(`err`,`🔒 ${n.info.label} 尝试重连被服务器拒绝！这说明旧设备的登录凭证已彻底失效，点击「重新授权」即可恢复。`),D(`warn`,`[${n.info.label}] CONNECT 鉴权被拒：${c.errorMessage||`ReasonAuthFail`}`);window.setTimeout(()=>void I(),250),P()}async function V(e,t){if(!s)return;let r=u.get(e);if(!r||!r.client||r.status!==`connected`)return;let i=t.value.trim();if(i){t.value=``;try{let e=await r.client.send(s.peer.uid,1,i);e.accepted?(L(r,{id:`${e.messageId}-${e.clientMsgNo}`,messageId:e.messageId,clientMsgNo:e.clientMsgNo,messageSeq:e.messageSeq||0,kind:`own`,sender:`我（本机发送）`,content:i,meta:`已同步到其他设备`}),b.sync=!0,T(`ok`,`✅ 你在「${r.info.label}」发了一条消息，好友收到的同时，你其他在线的设备也已实时同步显示。`),D(`ok`,`[${r.info.label}] 发送成功 (seq=${e.messageSeq})`)):(L(r,{id:`fail-${e.clientMsgNo}`,clientMsgNo:e.clientMsgNo,messageSeq:2**53-1,kind:`failed`,sender:e.reasonCode===25?`发送失败 · 账号已被禁言`:`发送失败 (${e.reasonText})`,content:i,meta:`错误码 ${e.reasonCode}`}),e.reasonCode===25&&T(`err`,`🔇 发送被拦截：当前账号处于全局禁言状态，但你依然可以正常接收好友发来的消息。`),D(`kick`,`[${r.info.label}] 发送被拒：code=${e.reasonCode} (${n(e.reasonCode)})`))}catch(e){E(e instanceof Error?e.message:String(e))}P()}}async function H(e){if(!s||!c||l!==`connected`)return;let t=w(`peer-input`),n=(e??t.value).trim();if(n){e===void 0&&(t.value=``),E(``);try{let e=await c.send(s.aliceUid,1,n);e.accepted&&(b.sync=!0,T(`ok`,`💬 好友发来了消息！请看下方：你在线的手机、电脑、网页双标签全部同时收到，且上方红点自动 +1（点「标为已读」即可全端清零）。`),D(`ok`,`[好友 Bob] 发送消息 (seq=${e.messageSeq})`),window.setTimeout(()=>void I(),250))}catch(e){E(e instanceof Error?e.message:String(e))}P()}}async function U(){if(s)try{await F(`/multidevicedemo/api/sessions/${s.sessionId}/clear-unread`,{method:`POST`,body:{},auth:!0}),T(`ok`,`✅ 已标为已读！服务端未读计数已清零，所有设备同步消除红点。`),D(`ok`,`POST /conversations/clearUnread -> 未读已清零`),await I()}catch(e){E(e instanceof Error?e.message:String(e))}}function W(){let e=Number(w(`input-reason-code`).value);return{reasonCode:Number.isInteger(e)&&e>=0&&e<=255?e:130,reason:w(`input-reason-text`).value.trim()||`安全中心检测到异常登录`}}async function G(e,t){if(!s)return;let{reasonCode:n,reason:r}=W();try{await F(`/multidevicedemo/api/sessions/${s.sessionId}/kick`,{method:`POST`,auth:!0,body:{mode:`session`,sessionId:e,reasonCode:n,reason:r}}),T(`warn`,`⏳ 已下发单会话踢出指令给「${t}」（约 2 秒断开）。因为保留了登录凭证，断开后直接点「重新连接」即可恢复。`),D(`kick`,`POST /user/device_quit (session_id=${e}, code=${n})`),window.setTimeout(()=>void I(),2500)}catch(e){E(e instanceof Error?e.message:String(e))}}async function K(e){if(!s)return;let t=u.get(e),{reasonCode:n,reason:r}=W();try{await F(`/multidevicedemo/api/sessions/${s.sessionId}/kick`,{method:`POST`,auth:!0,body:{mode:`device`,deviceKey:e,reasonCode:n,reason:r}}),t&&(t.info.revoked=!0),e===`pc1`&&(b.revokePc=!0),T(`err`,`🔒 已远程取消「${t?.info.label}」的授权（约 2 秒踢下线）。断开后点「试试直接重连」会被拒绝，必须先「重新授权」！`),D(`kick`,`POST /user/device_quit (device_id=${t?.info.deviceId}, code=${n})`),window.setTimeout(()=>void I(),2500),P()}catch(e){E(e instanceof Error?e.message:String(e))}}async function q(){if(!s)return;let{reasonCode:e,reason:t}=W();try{await F(`/multidevicedemo/api/sessions/${s.sessionId}/kick`,{method:`POST`,auth:!0,body:{mode:`all`,reasonCode:e,reason:t}});for(let e of u.values())e.info.revoked=!0;T(`err`,`🚨 已模拟修改密码全端强退：手机、电脑、网页全部设备的授权都已清空（约 2 秒全部断开）。`),D(`kick`,`POST /user/device_quit (device_flag=-1)`),window.setTimeout(()=>void I(),2500),P()}catch(e){E(e instanceof Error?e.message:String(e))}}async function J(e){if(s)try{let t=await F(`/multidevicedemo/api/sessions/${s.sessionId}/reissue`,{method:`POST`,auth:!0,body:{deviceKey:e}});if(t.devices){for(let e of t.devices){let t=u.get(e.key);t&&(t.info.token=e.token,t.info.revoked=!1,t.banner=``)}T(`ok`,`✅ 已恢复全部设备的登录授权，现在可以重新登录任意设备。`)}else if(t.device){let e=u.get(t.device.key);e&&(e.info.token=t.device.token,e.info.revoked=!1,e.banner=``,T(`ok`,`✅ 已为「${e.info.label}」重新授权，现在点击「重新登录」即可恢复正常。`))}await I()}catch(e){E(e instanceof Error?e.message:String(e))}}async function Y(){if(!s)return;let e=h===1?0:1;try{let t=await F(`/multidevicedemo/api/sessions/${s.sessionId}/send-ban`,{method:`POST`,auth:!0,body:{sendBan:e}});h=t.sendBan,g=t.sendBanVersion,b.ban=!0,T(e===1?`err`:`ok`,e===1?`🔇 已开启全局禁言！现在你在手机、电脑或网页任意一端发消息都会被拦截，但好友发给你的消息依然能正常收到。`:`🔊 已解除全局禁言！你的所有设备现在可以正常发消息了。`),D(e===1?`kick`:`ok`,`POST /user/send_ban -> send_ban=${h} (v=${g})`),P()}catch(e){E(e instanceof Error?e.message:String(e))}}function X(){y!==null&&(window.clearInterval(y),y=null),c?.close(),c=null,l=`disconnected`;for(let e of u.values())e.client?.close(),e.client=null;u.clear()}async function Z(){v=!0,E(``),X(),s&&F(`/multidevicedemo/api/sessions/${s.sessionId}`,{method:`DELETE`,auth:!0}).catch(()=>{}),s=null,_=[],p=[],m=0,h=0,g=`0`,d=`app1`,f=`web1`,b.sync=!1,b.kickPhone=!1,b.revokePc=!1,b.ban=!1,T(``,`正在为你的体验账号连接手机、电脑与网页端…`),P();try{s=await F(`/multidevicedemo/api/sessions`,{method:`POST`,body:{}});for(let e of s.devices)u.set(e.key,{info:{...e},status:`disconnected`,banner:``,client:null,messages:[]});c=new r({wsUrl:s.wsUrl,uid:s.peer.uid,token:s.peer.token,deviceId:s.peer.deviceId,deviceFlag:s.peer.deviceFlag,onStatus:e=>{l=e===`connected`?`connected`:e===`connecting`?`connecting`:`disconnected`,P()},onRecv:()=>{},onDisconnect:()=>{}}),await c.connect();for(let e of u.values())e.info.defaultConnect&&await B(e.info.key);await I(),T(``,`👇 你的账号已在「手机」「电脑」「网页双标签」同时在线！点下面任意一个按钮，或在任意设备输入框直接聊天试试：`),y=window.setInterval(()=>void I(),3e3)}catch(e){E(`启动失败：${e instanceof Error?e.message:String(e)}`),T(`err`,`连接演示服务失败，请点击右上角「重新开始」重试。`)}finally{v=!1,P()}}w(`btn-restart`).onclick=()=>void Z(),w(`peer-form`).onsubmit=e=>{e.preventDefault(),H()},w(`btn-clear-unread`).onclick=()=>void U(),w(`q-sync`).onclick=()=>void H(`大家好，这是多端同步测试消息 (${S()})`),w(`q-phone-kick`).onclick=async()=>{let e=u.get(`app1`)?.status===`connected`?`app2`:`app1`;await B(e),d=e===`app2`?`app1`:`app2`,j()},w(`q-revoke-pc`).onclick=()=>void K(`pc1`),w(`q-ban`).onclick=()=>void Y(),w(`tab-app1`).onclick=()=>{d=`app1`,j()},w(`tab-app2`).onclick=()=>{d=`app2`,j()},w(`form-phone`).onsubmit=e=>{e.preventDefault(),V(d,w(`input-phone`))},w(`btn-phone-connect`).onclick=()=>void B(d),w(`btn-phone-offline`).onclick=()=>R(d),w(`btn-phone-switch`).onclick=async()=>{await B(d===`app1`?`app2`:`app1`),j()},w(`btn-phone-reissue`).onclick=()=>void J(d),w(`form-pc`).onsubmit=e=>{e.preventDefault(),V(`pc1`,w(`input-pc`))},w(`btn-pc-connect`).onclick=()=>void B(`pc1`),w(`btn-pc-offline`).onclick=()=>R(`pc1`),w(`btn-pc-revoke`).onclick=()=>void K(`pc1`),w(`btn-pc-reissue`).onclick=()=>void J(`pc1`),w(`tab-web1`).onclick=()=>{f=`web1`,N()},w(`tab-web2`).onclick=()=>{f=`web2`,N()},w(`form-web`).onsubmit=e=>{e.preventDefault(),V(f,w(`input-web`))},w(`btn-web-connect`).onclick=()=>void B(f),w(`btn-web-offline`).onclick=()=>R(f),w(`btn-web-kick-session`).onclick=()=>{let e=u.get(f),t=p.find(t=>t.device_id===e?.info.deviceId);t&&G(t.session_id,e?.info.label||f)},w(`btn-web-reissue`).onclick=()=>void J(f),w(`btn-kick-all`).onclick=()=>void q(),w(`btn-reissue-all`).onclick=()=>void J(`all`),w(`btn-refresh-routes`).onclick=()=>void I(),Z();