"use strict";
const $ = id => document.getElementById(id);
const show = (id, visible) => { $(id).hidden = !visible; };
const text = (id, value) => { $(id).textContent = value; };
function escapeHTML(value) {
  return String(value ?? "").replace(/[&<>"']/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c]));
}
const icon = name => '<svg aria-hidden="true"><use href="#' + name + '"/></svg>';
const modal = $("modal");
const token = location.hash.slice(1) || sessionStorage.getItem("sfa");
if (location.hash) {
  history.replaceState(null, "", "/");
  sessionStorage.setItem("sfa", token);
}
let current, pendingConfirm, toastTimer, previousDevices, previousActivity;
let busy = false, stopped = false, polling = false;

async function request(action) {
  const options = {method:action ? "POST" : "GET", headers:{Authorization:"Bearer " + token}, cache:"no-store"};
  if (action) {
    options.body = JSON.stringify(action);
    options.headers["Content-Type"] = "application/json";
  }
  const response = await fetch(action ? "/api/action" : "/api/status", options);
  const result = await response.json();
  if (!response.ok) throw new Error(result.message || "本机程序没有响应");
  return result;
}
function toast(message) {
  text("toast", message);
  show("toast", true);
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => show("toast", false), 4600);
}
function report(message) {
  if (modal.open) {
    text("modalError", message);
    show("modalError", true);
  } else toast(message);
}
function panel(id, title) {
  text("modalTitle", title);
  for (const view of ["addForm","deleteForm","settings","official","confirmPanel"]) show(view, id === view);
  show("modalError", false);
  if (!modal.open) modal.showModal();
  $(id).querySelector("input:not([readonly]),button")?.focus();
}
function confirmation(title, explanation, label, action) {
  text("confirmText", explanation);
  text("confirmBtn", label);
  pendingConfirm = action;
  panel("confirmPanel", title);
}
async function copy(value) {
  try {
    await navigator.clipboard.writeText(value);
    if (modal.open) {
      text("copyPassword", "已复制");
      return;
    }
    toast("已复制到剪贴板");
  } catch {
    if (modal.open) {
      $("officialPassword").type = "text";
      $("officialPassword").select();
    }
    report("浏览器没有剪贴板权限，请手动选中复制");
  }
}
function size(n) {
  if (n < 1024) return n + " B";
  const units = ["KiB","MiB","GiB","TiB","PiB"];
  let index = -1;
  do { n /= 1024; index++; } while (n >= 1024 && index < units.length - 1);
  return n.toFixed(1) + " " + units[index];
}
const stages = {QUEUED:"已登记",ARCHIVED:"已归档",ACK:"收到回执",KEEP:"保留原件",DELETED:"已删原件",RETRY:"待重试",MISSING:"原件缺失",HOLD:"待核对"};
const special = ["RETRY","MISSING","HOLD"];
function displayTime(when) {
  const d = new Date(when);
  const pad = n => String(n).padStart(2,"0");
  return pad(d.getMonth()+1) + "-" + pad(d.getDate()) + " " + [d.getHours(),d.getMinutes(),d.getSeconds()].map(pad).join(":");
}
function activity(items, server) {
  const key = JSON.stringify(items);
  if (key === previousActivity) return;
  previousActivity = key;
  const seen = new Set();
  const deliveries = items.filter(item => {
    if (!item.id) return true;
    if (seen.has(item.id)) return false;
    seen.add(item.id);
    return true;
  });
  $("activity").innerHTML = deliveries.slice(0,12).map(item => {
    const warning = special.includes(item.stage);
    const badge = warning ? "warn" : ["KEEP","QUEUED"].includes(item.stage) ? "dim" : "";
    const details = item.stage === "ARCHIVED" ? "SHA-256 " + item.detail : item.detail;
    return '<div class="record"><time>' + escapeHTML(displayTime(item.time)) + '</time>' +
      '<span class="tag ' + badge + '">' + escapeHTML(stages[item.stage] || item.stage) + '</span>' +
      '<div class="filename" title="' + escapeHTML(details) + '">' + icon("fileIcon") + escapeHTML(item.file || "同步目录") +
      ((warning || item.stage === "KEEP" || item.stage === "DELETED") ?
        "<small>" + escapeHTML(item.stage === "KEEP" && item.detail === "保留原件" || item.stage === "DELETED" ? "已收到归档回执" : item.detail) + "</small>" : "") + '</div>' +
      '<small>' + escapeHTML(server ? item.device + " · " : "") + size(item.bytes || 0) + '</small></div>';
  }).join("") || '<div class="empty">' + icon("fileIcon") + (server ? "还没有归档记录。可以在客户端发送测试文件。" : "还没有回传记录。连接后先发送测试文件。") + '</div>';
}
function devices(list, server) {
  const key = JSON.stringify(list);
  if (key === previousDevices) return;
  previousDevices = key;
  const focused = document.activeElement;
  const restore = $("devices").contains(focused) ? focused.dataset?.button : "";
  $("devices").innerHTML = list.map((d, i) => {
    const p = d.progress;
    const percent = Math.min(100,Math.max(0,p?.completion || 0));
    const status = d.paused ? "已暂停" : d.connected ? "已连接" : "等待连接";
    const description = d.connected ? ((d.connection || "").toLowerCase().includes("relay") ? " · 中继" : " · 直连") : "";
    const buttons = server ?
      '<button data-button="open' + i + '" class="quiet" title="打开设备归档目录">' + icon("folder") + '归档</button>' +
      '<button data-button="state' + i + '" class="plain">' + (d.paused ? "恢复" : "暂停") + '</button>' :
      '<small>' + d.pending + ' 份待确认</small>';
    return '<div class="device"><div class="name">' + icon("screen") + '<div><b>' + escapeHTML(d.name) + '</b>' +
      '<small title="' + escapeHTML(d.id) + '">' + escapeHTML(d.id.slice(0,7)) + '…' + escapeHTML(d.id.slice(-7)) + '</small></div></div>' +
      '<span class="badge ' + (d.connected ? "" : "dim") + '">' + status + description + '</span>' +
      '<div>' + (d.connected && p ? '<small>同步 ' + percent.toFixed(1) + '% · ' + (p.needBytes > 0 ? '剩余 ' + size(p.needBytes) : server ? '待确认 ' + d.pending : '数据目录') +
      '</small><progress aria-label="数据同步" max="100" value="' + percent + '"></progress>' :
      '<small>' + (d.paused ? "已暂停收件" : "等待对端上线") + '</small>') + '</div>' +
      '<div class="actions">' + buttons + '</div></div>' +
      (d.error && !d.paused ? '<p class="errorline">' + escapeHTML(d.error) + '</p>' : "");
  }).join("") || '<div class="empty">' + icon("screen") + '请把配对信息发给现场，取得客户端设备 ID 后，点击「添加设备」。</div>';
  if (restore) $("devices").querySelector('[data-button="' + restore + '"]')?.focus({preventScroll:true});
}

function setup(v, server) {
  show("serverSetup", server);
  show("clientSetup", !server);
  text("introRole", server ? "服务端设置" : "客户端设置");
  text("introTitle", server ? "在这台电脑接收并归档文件" : "把现场文件传回服务端");
  text("introDesc", server ? "可接入多台设备，每台设备的文件分开保存。" : "Syncthing 直接监听成品目录，默认保留本机原件。");
  text("folderLabel", server ? "本机归档目录" : "默认发送目录");
  text("defaultPath", v.path);
  const steps = server ? [
    ["生成配对信息","选择网络方式，将配对信息发给现场。"],
    ["添加现场设备","核对客户端设备 ID，给每台设备取一个唯一名称。"],
    ["核对第一份归档","在客户端发送测试文件，检查归档和回执。"]
  ] : [
    ["粘贴配对信息","从接收文件的电脑复制完整的 SFA3 配对信息。"],
    ["让服务端添加本机","把下一页显示的设备 ID 发给服务端。"],
    ["发送测试文件","等到归档回执后，再决定是否启用自动清理。"]
  ];
  $("steps").innerHTML = steps.map(([title, hint]) => "<li><b>" + title + "</b><small>" + hint + "</small></li>").join("");
}

function expandPair(expanded) {
  $("togglePair").setAttribute("aria-expanded", String(expanded));
  show("pairDetail", expanded);
}
$("togglePair").onclick = () => expandPair($("pairDetail").hidden);

function render(v) {
  const first = !current || Boolean(current.mode) !== Boolean(v.mode);
  current = v;
  const server = v.role === "server", ready = v.engine === "ready";
  const peers = v.devices || [];
  const connected = peers.filter(d => d.connected).length;
  if (first) {
    const role = server ? "服务端" : "客户端";
    document.title = role + " · Syncthing File Archiver";
    text("role", role);
    text("versions", "File Archiver " + v.version + "  ·  Syncthing " + v.syncthing);
    if (!v.mode) setup(v, server);
    else expandPair(server ? peers.length === 0 : !v.hasReceipt);
    $("mainBtn").innerHTML = server ? icon("plus") + "添加设备" : icon("fileIcon") + "发送测试文件";
  }
  show("tools", true);
  show("setup", !v.mode);
  show("dashboard", Boolean(v.mode));
  show("notice", Boolean(v.error));
  text("notice", v.error || "");
  text("engine", ({setup:"等待设置",ready:"本机运行中",starting:"正在启动",error:"连接异常"})[v.engine] || "读取中");
  $("engine").className = "badge " + (ready ? "" : "dim");
  $("officialBtn").disabled = !ready;
  $("restartBtn").disabled = !v.mode;
  if (!v.mode) return;
  text("network", (server ? "服务端" : "客户端") + "  /  " + (v.mode === "direct" ? "内网直连 · " + v.address : v.relay ? "已加入公共中继" : "正在联系公共中继"));
  text("title", server ? "文件归档" : "现场回传");
  text("connectedLabel", server ? "已连接设备" : "服务端连接");
  text("connected", server ? connected + " / " + peers.length : connected ? "已连接" : "等待连接");
  text("connectionHint", !ready ? "请检查本机运行状态" : !connected ? (server ? "等待现场客户端接入" : "请确认服务端已添加本机") :
    (server ? "每台设备独立归档" : v.hasReceipt ? "已验证回执链路" : "请发送测试文件"));
  text("pendingLabel", server ? "待归档记录" : "待确认文件");
  text("pending", String(peers.reduce((sum,d) => sum + d.pending, 0)));
  text("pendingHint", server ? "校验并归档后发送回执" : "以归档回执为准");
  text("diskLabel", server ? "归档磁盘可用" : "发送磁盘可用");
  text("free", v.total ? size(v.free) : "—");
  text("diskTotal", v.total ? "共 " + size(v.total) + (v.free < v.total * 0.05 ? " · 空间紧张" : "") : "正在读取磁盘");
  $("disk").value = v.total ? 100 - v.free * 100 / v.total : 0;
  $("disk").className = v.free < v.total * 0.05 ? "low" : "";
  text("infoTitle", server ? "配对信息" : "本机设备 ID");
  text("copyText", server ? "复制配对信息" : "复制设备 ID");
  text("pairValue", server ? v.invite : v.id);
  text("pairHelp", server ? "发给可信客户端，核对对方返回的设备 ID 后再添加设备。" : "把这串 ID 发给服务端管理员，请对方添加本机。");
  text("pathTitle", server ? "本机归档目录" : "本机发送目录");
  text("pathLabel", server ? "按设备名称分开存放，现场删除不影响已归档文件。" : "只回传此目录及子目录。先写 .part，完成后改成唯一文件名，收到回执前请勿改动。");
  text("path", v.path);
  text("peerTitle", server ? "现场设备" : "连接详情");
  text("peerHint", "同步进度来自 Syncthing");
  show("cleanupPanel", !server);
  text("cleanupState", v.cleanup ? "已开启" : "已关闭");
  $("cleanupState").className = "tag " + (v.cleanup ? "warn" : "dim");
  text("cleanupBtn", v.cleanup ? "关闭清理" : "设置清理");
  $("cleanupBtn").disabled = !v.cleanup && !v.hasReceipt;
  text("cleanupHelp", v.cleanup ? "仅清理本次开启后新登记且通过归档复核的文件，已保留的原件不受影响。" :
    v.hasReceipt ? "当前保留本机原件。服务端独立归档后，可按需释放现场磁盘空间。" : "当前保留本机原件。发送测试文件并收到第一份归档回执后可开启。");
  devices(peers, server);
  activity(v.activity || [], server);
}

async function refresh() {
  if (stopped || polling || busy) return;
  polling = true;
  try {
    const data = await request();
    if (!stopped && !busy) {
      render(data);
      show("offline", false);
    }
  } catch (e) {
    show("offline", true);
    text("offline", "无法连接本机程序。请确认启动窗口仍在运行，重新双击启动程序可打开新页面。");
    show("tools", false);
    show("dashboard", false);
    show("setup", false);
  } finally { polling = false; }
}

async function act(action) {
  if (busy || stopped) return;
  busy = true;
  const button = document.activeElement;
  if (button instanceof HTMLButtonElement) button.disabled = true;
  show("modalError", false);
  try {
    const result = await request(action);
    if (action.kind === "official") {
      $("officialLink").href = result.url;
      $("officialPassword").value = result.password;
      text("copyPassword", "复制密码");
      panel("official","Syncthing 官方面板");
      return;
    }
    modal.close();
    if (action.kind === "stop") {
      stopped = true;
      show("tools", false);
      show("setup", false);
      show("dashboard", false);
      show("notice", false);
      text("offline", "已请求停止本机程序。等待启动窗口退出后即可关闭此页。");
      show("offline", true);
      return;
    }
    if (result.message) toast(result.message);
  } catch (e) {
    report(e.message || "操作未完成，请检查连接");
  } finally {
    busy = false;
    if (button instanceof HTMLButtonElement) button.disabled = false;
    refresh();
  }
}

$("serverSetup").onchange = () => {
  const direct = $("serverSetup").elements.mode.value === "direct";
  show("directField", direct);
  $("address").required = direct;
};
$("serverSetup").onsubmit = event => {
  event.preventDefault();
  const mode = $("serverSetup").elements.mode.value;
  act({kind:"configure", mode, address:mode === "direct" ? $("address").value.trim() : ""});
};
$("inviteInput").oninput = () => {
  text("inviteHint", $("inviteInput").value.trim().startsWith("SFA3/relay/") ?
    "跨网回传将使用公共发现和加密中继。请确认网络许可后再连接。" : "仅接受可信服务端发来的配对信息。");
};
$("clientSetup").onsubmit = event => {
  event.preventDefault();
  act({kind:"join", invite:$("inviteInput").value.trim(), source:$("source").value.trim()});
};
$("mainBtn").onclick = () => {
  if (current.role === "server") {
    $("addForm").reset();
    panel("addForm", "添加现场设备");
  } else act({kind:"probe"});
};
$("addForm").onsubmit = event => {
  event.preventDefault();
  act({kind:"add",id:$("deviceID").value.trim(),name:$("deviceName").value.trim()});
};
$("copyBtn").onclick = () => copy($("pairValue").textContent);
$("openBtn").onclick = () => act({kind:"open"});
$("devices").onclick = event => {
  const button = event.target.closest("button");
  if (!button) return;
  const match = /^(state|open)(\d+)$/.exec(button.dataset.button);
  if (!match) return;
  const d = current.devices[Number(match[2])];
  if (match[1] === "open") return act({kind:"open",id:d.id});
  if (d.paused) return act({kind:"resume",id:d.id});
  confirmation("暂停接收", "暂停「" + d.name + "」的新同步与归档，已归档文件和已发出的回执不变。", "暂停设备", {kind:"pause",id:d.id});
};
$("cleanupBtn").onclick = () => {
  if (current.cleanup) return act({kind:"cleanup",enable:false});
  $("deleteForm").reset();
  panel("deleteForm","开启归档后自动清理");
};
$("deleteForm").onsubmit = event => {
  event.preventDefault();
  act({kind:"cleanup",enable:true,confirm:$("confirm").value});
};
$("closeBtn").onclick = () => modal.close();
modal.onclose = () => {
  $("officialPassword").value = "";
  $("officialPassword").type = "password";
  $("officialLink").removeAttribute("href");
  $("confirm").value = "";
};
$("settingsBtn").onclick = () => panel("settings","本机管理");
$("officialBtn").onclick = () => act({kind:"official"});
$("copyPassword").onclick = () => copy($("officialPassword").value);
$("restartBtn").onclick = () => confirmation("重新连接", "本机 Syncthing 将重新启动，所有设备会短暂断开。原件和归档不会被清空。", "重新连接", {kind:"reconnect"});
$("stopBtn").onclick = () => confirmation("停止本机程序", "停止本机的传输与归档。下次启动会自动加载当前配对信息。", "确认停止", {kind:"stop"});
$("confirmBtn").onclick = () => act(pendingConfirm);
refresh();
setInterval(refresh, 2400);
