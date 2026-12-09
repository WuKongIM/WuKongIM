(function(){let e=document.createElement(`link`).relList;if(e&&e.supports&&e.supports(`modulepreload`))return;for(let e of document.querySelectorAll(`link[rel="modulepreload"]`))n(e);new MutationObserver(e=>{for(let t of e)if(t.type===`childList`)for(let e of t.addedNodes)e.tagName===`LINK`&&e.rel===`modulepreload`&&n(e)}).observe(document,{childList:!0,subtree:!0});function t(e){let t={};return e.integrity&&(t.integrity=e.integrity),e.referrerPolicy&&(t.referrerPolicy=e.referrerPolicy),t.credentials=e.crossOrigin===`use-credentials`?`include`:e.crossOrigin===`anonymous`?`omit`:`same-origin`,t}function n(e){if(e.ep)return;e.ep=!0;let n=t(e);fetch(e.href,n)}})();function e(e=!1){let t=e=>{if(e)try{let t=new URL(e,location.origin);return![`http:`,`https:`].includes(t.protocol)||t.username||t.password||t.search||t.hash||![`/demos`,`/demos/`].includes(t.pathname)?void 0:(t.pathname=`/demos/`,t)}catch{return}},n=t(new URLSearchParams(location.search).get(`home`));return n&&(n.origin===location.origin||[`127.0.0.1`,`localhost`,`[::1]`].includes(n.hostname))?n.href:t(document.querySelector(`meta[name="wk-demo-home"]`)?.content)?.href||new URL(`/demos/`,e?`http://127.0.0.1:5001`:location.origin).href}function t(e,t){let n=new TextEncoder().encode(e),r=``;for(let e of n)r+=String.fromCharCode(e);return`t1/12/${t}/${btoa(r).replace(/\+/g,`-`).replace(/\//g,`_`).replace(/=+$/,``)}`}function n(e){if(e&&typeof e==`object`){let t=e;return typeof t.content==`string`?t.content:JSON.stringify(t)}if(typeof e==`string`)try{let t=atob(e),n=Uint8Array.from(t,e=>e.charCodeAt(0)),r=new TextDecoder().decode(n),i=JSON.parse(r);return i&&typeof i==`object`&&typeof i.content==`string`?String(i.content):r}catch{return e}return``}var r=class{opts;ws=null;seq=0;pending=new Map;pingTimer=null;closed=!1;constructor(e){this.opts=e}async connect(){this.opts.onStatus(`connecting`),await new Promise((e,t)=>{let n=new WebSocket(this.opts.wsUrl);this.ws=n;let r=window.setTimeout(()=>{n.close(),t(Error(`WebSocket 连接超时`))},6e3);n.onopen=()=>{window.clearTimeout(r),e()},n.onerror=()=>{window.clearTimeout(r),t(Error(`WebSocket 连接失败`))},n.onmessage=e=>this.handleMessage(String(e.data)),n.onclose=()=>{this.opts.onStatus(`disconnected`),this.failPending(Error(`WebSocket 已断开`)),this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null)}});let e=await this.call(`connect`,{uid:this.opts.uid,token:this.opts.token,deviceId:`browser-${this.opts.uid}`,deviceFlag:1,clientTimestamp:Date.now()});if(e.error){let t=e.error;throw Error(`鉴权失败 (${t.code}): ${t.message||`unknown`}`)}this.opts.onStatus(`connected`),this.pingTimer=window.setInterval(()=>{!this.closed&&this.ws?.readyState===WebSocket.OPEN&&this.call(`ping`,{}).catch(()=>{})},25e3)}async send(e){let t=`h-${Date.now().toString(36)}-${Math.random().toString(36).slice(2,8)}`,n={channelId:e.channelId,channelType:e.channelType,clientMsgNo:t,payload:{type:1,content:e.text}};e.agentRouting&&(n.agentRouting=e.agentRouting);let r=await this.call(`send`,n);if(r.error){let e=r.error;return{accepted:!1,reasonCode:Number(e.code||0),reasonText:String(e.message||`error`),clientMsgNo:t}}let i=r.result||{},a=Number(i.reasonCode??1);return{accepted:a===1,reasonCode:a,reasonText:a===1?`ReasonSuccess`:`Reason(${a})`,messageId:String(i.messageId||``),messageSeq:Number(i.messageSeq||0),clientMsgNo:t}}close(){if(this.closed=!0,this.pingTimer!==null&&(window.clearInterval(this.pingTimer),this.pingTimer=null),this.failPending(Error(`连接已关闭`)),this.ws){try{this.ws.close()}catch{}this.ws=null}}call(e,t){if(!this.ws||this.ws.readyState!==WebSocket.OPEN)return Promise.reject(Error(`WebSocket 未连接`));let n=`ui-${++this.seq}`,r=JSON.stringify({jsonrpc:`2.0`,id:n,method:e,params:t});return new Promise((t,i)=>{let a=window.setTimeout(()=>{this.pending.delete(n),i(Error(`${e} 请求超时`))},1e4);this.pending.set(n,{resolve:e=>{window.clearTimeout(a),t(e)},reject:e=>{window.clearTimeout(a),i(e)}}),this.ws.send(r)})}failPending(e){for(let[t,n]of this.pending.entries())this.pending.delete(t),n.reject(e)}handleMessage(e){let t;try{t=JSON.parse(e)}catch{return}if(t.id!==void 0&&t.id!==null&&!t.method){let e=this.pending.get(String(t.id));e&&(this.pending.delete(String(t.id)),e.resolve(t))}else if(t.method===`recv`&&t.params){let e=t.params;this.ws?.readyState===WebSocket.OPEN&&this.ws.send(JSON.stringify({jsonrpc:`2.0`,method:`recvack`,params:{messageId:String(e.messageId||``),messageSeq:Number(e.messageSeq||0),...e.header?{header:e.header}:{}}})),this.opts.onRecv(e)}else if(t.method===`event`&&t.params){let e=t.params,n=null;if(typeof e.data==`string`)try{n=JSON.parse(e.data)}catch{}this.opts.onEvent({id:String(e.id||``),type:String(e.type||``),timestamp:Number(e.timestamp||0),data:n})}}};function i(){let e=document.querySelector(`meta[name="wk-swarm-backend"]`)?.content?.trim();return e===`same-origin`?window.location.origin:e&&/^https?:\/\//.test(e)?e.replace(/\/+$/,``):`http://127.0.0.1:5181`}var a=document.getElementById(`app`),o=i(),s=null,c=null,l=null,u=`idle`,d=``,f={max_consecutive_agent_turns:4,max_hop_depth:6},p=[],m=[],h=null,g=new Map,_=[],v=new Map,y=null,b=new Set,x=!1,S=``,C=``;function w(e){return e.replace(/&/g,`&amp;`).replace(/</g,`&lt;`).replace(/>/g,`&gt;`).replace(/"/g,`&quot;`)}function T(e){return s&&s.labels[e]||e}function E(e){if(!s)return e;for(let[t,n]of Object.entries(s.uids))if(n===e)return t;return e}async function D(e,t){let n=await fetch(o+e,t),r=await n.text(),i=null;try{i=r?JSON.parse(r):null}catch{}if(!n.ok)throw Error(i?.error||`HTTP ${n.status}`);return i}async function O(){if(s)try{let e=await D(`/swarmdemo/api/sessions/${encodeURIComponent(s.session_id)}/state`);f=e.policy||f,p=e.members||[],h=e.loop_frozen||null,m=e.audit_log||[],g=new Map((e.thread_summaries||[]).map(e=>[e.root_message_id,e])),H()}catch(e){d=e instanceof Error?e.message:String(e),H()}}async function k(){d=``,A();try{let e=await D(`/swarmdemo/api/sessions`,{method:`POST`,headers:{"Content-Type":`application/json`},body:`{}`});s=e,_=[],v=new Map,y=null,h=null,H(),c=new r({wsUrl:e.ws_url,uid:e.human_uid,token:e.human_token,onStatus:e=>{u=e,H()},onRecv:e=>M(e),onEvent:e=>N(e)}),await c.connect(),l=new EventSource(`${o}/swarmdemo/api/sessions/${encodeURIComponent(e.session_id)}/telemetry`),l.addEventListener(`snapshot`,e=>{try{let t=JSON.parse(e.data);if(Array.isArray(t.audit_log)&&(m=t.audit_log),h=t.loop_frozen||null,Array.isArray(t.telemetry)&&p.length>0){let e=new Map(t.telemetry.map(e=>[e.uid,e]));p=p.map(t=>({...t,telemetry:e.get(t.uid)||t.telemetry}))}H()}catch{}}),await O()}catch(e){d=`启动 Swarm 演示失败：${e instanceof Error?e.message:String(e)}`,H()}}function A(){if(l&&=(l.close(),null),c&&=(c.close(),null),s){let e=s.session_id;fetch(`${o}/swarmdemo/api/sessions/${encodeURIComponent(e)}`,{method:`DELETE`}).catch(()=>{})}s=null,u=`idle`}function j(e,t){let n=e.findIndex(e=>t.clientMsgNo&&e.clientMsgNo===t.clientMsgNo||t.messageId&&e.messageId===t.messageId);if(n>=0){let r=e[n];e[n]={...r,...t,text:t.text||r.text,streaming:t.streaming?r.streaming:!1,agentRouting:t.agentRouting||r.agentRouting}}else e.push(t),e.sort((e,t)=>e.messageSeq-t.messageSeq)}function M(e){if(!s)return;let t=n(e.payload),r={key:e.clientMsgNo||e.messageId,messageId:String(e.messageId||``),messageSeq:Number(e.messageSeq||0),clientMsgNo:e.clientMsgNo||``,fromUid:e.fromUid,text:t,streaming:t===``&&e.fromUid!==s.human_uid,agentRouting:e.agentRouting,channelId:e.channelId,channelType:e.channelType};if(e.channelType===13&&e.channelId.startsWith(`t1/12/`)){let t=v.get(e.channelId)||[];j(t,r),v.set(e.channelId,t),O()}else j(_,r);H()}function N(e){if(!s||!e.data)return;let t=String(e.data.client_msg_no||``),n=String(e.data.event_type||e.type||``);if(!t)return;let r=String(e.data.channel_id||s.channel_id),i=Number(e.data.channel_type||12),a=i===13?v.get(r)||[]:_,o=a.find(e=>e.clientMsgNo===t);o||(o={key:t,messageId:String(e.data.message_id||``),messageSeq:Number(e.data.message_seq||0),clientMsgNo:t,fromUid:String(e.data.from_uid||``),text:``,streaming:!0,channelId:r,channelType:i},a.push(o),i===13&&v.set(r,a));let c=e.data.payload||{};if(n===`stream.delta`&&typeof c.delta==`string`)o.text+=c.delta,o.streaming=!0;else if(n===`stream.finish`){c.snapshot?.text&&(o.text=c.snapshot.text),o.streaming=!1;let t=e.data.agent_routing;t&&(o.agentRouting={wakeUids:t.wake_uids,wakeAll:t.wake_all,traceId:t.trace_id,hopDepth:t.hop_depth}),O()}H()}async function P(e,t){if(!s||!c)return;let n=(e??S).trim();if(!n)return;d=``;let r=t;!r&&(b.size>0||x)&&(r={...b.size>0?{wakeUids:[...b]}:{},...x?{wakeAll:!0}:{},traceId:`tr-ui-${Date.now().toString(36)}`});try{let t=await c.send({channelId:s.channel_id,channelType:12,text:n,agentRouting:r});t.accepted?(e===void 0&&(S=``),j(_,{key:t.clientMsgNo,messageId:t.messageId||``,messageSeq:t.messageSeq||0,clientMsgNo:t.clientMsgNo,fromUid:s.human_uid,text:n,streaming:!1,agentRouting:r?{...r,hopDepth:0}:{hopDepth:0},channelId:s.channel_id,channelType:12})):d=`发送被拒绝：reasonCode=${t.reasonCode} (${t.reasonText})`,H()}catch(e){d=e instanceof Error?e.message:String(e),H()}}function F(e){if(e)return{wakeUids:e.wakeUids??e.wake_uids,wakeAll:e.wakeAll??e.wake_all,traceId:e.traceId??e.trace_id,causationMsgId:e.causationMsgId??e.causation_msg_id,hopDepth:e.hopDepth??e.hop_depth}}async function I(e){if(!s)return;y=e;let r=t(s.channel_id,e);try{let e=await D(`/swarmdemo/api/sessions/${encodeURIComponent(s.session_id)}/sync`,{method:`POST`,headers:{"Content-Type":`application/json`},body:JSON.stringify({channel_id:r,channel_type:13,limit:50})}),t=v.get(r)||[];for(let i of e.messages||[])j(t,{key:i.client_msg_no||i.message_idstr||``,messageId:i.message_idstr||``,messageSeq:Number(i.message_seq||0),clientMsgNo:i.client_msg_no||``,fromUid:i.from_uid||``,text:n(i.payload),streaming:!1,agentRouting:F(i.agent_routing),channelId:r,channelType:13});v.set(r,t)}catch{}H()}async function L(e){if(!s||!c||!y)return;let n=(e??C).trim();if(!n)return;let r=t(s.channel_id,y),i={wakeUids:[s.uids.coder],traceId:`tr-thread-${Date.now().toString(36)}`},a=await c.send({channelId:r,channelType:13,text:n,agentRouting:i});if(a.accepted){e===void 0&&(C=``);let t=v.get(r)||[];j(t,{key:a.clientMsgNo,messageId:a.messageId||``,messageSeq:a.messageSeq||0,clientMsgNo:a.clientMsgNo,fromUid:s.human_uid,text:n,streaming:!1,agentRouting:{...i,hopDepth:0},channelId:r,channelType:13}),v.set(r,t),O()}else d=`Thread 发送被拒绝：reasonCode=${a.reasonCode}`;H()}async function R(e,t){if(!s)return;let n={uid:e.uid};t===`wake_mode`?n.wake_mode=e.wake_mode===`always`?`targeted`:`always`:n.read_only=!e.read_only;try{await D(`/swarmdemo/api/sessions/${encodeURIComponent(s.session_id)}/member-attributes`,{method:`POST`,headers:{"Content-Type":`application/json`},body:JSON.stringify({updates:[n]})}),await O()}catch(e){d=e instanceof Error?e.message:String(e),H()}}async function z(e,t){if(s)try{await D(`/swarmdemo/api/sessions/${encodeURIComponent(s.session_id)}/policy`,{method:`POST`,headers:{"Content-Type":`application/json`},body:JSON.stringify({agent_group_policy:{max_consecutive_agent_turns:e,max_hop_depth:t}})}),await O()}catch(e){d=e instanceof Error?e.message:String(e),H()}}async function B(){if(s)try{await D(`/swarmdemo/api/sessions/${encodeURIComponent(s.session_id)}/test-readonly`,{method:`POST`,headers:{"Content-Type":`application/json`},body:`{}`}),await O()}catch(e){d=e instanceof Error?e.message:String(e),H()}}function V(e,t){let n=s?e.fromUid===s.human_uid:!1,r=e.agentRouting,i=(r?.wakeUids||[]).map(e=>E(e)).join(`, `),a=e.messageId?g.get(e.messageId):void 0;return`
    <div class="msg-card ${n?`own`:``} ${e.streaming?`streaming`:``}">
      <div class="msg-header">
        <span class="msg-sender">${w(T(e.fromUid))}</span>
        <span class="msg-seq">#${e.messageSeq||`…`}</span>
      </div>
      <div class="msg-body">${w(e.text||(e.streaming?`正在流式生成…`:``))}</div>
      <div class="routing-row">
        ${e.streaming?`<span class="pill stream">stream.delta 生成中</span>`:``}
        ${i?`<span class="pill wake">wake_uids: ${w(i)}</span>`:``}
        ${r?.wakeAll?`<span class="pill wake">wake_all: true</span>`:``}
        ${typeof r?.hopDepth==`number`?`<span class="pill hop">hopDepth: ${r.hopDepth}</span>`:``}
        ${r?.traceId?`<span class="pill">trace: ${w(r.traceId)}</span>`:``}
      </div>
      ${t&&e.messageId?`
        <div class="msg-footer">
          <button class="btn" data-open-thread="${w(e.messageId)}">
            🧵 Thread${a?` (${a.reply_count} 条回复)`:` 子话题深挖`}
          </button>
        </div>
      `:``}
    </div>
  `}function H(){let n=e(!1),r=s&&y?t(s.channel_id,y):null,i=r&&v.get(r)||[];a.innerHTML=`
    <div class="swarm-shell">
      <header class="topbar">
        <div class="topbar-left">
          <a class="demo-home-link" data-demo-home href="${w(n)}">← 返回首页</a>
          <span class="brand-pill"><span class="brand-badge">W</span>Multi-Agent Swarm · channel_type=12</span>
          <span class="status-chip ${u===`connected`?`ok`:u===`disconnected`?`err`:``}">
            ${u===`connected`?`● 已连接 ${w(s?.channel_id||``)}`:u===`connecting`?`○ 正在建立真实 WS…`:`○ 未启动演示`}
          </span>
        </div>
        <div class="topbar-right">
          <div class="backend-bar">
            <span>后端</span>
            <input id="backend-input" value="${w(o)}" aria-label="Swarm 后端地址" />
          </div>
          <button class="btn btn-primary" id="btn-start">${s?`新建演示群`:`开始演示`}</button>
        </div>
      </header>

      <div class="workspace ${y?`with-thread`:``}">
        <section class="main-stage">
          <div class="scenario-bar">
            <span class="scenario-label">一键演练：</span>
            <button class="btn" id="sc-handoff" ${s?``:`disabled`}>🚀 选择性唤醒 + 流式终态交接</button>
            <button class="btn" id="sc-direct-rev" ${s?``:`disabled`}>🎯 仅唤醒 Reviewer（Coder 静默）</button>
            <button class="btn btn-danger" id="sc-loop" ${s?``:`disabled`}>🔥 反死循环熔断 (reason=31)</button>
            <button class="btn" id="sc-readonly" ${s?``:`disabled`}>🛡️ 测试 Auditor 只读拦截</button>
          </div>

          ${d?`<div class="loop-banner"><span>${w(d)}</span><button class="btn" id="btn-clear-err">关闭</button></div>`:``}
          ${h?`
            <div class="loop-banner">
              <span>⛔ <strong>Chain Guard 已熔断（reasonCode=31）</strong>：${w(h.rejectedBy)} 发送被内核同步拦截，所有 Agent 续聊已冻结。</span>
              <button class="btn btn-primary" id="btn-human-reset">人类发言一键重置循环</button>
            </div>
          `:``}

          <div class="timeline" id="main-timeline">
            ${s?_.length===0?`
              <div class="empty-state">
                <h2>群组 <code>${w(s.channel_id)}</code> 已就绪</h2>
                <p>试试上方「一键演练」，或直接输入任务发送消息。右侧面板可实时观察每个 Agent 的真实 WS 唤醒计数与正交属性。</p>
              </div>
            `:_.map(e=>V(e,!0)).join(``):`
              <div class="empty-state">
                <h2>Multi-Agent 群聊协作基础设施</h2>
                <p>点击「开始演示」，后端将自动在 WuKongIM 中创建 <code>channel_type=12</code>（AgentGroup），通过 4 条真实 JSON-RPC WebSocket 连接调度官、工程师、安全评审与只读审计官。</p>
                <button class="btn btn-primary" id="btn-start-hero">开始 Multi-Agent 演示</button>
              </div>
            `}
          </div>

          <form class="composer" id="main-composer">
            <div class="target-row">
              <span>显式 agentRouting：</span>
              <button type="button" class="chip-toggle ${s&&b.has(s.uids.coder)?`active`:``}" data-target="coder">@coder</button>
              <button type="button" class="chip-toggle ${s&&b.has(s.uids.reviewer)?`active`:``}" data-target="reviewer">@reviewer</button>
              <button type="button" class="chip-toggle ${x?`active`:``}" id="toggle-wake-all">wake_all</button>
            </div>
            <div class="composer-row">
              <input id="main-input" placeholder="输入任务，例如：排查订单接口 503 并给出修复方案…" value="${w(S)}" ${s?``:`disabled`} />
              <button class="btn btn-primary" type="submit" ${s?``:`disabled`}>发送</button>
            </div>
          </form>
        </section>

        ${y?`
          <aside class="thread-pane">
            <div class="thread-header">
              <span>🧵 Thread t1/12/${w(y)}</span>
              <button class="btn" id="btn-close-thread">关闭</button>
            </div>
            <div class="timeline" id="thread-timeline">
              ${i.length===0?`<div class="empty-state"><p>在该子话题中发言将定向唤醒 Coder → Reviewer，主群 Coordinator 保持静默且反循环计数独立隔离。</p></div>`:i.map(e=>V(e,!1)).join(``)}
            </div>
            <form class="composer" id="thread-composer">
              <div class="composer-row">
                <input id="thread-input" placeholder="在 Thread 中深挖细节（自动唤醒 Coder）…" value="${w(C)}" />
                <button class="btn btn-primary" type="submit">回复</button>
              </div>
            </form>
          </aside>
        `:``}

        <aside class="inspector-pane">
          <div class="panel-card">
            <h3>成员正交属性与真实唤醒计数 <span>${p.length}/1024</span></h3>
            ${p.length===0?`<p style="font-size:12px;color:var(--muted);margin:0;">启动演示后显示实时成员快照。</p>`:p.map(e=>`
              <div class="roster-item">
                <div class="roster-top">
                  <span>${w(e.label)}</span>
                  <span class="pill ${e.telemetry?.connected?`wake`:``}">${e.telemetry?.connected?`WS 在线`:`离线`}</span>
                </div>
                <div class="roster-meta">
                  <span class="pill">actor:${w(e.actor_kind)}</span>
                  <span class="pill wake">wake:${w(e.wake_mode)}</span>
                  ${e.read_only?`<span class="pill ro">read_only</span>`:`<span class="pill">writable</span>`}
                  <span class="pill">v${e.attr_version}</span>
                </div>
                <div class="roster-actions">
                  <span>WS 唤醒: <strong>${e.telemetry?.recvCount??0}</strong> · 流事件: <strong>${e.telemetry?.streamEventCount??0}</strong></span>
                  ${e.key===`human`?``:`
                    <span>
                      <button class="btn" style="padding:2px 6px;font-size:11px;" data-toggle-wake="${w(e.uid)}">切 wake</button>
                      <button class="btn" style="padding:2px 6px;font-size:11px;" data-toggle-ro="${w(e.uid)}">切只读</button>
                    </span>
                  `}
                </div>
              </div>
            `).join(``)}
          </div>

          <div class="panel-card">
            <h3>反死循环策略 (Chain Guard)</h3>
            <div class="policy-row">
              <label>max_consecutive_agent_turns
                <input id="pol-turns" type="number" min="1" max="64" value="${f.max_consecutive_agent_turns}" ${s?``:`disabled`} />
              </label>
              <label>max_hop_depth
                <input id="pol-hop" type="number" min="1" max="64" value="${f.max_hop_depth}" ${s?``:`disabled`} />
              </label>
            </div>
            <button class="btn" id="btn-save-policy" ${s?``:`disabled`}>保存策略（立即生效）</button>
          </div>

          <div class="panel-card">
            <h3>Auditor 实时审计 & 拦截记录 <span>${m.length}</span></h3>
            <div class="audit-list">
              ${m.slice().reverse().map(e=>`
                <div class="audit-row ${w(e.kind)}">${w(e.text)}</div>
              `).join(``)||`<div class="audit-row">尚无事件</div>`}
            </div>
          </div>
        </aside>
      </div>
    </div>
  `,U()}function U(){let e=document.getElementById(`backend-input`);e?.addEventListener(`change`,()=>{o=e.value.trim().replace(/\/+$/,``)||i()}),document.getElementById(`btn-start`)?.addEventListener(`click`,()=>{k()}),document.getElementById(`btn-start-hero`)?.addEventListener(`click`,()=>{k()}),document.getElementById(`btn-clear-err`)?.addEventListener(`click`,()=>{d=``,H()}),document.getElementById(`btn-human-reset`)?.addEventListener(`click`,()=>{P(`收到，停止互评，按当前修复方案执行并关闭循环。`)}),document.getElementById(`sc-handoff`)?.addEventListener(`click`,()=>{P(`排查订单接口偶发 503 并给出修复方案，完成后请安全评审。`)}),document.getElementById(`sc-direct-rev`)?.addEventListener(`click`,()=>{P(`@reviewer 请单独检查最新鉴权中间件，不需要唤醒工程师。`)}),document.getElementById(`sc-loop`)?.addEventListener(`click`,()=>{P(`#loop 启动反循环熔断演练`)}),document.getElementById(`sc-readonly`)?.addEventListener(`click`,()=>{B()});let t=document.getElementById(`main-input`);t?.addEventListener(`input`,()=>{S=t.value}),document.getElementById(`main-composer`)?.addEventListener(`submit`,e=>{e.preventDefault(),P()});let n=document.getElementById(`thread-input`);n?.addEventListener(`input`,()=>{C=n.value}),document.getElementById(`thread-composer`)?.addEventListener(`submit`,e=>{e.preventDefault(),L()}),document.getElementById(`btn-close-thread`)?.addEventListener(`click`,()=>{y=null,H()}),document.querySelectorAll(`[data-target]`).forEach(e=>{e.addEventListener(`click`,()=>{if(!s)return;let t=e.dataset.target,n=s.uids[t];b.has(n)?b.delete(n):b.add(n),H()})}),document.getElementById(`toggle-wake-all`)?.addEventListener(`click`,()=>{x=!x,H()}),document.querySelectorAll(`[data-open-thread]`).forEach(e=>{e.addEventListener(`click`,()=>{let t=e.dataset.openThread;t&&I(t)})}),document.querySelectorAll(`[data-toggle-wake]`).forEach(e=>{e.addEventListener(`click`,()=>{let t=p.find(t=>t.uid===e.dataset.toggleWake);t&&R(t,`wake_mode`)})}),document.querySelectorAll(`[data-toggle-ro]`).forEach(e=>{e.addEventListener(`click`,()=>{let t=p.find(t=>t.uid===e.dataset.toggleRo);t&&R(t,`read_only`)})}),document.getElementById(`btn-save-policy`)?.addEventListener(`click`,()=>{z(Number(document.getElementById(`pol-turns`)?.value||4),Number(document.getElementById(`pol-hop`)?.value||6))})}window.addEventListener(`beforeunload`,()=>A()),H();