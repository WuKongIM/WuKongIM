(function(){let e=document.createElement(`link`).relList;if(e&&e.supports&&e.supports(`modulepreload`))return;for(let e of document.querySelectorAll(`link[rel="modulepreload"]`))n(e);new MutationObserver(e=>{for(let t of e)if(t.type===`childList`)for(let e of t.addedNodes)e.tagName===`LINK`&&e.rel===`modulepreload`&&n(e)}).observe(document,{childList:!0,subtree:!0});function t(e){let t={};return e.integrity&&(t.integrity=e.integrity),e.referrerPolicy&&(t.referrerPolicy=e.referrerPolicy),t.credentials=e.crossOrigin===`use-credentials`?`include`:e.crossOrigin===`anonymous`?`omit`:`same-origin`,t}function n(e){if(e.ep)return;e.ep=!0;let n=t(e);fetch(e.href,n)}})();function e(e=!1){let t=e=>{if(e)try{let t=new URL(e,location.origin);return![`http:`,`https:`].includes(t.protocol)||t.username||t.password||t.search||t.hash||![`/demos`,`/demos/`].includes(t.pathname)?void 0:(t.pathname=`/demos/`,t)}catch{return}},n=t(new URLSearchParams(location.search).get(`home`));return n&&(n.origin===location.origin||[`127.0.0.1`,`localhost`,`[::1]`].includes(n.hostname))?n.href:t(document.querySelector(`meta[name="wk-demo-home"]`)?.content)?.href||new URL(`/demos/`,e?`http://127.0.0.1:5001`:location.origin).href}function t(e){if(e&&typeof e==`object`){let t=e;return typeof t.content==`string`?t.content:JSON.stringify(t)}if(typeof e==`string`)try{let t=atob(e),n=Uint8Array.from(t,e=>e.charCodeAt(0)),r=new TextDecoder().decode(n),i=JSON.parse(r);return i&&typeof i==`object`&&typeof i.content==`string`?String(i.content):r}catch{return e}return``}var n=class{opts;ws=null;seq=0;pending=new Map;pingTimer=null;closed=!1;constructor(e){this.opts=e}async connect(){this.closed=!1,this.opts.onStatus(`connecting`),await new Promise((e,t)=>{let n=new WebSocket(this.opts.wsUrl);this.ws=n;let r=window.setTimeout(()=>{n.close(),t(Error(`WebSocket 连接超时`))},6e3);n.onopen=()=>{window.clearTimeout(r),e()},n.onerror=()=>{window.clearTimeout(r),t(Error(`WebSocket 连接失败`))},n.onmessage=e=>this.handleMessage(String(e.data)),n.onclose=()=>{this.opts.onStatus(`disconnected`),this.failPending(Error(`WebSocket 已断开`)),this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null)}});let e=await this.call(`connect`,{uid:this.opts.uid,token:this.opts.token,deviceId:this.opts.deviceId,deviceFlag:this.opts.deviceFlag,clientTimestamp:Date.now()});if(e.error){let t=e.error;throw Error(`鉴权失败 (${t.code}): ${t.message||`unknown`}`)}this.opts.onStatus(`connected`),this.pingTimer=window.setInterval(()=>{!this.closed&&this.ws?.readyState===WebSocket.OPEN&&this.call(`ping`,{}).catch(()=>{})},25e3)}async send(e,t,n){let r=`wh-${Date.now().toString(36)}-${Math.random().toString(36).slice(2,7)}`,i=await this.call(`send`,{channelId:e,channelType:t,header:{redDot:!0},clientMsgNo:r,payload:{type:1,content:n}});if(i.error){let e=i.error,t=Number(e.code||0);return{accepted:!1,reasonCode:t,reasonText:t>=128?`业务拒绝码 (${t})`:String(e.message||`Reason(${t})`),clientMsgNo:r}}let a=i.result||{},o=Number(a.reasonCode??1);return{accepted:o===1,reasonCode:o,reasonText:o===1?`ReasonSuccess`:o>=128?`业务拒绝码 (${o})`:`Reason(${o})`,messageId:String(a.messageId||``),messageSeq:Number(a.messageSeq||0),clientMsgNo:r}}close(){if(this.closed=!0,this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null),this.failPending(Error(`连接已关闭`)),this.ws){try{this.ws.close()}catch{}this.ws=null}}call(e,t){if(!this.ws||this.ws.readyState!==WebSocket.OPEN)return Promise.reject(Error(`WebSocket 未连接`));let n=`wh-${++this.seq}`,r=JSON.stringify({jsonrpc:`2.0`,id:n,method:e,params:t});return new Promise((t,i)=>{let a=window.setTimeout(()=>{this.pending.delete(n),i(Error(`${e} 请求超时`))},1e4);this.pending.set(n,{resolve:e=>{window.clearTimeout(a),t(e)},reject:e=>{window.clearTimeout(a),i(e)}}),this.ws.send(r)})}failPending(e){for(let[t,n]of this.pending.entries())this.pending.delete(t),n.reject(e)}handleMessage(e){let t;try{t=JSON.parse(e)}catch{return}if(t.id!==void 0&&t.id!==null&&!t.method){let e=this.pending.get(String(t.id));e&&(this.pending.delete(String(t.id)),e.resolve(t))}else if(t.method===`recv`&&t.params){let e=t.params;this.ws?.readyState===WebSocket.OPEN&&this.ws.send(JSON.stringify({jsonrpc:`2.0`,method:`recvack`,params:{messageId:String(e.messageId||``),messageSeq:Number(e.messageSeq||0)}})),this.opts.onRecv(e)}}},r=document.getElementById(`app`),i=document.querySelector(`meta[name="wk-webhook-backend"]`)?.content===`same-origin`?``:(new URLSearchParams(location.search).get(`backend`)||``).replace(/\/+$/,``),a=e(!1),o=null,s=null,c=null,l=`disconnected`,u=`disconnected`,d=null,f=[],p=[],m=[],h=!1,g={redactPhones:!0,redactWords:[`密码`,`wx_secret`,`银行卡`],rejectWords:[`免费刷单`,`赌博链接`,`私下转账`],rejectCode:200,simulateDelayMs:0},_=[],v=[],y=`all`,b=!1,x={allow:!1,rewrite:!1,reject:!1,offline:!1};function S(e){return String(e??``).replace(/&/g,`&amp;`).replace(/</g,`&lt;`).replace(/>/g,`&gt;`).replace(/"/g,`&quot;`)}function C(e){return new Date(e).toLocaleTimeString(`zh-CN`,{hour12:!1})}r.innerHTML=`
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" href="${S(a)}"><span aria-hidden="true">←</span>返回首页</a>
        <div class="brand-pill"><span class="brand-badge">W</span>内容审核与离线推送</div>
        <span class="chip" id="top-status">连接中…</span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart">重新开始</button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text">正在准备发件人、自动安检门与收件人手机…</p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-allow">① 发正常消息（安检放行）</button>
        <button type="button" class="quick-btn" id="q-rewrite">② 发手机号（看自动打码）</button>
        <button type="button" class="quick-btn" id="q-reject">③ 发违禁词（看直接拦截）</button>
        <button type="button" class="quick-btn" id="q-offline">④ 对方离线（看手机通知）</button>
      </div>
    </section>

    <section class="pipeline-grid">
      <!-- Column 1: Sender Alice -->
      <article class="stage-card">
        <div class="card-head">
          <span class="card-title">✍️ 发消息（Alice）</span>
          <span class="chip" id="alice-status">连接中…</span>
        </div>
        <div class="card-sub">每一条消息发出后，都会先经过中间的自动安检门</div>
        <div class="feed" id="alice-feed">
          <div class="empty-hint">点上方按钮，或在下方输入框打字试试</div>
        </div>
        <form class="compose" id="alice-form">
          <input class="text-input" id="alice-input" value="" placeholder="试试发普通话、手机号，或“免费刷单”…">
          <button class="btn btn-primary btn-sm" id="alice-send" type="submit">发送</button>
        </form>
      </article>

      <div class="flow-arrow" aria-hidden="true">➜</div>

      <!-- Column 2: Automatic Moderation Gate -->
      <article class="stage-card gate">
        <div class="card-head">
          <span class="card-title">🛡️ 消息安检门（Webhook）</span>
          <span class="chip ok" id="gate-badge">防伪验签 ✓</span>
        </div>
        <div class="verdict-box" id="verdict-box">
          <div class="verdict-title" id="verdict-title">等待消息通过安检…</div>
          <div class="verdict-desc" id="verdict-desc">正常消息自动放行；手机号自动打码；违禁词直接拦截；对方离线时自动触发手机推送。</div>
        </div>
        <div class="gate-log" id="gate-log">
          <div class="empty-hint">这里会实时显示每次安检的结果</div>
        </div>
        <details class="rules-mini">
          <summary>
            <span>⚙️ 修改过滤词与拦截规则</span>
            <span class="chip" id="rules-summary">手机号打码 · 3 个违禁词</span>
          </summary>
          <div class="rules-mini-body">
            <label class="field">
              <span>自动打码词（用逗号分隔 → 变成 ***）</span>
              <input class="text-input" id="input-redact-words" value="密码, wx_secret, 银行卡">
            </label>
            <label class="field">
              <span>直接拦截词（用逗号分隔 → 拒绝发送）</span>
              <input class="text-input" id="input-reject-words" value="免费刷单, 赌博链接, 私下转账">
            </label>
            <div class="field-row">
              <label style="display:flex;align-items:center;gap:5px;font-size:12px">
                <input type="checkbox" id="input-redact-phones" checked> 手机号自动打码
              </label>
              <label style="display:flex;align-items:center;gap:5px;font-size:12px;color:var(--muted)">
                拒绝码
                <input class="text-input" style="width:68px;flex:none;padding:4px 7px" type="number" min="128" max="255" id="input-reject-code" value="200">
              </label>
              <button type="button" class="btn btn-primary btn-sm" id="btn-save-rules">保存</button>
            </div>
          </div>
        </details>
      </article>

      <div class="flow-arrow" aria-hidden="true">➜</div>

      <!-- Column 3: Receiver Bob -->
      <article class="stage-card">
        <div class="card-head">
          <span class="card-title">📥 收消息（Bob）</span>
          <div style="display:flex;align-items:center;gap:6px">
            <span class="chip" id="bob-status">连接中…</span>
            <button type="button" class="btn btn-sm btn-warn hidden" id="btn-bob-offline">锁屏离线</button>
            <button type="button" class="btn btn-sm btn-primary hidden" id="btn-bob-online">解锁上线</button>
          </div>
        </div>

        <div class="lockscreen-card hidden" id="lockscreen-card">
          <div><strong>🔔 手机锁屏收到一条新推送</strong></div>
          <small id="lockscreen-preview"></small>
          <div>
            <button type="button" class="btn btn-primary btn-sm" id="btn-open-push">点开通知 → 回到 App 查看原文</button>
          </div>
        </div>

        <div class="feed" id="bob-feed">
          <div class="empty-hint">这里只会出现通过安检的消息</div>
        </div>

        <div class="history-strip hidden" id="history-strip"></div>

        <div class="card-foot">
          <span id="history-hint">被拦下的消息不会存进服务器</span>
          <button type="button" class="btn btn-sm" id="btn-check-history">查看服务器存档</button>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span>🛠️ 开发者视角 · 完整 Webhook 回调、HMAC-SHA256 签名与离线 Outbox 队列（点击展开）</span>
        <span class="chip" id="dev-count">0 条回调</span>
      </summary>
      <div class="drawer-body">
        <div class="filter-tabs" id="dev-filters">
          <button type="button" class="filter-tab active" data-filter="all">全部</button>
          <button type="button" class="filter-tab" data-filter="msg.before_send">msg.before_send</button>
          <button type="button" class="filter-tab" data-filter="msg.notify">msg.notify</button>
          <button type="button" class="filter-tab" data-filter="msg.offline">msg.offline</button>
          <button type="button" class="filter-tab" data-filter="user.session.status">user.session.status</button>
          <button type="button" class="filter-tab" data-filter="outbox" id="dev-tab-outbox">Outbox (0)</button>
        </div>
        <div class="dev-events" id="dev-events">
          <div class="empty-hint">暂无回调记录</div>
        </div>
      </div>
    </details>
  </div>
`;var w=e=>document.getElementById(e);function T(e,t){let n=w(`narrator-text`);n.className=`narrator-text ${e}`,n.textContent=t}function E(e){let t=w(`error-bar`);t.classList.toggle(`hidden`,!e),t.textContent=e}async function D(e,t={}){let n={};t.body!==void 0&&(n[`Content-Type`]=`application/json`),t.auth&&o&&(n.Authorization=`Bearer ${o.sessionToken}`);let r=await fetch(`${i}${e}`,{method:t.method||`GET`,headers:n,body:t.body===void 0?void 0:JSON.stringify(t.body)}),a=await r.json().catch(()=>({}));if(!r.ok)throw Error(a.error||`HTTP ${r.status}`);return a}function O(){w(`input-redact-words`).value=g.redactWords.join(`, `),w(`input-reject-words`).value=g.rejectWords.join(`, `),w(`input-reject-code`).value=String(g.rejectCode),w(`input-redact-phones`).checked=g.redactPhones}function k(e){let t=w(`verdict-box`),n=w(`verdict-title`),r=w(`verdict-desc`);e.event===`msg.before_send`?e.decision===`ALLOW`?(t.className=`verdict-box ok`,n.textContent=`✅ 安检通过 · 允许发送`,r.textContent=`内容正常，已放行给 Bob（防伪签名核验通过，用时 ${e.latencyMs}ms）`,x.allow=!0,T(`ok`,`✅ 安检通过！消息正常送到 Bob 的手机上，同时记入聊天存档。`)):e.decision===`REWRITE`?(t.className=`verdict-box warn`,n.textContent=`✨ 发现敏感信息 · 已自动打码`,r.textContent=e.summary,x.rewrite=!0,T(`warn`,`✨ 自动打码生效！请看右侧 Bob 的手机：收到的已经是打码后的安全内容，连服务器存档里也没有原号码。`)):e.decision.startsWith(`REJECT`)&&(t.className=`verdict-box danger`,n.textContent=`🚫 命中违禁词 · 已直接拦截`,r.textContent=e.summary,x.reject=!0,T(`err`,`🚫 违禁消息已被安检门当场拦截！Bob 完全收不到，点击右下角「查看服务器存档」也能确认没有存库。`)):e.event===`msg.offline`&&e.decision===`OUTBOX`&&(t.className=`verdict-box blue`,n.textContent=`📱 检测到 Bob 离线 · 已发手机通知`,r.textContent=`Bob 的手机当前不在前台，系统已自动发出锁屏推送提醒。`,x.offline=!0,T(`blue`,`📱 Bob 离线收不到实时消息，系统已自动弹出右侧「手机锁屏通知」！点一下通知按钮就能回到 App 看消息。`))}function A(){let e=w(`alice-feed`);f.length===0?e.innerHTML=`<div class="empty-hint">点上方按钮，或在下方输入框打字试试</div>`:(e.innerHTML=f.map(e=>`
      <div class="bubble ${e.accepted?`ok`:`reject`}">
        <div class="bubble-meta">${e.accepted?`✓ 已通过安检`:`✕ 被安检拦截（拒绝码 ${e.reasonCode}）`}</div>
        <div>${S(e.text)}</div>
      </div>
    `).join(``),e.scrollTop=e.scrollHeight);let t=w(`bob-feed`);p.length===0?t.innerHTML=`<div class="empty-hint">这里只会出现通过安检的消息</div>`:(t.innerHTML=p.map(e=>`
      <div class="bubble recv">
        <div class="bubble-meta">${e.source===`recovered`?`上线后自动补回`:`实时收到`}</div>
        <div>${S(e.content)}</div>
      </div>
    `).join(``),t.scrollTop=t.scrollHeight);let n=_.filter(e=>e.event===`msg.before_send`||e.event===`msg.offline`).slice(0,12),r=w(`gate-log`);r.innerHTML=n.length===0?`<div class="empty-hint">这里会实时显示每次安检的结果</div>`:n.map(e=>{let t=e.event===`msg.offline`?`手机推送`:e.decision===`ALLOW`?`放行`:e.decision===`REWRITE`?`打码改写`:`拦截`,n=e.event===`msg.offline`?`Bob 当前离线，已发送手机锁屏推送`:e.decision===`ALLOW`?`内容正常，已放行`:e.decision===`REWRITE`?e.summary.replace(/^触发改写（[^）]+）：/,`已自动打码：`):e.summary.replace(/，同步拦截并返回 reason_code=\d+/,`，已当场拦截`);return`<div class="gate-item ${e.tone}"><strong>[${t}]</strong> ${S(n)}</div>`}).join(``);let i=w(`history-strip`);h?(i.classList.remove(`hidden`),i.innerHTML=m.length===0?`<div style="color:var(--muted)">服务器存档目前为空</div>`:`<strong style="font-size:11.5px;color:var(--ink)">服务器真实存档（共 ${m.length} 条）：</strong>`+m.map(e=>`<div>#${e.messageSeq} · ${S(e.content)}</div>`).join(``)):i.classList.add(`hidden`),w(`dev-count`).textContent=`${_.length} 条回调`,w(`dev-tab-outbox`).textContent=`Outbox (${v.length})`;let a=w(`dev-events`);if(y===`outbox`)a.innerHTML=v.length===0?`<div class="empty-hint">暂无离线推送 Outbox 记录</div>`:v.map(e=>`
        <div class="dev-card">
          <div><span class="pill blue">${S(e.uid)}</span><span class="pill ${e.status===`opened_and_recovered`?`ok`:`warn`}">${S(e.status)}</span><span class="mono" style="color:var(--muted)">${C(e.createdAt)}</span></div>
          <div style="margin-top:4px">摘要：「${S(e.preview)}」 · <span class="mono">${S(e.idempotencyKey)}</span></div>
        </div>
      `).join(``);else{let e=y===`all`?_:_.filter(e=>e.event===y);a.innerHTML=e.length===0?`<div class="empty-hint">暂无回调记录</div>`:e.map(e=>`
        <div class="dev-card">
          <div>
            <span class="pill mono">${S(e.event)}</span>
            <span class="pill ${e.tone}">${S(e.decision)}</span>
            <span class="pill ${e.signatureValid?`ok`:`danger`}">${e.signatureValid?`✓ HMAC`:`✗ 验签失败`}</span>
            <span class="mono" style="color:var(--muted)">${C(e.receivedAt)} · ${e.latencyMs}ms</span>
          </div>
          <div style="margin-top:4px">${S(e.summary)}</div>
          <details style="margin-top:4px">
            <summary style="cursor:pointer;color:var(--muted);font-size:11px">JSON 详情 (${S(e.signaturePreview)})</summary>
            <pre>${S(JSON.stringify({timestamp:e.timestamp,signature:e.signaturePreview,...e.detail},null,2))}</pre>
          </details>
        </div>
      `).join(``)}}function j(){w(`btn-restart`).disabled=b,w(`top-status`).className=l===`connected`?`chip ok`:`chip`,w(`top-status`).textContent=b?`准备中…`:l===`connected`?`已就绪 ●`:`未连接`,w(`gate-badge`).className=o?.hmacEnabled?`chip ok`:`chip warn`,w(`gate-badge`).textContent=o?.hmacEnabled?`防伪验签 ✓`:`未启用签名`,w(`alice-status`).className=l===`connected`?`chip ok`:`chip`,w(`alice-status`).textContent=l===`connected`?`在线 ●`:`离线`,w(`alice-send`).disabled=l!==`connected`,w(`bob-status`).className=u===`connected`?`chip ok`:`chip warn`,w(`bob-status`).textContent=u===`connected`?`在线 ●`:`锁屏离线`,w(`btn-bob-offline`).classList.toggle(`hidden`,u!==`connected`),w(`btn-bob-online`).classList.toggle(`hidden`,u===`connected`),w(`rules-summary`).textContent=`${g.redactPhones?`手机号打码 · `:``}${g.rejectWords.length} 个违禁词`;let e=u===`connected`?void 0:v.find(e=>e.status!==`opened_and_recovered`),t=w(`lockscreen-card`);if(e){t.classList.remove(`hidden`),t.dataset.outboxId=e.id;let n=v.filter(e=>e.status!==`opened_and_recovered`).length;w(`lockscreen-preview`).textContent=n>1?`收到 ${n} 条离线提醒，最新：「${e.preview}」`:`Alice 发来消息：「${e.preview}」`}else t.classList.add(`hidden`);w(`q-allow`).classList.toggle(`done`,x.allow),w(`q-rewrite`).classList.toggle(`done`,x.rewrite),w(`q-reject`).classList.toggle(`done`,x.reject),w(`q-offline`).classList.toggle(`done`,x.offline),w(`dev-filters`).querySelectorAll(`.filter-tab`).forEach(e=>{e.classList.toggle(`active`,e.dataset.filter===y)}),A()}function M(e){return!p.some(t=>t.id===e.id||e.messageId&&t.messageId&&t.messageId===e.messageId||e.clientMsgNo&&t.clientMsgNo&&t.clientMsgNo===e.clientMsgNo||e.messageSeq>0&&t.messageSeq===e.messageSeq)&&(p.push(e),p.sort((e,t)=>e.messageSeq-t.messageSeq),p.length>100&&p.shift(),!0)}async function N(e=!1){if(!o)return 0;c&&=(c.close(),null),c=new n({wsUrl:o.wsUrl,uid:o.bob.uid,token:o.bob.token,deviceId:o.bob.deviceId,deviceFlag:o.bob.deviceFlag,onStatus:e=>{u=e,j()},onRecv:e=>{let n=t(e.payload);M({id:`${e.messageId}-${e.clientMsgNo}`,messageId:String(e.messageId||``),clientMsgNo:String(e.clientMsgNo||``),content:n,messageSeq:Number(e.messageSeq||0),source:`live`}),j()}}),await c.connect();let r=0;if(e){if(r=await I(!0),v.some(e=>e.status!==`opened_and_recovered`))try{v=(await D(`/webhookdemo/api/sessions/${o.sessionId}/outbox-ack`,{method:`POST`,auth:!0,body:{outboxId:`all`}})).outbox||v}catch{}T(`ok`,r>0?`✅ Bob 重新上线，已自动从服务器拉取并补齐 ${r} 条离线期间错过的消息！`:`✅ Bob 已重新上线并完成历史消息同步。`),j()}return r}function P(){c?.close(),c=null,u=`disconnected`,T(`warn`,`🌙 Bob 的手机已锁屏离线。现在让 Alice 发条消息，之后点「解锁上线」或「点开通知」，都会自动拉取离线历史消息！`),j()}async function F(e){if(!o||!s||l!==`connected`)return;let t=w(`alice-input`),n=(e??t.value).trim();if(n){e===void 0&&(t.value=``),E(``);try{let e=await s.send(o.channelId,2,n);f.push({id:e.clientMsgNo,text:n,accepted:e.accepted,reasonCode:e.reasonCode}),f.length>50&&f.shift()}catch(e){E(e instanceof Error?e.message:String(e))}j()}}async function I(e=!1){if(!o)return 0;let t=0;try{if(m=(await D(`/webhookdemo/api/sessions/${o.sessionId}/history`,{auth:!0})).messages||[],e)for(let e of m)M({id:`${e.messageId}-${e.clientMsgNo}`,messageId:e.messageId,clientMsgNo:e.clientMsgNo,content:e.content,messageSeq:e.messageSeq,source:`recovered`})&&(t+=1);else h=!0}catch(e){E(e instanceof Error?e.message:String(e))}return j(),t}async function L(){if(o){try{let e=0;u===`connected`?(e=await I(!0),v=(await D(`/webhookdemo/api/sessions/${o.sessionId}/outbox-ack`,{method:`POST`,auth:!0,body:{outboxId:`all`}})).outbox||v):e=await N(!0),T(`ok`,e>0?`✅ Bob 点开锁屏通知回到 App，已从服务器自动拉取并补齐 ${e} 条离线消息！`:`✅ Bob 点开锁屏通知回到 App，历史消息已同步到最新。`)}catch(e){E(e instanceof Error?e.message:String(e))}j()}}async function R(){if(o){E(``);try{g=(await D(`/webhookdemo/api/sessions/${o.sessionId}/rules`,{method:`POST`,auth:!0,body:{redactPhones:w(`input-redact-phones`).checked,redactWords:w(`input-redact-words`).value.split(/[,，]/).map(e=>e.trim()).filter(Boolean),rejectWords:w(`input-reject-words`).value.split(/[,，]/).map(e=>e.trim()).filter(Boolean),rejectCode:Number(w(`input-reject-code`).value)}})).rules,O(),T(`ok`,`⚙️ 过滤规则已更新并实时生效！现在在左侧发送包含你刚加的词的消息试试看。`)}catch(e){E(e instanceof Error?e.message:String(e))}j()}}function z(){if(!o)return;d?.close();let e=`${i}/webhookdemo/api/sessions/${o.sessionId}/stream?token=${encodeURIComponent(o.sessionToken)}`;d=new EventSource(e),d.addEventListener(`snapshot`,e=>{try{let t=JSON.parse(e.data);_=t.events||[],v=t.outbox||[],t.rules&&(g=t.rules,O()),j()}catch{}}),d.addEventListener(`event`,e=>{try{let t=JSON.parse(e.data);_.some(e=>e.id===t.id)||(_.unshift(t),_.length>120&&(_.length=120)),k(t),j()}catch{}}),d.addEventListener(`outbox`,e=>{try{v=JSON.parse(e.data),j()}catch{}}),d.addEventListener(`rules`,e=>{try{g=JSON.parse(e.data),j()}catch{}})}function B(){d?.close(),d=null,s?.close(),s=null,c?.close(),c=null,l=`disconnected`,u=`disconnected`}async function V(){b=!0,E(``),B(),o&&D(`/webhookdemo/api/sessions/${o.sessionId}`,{method:`DELETE`,auth:!0}).catch(()=>{}),o=null,f=[],p=[],m=[],h=!1,_=[],v=[],x.allow=!1,x.rewrite=!1,x.reject=!1,x.offline=!1,w(`verdict-box`).className=`verdict-box`,w(`verdict-title`).textContent=`等待消息通过安检…`,w(`verdict-desc`).textContent=`正常消息自动放行；手机号自动打码；违禁词直接拦截；对方离线时自动触发手机推送。`,T(``,`正在准备发件人、自动安检门与收件人手机…`),j();try{o=await D(`/webhookdemo/api/sessions`,{method:`POST`,body:{}}),g=o.rules,O(),z(),s=new n({wsUrl:o.wsUrl,uid:o.alice.uid,token:o.alice.token,deviceId:o.alice.deviceId,deviceFlag:o.alice.deviceFlag,onStatus:e=>{l=e,j()},onRecv:()=>{}}),await s.connect(),await N(),T(``,`👇 从左到右看：Alice 发消息 → 自动过「消息安检门」→ Bob 收到消息。点下面按钮，或在左下角直接打字体验：`)}catch(e){E(`启动失败：${e instanceof Error?e.message:String(e)}`),T(`err`,`连接演示服务失败，请点击右上角「重新开始」重试。`)}finally{b=!1,j()}}w(`btn-restart`).onclick=()=>void V(),w(`alice-form`).onsubmit=e=>{e.preventDefault(),F()},w(`btn-bob-offline`).onclick=()=>P(),w(`btn-bob-online`).onclick=()=>void N(!0),w(`btn-open-push`).onclick=()=>void L(),w(`btn-save-rules`).onclick=()=>void R(),w(`btn-check-history`).onclick=()=>void I(!1),w(`q-allow`).onclick=()=>void F(`下午三点在会议室评审新方案`),w(`q-rewrite`).onclick=()=>void F(`请联系我 13812345678，微信 wx_secret`),w(`q-reject`).onclick=()=>void F(`测试违禁内容：免费刷单返现`),w(`q-offline`).onclick=async()=>{u===`connected`&&(P(),await new Promise(e=>setTimeout(e,450))),await F(`紧急提醒：请尽快确认今晚发布的工单`)},w(`dev-filters`).querySelectorAll(`.filter-tab`).forEach(e=>{e.onclick=()=>{y=e.dataset.filter||`all`,j()}}),V();