(function(){let e=document.createElement(`link`).relList;if(e&&e.supports&&e.supports(`modulepreload`))return;for(let e of document.querySelectorAll(`link[rel="modulepreload"]`))n(e);new MutationObserver(e=>{for(let t of e)if(t.type===`childList`)for(let e of t.addedNodes)e.tagName===`LINK`&&e.rel===`modulepreload`&&n(e)}).observe(document,{childList:!0,subtree:!0});function t(e){let t={};return e.integrity&&(t.integrity=e.integrity),e.referrerPolicy&&(t.referrerPolicy=e.referrerPolicy),t.credentials=e.crossOrigin===`use-credentials`?`include`:e.crossOrigin===`anonymous`?`omit`:`same-origin`,t}function n(e){if(e.ep)return;e.ep=!0;let n=t(e);fetch(e.href,n)}})();function e(e=!1){let t=e=>{if(e)try{let t=new URL(e,location.origin);return![`http:`,`https:`].includes(t.protocol)||t.username||t.password||t.search||t.hash||![`/demos`,`/demos/`].includes(t.pathname)?void 0:(t.pathname=`/demos/`,t)}catch{return}},n=t(new URLSearchParams(location.search).get(`home`));return n&&(n.origin===location.origin||[`127.0.0.1`,`localhost`,`[::1]`].includes(n.hostname))?n.href:t(document.querySelector(`meta[name="wk-demo-home"]`)?.content)?.href||new URL(`/demos/`,e?`http://127.0.0.1:5001`:location.origin).href}function t(e){if(e&&typeof e==`object`)return e;if(typeof e==`string`)try{let t=atob(e),n=Uint8Array.from(t,e=>e.charCodeAt(0)),r=new TextDecoder().decode(n),i=JSON.parse(r);return i&&typeof i==`object`?i:{content:r}}catch{return{content:e}}return{}}function n(e,t,n){if(!e)return!1;let r=e[t]??e[n];return r===!0||r===1}var r=class{opts;ws=null;seq=0;pending=new Map;pingTimer=null;closed=!1;constructor(e){this.opts=e}get isConnected(){return!this.closed&&this.ws?.readyState===WebSocket.OPEN}async connect(){this.closed=!1,this.opts.onStatus(`connecting`),await new Promise((e,t)=>{let n=new WebSocket(this.opts.wsUrl);this.ws=n;let r=window.setTimeout(()=>{n.close(),t(Error(`WebSocket 连接超时`))},6e3);n.onopen=()=>{window.clearTimeout(r),e()},n.onerror=()=>{window.clearTimeout(r),t(Error(`WebSocket 连接失败`))},n.onmessage=e=>this.handleMessage(String(e.data)),n.onclose=()=>{this.opts.onStatus(`disconnected`),this.failPending(Error(`WebSocket 已断开`)),this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null)}});let e=await this.call(`connect`,{uid:this.opts.uid,token:this.opts.token,deviceId:this.opts.deviceId,deviceFlag:this.opts.deviceFlag,clientTimestamp:Date.now()});if(e.error){let t=e.error;throw Error(`鉴权失败 (${t.code}): ${t.message||`unknown`}`)}this.opts.onStatus(`connected`),this.pingTimer=window.setInterval(()=>{!this.closed&&this.ws?.readyState===WebSocket.OPEN&&this.call(`ping`,{}).catch(()=>{})},25e3)}close(){if(this.closed=!0,this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null),this.failPending(Error(`连接关闭`)),this.ws){try{this.ws.close()}catch{}this.ws=null}}call(e,t){if(!this.ws||this.ws.readyState!==WebSocket.OPEN)return Promise.reject(Error(`WebSocket 未连接`));let n=`call-${++this.seq}`;return new Promise((r,i)=>{let a=window.setTimeout(()=>{this.pending.delete(n),i(Error(`${e} 请求超时`))},1e4);this.pending.set(n,{resolve:e=>{window.clearTimeout(a),r(e)},reject:e=>{window.clearTimeout(a),i(e)}}),this.ws.send(JSON.stringify({jsonrpc:`2.0`,id:n,method:e,params:t}))})}failPending(e){for(let[t,n]of this.pending.entries())this.pending.delete(t),n.reject(e)}handleMessage(e){let t;try{t=JSON.parse(e)}catch{return}if(t.id!==void 0&&t.id!==null&&!t.method){let e=this.pending.get(String(t.id));e&&(this.pending.delete(String(t.id)),e.resolve(t))}else if(t.method===`recv`&&t.params){let e=t.params;this.ws?.readyState===WebSocket.OPEN&&this.ws.send(JSON.stringify({jsonrpc:`2.0`,method:`recvack`,params:{messageId:String(e.messageId||``),messageSeq:Number(e.messageSeq||0)}})),this.opts.onRecv(e)}}},i={session:null,busy:!1,guideTip:`点击下方 ①–④ 一键演练，或直接点击左侧「发起语音通话」，观察 Bob 手机与电脑双端同振、一端接听另一端瞬间止振！`,aliceWs:null,bobPhoneWs:null,bobPcWs:null,wsStatus:{alice:`disconnected`,phone:`disconnected`,pc:`disconnected`},offlineSim:{phone:!1,pc:!1},callId:``,callMode:`voice`,aliceCallState:`idle`,answeredByLabel:``,callSeconds:0,deviceState:{phone:`idle`,pc:`idle`},deviceBanner:{phone:`待机监听来电信令`,pc:`待机监听来电信令`},stats:{transientSignals:0,stopRingCmds:0,persistedRecords:0,cmdPolluted:!1},aliceRecords:[],bobRecords:[],signals:[],devLogs:[]},a=null;function o(){return new Date().toTimeString().slice(0,8)}function s(e){return e.replace(/&/g,`&amp;`).replace(/</g,`&lt;`).replace(/>/g,`&gt;`)}function c(e){return`${String(Math.floor(e/60)).padStart(2,`0`)}:${String(e%60).padStart(2,`0`)}`}function l(e){return new Promise(t=>window.setTimeout(t,e))}function u(e,t,n){i.signals.unshift({time:o(),lane:e,title:t,detail:n}),i.signals.length>30&&(i.signals.length=30),i.devLogs.unshift({time:o(),text:`[${e}] ${t} — ${n}`}),i.devLogs.length>60&&(i.devLogs.length=60)}function d(){a!==null&&(window.clearInterval(a),a=null)}function f(){d(),i.callSeconds=0,a=window.setInterval(()=>{i.callSeconds+=1,j()},1e3)}async function p(e,t,n=!0){let r={"Content-Type":`application/json`};n&&i.session&&(r[`X-WK-Demo-Token`]=i.session.sessionToken);let a=await fetch(e,{method:`POST`,headers:r,body:JSON.stringify(t)}),o=await a.json().catch(()=>({}));if(!a.ok)throw Error(String(o.error||`HTTP ${a.status}`));return o}function m(e,t,n,r){t>0&&e.some(e=>e.seq===t)||(e.unshift({seq:t,summary:n,outcome:r}),e.length>10&&(e.length=10))}function h(e){let n=t(e.payload),r=String(n.kind||``);r===`call.accept`?(i.stats.transientSignals+=1,i.aliceCallState=`connected`,i.answeredByLabel=String(n.answeredLabel||`对方`),f(),u(`nopersist`,`Alice 收到 call.accept`,`对方已在${i.answeredByLabel}接听（no_persist=1）`),j()):r===`call.reject`?(i.stats.transientSignals+=1,i.aliceCallState=`idle`,d(),u(`nopersist`,`Alice 收到 call.reject`,`对方在${String(n.rejectedLabel||`终端`)}拒接`),j()):r===`call.hangup`?(i.stats.transientSignals+=1,i.aliceCallState=`idle`,d(),u(`nopersist`,`Alice 收到 call.hangup`,`通话结束信号（no_persist=1）`),j()):r===`call.ice`?(i.stats.transientSignals+=1,u(`nopersist`,`Alice 收到 call.ice`,`ICE Candidate: ${String(n.candidate||``)}`),j()):r===`call.record`&&(m(i.aliceRecords,Number(e.messageSeq||0),String(n.content||`通话记录`),String(n.outcome||``)),i.stats.persistedRecords=Math.max(i.stats.persistedRecords,i.aliceRecords.length),j())}function g(e,r){let a=t(r.payload),o=String(a.kind||``),s=n(r.header,`syncOnce`,`sync_once`),c=e===`phone`?`Bob 手机端`:`Bob 电脑端`;if(o===`call.invite`)i.stats.transientSignals+=1,i.callId=String(a.callId||i.callId),i.callMode=a.mode===`video`?`video`:`voice`,i.deviceState[e]=`ringing`,i.deviceBanner[e]=`🔔 Alice 发起${i.callMode===`video`?`视频`:`语音`}来电，正在振铃…`,e===`phone`&&u(`nopersist`,`双端收到 call.invite`,`callId=${i.callId} · 手机端 & 电脑端同步振铃（no_persist=1）`),j();else if(o===`call.stop_ring`||s){let t=String(a.action||``),n=String(a.handledBy||``),r=String(a.handledLabel||``);e===`phone`&&(i.stats.stopRingCmds+=1),t===`answered`?n===e?(i.deviceState[e]=`connected`,i.deviceBanner[e]=`🟢 本端已接听，正在与 Alice 通话中`):(i.deviceState[e]=`stopped_other`,i.deviceBanner[e]=`✓ 已在${r}接听，本端自动止振（sync_once=1）`,u(`synconce`,`${c}收到止振指令`,`call.stop_ring (sync_once=1) -> 已在${r}接听，立即停响`)):t===`rejected`?(i.deviceState[e]=n===e?`idle`:`stopped_other`,i.deviceBanner[e]=n===e?`已拒接来电`:`✓ 已在${r}拒接，本端自动止振`,n!==e&&u(`synconce`,`${c}收到止振指令`,`call.stop_ring (sync_once=1) -> 已在${r}拒接`)):(i.deviceState[e]=`idle`,i.deviceBanner[e]=t===`cancelled`?`主叫已取消呼叫`:`通话已结束，待机中`),_(),j()}else o===`call.hangup`?(i.deviceState[e]=`idle`,i.deviceBanner[e]=`通话已挂断，待机中`,j()):o===`call.ice`?(e===`phone`&&(i.stats.transientSignals+=1,u(`nopersist`,`Bob 收到 call.ice`,`实时媒体协商脉冲（0 落盘）`)),j()):o===`call.record`&&(m(i.bobRecords,Number(r.messageSeq||0),String(a.content||`通话记录`),String(a.outcome||``)),i.stats.persistedRecords=Math.max(i.stats.persistedRecords,i.bobRecords.length),j())}async function _(){if(i.session)try{let e=await p(`/calldemo/api/call/cmd-drain`,{sessionId:i.session.sessionId});i.stats.cmdPolluted=!!e.cmdPolluted}catch{}}async function v(e){if(!i.session)return 0;let t=await p(`/calldemo/api/call/history`,{sessionId:i.session.sessionId,role:e}),n=Array.isArray(t.records)?t.records:[],r=e===`alice`?i.aliceRecords:i.bobRecords;r.length=0;for(let e of n){let t=e.payload||{};t.kind===`call.record`&&r.unshift({seq:Number(e.messageSeq||0),summary:String(t.content||`通话记录`),outcome:String(t.outcome||``)})}return i.stats.persistedRecords=Math.max(i.aliceRecords.length,i.bobRecords.length),j(),r.length}async function y(e){if(!i.session)return;if(e===`alice`){i.aliceWs?.close(),i.aliceWs=new r({wsUrl:i.session.wsUrl,...i.session.alice,onStatus:e=>{i.wsStatus.alice=e,j()},onRecv:e=>h(e)}),await i.aliceWs.connect();return}let t=e===`phone`?i.session.bobPhone:i.session.bobPc;e===`phone`?i.bobPhoneWs?.close():i.bobPcWs?.close();let n=new r({wsUrl:i.session.wsUrl,...t,onStatus:t=>{i.wsStatus[e]=t,j()},onRecv:t=>g(e,t)});e===`phone`?i.bobPhoneWs=n:i.bobPcWs=n,await n.connect()}async function b(e,t){let n=t===void 0?!i.offlineSim[e]:t;i.offlineSim[e]=n,n?(e===`phone`?i.bobPhoneWs?.close():i.bobPcWs?.close(),i.wsStatus[e]=`disconnected`,i.deviceState[e]=`idle`,i.deviceBanner[e]=`当前已模拟离线（收不到振铃）`,j()):(await y(e),i.deviceBanner[e]=`已重新上线，自动拉取未接通话记录…`,await v(`bob`),await _(),i.deviceBanner[e]=`在线待机监听来电信令`,j())}async function x(e){if(!i.session)return;i.callMode=e;let t=await p(`/calldemo/api/call/invite`,{sessionId:i.session.sessionId,mode:e});i.callId=String(t.callId||``),t.online?(i.aliceCallState=`calling`,i.answeredByLabel=``,u(`nopersist`,`Alice 发起${e===`video`?`视频`:`语音`}呼叫`,`/user/onlinestatus=1（在线）-> 发送 call.invite (no_persist=1)`),i.guideTip=`正在呼叫 Bob：请看右侧📱手机端与💻电脑端同时振铃！点击任意一端「接听」，观察另一端瞬间止振。`,j()):(i.aliceCallState=`idle`,d(),u(`persist`,`/user/onlinestatus 检测到 Bob 离线`,`立即返回未接来电并写入持久通话记录`),await v(`alice`),i.guideTip=`Bob 当前所有终端均离线：内核 /user/onlinestatus 立即探测到离线状态并写入「未接来电」持久记录！`,j())}async function S(e){if(!i.session)return;let t=await p(`/calldemo/api/call/answer`,{sessionId:i.session.sessionId,callId:i.callId,device:e});i.guideTip=`Bob 已在${String(t.deviceLabel||(e===`phone`?`手机端`:`电脑端`))}接听！内核同步推送 sync_once=1 止振指令，${e===`phone`?`电脑端`:`手机端`}瞬间停响，双方进入通话！`,j(),await l(250),i.aliceCallState===`connected`&&await p(`/calldemo/api/call/ice`,{sessionId:i.session.sessionId,callId:i.callId,actor:`alice`,candidate:`srflx 203.0.113.8:49152 udp typ host`})}async function C(e){i.session&&(await p(`/calldemo/api/call/reject`,{sessionId:i.session.sessionId,callId:i.callId,device:e}),i.aliceCallState=`idle`,d(),await Promise.all([v(`alice`),v(`bob`)]),i.guideTip=`Bob 在${e===`phone`?`手机端`:`电脑端`}拒接了来电：另一端同步止振，并写入持久拒接记录。`,j())}async function w(e){if(!i.session)return;let t=await p(`/calldemo/api/call/hangup`,{sessionId:i.session.sessionId,callId:i.callId,actor:e,durationSec:i.aliceCallState===`connected`?Math.max(1,i.callSeconds):0});i.aliceCallState=`idle`,d(),i.deviceState.phone=`idle`,i.deviceState.pc=`idle`,i.deviceBanner.phone=`通话已结束，待机中`,i.deviceBanner.pc=`通话已结束，待机中`,u(`persist`,`写入持久通话记录卡片`,`channel_type=1 · message_seq=#${String(t.record?.messageSeq||``)}`),await Promise.all([v(`alice`),v(`bob`),_()]),i.guideTip=`通话已挂断：瞬态呼叫信令零污染历史，最终通话时长卡片已持久化到双方单聊记录！`,j()}async function T(){i.busy=!0,d(),i.aliceWs?.close(),i.bobPhoneWs?.close(),i.bobPcWs?.close(),i.callId=``,i.aliceCallState=`idle`,i.callSeconds=0,i.offlineSim={phone:!1,pc:!1},i.deviceState={phone:`idle`,pc:`idle`},i.deviceBanner={phone:`待机监听来电信令`,pc:`待机监听来电信令`},i.stats={transientSignals:0,stopRingCmds:0,persistedRecords:0,cmdPolluted:!1},i.aliceRecords=[],i.bobRecords=[],i.signals=[],i.devLogs=[],i.guideTip=`正在初始化主叫 Alice 与被叫 Bob 双端（手机 + 电脑）WebSocket 及 CMD 止振通道…`,j();try{let e=await p(`/calldemo/api/session`,{},!1);i.session=e,await Promise.all([y(`alice`),y(`phone`),y(`pc`)]),u(`synconce`,`已绑定跨端止振通道`,`System UID + /message/cmd/bind (${e.cmdChannelId})`),i.guideTip=`3 个真实终端已在线待机！点击上方 ① 发起通话，体验手机与电脑双端同振与跨端瞬间止振。`}catch(e){i.guideTip=`初始化失败：${e instanceof Error?e.message:String(e)}`}finally{i.busy=!1,j()}}async function E(){if(!i.busy&&i.session){i.busy=!0,j();try{i.offlineSim.phone&&await b(`phone`,!1),i.offlineSim.pc&&await b(`pc`,!1),i.aliceCallState!==`idle`&&await w(`alice`),await l(150),await x(`voice`)}finally{i.busy=!1,j()}}}async function D(){if(!i.busy&&i.session){i.busy=!0,j();try{i.aliceCallState!==`calling`&&(i.offlineSim.phone&&await b(`phone`,!1),i.offlineSim.pc&&await b(`pc`,!1),await x(`voice`),await l(350)),await S(`phone`)}finally{i.busy=!1,j()}}}async function O(){if(!i.busy&&i.session){i.busy=!0,j();try{i.aliceCallState===`idle`&&(i.offlineSim.phone&&await b(`phone`,!1),i.offlineSim.pc&&await b(`pc`,!1),await x(`voice`),await l(300),await S(`phone`),await l(1100)),await w(`alice`)}finally{i.busy=!1,j()}}}async function k(){if(!i.busy&&i.session){i.busy=!0,j();try{i.aliceCallState!==`idle`&&await w(`alice`),await b(`phone`,!0),await b(`pc`,!0),await l(250),await x(`video`),await l(450),await b(`phone`,!1),i.guideTip=`演练 ④ 完成：Bob 全端离线时 /user/onlinestatus 立即拦截并落盘「未接视频通话」，手机重新上线后自动通过 /channel/messagesync 拉取到未接卡片！`}finally{i.busy=!1,j()}}}function A(e){let t=e===`phone`,n=t?`📱 Bob 手机端`:`💻 Bob 电脑端`,r=t?`flag=0 · APP Master`:`flag=2 · PC Master`,a=i.wsStatus[e]===`connected`,o=i.deviceState[e],c=a?o===`ringing`?`ringing`:o===`connected`?`connected`:o===`stopped_other`?`stopped`:``:`offline`,l=``;return a&&o===`ringing`?l=`
      <div class="btn-row">
        <button class="btn primary sm" data-answer="${e}">✓ ${t?`手机`:`电脑`}接听</button>
        <button class="btn danger sm" data-reject="${e}">✕ 拒接</button>
      </div>
    `:a&&o===`connected`&&(l=`
      <div class="btn-row">
        <button class="btn danger sm" data-hangup="bob">挂断通话</button>
      </div>
    `),`
    <div class="device-card ${c}">
      <div class="device-head">
        <div>
          <div class="device-name">${n}</div>
          <div class="device-meta">${r}</div>
        </div>
        <div style="display:flex;align-items:center;gap:6px">
          <span class="chip ${a?`ok`:`warn`}">${a?`WS 在线 ●`:`离线`}</span>
          <button class="btn sm ${a?`warn`:`primary`}" data-toggle-dev="${e}">${a?`模拟离线`:`上线`}</button>
        </div>
      </div>
      <div class="device-status-box">${s(i.deviceBanner[e])}</div>
      ${l}
    </div>
  `}function j(){let t=document.getElementById(`app`);if(!t)return;let n=[i.wsStatus.alice,i.wsStatus.phone,i.wsStatus.pc].filter(e=>e===`connected`).length,r=i.aliceCallState===`calling`?`ringing`:i.aliceCallState===`connected`?`connected`:``;t.innerHTML=`
    <div class="page">
      <header class="topbar">
        <div class="topbar-left">
          <a class="demo-home-link" href="${e()}"><span>←</span>返回首页</a>
          <div class="brand-pill">
            <span class="brand-badge">W</span>
            <span>音视频呼叫信令台</span>
          </div>
          <span class="chip ${n===3?`ok`:`warn`}">${n}/3 终端 WS 在线</span>
          <span class="chip ${i.stats.cmdPolluted?`danger`:`ok`}">会话列表 CMD 污染: ${i.stats.cmdPolluted?`有`:`0 ✓`}</span>
        </div>
        <div class="topbar-right">
          <button class="btn" id="btn-reset">重置演示</button>
        </div>
      </header>

      <section class="guide-bar">
        <div class="guide-tip">${s(i.guideTip)}</div>
        <div class="guide-actions">
          <button class="guide-btn" data-guide="1" ${i.busy?`disabled`:``}>① 发起语音呼叫（看双端同振）</button>
          <button class="guide-btn blue" data-guide="2" ${i.busy?`disabled`:``}>② 手机接听（看电脑瞬间止振！）</button>
          <button class="guide-btn danger" data-guide="3" ${i.busy?`disabled`:``}>③ 挂断并写入持久通话记录</button>
          <button class="guide-btn warn" data-guide="4" ${i.busy?`disabled`:``}>④ 模拟 Bob 全端离线 → 未接来电 + 重连补齐</button>
        </div>
      </section>

      <main class="stage-grid">
        <section class="panel caller">
          <div class="panel-head">
            <div class="panel-title">📞 主叫方 Alice</div>
            <span class="chip ${i.wsStatus.alice===`connected`?`ok`:`warn`}">${i.wsStatus.alice===`connected`?`WS 在线 ●`:`连接中`}</span>
          </div>

          <div class="call-screen ${r}">
            <div class="avatar-circle ${i.aliceCallState===`calling`?`pulse`:``}">B</div>
            <div class="call-name">呼叫对象：Bob</div>
            ${i.aliceCallState===`idle`?`<div class="call-sub">选择语音或视频通话，自动经 /user/onlinestatus 探测后振铃</div>
                   <div class="btn-row">
                     <button class="btn primary" id="btn-call-voice" ${i.busy?`disabled`:``}>📞 语音通话</button>
                     <button class="btn blue" id="btn-call-video" ${i.busy?`disabled`:``}>🎥 视频通话</button>
                   </div>`:i.aliceCallState===`calling`?`<div class="call-sub">正在等待 Bob 接听（${i.callMode===`video`?`视频`:`语音`}呼叫中…）</div>
                     <div class="btn-row">
                       <button class="btn danger" data-hangup="alice">取消呼叫</button>
                     </div>`:`<div class="call-sub">已接通（对方设备：${s(i.answeredByLabel||`手机端`)}）</div>
                     <div class="call-timer">${c(i.callSeconds)}</div>
                     <div class="wave-bars"><span></span><span></span><span></span><span></span><span></span></div>
                     <div class="btn-row">
                       <button class="btn blue sm" id="btn-send-ice">发送 ICE 信令脉冲</button>
                       <button class="btn danger" data-hangup="alice">🔴 挂断通话</button>
                     </div>`}
          </div>

          <div class="records-box">
            <div class="records-title">
              <span>持久通话记录（ChannelType=1）</span>
              <span>${i.aliceRecords.length} 条</span>
            </div>
            ${i.aliceRecords.length===0?`<div class="device-meta">挂断或对方离线后自动写入持久通话卡片</div>`:i.aliceRecords.map(e=>`<div class="record-item"><span>${s(e.summary)}</span><span class="device-meta">seq #${e.seq}</span></div>`).join(``)}
          </div>
        </section>

        <section class="panel bus">
          <div class="panel-head">
            <div class="panel-title">⚡ WuKongIM 三轨呼叫信令总线</div>
            <span class="chip blue">真实内核</span>
          </div>

          <div class="bus-metrics">
            <div class="bus-kpi">
              <div class="bus-kpi-val warn">${i.stats.transientSignals}</div>
              <div class="bus-kpi-lbl">瞬态信令</div>
            </div>
            <div class="bus-kpi">
              <div class="bus-kpi-val blue">${i.stats.stopRingCmds}</div>
              <div class="bus-kpi-lbl">止振 CMD</div>
            </div>
            <div class="bus-kpi">
              <div class="bus-kpi-val accent">${i.stats.persistedRecords}</div>
              <div class="bus-kpi-lbl">持久记录</div>
            </div>
          </div>

          <div class="lane-legend">
            <div class="lane-item"><span class="tag nopersist">no_persist=1</span><span>振铃 / 接听 / ICE / 挂断，零落盘毫秒推送</span></div>
            <div class="lane-item"><span class="tag synconce">sync_once=1</span><span>跨端止振 CMD，不进聊天列表与未读红点</span></div>
            <div class="lane-item"><span class="tag persist">ChannelType=1</span><span>挂断/未接通话记录卡片持久化，支持离线补齐</span></div>
          </div>

          <div class="signal-feed">
            ${i.signals.length===0?`<div class="device-meta">等待发起呼叫，实时展示每一帧信令流向…</div>`:i.signals.map(e=>`
                  <div class="signal-item">
                    <div class="signal-top">
                      <span><span class="tag ${e.lane}">${e.lane===`nopersist`?`no_persist`:e.lane===`synconce`?`sync_once`:`persist`}</span> <strong>${s(e.title)}</strong></span>
                      <span class="device-meta">${e.time}</span>
                    </div>
                    <div class="signal-desc">${s(e.detail)}</div>
                  </div>`).join(``)}
          </div>
        </section>

        <section class="panel callee">
          <div class="panel-head">
            <div class="panel-title">📲 被叫方 Bob（双端同振对比）</div>
            <span class="chip ok">跨平台共存</span>
          </div>

          ${A(`phone`)}
          ${A(`pc`)}

          <div class="records-box">
            <div class="records-title">
              <span>Bob 持久通话记录（含离线重连补齐）</span>
              <span>${i.bobRecords.length} 条</span>
            </div>
            ${i.bobRecords.length===0?`<div class="device-meta">离线未接或通话结束后将在此同步</div>`:i.bobRecords.map(e=>`<div class="record-item"><span>${s(e.summary)}</span><span class="device-meta">seq #${e.seq}</span></div>`).join(``)}
          </div>
        </section>
      </main>

      <details class="dev-drawer">
        <summary>
          <span>🛠️ 开发者视角 · /user/onlinestatus、no_persist=1 呼叫信令与 sync_once=1 跨端止振实录（点击展开）</span>
          <span class="chip">${i.devLogs.length} 条记录</span>
        </summary>
        <div class="dev-logs">
          ${i.devLogs.map(e=>`<div class="dev-row"><span>${s(e.text)}</span><span style="color:var(--muted);flex-shrink:0">${e.time}</span></div>`).join(``)}
        </div>
      </details>
    </div>
  `,document.getElementById(`btn-reset`)?.addEventListener(`click`,()=>void T()),document.getElementById(`btn-call-voice`)?.addEventListener(`click`,()=>void x(`voice`)),document.getElementById(`btn-call-video`)?.addEventListener(`click`,()=>void x(`video`)),document.getElementById(`btn-send-ice`)?.addEventListener(`click`,()=>{i.session&&p(`/calldemo/api/call/ice`,{sessionId:i.session.sessionId,callId:i.callId,actor:`alice`,candidate:`relay 198.51.100.${Math.floor(Math.random()*200)+10}:3478 udp`})}),document.querySelector(`[data-guide="1"]`)?.addEventListener(`click`,()=>void E()),document.querySelector(`[data-guide="2"]`)?.addEventListener(`click`,()=>void D()),document.querySelector(`[data-guide="3"]`)?.addEventListener(`click`,()=>void O()),document.querySelector(`[data-guide="4"]`)?.addEventListener(`click`,()=>void k());for(let e of document.querySelectorAll(`[data-answer]`))e.addEventListener(`click`,()=>void S(e.getAttribute(`data-answer`)));for(let e of document.querySelectorAll(`[data-reject]`))e.addEventListener(`click`,()=>void C(e.getAttribute(`data-reject`)));for(let e of document.querySelectorAll(`[data-hangup]`))e.addEventListener(`click`,()=>void w(e.getAttribute(`data-hangup`)));for(let e of document.querySelectorAll(`[data-toggle-dev]`))e.addEventListener(`click`,()=>void b(e.getAttribute(`data-toggle-dev`)))}T();