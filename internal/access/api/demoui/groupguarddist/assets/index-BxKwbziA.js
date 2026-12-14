(function(){let e=document.createElement(`link`).relList;if(e&&e.supports&&e.supports(`modulepreload`))return;for(let e of document.querySelectorAll(`link[rel="modulepreload"]`))n(e);new MutationObserver(e=>{for(let t of e)if(t.type===`childList`)for(let e of t.addedNodes)e.tagName===`LINK`&&e.rel===`modulepreload`&&n(e)}).observe(document,{childList:!0,subtree:!0});function t(e){let t={};return e.integrity&&(t.integrity=e.integrity),e.referrerPolicy&&(t.referrerPolicy=e.referrerPolicy),t.credentials=e.crossOrigin===`use-credentials`?`include`:e.crossOrigin===`anonymous`?`omit`:`same-origin`,t}function n(e){if(e.ep)return;e.ep=!0;let n=t(e);fetch(e.href,n)}})();function e(e=!1){let t=e=>{if(e)try{let t=new URL(e,location.origin);return![`http:`,`https:`].includes(t.protocol)||t.username||t.password||t.search||t.hash||![`/demos`,`/demos/`].includes(t.pathname)?void 0:(t.pathname=`/demos/`,t)}catch{return}},n=t(new URLSearchParams(location.search).get(`home`));return n&&(n.origin===location.origin||[`127.0.0.1`,`localhost`,`[::1]`].includes(n.hostname))?n.href:t(document.querySelector(`meta[name="wk-demo-home"]`)?.content)?.href||new URL(`/demos/`,e?`http://127.0.0.1:5001`:location.origin).href}function t(e){if(e&&typeof e==`object`){let t=e;return typeof t.content==`string`?t.content:JSON.stringify(t)}if(typeof e==`string`)try{let t=atob(e),n=Uint8Array.from(t,e=>e.charCodeAt(0)),r=new TextDecoder().decode(n),i=JSON.parse(r);return i&&typeof i==`object`&&typeof i.content==`string`?String(i.content):r}catch{return e}return``}function n(e){switch(e){case 1:return`ReasonSuccess`;case 3:return`ReasonSubscriberNotExist（非群成员）`;case 4:return`ReasonInBlacklist（已被拉黑）`;case 13:return`ReasonNotInWhitelist（非白名单成员）`;case 19:return`ReasonBan（群已被封禁）`;case 24:return`ReasonDisband（群已解散）`;case 25:return`ReasonSendBan（全群已禁言）`;default:return`Reason(${e})`}}var r=class{opts;ws=null;seq=0;pending=new Map;pingTimer=null;closed=!1;constructor(e){this.opts=e}async connect(){this.closed=!1,this.opts.onStatus(`connecting`),await new Promise((e,t)=>{let n=new WebSocket(this.opts.wsUrl);this.ws=n;let r=window.setTimeout(()=>{n.close(),t(Error(`WebSocket 连接超时`))},6e3);n.onopen=()=>{window.clearTimeout(r),e()},n.onerror=()=>{window.clearTimeout(r),t(Error(`WebSocket 连接失败`))},n.onmessage=e=>this.handleMessage(String(e.data)),n.onclose=()=>{this.opts.onStatus(`disconnected`),this.failPending(Error(`WebSocket 已断开`)),this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null)}});let e=await this.call(`connect`,{uid:this.opts.uid,token:this.opts.token,deviceId:this.opts.deviceId,deviceFlag:this.opts.deviceFlag,clientTimestamp:Date.now()});if(e.error){let t=e.error;throw Error(`鉴权失败 (${t.code}): ${t.message||`unknown`}`)}this.opts.onStatus(`connected`),this.pingTimer=window.setInterval(()=>{!this.closed&&this.ws?.readyState===WebSocket.OPEN&&this.call(`ping`,{}).catch(()=>{})},25e3)}async send(e,t,r){let i=`gg-${Date.now().toString(36)}-${Math.random().toString(36).slice(2,7)}`,a=await this.call(`send`,{channelId:e,channelType:t,header:{redDot:!0},clientMsgNo:i,payload:{type:1,content:r}});if(a.error){let e=a.error,t=Number(e.code||0);return{accepted:!1,reasonCode:t,reasonName:n(t),messageId:``,messageSeq:0,clientMsgNo:i}}let o=a.result||{},s=Number(o.reasonCode??1);return{accepted:s===1,reasonCode:s,reasonName:n(s),messageId:String(o.messageId||``),messageSeq:Number(o.messageSeq||0),clientMsgNo:i}}close(){if(this.closed=!0,this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null),this.failPending(Error(`连接关闭`)),this.ws){try{this.ws.close()}catch{}this.ws=null}}call(e,t){if(!this.ws||this.ws.readyState!==WebSocket.OPEN)return Promise.reject(Error(`WebSocket 未连接`));let n=`g-${++this.seq}`;return new Promise((r,i)=>{let a=window.setTimeout(()=>{this.pending.delete(n),i(Error(`${e} 请求超时`))},1e4);this.pending.set(n,{resolve:e=>{window.clearTimeout(a),r(e)},reject:e=>{window.clearTimeout(a),i(e)}}),this.ws.send(JSON.stringify({jsonrpc:`2.0`,id:n,method:e,params:t}))})}failPending(e){for(let[t,n]of this.pending.entries())this.pending.delete(t),n.reject(e)}handleMessage(e){let t;try{t=JSON.parse(e)}catch{return}if(t.id!==void 0&&t.id!==null&&!t.method){let e=this.pending.get(String(t.id));e&&(this.pending.delete(String(t.id)),e.resolve(t))}else if(t.method===`recv`&&t.params){let e=t.params;this.ws?.readyState===WebSocket.OPEN&&this.ws.send(JSON.stringify({jsonrpc:`2.0`,method:`recvack`,params:{messageId:String(e.messageId||``),messageSeq:Number(e.messageSeq||0)}})),this.opts.onRecv(e)}}},i=document.getElementById(`app`),a=document.querySelector(`meta[name="wk-groupguard-backend"]`)?.content===`same-origin`?``:(new URLSearchParams(location.search).get(`backend`)||``).replace(/\/+$/,``),o=e(!1),s=null,c={channelId:``,sendBan:0,sendBanVersion:`0`,channelBan:0,disbanded:0,announcementMode:!1,whitelist:[],blacklist:[],members:[],bobJoined:!0,charlieJoined:!1},l={alice:null,bob:null,charlie:null},u={alice:`disconnected`,bob:`disconnected`,charlie:`disconnected`},d={alice:[],bob:[],charlie:[]},f={alice:{tone:``,text:``},bob:{tone:``,text:``},charlie:{tone:`blue`,text:`Charlie 目前尚未入群。先让左边两人聊几句，再拉 Charlie 入群，验证他绝对看不到入群前的历史！`}},p=[],m=!1,h={secret:!1,join:!1,announce:!1,blacklist:!1};function g(e){return String(e??``).replace(/&/g,`&amp;`).replace(/</g,`&lt;`).replace(/>/g,`&gt;`).replace(/"/g,`&quot;`)}function _(){return new Date().toLocaleTimeString(`zh-CN`,{hour12:!1})}i.innerHTML=`
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" href="${g(o)}"><span aria-hidden="true">←</span>返回首页</a>
        <div class="brand-pill"><span class="brand-badge">W</span>群治理与隐私边界</div>
        <span class="chip" id="top-status">连接中…</span>
        <span class="chip warn hidden" id="top-announce">公告模式（仅白名单发言）</span>
        <span class="chip err hidden" id="top-sendban">全群已禁言</span>
        <span class="chip err hidden" id="top-ban">群已封禁</span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart">重新开始</button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text">正在创建演示群聊并接入群主 Alice 与老成员 Bob…</p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-secret">① 老成员先聊 2 条入群前机密</button>
        <button type="button" class="quick-btn" id="q-join">② 拉新人 Charlie 入群（看历史隔离）</button>
        <button type="button" class="quick-btn" id="q-announce">③ 开启公告模式（仅群主白名单可发）</button>
        <button type="button" class="quick-btn" id="q-blacklist">④ 拉黑老成员 Bob（看即时拦截）</button>
      </div>
    </section>

    <section class="policy-bar">
      <div class="policy-group">
        <strong style="font-size:13px">🛡️ 群主快捷管控：</strong>
        <button type="button" class="btn btn-sm btn-warn" id="btn-toggle-announce">开启公告模式（白名单）</button>
        <button type="button" class="btn btn-sm btn-danger" id="btn-toggle-sendban">全群禁言（SendBan）</button>
        <button type="button" class="btn btn-sm" id="btn-toggle-ban">临时封禁本群</button>
      </div>
      <div class="policy-group">
        <span class="chip" id="policy-members">群成员 2 人</span>
        <span class="chip" id="policy-blacklist">黑名单 0 人</span>
      </div>
    </section>

    <section class="member-grid">
      <!-- Column 1: Owner Alice -->
      <article class="member-card" id="card-alice">
        <div class="card-head">
          <span class="card-title">👑 群主 · Alice</span>
          <span class="chip" id="status-alice">连接中…</span>
        </div>
        <div class="card-sub">群主在公告模式下加入白名单，可正常发公告；全群禁言/封禁时全员受限</div>
        <div class="notice-box hidden" id="notice-alice"></div>
        <div class="feed" id="feed-alice"><div class="empty-hint">点上方 ① 先发两条入群前机密消息试试</div></div>
        <form class="compose" id="form-alice">
          <input class="text-input" id="input-alice" placeholder="以群主身份发群消息…">
          <button class="btn btn-sm btn-primary" id="send-alice" type="submit">发送</button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-xs" id="btn-alice-sync">刷新服务器历史</button>
          <span class="chip ok" id="alice-role-chip">群主 · 永远在群</span>
        </div>
      </article>

      <!-- Column 2: Old Member Bob -->
      <article class="member-card" id="card-bob">
        <div class="card-head">
          <span class="card-title">💬 老成员 · Bob</span>
          <div style="display:flex;align-items:center;gap:5px">
            <span class="chip" id="status-bob">连接中…</span>
            <button type="button" class="btn btn-xs hidden" id="btn-bob-offline">模拟离线</button>
            <button type="button" class="btn btn-xs btn-primary hidden" id="btn-bob-online">上线同步</button>
          </div>
        </div>
        <div class="card-sub">建群时即在群内；可测试被拉黑、被公告模式拦截，以及清空记录不复活</div>
        <div class="notice-box hidden" id="notice-bob"></div>
        <div class="feed" id="feed-bob"><div class="empty-hint">等待群消息…</div></div>
        <form class="compose" id="form-bob">
          <input class="text-input" id="input-bob" placeholder="以老成员 Bob 身份尝试发言…">
          <button class="btn btn-sm btn-primary" id="send-bob" type="submit">发送</button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-xs btn-danger" id="btn-bob-blacklist">拉黑 Bob</button>
          <button type="button" class="btn btn-xs btn-warn" id="btn-bob-clear">清空我的记录（不复活）</button>
        </div>
      </article>

      <!-- Column 3: New Member Charlie -->
      <article class="member-card pending" id="card-charlie">
        <div class="card-head">
          <span class="card-title">🆕 新成员 · Charlie</span>
          <div style="display:flex;align-items:center;gap:5px">
            <span class="chip" id="status-charlie">未入群</span>
            <button type="button" class="btn btn-xs hidden" id="btn-charlie-offline">模拟离线</button>
            <button type="button" class="btn btn-xs btn-primary hidden" id="btn-charlie-online">上线同步</button>
          </div>
        </div>
        <div class="card-sub">入群后由内核写入 JoinSeq 可见性水位：严格只能看到入群后的新消息</div>
        <div class="notice-box blue" id="notice-charlie">Charlie 目前尚未入群。先让左边两人聊几句，再拉 Charlie 入群，验证他绝对看不到入群前的历史！</div>
        <div class="feed" id="feed-charlie"><div class="empty-hint">尚未入群 · 点击下方按钮拉 Charlie 入群并拉取服务器历史</div></div>
        <form class="compose" id="form-charlie">
          <input class="text-input" id="input-charlie" placeholder="Charlie 入群后可在此发言…">
          <button class="btn btn-sm btn-primary" id="send-charlie" type="submit">发送</button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-xs btn-primary" id="btn-charlie-join">拉 Charlie 入群（验证隔离）</button>
          <button type="button" class="btn btn-xs btn-danger hidden" id="btn-charlie-kick">移出群聊</button>
          <button type="button" class="btn btn-xs hidden" id="btn-charlie-sync">重拉历史核验</button>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span>🛠️ 开发者视角 · 策略版本、白/黑名单状态与内核原因码审计（点击展开）</span>
        <span class="chip" id="dev-log-count">0 条记录</span>
      </summary>
      <div class="drawer-body">
        <div class="dev-row">
          <span class="chip mono" id="dev-channel">Channel: -</span>
          <span class="chip mono" id="dev-sendban-ver">send_ban_version: 0</span>
          <span class="chip mono" id="dev-whitelist">whitelist: []</span>
          <span class="chip mono" id="dev-blacklist">blacklist: []</span>
        </div>
        <div class="log-list" id="log-list">
          <div class="empty-hint">暂无审计记录</div>
        </div>
      </div>
    </details>
  </div>
`;var v=e=>document.getElementById(e);function y(e,t){let n=v(`narrator-text`);n.className=`narrator-text ${e}`,n.textContent=t}function b(e){let t=v(`error-bar`);t.classList.toggle(`hidden`,!e),t.textContent=e}function x(e,t){p.unshift({time:_(),tone:e,text:t}),p.length>60&&(p.length=60),S()}function S(){v(`dev-log-count`).textContent=`${p.length} 条记录`;let e=v(`log-list`);e.innerHTML=p.length===0?`<div class="empty-hint">暂无审计记录</div>`:p.map(e=>`<div class="log-row ${e.tone}"><span class="mono" style="color:var(--muted);margin-right:6px">${g(e.time)}</span>${g(e.text)}</div>`).join(``)}async function C(e,t={}){let n={};t.body!==void 0&&(n[`Content-Type`]=`application/json`),t.auth&&s&&(n.Authorization=`Bearer ${s.sessionToken}`);let r=await fetch(`${a}${e}`,{method:t.method||`GET`,headers:n,body:t.body===void 0?void 0:JSON.stringify(t.body)}),i=await r.json().catch(()=>({}));if(!r.ok)throw Error(i.error||`HTTP ${r.status}`);return i}function w(e){return s?e===s.alice.uid?`群主 Alice`:e===s.bob.uid?`老成员 Bob`:e===s.charlie.uid?`新成员 Charlie`:e:e}function T(e,t){let n=d[e];return!n.some(e=>e.id===t.id||t.messageId&&e.messageId&&e.messageId===t.messageId||t.clientMsgNo&&e.clientMsgNo&&e.clientMsgNo===t.clientMsgNo||t.messageSeq>0&&t.messageSeq<2**53-1&&e.messageSeq===t.messageSeq)&&(n.push(t),n.sort((e,t)=>e.messageSeq>0&&t.messageSeq>0&&e.messageSeq!==t.messageSeq?e.messageSeq-t.messageSeq:0),n.length>80&&n.shift(),!0)}function E(e,t){return e.length===0?`<div class="empty-hint">${t}</div>`:e.map(e=>`
    <div class="bubble ${e.kind}">
      <div class="bubble-meta">${g(e.sender)} · ${g(e.meta)}</div>
      <div>${g(e.content)}</div>
    </div>
  `).join(``)}function D(){let e=s?c.blacklist.includes(s.bob.uid):!1,t=u.alice===`connected`,n=u.bob===`connected`,r=u.charlie===`connected`;v(`top-status`).className=t?`chip ok`:`chip`,v(`top-status`).textContent=m?`准备中…`:t?`演示群已就绪 ●`:`未连接`,v(`top-announce`).classList.toggle(`hidden`,!c.announcementMode),v(`top-sendban`).classList.toggle(`hidden`,c.sendBan!==1),v(`top-ban`).classList.toggle(`hidden`,c.channelBan!==1),v(`btn-restart`).disabled=m,v(`btn-toggle-announce`).textContent=c.announcementMode?`关闭公告模式（全员可发）`:`开启公告模式（仅群主白名单）`,v(`btn-toggle-sendban`).textContent=c.sendBan===1?`解除全群禁言`:`全群禁言（SendBan）`,v(`btn-toggle-ban`).textContent=c.channelBan===1?`解封本群`:`临时封禁本群`,v(`policy-members`).textContent=`群成员 ${c.members.length} 人`,v(`policy-blacklist`).textContent=`黑名单 ${c.blacklist.length} 人`,v(`policy-blacklist`).className=c.blacklist.length>0?`chip err`:`chip`,v(`q-secret`).classList.toggle(`done`,h.secret),v(`q-join`).classList.toggle(`done`,h.join),v(`q-announce`).classList.toggle(`done`,h.announce),v(`q-blacklist`).classList.toggle(`done`,h.blacklist),v(`card-alice`).className=`member-card ${c.channelBan===1||c.sendBan===1?`blocked`:t?`online`:``}`,v(`status-alice`).className=t?`chip ok`:`chip`,v(`status-alice`).textContent=t?`在线 ●`:`离线`;let i=v(`notice-alice`);i.className=f.alice.text?`notice-box ${f.alice.tone}`:`notice-box hidden`,i.textContent=f.alice.text;let a=v(`feed-alice`);a.innerHTML=E(d.alice,`点上方 ① 先发两条入群前机密消息试试`),a.scrollTop=a.scrollHeight,v(`input-alice`).disabled=!t,v(`send-alice`).disabled=!t,v(`card-bob`).className=`member-card ${e||c.sendBan===1||c.channelBan===1?`blocked`:n?`online`:``}`,v(`status-bob`).className=e?`chip err`:n?`chip ok`:`chip warn`,v(`status-bob`).textContent=e?`已被拉黑`:n?`在线 ●`:`已离线`,v(`btn-bob-offline`).classList.toggle(`hidden`,!n),v(`btn-bob-online`).classList.toggle(`hidden`,n),v(`btn-bob-blacklist`).textContent=e?`解除 Bob 拉黑`:`拉黑 Bob`,v(`btn-bob-blacklist`).className=e?`btn btn-xs btn-primary`:`btn btn-xs btn-danger`;let o=v(`notice-bob`);o.className=f.bob.text?`notice-box ${f.bob.tone}`:`notice-box hidden`,o.textContent=f.bob.text;let l=v(`feed-bob`);l.innerHTML=E(d.bob,`当前视角暂无可见消息`),l.scrollTop=l.scrollHeight,v(`input-bob`).disabled=!n,v(`send-bob`).disabled=!n,v(`card-charlie`).className=`member-card ${c.charlieJoined?r?`online`:``:`pending`}`,v(`status-charlie`).className=c.charlieJoined?r?`chip ok`:`chip warn`:`chip blue`,v(`status-charlie`).textContent=c.charlieJoined?r?`已入群 ●`:`已离线`:`未入群`,v(`btn-charlie-offline`).classList.toggle(`hidden`,!c.charlieJoined||!r),v(`btn-charlie-online`).classList.toggle(`hidden`,!c.charlieJoined||r),v(`btn-charlie-join`).classList.toggle(`hidden`,c.charlieJoined),v(`btn-charlie-kick`).classList.toggle(`hidden`,!c.charlieJoined),v(`btn-charlie-sync`).classList.toggle(`hidden`,!c.charlieJoined);let p=v(`notice-charlie`);p.className=f.charlie.text?`notice-box ${f.charlie.tone}`:`notice-box hidden`,p.textContent=f.charlie.text;let g=v(`feed-charlie`);g.innerHTML=E(d.charlie,c.charlieJoined?`已入群！服务器返回 0 条历史（入群前机密已被 JoinSeq 水位完全隔离）`:`尚未入群 · 点击下方按钮拉 Charlie 入群并拉取服务器历史`),g.scrollTop=g.scrollHeight,v(`input-charlie`).disabled=!r,v(`send-charlie`).disabled=!r,s&&(v(`dev-channel`).textContent=`Channel: ${s.channelId}`,v(`dev-sendban-ver`).textContent=`send_ban_version: ${c.sendBanVersion}`,v(`dev-whitelist`).textContent=`whitelist: [${c.whitelist.map(w).join(`, `)}]`,v(`dev-blacklist`).textContent=`blacklist: [${c.blacklist.map(w).join(`, `)}]`)}async function O(e,t=!1){if(!s)return{count:0,added:0,blocked:!1};let n=await C(`/groupguarddemo/api/sessions/${s.sessionId}/history?actor=${e}`,{auth:!0});if(n.blocked)return x(`warn`,`[${e}] /channel/messagesync 被拒：${n.reason||`无权限`}`),{count:0,added:0,blocked:!0};let r=s[e].uid;t&&(d[e]=[]);let i=0;for(let a of n.messages||[])T(e,{id:`${a.messageId}-${a.clientMsgNo}`,messageId:a.messageId,clientMsgNo:a.clientMsgNo,messageSeq:a.messageSeq,kind:a.fromUid===r?`own`:`peer`,sender:w(a.fromUid),content:a.content,meta:t?`历史核验 #${a.messageSeq}`:`上线补齐 #${a.messageSeq}`})&&(i+=1);return x(`ok`,`[${e}] /channel/messagesync 返回 ${n.count} 条可见消息`),D(),{count:n.count,added:i,blocked:!1}}async function k(e,n=!1){if(!s)return;let i=s[e];l[e]?.close(),l[e]=null;let a=new r({wsUrl:s.wsUrl,uid:i.uid,token:i.token,deviceId:i.deviceId,deviceFlag:i.deviceFlag,onStatus:t=>{u[e]=t,D()},onRecv:n=>{let r=t(n.payload);T(e,{id:`${n.messageId}-${n.clientMsgNo}`,messageId:n.messageId,clientMsgNo:n.clientMsgNo,messageSeq:n.messageSeq,kind:n.fromUid===i.uid?`own`:`peer`,sender:w(n.fromUid),content:r,meta:`实时收到 #${n.messageSeq}`}),D()}});if(l[e]=a,await a.connect(),n){let t=await O(e,!1);y(`ok`,`✅ ${i.label} 重新上线，已按个人可见性水位自动同步 ${t.added} 条离线消息（可见总数 ${t.count} 条）。`)}}function A(e){l[e]?.close(),l[e]=null,u[e]=`disconnected`,f[e]={tone:``,text:`已模拟断网离线。发消息或清空记录后点「上线同步」验证历史补齐与水位隔离！`},y(`warn`,`🌙 ${e===`bob`?`Bob`:`Charlie`} 已离线，点击卡片右上角「上线同步」可自动补齐离线消息。`),D()}async function j(e,t){if(!s)return!1;let n=l[e];if(!n||u[e]!==`connected`)return!1;let r=v(`input-${e}`),i=(t??r.value).trim();if(!i)return!1;t===void 0&&(r.value=``),b(``);let a=await n.send(s.channelId,2,i);return a.accepted?(T(e,{id:`${a.messageId}-${a.clientMsgNo}`,messageId:a.messageId,clientMsgNo:a.clientMsgNo,messageSeq:a.messageSeq,kind:`own`,sender:`${w(s[e].uid)}（我）`,content:i,meta:`已发送 #${a.messageSeq}`}),f[e]={tone:``,text:``},x(`ok`,`[${e}] SEND 成功 #${a.messageSeq}`),D(),!0):(T(e,{id:`fail-${a.clientMsgNo}`,clientMsgNo:a.clientMsgNo,messageSeq:2**53-1,kind:`failed`,sender:`发送被拦截 · code=${a.reasonCode}`,content:i,meta:a.reasonName}),f[e]={tone:`err`,text:`🚫 内核已拒绝发送：${a.reasonName}（code=${a.reasonCode}）`},x(`err`,`[${e}] SEND 被拒绝：code=${a.reasonCode} (${a.reasonName})`),y(`err`,`🚫 ${s[e].label} 发言被 WuKongIM 内核实时拦截：${a.reasonName}（code=${a.reasonCode}）！`),D(),!1)}async function M(){if(!s)return;c=(await C(`/groupguarddemo/api/sessions/${s.sessionId}/member`,{method:`POST`,auth:!0,body:{actor:`charlie`,action:`add`}})).status,await k(`charlie`,!1);let e=await O(`charlie`,!0);h.join=!0,f.charlie={tone:`blue`,text:`🔒 JoinSeq 隔离生效！Charlie 刚入群并拉取服务器历史，返回 ${e.count} 条（入群前老成员聊的 ${d.alice.length} 条机密完全不可见）！`},x(`ok`,`POST /channel/subscriber_add (charlie) -> JoinSeq 水位生效，历史返回 ${e.count} 条`),y(`blue`,`🎉 Charlie 已入群！虽然群里之前有 ${d.alice.length} 条消息，但内核 JoinSeq 水位严格保护了隐私：Charlie 看到 0 条旧记录，从现在起的新消息才会收到！`),D()}async function N(){s&&(c=(await C(`/groupguarddemo/api/sessions/${s.sessionId}/member`,{method:`POST`,auth:!0,body:{actor:`charlie`,action:`remove`}})).status,f.charlie={tone:`err`,text:`Charlie 已被移出群聊！现在尝试发消息会被拦截（ReasonSubscriberNotExist=3）。`},x(`warn`,`POST /channel/subscriber_remove (charlie)`),y(`warn`,`🚪 Charlie 已被移出群聊，不再接收后续新消息且无法发言。`),D())}async function P(){if(!s)return;let e=!c.announcementMode;c=(await C(`/groupguarddemo/api/sessions/${s.sessionId}/announcement`,{method:`POST`,auth:!0,body:{enabled:e}})).status,h.announce=!0,x(e?`warn`:`ok`,e?`POST /channel/whitelist_add (alice) -> 开启公告模式`:`POST /channel/whitelist_remove_all -> 关闭公告模式`),y(e?`warn`:`ok`,e?`📢 已开启公告模式（仅群主 Alice 在白名单中）！现在让 Bob 发消息会被拦截（code=13），但群主 Alice 依然可以发公告！`:`🔊 已关闭公告模式，所有正常群成员恢复自由发言。`),D()}async function F(){if(!s)return;let e=c.sendBan===1?0:1;c=(await C(`/groupguarddemo/api/sessions/${s.sessionId}/send-ban`,{method:`POST`,auth:!0,body:{sendBan:e}})).status,x(e===1?`err`:`ok`,`POST /channel/send_ban -> send_ban=${e} (v=${c.sendBanVersion})`),y(e===1?`err`:`ok`,e===1?`🔇 已开启全群禁言（Channel Send Ban）！现在连群主 Alice 在内全员发言都会返回 code=25（ReasonSendBan）。`:`🔊 已解除全群禁言！`),D()}async function I(){if(!s)return;let e=c.channelBan===1?0:1;c=(await C(`/groupguarddemo/api/sessions/${s.sessionId}/channel-state`,{method:`POST`,auth:!0,body:{ban:e}})).status,x(e===1?`err`:`ok`,`POST /channel/info -> ban=${e}`),y(e===1?`err`:`ok`,e===1?`⛔ 本群已被临时封禁（ban=1）！所有人发言立即返回 code=19（ReasonBan）。`:`✅ 已解封本群，恢复正常通信。`),D()}async function L(){if(!s)return;let e=!c.blacklist.includes(s.bob.uid);c=(await C(`/groupguarddemo/api/sessions/${s.sessionId}/blacklist`,{method:`POST`,auth:!0,body:{actor:`bob`,blocked:e}})).status,h.blacklist=!0,f.bob=e?{tone:`err`,text:`🚫 Bob 已被加入本群黑名单！现在尝试发言会立即被拒（ReasonInBlacklist=4）。`}:{tone:``,text:``},x(e?`err`:`ok`,e?`POST /channel/blacklist_add (bob)`:`POST /channel/blacklist_remove (bob)`),y(e?`err`:`ok`,e?`🚫 已将 Bob 加入群黑名单！Bob 发消息会被立即拒绝（code=4），其他成员不受影响。`:`✅ 已将 Bob 移出群黑名单，Bob 立即恢复正常发言。`),D()}async function R(){if(!s)return;await C(`/groupguarddemo/api/sessions/${s.sessionId}/clear-history`,{method:`POST`,auth:!0,body:{actor:`bob`}});let e=await O(`bob`,!0);f.bob={tone:`blue`,text:`🧹 已调用 /conversations/delete 推进 DeletedToSeq 水位！重新向服务器拉取历史仅返回 ${e.count} 条，旧消息绝不会幽灵复活（Alice 仍保留完整记录）。`},x(`ok`,`POST /conversations/delete (bob) -> DeletedToSeq 推进，重拉历史返回 ${e.count} 条`),y(`blue`,`🧹 Bob 已清空本群会话记录！刷新/重连后服务器严格按 DeletedToSeq 水位过滤，已删消息不会复活，且不影响 Alice 的历史！`),D()}function z(){for(let e of[`alice`,`bob`,`charlie`])l[e]?.close(),l[e]=null,u[e]=`disconnected`}async function B(){m=!0,b(``),z(),s&&C(`/groupguarddemo/api/sessions/${s.sessionId}`,{method:`DELETE`,auth:!0}).catch(()=>{}),s=null,d.alice=[],d.bob=[],d.charlie=[],f.alice={tone:``,text:``},f.bob={tone:``,text:``},f.charlie={tone:`blue`,text:`Charlie 目前尚未入群。先让左边两人聊几句，再拉 Charlie 入群，验证他绝对看不到入群前的历史！`},p=[],h.secret=!1,h.join=!1,h.announce=!1,h.blacklist=!1,y(``,`正在创建演示群聊并接入群主 Alice 与老成员 Bob…`),D();try{s=await C(`/groupguarddemo/api/sessions`,{method:`POST`,body:{}}),c=await C(`/groupguarddemo/api/sessions/${s.sessionId}/status`,{auth:!0}),await k(`alice`),await k(`bob`),y(``,`👇 群主 Alice 与老成员 Bob 已在群内，新人 Charlie 尚未入群。依次点 ①→②→③→④ 体验历史隔离、公告白名单与拉黑管控：`)}catch(e){b(`启动失败：${e instanceof Error?e.message:String(e)}`),y(`err`,`连接演示服务失败，请点击右上角「重新开始」重试。`)}finally{m=!1,D()}}v(`btn-restart`).onclick=()=>void B(),v(`form-alice`).onsubmit=e=>{e.preventDefault(),j(`alice`)},v(`form-bob`).onsubmit=e=>{e.preventDefault(),j(`bob`)},v(`form-charlie`).onsubmit=e=>{e.preventDefault(),j(`charlie`)},v(`btn-toggle-announce`).onclick=()=>void P(),v(`btn-toggle-sendban`).onclick=()=>void F(),v(`btn-toggle-ban`).onclick=()=>void I(),v(`btn-alice-sync`).onclick=()=>void O(`alice`,!0),v(`btn-bob-offline`).onclick=()=>A(`bob`),v(`btn-bob-online`).onclick=()=>void k(`bob`,!0),v(`btn-bob-blacklist`).onclick=()=>void L(),v(`btn-bob-clear`).onclick=()=>void R(),v(`btn-charlie-join`).onclick=()=>void M(),v(`btn-charlie-kick`).onclick=()=>void N(),v(`btn-charlie-sync`).onclick=()=>void O(`charlie`,!0),v(`btn-charlie-offline`).onclick=()=>A(`charlie`),v(`btn-charlie-online`).onclick=()=>void k(`charlie`,!0),v(`q-secret`).onclick=async()=>{await j(`alice`,`【入群前机密 #1】本季度核心架构与薪资评审方案`),await j(`bob`,`【入群前机密 #2】收到，新人入群前我们先把预算定下来`),h.secret=!0,y(`ok`,`🔒 老成员已发送 2 条入群前机密！现在点 ② 拉新人 Charlie 入群，看看他能不能看到这两条！`),D()},v(`q-join`).onclick=async()=>{c.charlieJoined?await j(`alice`,`入群后的新通知 (${_()})`):(await M(),await j(`alice`,`欢迎新同学 Charlie 入群！（这条入群后的消息 Charlie 可以看到）`))},v(`q-announce`).onclick=async()=>{c.announcementMode||await P(),await j(`bob`,`测试普通成员在公告模式下发言`),await j(`alice`,`【群主公告】只有白名单里的群主可以发言！`)},v(`q-blacklist`).onclick=async()=>{s&&!c.blacklist.includes(s.bob.uid)&&await L(),await j(`bob`,`已被拉黑，尝试发一条消息验证拦截`)},B();