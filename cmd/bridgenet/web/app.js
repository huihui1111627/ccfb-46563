// 前端逻辑：定时拉取快照，渲染维护域、拓扑、告警、带宽，发起追踪/环回。
const $ = (id) => document.getElementById(id);
let snap = null;

async function getJSON(url, opts) {
  const r = await fetch(url, opts);
  return r.json();
}

function levelName(lv) {
  return ["班组级 L0", "施工方级 L1", "运营方级 L2"][lv] || ("L" + lv);
}

function stateClass(st) {
  return "state-" + st;
}

function stateText(st) {
  return { ok: "正常", down: "失联", degraded: "劣化", rdi: "RDI远端缺陷" }[st] || st;
}

// ---------- 渲染：维护域与端点 ----------
function renderDomains() {
  const host = $("domains");
  host.innerHTML = "";
  for (const d of snap.domains) {
    const div = document.createElement("div");
    div.className = "domain";
    let mepRows = "";
    for (const m of d.meps) {
      const mis = m.effectiveLevel !== m.level
        ? `<span class="tag" style="background:#5a2a20;color:#ffb4bd">实际级别L${m.effectiveLevel}（配置错误）</span>` : "";
      let rem = "";
      if (m.remotes.length === 0) {
        rem = `<tr><td colspan="5" class="muted">尚未学习到对端状态</td></tr>`;
      } else {
        for (const r of m.remotes) {
          rem += `<tr>
            <td>对端 MEP${r.peerId}</td>
            <td>优先级 ${r.priority}</td>
            <td class="${stateClass(r.state)}">${stateText(r.state)}</td>
            <td>丢包 ${(r.lossRate * 100).toFixed(0)}% 收${r.received}/失${r.missed}</td>
            <td>${r.rdi ? "收到RDI" : ""}</td>
          </tr>`;
        }
      }
      mepRows += `
        <div style="margin-bottom:10px">
          <div class="domain-head">
            <b>MEP${m.id}</b>
            <span class="muted">${m.device} · ${m.port}</span>
            ${mis}
          </div>
          <table><thead><tr><th>对端</th><th>优先级</th><th>状态</th><th>丢包统计</th><th>RDI</th></tr></thead>
          <tbody>${rem}</tbody></table>
        </div>`;
    }
    div.innerHTML = `
      <div class="domain-head">
        <b>${d.name}</b>
        <span class="tag lvl${d.level}">${levelName(d.level)}</span>
        <span class="tag">CCM间隔 ${d.intervalMs}ms</span>
        <span class="tag">MEP ${d.meps.length} 个 · MIP ${d.mips.length} 个</span>
      </div>
      ${mepRows}`;
    host.appendChild(div);
  }
}

// ---------- 渲染：拓扑长链 ----------
function renderTopology() {
  const host = $("topology");
  host.innerHTML = "";
  const fault = snap.fault;
  snap.devices.forEach((d, i) => {
    const cab = document.createElement("div");
    cab.className = "cabinet";
    const isFaultDev = fault && (fault.device === d.name);
    const faultLink = fault && (fault.deviceA === d.name || fault.deviceB === d.name);
    if (fault && fault.kind === "level-misconfig" && isFaultDev) cab.classList.add("miscfg");
    else if (faultLink && fault.kind !== "level-misconfig") cab.classList.add("fault");

    let drops = "";
    if (d.levelDrops) {
      const total = Object.values(d.levelDrops).reduce((a, b) => a + b, 0);
      if (total > 0) drops = `<div class="drops">低级别报文丢弃 ${total} 帧（配置错误线索）</div>`;
    }
    cab.innerHTML = `
      <div class="name">${d.name}</div>
      <div class="levels">MEP级别: ${d.mepLevels.length ? d.mepLevels.map(l => "L" + l).join(",") : "—"}</div>
      <div class="levels">MIP级别: ${d.mipLevels.length ? d.mipLevels.map(l => "L" + l).join(",") : "—"}</div>
      ${drops}`;
    host.appendChild(cab);

    if (i < snap.devices.length - 1) {
      const link = snap.links[i];
      const seg = document.createElement("div");
      seg.className = "link-seg";
      if (link.broken) seg.classList.add("broken");
      else if (link.oneway) seg.classList.add("oneway");
      else if (link.lossAB > 0 || link.lossBA > 0) seg.classList.add("loss");
      seg.title = `${link.name} 延迟${link.latency}ms 丢帧 AB:${link.dropAB} BA:${link.dropBA}`;
      seg.innerHTML = `<span class="lbl">${link.name}<br>${link.latency}ms 丢${link.dropAB + link.dropBA}</span>`;
      host.appendChild(seg);
    }
  });
}

// ---------- 渲染：告警 ----------
function renderAlarms() {
  const c = $("alarm-count");
  c.innerHTML = "";
  for (const lv of [0, 1, 2]) {
    const box = document.createElement("div");
    box.className = "box";
    box.innerHTML = `<div class="num">${snap.alarmCountByLevel[lv] || 0}</div><div>${levelName(lv)}</div>`;
    c.appendChild(box);
  }
  const list = $("alarms");
  list.innerHTML = "";
  const recent = snap.alarms.slice(-40).reverse();
  for (const a of recent) {
    const div = document.createElement("div");
    div.className = "alarm " + a.kind;
    const kindText = { down: "失联", degraded: "劣化", rdi: "RDI", clear: "恢复", leveldrop: "级别丢弃" }[a.kind] || a.kind;
    div.innerHTML = `<span class="t">@${a.time}ms</span>
      <span class="tag lvl${a.level}">L${a.level}</span>
      <b>[${kindText}]</b> ${a.domain} · ${a.device} MEP${a.mepId} · 优先级${a.priority}
      <div class="muted">${a.detail}${a.cleared ? "（已恢复@" + a.clearAt + "ms）" : ""}</div>`;
    list.appendChild(div);
  }
}

// ---------- 渲染：带宽 ----------
function renderBandwidth() {
  const host = $("bandwidth");
  const hist = snap.bandwidth;
  if (!hist.length) { host.innerHTML = '<div class="muted">等待采样…</div>'; return; }
  const last = hist[hist.length - 1];
  let max = 1;
  for (const lv of [0, 1, 2]) max = Math.max(max, last.rates[lv] || 0);
  host.innerHTML = "";
  for (const lv of [0, 1, 2]) {
    const bps = last.rates[lv] || 0;
    const row = document.createElement("div");
    row.className = "bw-row";
    row.innerHTML = `
      <div class="label">${levelName(lv)}</div>
      <div class="bw-bar-bg"><div class="bw-bar" style="width:${(bps / max * 100).toFixed(1)}%"></div></div>
      <div class="bw-val">${bps.toLocaleString()} bps</div>`;
    host.appendChild(row);
  }
  const total = Object.values(last.rates).reduce((a, b) => a + b, 0);
  host.innerHTML += `<div class="muted" style="margin-top:6px">三层合计 ${total.toLocaleString()} bps；低层间隔短、帧频高，占用带宽最大</div>`;
}

// ---------- 下拉框 ----------
function fillSelects() {
  const mk = (sel) => sel.map(([id, label]) => `<option value="${id}">${label}</option>`).join("");
  const traceOpts = [];
  const loopOpts = [];
  for (const d of snap.domains) {
    for (const m of d.meps) {
      const label = `${d.name} L${d.level} MEP${m.id} (${m.device})`;
      traceOpts.push([m.id, label]);
      loopOpts.push([m.id, label]);
    }
  }
  // 级别下拉
  const levels = [...new Set(snap.domains.map(d => d.level))].sort();
  const lvlOpts = levels.map(l => `<option value="${l}">${levelName(l)}</option>`).join("");
  $("trace-level").innerHTML = lvlOpts;
  $("loop-level").innerHTML = lvlOpts;
  $("trace-src").innerHTML = mk(traceOpts);
  $("trace-dst").innerHTML = mk(traceOpts);
  $("loop-src").innerHTML = mk(loopOpts);
  $("loop-prio").innerHTML = [0,1,2,3,4,5,6,7].map(p => `<option value="${p}">优先级 ${p}</option>`).join("");
  // 默认选运营方两端
  const op = snap.domains.find(d => d.level === 2);
  if (op) {
    $("trace-level").value = "2";
    $("loop-level").value = "2";
    $("trace-src").value = op.meps[0].id;
    $("trace-dst").value = op.meps[1].id;
    $("loop-src").value = op.meps[0].id;
  }
}

// ---------- 故障横幅 ----------
function renderFault() {
  const banner = $("fault-banner");
  const detail = $("fault-detail");
  if (snap.fault) {
    banner.classList.remove("hidden");
    banner.textContent = "活动故障：" + snap.fault.detail;
    detail.innerHTML = `<b>${snap.fault.kind}</b>：${snap.fault.detail}`;
  } else {
    banner.classList.add("hidden");
    detail.textContent = "当前无注入故障";
  }
  $("clock").textContent = snap.nowMs;
}

// ---------- 追踪 / 环回 ----------
async function doTrace() {
  const body = {
    level: +$("trace-level").value,
    sourceId: +$("trace-src").value,
    targetId: +$("trace-dst").value,
  };
  const r = await getJSON("/api/trace", {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  const host = $("trace-result");
  let hops = r.hops.map(h =>
    `<div class="hop"><span class="dist">跳${h.distance}</span>${h.device} · 入端口 ${h.inPort || "—"}</div>`
  ).join("") || '<div class="muted">无任何应答（源端附近即中断）</div>';
  const note = r.breakLink
    ? `<div class="break-note">定位结果：${r.note}<br>故障链路 <b>${r.breakLink}</b>，端口段 <b>${r.breakPort}</b></div>`
    : `<div class="ok-note">${r.note || "路径完整"}</div>`;
  host.innerHTML = hops + note;
}

async function doLoop() {
  const level = +$("loop-level").value;
  const sourceId = +$("loop-src").value;
  const prio = +$("loop-prio").value;
  const targetIds = [];
  for (const d of snap.domains.filter(x => x.level === level)) {
    for (const m of d.meps) if (m.id !== sourceId) targetIds.push(m.id);
  }
  const r = await getJSON("/api/loop", {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ level, sourceId, priority: prio, targetIds }),
  });
  const host = $("loop-result");
  host.innerHTML = r.targets.map((t, i) =>
    `<div class="hop"><span class="dist">#${i + 1}</span>${t.device} MEP${t.targetId}：` +
    (t.reached ? `<b class="state-ok">${t.rtt} ms 往返</b>` : `<b class="state-down">超时不可达</b>`) +
    `</div>`).join("");
}

// ---------- 事件绑定与轮询 ----------
document.querySelectorAll("button[data-kind]").forEach(btn => {
  btn.addEventListener("click", async () => {
    await getJSON("/api/fault/inject", {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ kind: btn.dataset.kind }),
    });
    refresh();
  });
});
$("btn-clear").addEventListener("click", async () => {
  await getJSON("/api/fault/clear", { method: "POST" });
  refresh();
});
$("btn-trace").addEventListener("click", doTrace);
$("btn-loop").addEventListener("click", doLoop);

async function refresh() {
  snap = await getJSON("/api/snapshot");
  renderFault();
  renderDomains();
  renderTopology();
  renderAlarms();
  renderBandwidth();
  if (!$("trace-src").innerHTML) fillSelects();
}

refresh();
setInterval(refresh, 1000);
