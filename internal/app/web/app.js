"use strict";

const $ = id => document.getElementById(id);
const show = (id, visible) => { $(id).hidden = !visible; };
function setText(node, value) {
  if (node.textContent !== String(value)) node.textContent = value;
}
const text = (id, value) => setText($(id), value);
const modal = $("modal");
const stages = {
  QUEUED: "已登记", ARCHIVED: "已归档", ACK: "收到回执", KEEP: "保留原件",
  DELETED: "已删原件", RETRY: "待重试", MISSING: "原件缺失", HOLD: "待核对"
};
const changedOriginal = e => e?.stage === "KEEP" && Boolean(e.detail) && e.detail !== "保留原件";
const warning = e => ["RETRY", "MISSING", "HOLD"].includes(e?.stage) || changedOriginal(e);
let current, confirmationAction, trial, toastTimer, pollController;
let stopped = false, busy = false, manualPair = false;

// Keep the local session out of browser history, links and error messages.
// Still allow this page to work if the browser has disabled session storage.
function sessionToken() {
  const fromURL = location.hash.slice(1);
  if (location.hash) history.replaceState(null, "", "/");
  try {
    if (fromURL) sessionStorage.setItem("sfa", fromURL);
    return fromURL || sessionStorage.getItem("sfa");
  } catch {
    return fromURL;
  }
}
const token = sessionToken();

async function request(action, signal) {
  const options = {
    method: action ? "POST" : "GET", signal, redirect: "error", cache: "no-store",
    headers: {Authorization: "Bearer " + token}
  };
  if (action) {
    options.body = JSON.stringify(action);
    options.headers["Content-Type"] = "application/json";
  }
  const res = await fetch(action ? "/api/action" : "/api/status", options);
  const data = await res.json();
  if (!res.ok) {
    const err = new Error(data.message || "本机程序未完成操作");
    err.status = res.status;
    throw err;
  }
  return data;
}

function toast(message) {
  text("toast", message);
  show("toast", true);
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => show("toast", false), 4400);
}

function feedback(message) {
  if (modal.open) {
    text("modalError", message);
    show("modalError", true);
  } else if (current && !current.mode) {
    const id = current.role + "Error";
    text(id, message);
    show(id, true);
    $(id).scrollIntoView({block: "nearest"});
  } else toast(message);
}

function panel(id, title) {
  text("modalTitle", title);
  for (const view of ["addForm", "deleteForm", "settings", "official", "confirmPanel"]) show(view, id === view);
  show("modalError", false);
  show("modalStatus", false);
  show("toast", false);
  if (!modal.open) modal.showModal();
  // On a destructive confirmation, the safe way back gets focus first.
  const first = $(id).querySelector("input:not([readonly])") || $(id).querySelector("button:enabled:not([hidden])");
  (id === "confirmPanel" || !first ? $("closeBtn") : first).focus();
}

function confirmation(title, explanation, label, action) {
  text("confirmText", explanation);
  text("confirmBtn", label);
  $("confirmBtn").className = action.kind === "stop" ? "danger wide" : "primary wide";
  confirmationAction = action;
  panel("confirmPanel", title);
}

async function copy(value, fallback) {
  try {
    await navigator.clipboard.writeText(value);
    if (modal.open) {
      text("modalStatus", "已复制到剪贴板");
      show("modalStatus", true);
      show("modalError", false);
    } else toast("已复制到剪贴板");
  } catch {
    if (fallback) {
      if (fallback.type === "password") {
        feedback("未获得剪贴板权限。确认周围无人查看后，可点「显示密码」手动复制。");
        return;
      } else if (fallback.tagName === "INPUT") {
        fallback.focus();
        fallback.select();
      } else {
        const range = document.createRange();
        range.selectNodeContents(fallback);
        const selection = window.getSelection();
        selection.removeAllRanges();
        selection.addRange(range);
      }
      feedback("未获得剪贴板权限，请手动复制选中的内容。");
    } else feedback("未获得剪贴板权限，请在配对信息中手动复制。");
  }
}

function size(n) {
  if (n < 1024) return n + " B";
  const units = ["KiB", "MiB", "GiB", "TiB", "PiB"];
  let index = -1;
  do { n /= 1024; index++; } while (n >= 1024 && index < units.length - 1);
  return n.toFixed(1) + " " + units[index];
}

function percentage(value, complete) {
  if (!complete && value >= 99.95) return "> 99.9%";
  if (value > 0 && value < 0.05) return "< 0.1%";
  return value.toFixed(1) + "%";
}

function displayTime(when, full = false) {
  const date = new Date(when);
  if (isNaN(date.getTime())) return "—";
  const pad = n => String(n).padStart(2, "0");
  const prefix = full || date.getFullYear() !== new Date().getFullYear() ? date.getFullYear() + "-" : "";
  return prefix + pad(date.getMonth() + 1) + "-" + pad(date.getDate()) + " " +
    [date.getHours(), date.getMinutes(), date.getSeconds()].map(pad).join(":");
}

function elapsed(when) {
  if (!when || isNaN(Date.parse(when))) return "";
  const minutes = Math.max(0, Math.floor((Date.now() - Date.parse(when)) / 60000));
  if (!minutes) return "不足 1 分钟";
  if (minutes < 60) return minutes + " 分钟";
  if (minutes < 1440) return Math.floor(minutes / 60) + " 小时 " + minutes % 60 + " 分钟";
  return Math.floor(minutes / 1440) + " 天 " + Math.floor(minutes / 60) % 24 + " 小时";
}

function runInfo(v) {
  const modes = {
    desktop: ["用户后台", "退出托盘不会停止传输，注销 Windows 后会停止。完成配对后，右键托盘图标可设置「登录 Windows 后启动」。"],
    service: ["Windows 系统服务", "退出托盘或注销不会停止传输。如需停用，请在 Windows 服务管理器中停止此服务，或使用 service stop 命令。"],
    systemd: ["systemd 服务", "关闭终端不影响服务。启动和停止由 systemd 管理。"],
    foreground: ["前台运行", "请保留启动终端。关闭终端可能停止传输。"]
  };
  const [mode, help] = modes[v.runtime] || modes.foreground;
  const title = {setup: "等待设置", ready: mode, starting: "正在启动", error: "本机异常"};
  text("engine", title[v.engine] || "读取中");
  $("engine").className = "badge " + (v.engine === "ready" ? "" : v.engine === "error" ? "warn" : "dim");
  text("runtime", mode);
  text("since", v.startedAt ? "本次启动于 " + displayTime(v.startedAt, true) : "");
  text("runHelp", "关闭管理页不影响运行。" + help);
  const runtimeHint = v.runtime === "desktop" && v.mode ? " · 右键托盘图标可设置登录自启" :
    mode === "前台运行" ? "，请保留终端" : "";
  text("runtimeHint", "只在本机管理 · 关闭网页后继续运行" + runtimeHint);
  text("versions", "File Archiver " + v.version + "  ·  Syncthing " + v.syncthing);
  show("stopBtn", v.runtime !== "service");
  $("officialBtn").disabled = v.engine !== "ready";
  $("restartBtn").disabled = !v.mode;
}

function setup(v, server) {
  show("serverSetup", server);
  show("clientSetup", !server);
  text("introRole", server ? "服务端设置" : "客户端设置");
  text("introTitle", server ? "在这台电脑接收文件" : "把现场文件传回服务端");
  text("introDesc", server ? "接入多台现场设备，文件按设备名称独立归档。" : "只发送指定目录的成品。每份文件完成归档后，都会收到对应的回执。");
  const steps = server ? [
    ["生成配对信息", "选择网络方式，确认归档位置。"],
    ["添加现场设备", "发送配对信息，用对方返回的设备 ID 授权。"],
    ["核对首次归档", "让客户端发送测试文件，再打开归档目录核对。"]
  ] : [
    ["填写配对信息", "从接收文件的电脑复制完整配对信息。"],
    ["登记本机", "把下一页的设备 ID 发给服务端管理员添加。"],
    ["发送测试文件", "收到回执后核对归档，再决定是否开启清理。"]
  ];
  $("steps").replaceChildren();
  for (const [title, detail] of steps) {
    const li = document.createElement("li");
    const label = document.createElement("b");
    const hint = document.createElement("small");
    label.textContent = title;
    hint.textContent = detail;
    li.append(label, hint);
    $("steps").append(li);
  }
  const field = server ? "archive" : "source";
  text(field + "Path", $(field).value.trim() || v.path);
}

function expandPair(expanded) {
  $("togglePair").setAttribute("aria-expanded", String(expanded));
  show("pairDetail", expanded);
}

function pairing(v, server, list, connected, canOpen) {
  const hasArchive = list.some(d => d.lastSuccess) || v.activity?.some(e => e.stage === "ARCHIVED");
  const needsPair = server ? !list.length : !connected && !v.hasReceipt;
  if (!manualPair) expandPair(needsPair);
  const linkedByRelay = list.some(d => !d.paused && d.connected && d.connection?.toLowerCase().includes("relay"));
  text("network", v.mode === "direct" ? "直连 · " + v.address :
    linkedByRelay ? "设备已通过中继连接" :
    v.relay ? "已加入公共中继" : "跨网回传 · 等待中继");
  text("infoTitle", server ? "配对信息" : "本机设备 ID");
  const waitingForRelay = server && v.mode === "relay" && !v.relay && !connected;
  text("pairTitle", waitingForRelay ? "等待本机加入公共中继" :
    server ? "将配对信息发给可信客户端" : "把这台设备的 ID 发给服务端管理员");
  text("copyText", server ? "复制配对信息" : "复制设备 ID");
  text("pairValue", server ? v.invite : v.id);
  text("pairHelp", waitingForRelay ?
    "请先等本机显示「已加入公共中继」，再把配对信息发给客户端。" : server ?
    "客户端粘贴后会显示自己的设备 ID。核对完整 ID，再点击「添加设备」。" :
    "请对方在服务端点击「添加设备」，填写这个 ID。两端保持运行，连接成功后发送测试文件。");
  text("mainText", server ? "添加设备" : "发送测试文件");
  $("mainIcon").setAttribute("href", server ? "#plus" : "#send");
  text("pathTitle", server ? "本机归档目录" : "本机发送目录");
  text("pathLabel", server ? "按设备名称分开保存。客户端删除原件后，独立归档仍保留。" :
    "只发送此目录及子目录。写完 .part 临时文件后改成唯一文件名，收到回执前请勿移动或覆盖。");
  text("path", v.path);
  show("openBtn", canOpen);
  nextAction(v, server, list, connected, hasArchive);
}

function nextAction(v, server, list, connected, hasArchive) {
  // The last event describes an observation, not an exact live error count.
  const issue = list.find(d => !d.paused && (d.error || warning(d.last)));
  let next = "";
  show("locateIssue", Boolean(issue));
  $("nextStep").classList.toggle("issue", Boolean(issue));
  if (issue) {
    const reason = issue.error || issue.last.detail || stages[issue.last.stage];
    const guidance = ["MISSING", "HOLD"].includes(issue.last?.stage) ?
      "请暂停采集和清理，先核对原件与归档。" : "";
    next = ["最近异常", issue.name, reason.length > 100 ? reason.slice(0, 100) + "…" : reason, guidance].filter(Boolean).join(" · ");
    $("locateIssue").dataset.device = issue.id;
  } else if (v.engine === "ready" && !trial && !v.error) {
    if (server && connected && !hasArchive) {
      next = "已连接。请让现场客户端发送测试文件，归档成功后在下方「最近记录」核对。";
    } else if (!server && connected && !v.hasReceipt) {
      next = list.some(d => d.pending) ? "正在等待归档回执。同步到 100% 后还需核验归档，请保留原件。" :
        "已连接。请先发送一份测试文件，看到「收到回执」后核对服务端归档。";
    } else if (!connected && v.mode === "relay" && v.relay &&
        list.some(d => !d.paused && d.offlineSince && Date.now() - Date.parse(d.offlineSince) >= 180000)) {
      next = "两端都已加入中继仍未连通时，请先核对设备 ID 与暂停状态，再在客户端执行一次「更多操作 → 重新连接所有设备」。待确认的原件会保留。";
    } else if (!connected && list.some(d => !d.paused) && $("pairDetail").hidden) {
      next = v.mode === "relay" ? "等待对端上线。加入中继后还需两端完成配对并保持运行，请核对设备 ID、外网访问以及服务端是否暂停了设备。" :
        "等待对端上线。请确认服务端已添加设备且未暂停，核对配对 ID、内网地址和端口。";
    }
  }
  text("nextText", next);
  show("nextStep", Boolean(next));
}

// First contact can take a while. Reserve the offline label for peers with a
// past successful delivery and a current disconnection observed by this run.
function knownOffline(d) {
  return !d.paused && !d.connected && Boolean(d.lastSuccess && d.offlineSince);
}

function metrics(v, server, list, connected) {
  const waiting = list.reduce((n, d) => n + d.pending, 0);
  const paused = list.filter(d => d.paused).length;
  const offline = list.filter(knownOffline).length;
  const connecting = list.length - connected - paused - offline;
  text("connectedLabel", server ? "已连接设备" : "服务端连接");
  text("connected", server ? connected + " / " + list.length : connected ? "已连接" : offline ? "已离线" : "等待连接");
  const countHint = [offline && offline + " 台离线", connecting && connecting + " 台等待连接", paused && paused + " 台已暂停"].filter(Boolean).join(" · ");
  text("connectionHint", v.engine !== "ready" ? "请检查本机状态" : server ?
    (!list.length ? "等待添加设备" : countHint || "全部在线") :
    connected ? (v.hasReceipt ? "已收到过归档回执" : "等待首份回执") :
      v.hasReceipt ? "自动重连中，请保留未确认的原件" : "请确认服务端已添加本机");
  text("pendingLabel", server ? "本机待归档" : "待确认文件");
  text("pending", String(waiting));
  text("pendingHint", server ? "只统计本机已收到的记录" : "收到回执并复核后完成");
  text("diskLabel", server ? "归档盘可用" : "发送盘可用");
  text("free", v.total ? size(v.free) : "—");
  const used = v.total ? 100 - v.free * 100 / v.total : 0;
  text("diskTotal", v.total ? "共 " + size(v.total) + " · 已用 " + percentage(used, v.free === 0) + (v.free < v.total * 0.05 ? " · 空间紧张" : "") :
    v.diskWarning ? "暂时无法读取" : "正在读取磁盘");
  $("disk").hidden = !v.total;
  $("disk").value = used;
  $("disk").className = v.free < v.total * 0.05 ? "low" : "";
}

function cleanup(v, server) {
  show("cleanupPanel", !server);
  if (server) return;
  text("cleanupState", v.cleanupBlocked ? "已暂停" : v.cleanup ? "已开启" : "已关闭");
  $("cleanupState").className = "tag " + (v.cleanup ? "warn" : "dim");
  text("cleanupBtn", v.cleanupBlocked ? "重试关闭" : v.cleanup ? "关闭清理" : "设置清理");
  $("cleanupBtn").disabled = !v.cleanup && !v.hasReceipt;
  text("cleanupHelp", v.cleanupBlocked ? "关闭设置未保存。请修复工作区空间或权限后重试关闭，重启前务必确认已关闭。" : v.cleanup ?
    "仅本次开启后新登记的文件，在收到回执并复核通过后永久删除。重启后仍生效。" :
    v.hasReceipt ? "当前保留原件。核对服务端归档后，可按需开启清理，之前已登记的文件不会补删。" :
      "当前保留原件。先发送测试文件，收到第一份有效归档回执后才能开启。");
}

function trackTrial(v, connected) {
  show("trial", Boolean(trial));
  if (!trial) return;
  const item = v.probes?.find(e => e.file === trial.file) || v.activity?.find(e => e.file === trial.file);
  if (item) trial.event = item;
  const stage = trial.event?.stage;
  const review = changedOriginal(trial.event);
  const complete = !review && (stage === "KEEP" || stage === "DELETED");
  const done = complete ? 4 : review || stage === "ACK" ? 3 : stage === "QUEUED" ? 2 : 1;
  text("trialFile", trial.file);
  text("trialArchive", done >= 3 ? "已归档" : "等待归档");
  text("trialOutcome", complete ? stages[stage] : "核对原件");
  for (const [i, el] of [...$("trialSteps").children].entries()) el.classList.toggle("done", i < done);
  const late = Date.now() - trial.started > 60000;
  let message;
  if (review) message = "已收到归档回执，原件需核对。" + trial.event.detail + "。请检查发送目录和独立归档。";
  else if (warning(trial.event)) message = stages[stage] + " · " + trial.event.detail;
  else if (stage === "DELETED") message = "已收到归档回执，测试原件已删除。请到服务端核对独立归档。";
  else if (stage === "KEEP") message = "已收到归档回执，原件保留在发送目录。请打开服务端的归档目录核对文件。";
  else if (stage === "ACK") message = "已收到归档回执，请查看对应的原件处理记录。";
  else if (late) message = "尚未看到对应回执。请检查两端连接、最近记录或 state/activity.log，核对同一文件名。";
  else if (!connected) message = "已创建测试文件，连接恢复后会自动回传。";
  else if (stage === "QUEUED") message = "已登记。同步完成后还要等待服务端校验并写入回执。";
  else message = "正在等待文件登记，通常需要几秒钟。";
  text("trialMessage", message);
  $("trial").classList.toggle("attention", warning(trial.event) || (late && !complete));
}

// Reuse rows between refreshes so an expanded device, a selected ID and a
// keyboard user's focus remain intact even as transfer progress changes.
function updateRows(root, template, data, empty, renderRow) {
  if (!data.length) {
    let note = root.querySelector(".empty");
    if (!note) {
      note = document.createElement("p");
      note.className = "empty";
      root.replaceChildren(note);
    }
    setText(note, empty);
    return;
  }
  const old = new Map(Array.from(root.children, node => [node.dataset.key, node]));
  const next = data.map((item, index) => {
    const row = old.get(item.key) || $(template).content.firstElementChild.cloneNode(true);
    old.delete(item.key);
    row.dataset.key = item.key;
    renderRow(row, item, index);
    return row;
  });
  const focused = root.contains(document.activeElement) ? document.activeElement : null;
  for (const row of old.values()) row.remove();
  next.forEach((row, index) => {
    if (root.children[index] !== row) root.insertBefore(row, root.children[index] || null);
  });
  if (focused?.isConnected && document.activeElement !== focused) focused.focus({preventScroll: true});
}

function toggleIdentity(row, expanded) {
  row.querySelector(".identity").setAttribute("aria-expanded", String(expanded));
  row.querySelector(".peerDetails").hidden = !expanded;
}

function devices(list, server, canOpen) {
  text("peerTitle", server ? "现场设备" : "连接详情");
  text("peerHint", "同步进度只反映数据目录，归档以回执为准");
  const data = list.map(device => ({key: device.id, device}));
  const empty = server ? "还没有设备。取得客户端设备 ID 后，点击「添加设备」。" : "等待服务端信息";
  updateRows($("devices"), "deviceRow", data, empty, (row, {device: d}, index) => {
    const el = selector => row.querySelector(selector);
    const set = (sel, val) => setText(el(sel), val);
    const detailID = "peer-" + index;
    el(".peerDetails").id = detailID;
    el(".identity").setAttribute("aria-controls", detailID);
    set(".peerName", d.name);
    set(".shortID", d.id.slice(0, 7) + "…" + d.id.slice(-7));
    set(".peerID", d.id);
    el(".archivePath").hidden = !server;
    set(".archivePath code", d.path);
    set(".state", d.paused ? "已暂停" : d.connected ? "已连接" : knownOffline(d) ? "已离线" : "等待连接");
    el(".state").className = "state badge " + (d.paused ? "dim" : d.connected ? "" : "warn");
    const connection = (d.connection || "").toLowerCase();
    const method = connection.includes("relay") ? "中继" : connection ? "直连" : "已建立连接";
    const away = elapsed(d.offlineSince);
    set(".connection", d.paused ? "已暂停收件" : d.connected ? method : away ? "等待 " + away : "等待对端上线");
    const syncing = d.connected && d.progress;
    const percent = Math.min(100, Math.max(0, d.progress?.completion || 0));
    el(".percent").hidden = !syncing;
    el(".percent").value = percent;
    const bytes = d.progress?.needBytes;
    const pending = d.pending + (server ? " 份待归档" : " 份待确认");
    const wait = d.pending && Date.now() - Date.parse(d.pendingSince) >= 60000 && elapsed(d.pendingSince);
    set(".progressLabel", syncing ? "同步 " + percentage(percent, percent === 100 && !bytes) + (bytes > 0 ? " · 剩余 " + size(bytes) : "") : "数据同步 —");
    set(".waiting", pending + (wait ? " · 持续 " + wait : ""));
    const latest = d.lastSuccess;
    set(".successLabel", server ? "最近归档" : "最近回执");
    set(".successTime", latest ? displayTime(latest.time) : "暂无记录");
    el(".successFile").hidden = !latest?.file;
    set(".successFile p", server ? "最近归档的文件" : "最近收到回执的文件");
    set(".successFile code", latest?.file || "");
    el(".actions").hidden = !server;
    el(".viewPath").dataset.button = "open" + index;
    set(".viewPath span", canOpen ? "归档" : "复制路径");
    el(".viewPath").setAttribute("aria-label", (canOpen ? "打开归档目录" : "复制路径") + " · " + d.name);
    const toggle = d.paused ? "恢复" : "暂停";
    el(".toggle").dataset.button = "state" + index;
    el(".toggle").setAttribute("aria-label", toggle + " · " + d.name);
    set(".toggle", toggle);
    const failed = warning(d.last) ? "最近异常 · " + d.last.detail : "";
    const explanation = d.paused ? "" : d.error || failed;
    el(".errorline").hidden = !explanation;
    set(".errorline", explanation);
  });
}

// One delivery can produce QUEUED, ACK and KEEP or DELETED. Display its
// latest result and retain all available events in a keyboard-openable row.
function activity(items, server) {
  const groups = new Map();
  for (const item of items) {
    const key = item.device + "/" + (item.id || item.time + "/" + item.stage + "/" + item.file);
    if (!groups.has(key)) groups.set(key, {key, events: []});
    groups.get(key).events.push(item);
  }
  const empty = server ? "尚无归档记录。请在客户端发送测试文件。" :
    trial ? "测试文件已创建，登记后会在这里显示进度。" : "尚无回传记录。连接后请先发送测试文件。";
  updateRows($("activity"), "eventRow", [...groups.values()], empty, (row, {events}) => {
    const item = events[0];
    const el = selector => row.querySelector(selector);
    const set = (sel, val) => setText(el(sel), val);
    const stage = item.stage;
    const issue = warning(item);
    el("time").dateTime = item.time;
    set("time", displayTime(item.time));
    el(".tag").className = "tag " + (issue ? "warn" : stage === "QUEUED" ? "dim" : "");
    set(".tag", changedOriginal(item) ? "原件待核对" : stages[stage] || stage);
    set(".file bdi", item.file || "同步目录");
    const receipt = stage === "KEEP" || stage === "DELETED";
    const note = changedOriginal(item) ? "已收到归档回执 · " + item.detail : issue ? item.detail : receipt ? "已收到归档回执" : stage === "QUEUED" ? "等待归档回执" : "";
    el(".recordHint").hidden = !note;
    set(".recordHint", note);
    const bytes = issue && !item.bytes ? "" : size(item.bytes || 0);
    set(".meta", [server && item.device, bytes].filter(Boolean).join(" · "));
    const timeline = el(".timeline");
    if (timeline.dataset.stage === stage && timeline.childElementCount === events.length) return;
    timeline.dataset.stage = stage;
    timeline.replaceChildren();
    for (const e of events.slice().reverse()) {
      const summary = document.createElement("p");
      summary.textContent = [displayTime(e.time, true), e.stage, e.stage === "ARCHIVED" ? "SHA-256 " + e.detail : e.detail].join(" · ");
      timeline.append(summary);
    }
  });
}

function render(v) {
  const first = !current || Boolean(current.mode) !== Boolean(v.mode);
  const server = v.role === "server";
  const list = v.devices || [];
  const connected = list.filter(d => d.connected && !d.paused).length;
  const canOpen = v.platform === "windows" && v.runtime !== "service";
  current = v;
  show("offline", false);
  show("tools", true);
  show("role", true);
  show("setup", !v.mode);
  show("dashboard", Boolean(v.mode));
  show("footer", true);
  if (first) {
    const role = server ? "服务端" : "客户端";
    document.title = role + " · Syncthing File Archiver";
    text("role", role);
    text("title", server ? "文件归档" : "现场回传");
    if (!v.mode) setup(v, server);
    else $("title").focus({preventScroll: true});
  }
  runInfo(v);
  show("notice", Boolean(v.error));
  text("notice", v.error || "");
  if (v.error && $("toast").textContent === v.error) show("toast", false);
  show("diskNotice", Boolean(v.diskWarning));
  text("diskNotice", v.diskWarning || "");
  if (!v.mode) return;
  pairing(v, server, list, connected, canOpen);
  trackTrial(v, connected);
  metrics(v, server, list, connected);
  cleanup(v, server);
  devices(list, server, canOpen);
  activity(v.activity || [], server);
}

function offline(title, message, retry) {
  if (modal.open) modal.close();
  for (const id of ["dashboard", "setup", "tools", "notice", "diskNotice", "footer", "toast"]) show(id, false);
  show("offline", true);
  text("offlineTitle", title);
  text("offlineText", message);
  show("retryBtn", retry);
  stopped = !retry;
}

function expired() {
  offline("本机会话已失效", "请从本机应用或托盘重新打开管理页。不要分享浏览器地址或会话链接。", false);
}

async function refresh() {
  if (!token) return expired();
  if (stopped || pollController || busy) return;
  const controller = new AbortController();
  pollController = controller;
  const timeout = setTimeout(() => controller.abort(), 10000);
  try {
    const data = await request(null, controller.signal);
    if (pollController === controller && !stopped && !busy) render(data);
  } catch (err) {
    if (pollController !== controller || stopped || busy) return;
    if (err.status === 401) expired();
    else offline("无法连接本机程序", "正在重试。请确认本机程序仍在运行。若已重启，请从应用重新打开管理页。", true);
  } finally {
    clearTimeout(timeout);
    if (pollController === controller) pollController = null;
  }
}

function official(result) {
  const url = new URL(result.url);
  if (url.protocol !== "http:" || url.hostname !== "127.0.0.1" || !url.port || url.username || url.password) {
    throw new Error("官方管理地址异常，请重启本机程序。");
  }
  $("officialLink").href = url.href;
  $("officialUser").value = result.user;
  $("officialPassword").value = result.password;
  panel("official", "Syncthing 官方面板");
}

async function act(action) {
  if (busy || stopped) return;
  busy = true;
  // A status request begun before this action must not roll the UI back.
  pollController?.abort();
  pollController = null;
  const button = document.activeElement;
  const context = modal.open ? modal : current.mode ? $("dashboard") : $("setup");
  context.setAttribute("aria-busy", "true");
  if (button instanceof HTMLButtonElement) {
    button.disabled = true;
    button.setAttribute("aria-busy", "true");
  }
  for (const id of ["modalError", "modalStatus", "serverError", "clientError", "toast"]) show(id, false);
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 60000);
  try {
    const result = await request(action, controller.signal);
    if (action.kind === "official") return official(result);
    modal.close();
    if (action.kind === "stop") {
      return offline("已请求停止本机程序", "配对和归档会保留。可以关闭此页，需要继续回传时请重新启动程序。", false);
    }
    if (action.kind === "probe" && result.file) {
      trial = {file: result.file, started: Date.now()};
      // Don't leave the previous sample's receipt on screen until the next poll.
      render(current);
    } else if (result.message && !["configure", "join"].includes(action.kind)) toast(result.message);
    if (action.kind === "add") {
      manualPair = false;
      expandPair(false);
    }
    if (action.kind === "configure" || action.kind === "join") {
      window.scrollTo(0, 0);
    }
  } catch (err) {
    if (err.status === 401) return expired();
    if (err instanceof TypeError || err.name === "AbortError") {
      feedback("未能确认结果。请检查本机状态后再操作，避免重复提交。");
    } else feedback(err.message);
  } finally {
    clearTimeout(timeout);
    context.removeAttribute("aria-busy");
    busy = false;
    if (button instanceof HTMLButtonElement) {
      button.removeAttribute("aria-busy");
      button.disabled = false;
      if (document.activeElement === document.body && (!modal.open || modal.contains(button))) button.focus({preventScroll: true});
    }
    refresh();
  }
}

$("retryBtn").onclick = refresh;
$("serverSetup").onchange = () => {
  const direct = $("serverSetup").elements.mode.value === "direct";
  show("directField", direct);
  $("address").disabled = !direct;
  $("address").required = direct;
};
$("loopback").onclick = () => {
  $("address").value = "127.0.0.1:22000";
  $("address").focus();
  show("serverError", false);
};
$("serverSetup").onsubmit = event => {
  event.preventDefault();
  const mode = $("serverSetup").elements.mode.value;
  act({kind: "configure", mode, archive: $("archive").value.trim(), address: mode === "direct" ? $("address").value.trim() : ""});
};
$("inviteInput").oninput = () => {
  const value = $("inviteInput").value.trim();
  let hint = "向接收电脑索取整段配对信息，只连接可信的服务端。";
  if (value.startsWith("SFA3/relay/")) hint = "跨网回传会使用公共发现和加密中继。请确认公司允许后再连接。";
  else if (value.startsWith("SFA3/127.")) hint = "仅本机试用。此地址只能连接同一台电脑上的服务端。";
  else if (/^SFA3\/[0-9.]+:\d+\//.test(value)) hint = "内网直连。请确认本机能访问服务端的地址和端口。";
  else if (value) hint = "需要以 SFA3/ 开头的完整配对信息，请勿只填设备 ID。";
  text("inviteHint", hint);
};
for (const field of ["archive", "source"]) {
  $(field).oninput = () => text(field + "Path", $(field).value.trim() || current.path);
}
$("serverSetup").oninput = () => show("serverError", false);
$("clientSetup").oninput = () => show("clientError", false);
$("clientSetup").onsubmit = event => {
  event.preventDefault();
  act({kind: "join", invite: $("inviteInput").value.trim(), source: $("source").value.trim()});
};

$("togglePair").onclick = () => {
  manualPair = true;
  expandPair($("pairDetail").hidden);
  render(current);
};
$("copyBtn").onclick = () => copy($("pairValue").textContent, $("pairValue"));
$("copyInvite").onclick = () => copy(current.invite);
$("copyPath").onclick = () => copy(current.path, $("path"));
$("openBtn").onclick = () => act({kind: "open"});
$("locateIssue").onclick = () => {
  const row = [...$("devices").children].find(node => node.dataset.key === $("locateIssue").dataset.device);
  if (row) {
    row.querySelector(".identity").focus({preventScroll: true});
    row.scrollIntoView({block: "center"});
  }
};
$("mainBtn").onclick = () => {
  if (busy) return;
  if (current.role === "server") {
    $("addForm").reset();
    panel("addForm", "添加现场设备");
  } else act({kind: "probe"});
};
$("addForm").onsubmit = event => {
  event.preventDefault();
  act({kind: "add", id: $("deviceID").value.trim(), name: $("deviceName").value.trim()});
};
$("dismissTrial").onclick = () => {
  trial = null;
  render(current);
  $("mainBtn").focus();
};
$("devices").onclick = event => {
  const button = event.target.closest("button");
  if (!button || busy) return;
  const row = button.closest(".peer");
  if (button.classList.contains("identity")) {
    return toggleIdentity(row, button.getAttribute("aria-expanded") === "false");
  }
  const d = current.devices.find(item => item.id === row.dataset.key);
  if (!d || current.role !== "server") return;
  if (button.classList.contains("viewPath")) {
    if (!$("openBtn").hidden) return act({kind: "open", id: d.id});
    toggleIdentity(row, true);
    return copy(d.path, row.querySelector(".archivePath code"));
  }
  if (d.paused) return act({kind: "resume", id: d.id});
  confirmation("暂停接收", "暂停「" + d.name + "」的新同步与归档。已归档文件和已发出的回执不变，客户端仍可处理这些回执。",
    "暂停设备", {kind: "pause", id: d.id});
};
$("cleanupBtn").onclick = () => {
  if (busy) return;
  if (current.cleanup) return act({kind: "cleanup", enable: false});
  $("deleteForm").reset();
  $("enableCleanup").disabled = true;
  text("deletePath", current.path);
  panel("deleteForm", "开启归档后自动清理");
};
$("deleteForm").oninput = () => {
  $("enableCleanup").disabled = !$("reviewed").checked || $("confirm").value !== "DELETE";
};
$("deleteForm").onsubmit = event => {
  event.preventDefault();
  if ($("reviewed").checked && $("confirm").value === "DELETE") {
    act({kind: "cleanup", enable: true, confirm: $("confirm").value});
  }
};
$("closeBtn").onclick = () => { if (!busy) modal.close(); };
modal.oncancel = event => { if (busy) event.preventDefault(); };
modal.onclose = () => {
  $("officialPassword").value = "";
  maskPassword();
  $("officialLink").removeAttribute("href");
  $("deleteForm").reset();
  confirmationAction = null;
};
$("settingsBtn").onclick = () => { if (!busy) panel("settings", "本机管理"); };
$("officialBtn").onclick = () => act({kind: "official"});
$("copyPassword").onclick = () => copy($("officialPassword").value, $("officialPassword"));
function maskPassword() {
  $("officialPassword").type = "password";
  text("revealPassword", "显示密码");
}
document.addEventListener("visibilitychange", () => {
  if (document.hidden) maskPassword();
  else refresh();
});
$("revealPassword").onclick = () => {
  const reveal = $("officialPassword").type === "password";
  $("officialPassword").type = reveal ? "text" : "password";
  text("revealPassword", reveal ? "隐藏密码" : "显示密码");
};
$("restartBtn").onclick = () => confirmation("重新连接", "本机 Syncthing 将重新启动，所有设备会短暂断开。原件和归档会保留。", "重新连接", {kind: "reconnect"});
$("stopBtn").onclick = () => confirmation("停止本机程序", "停止后将中断传输与归档，直到下次启动。如只需收起管理页，直接关闭浏览器标签页即可。", "确认停止", {kind: "stop"});
$("confirmBtn").onclick = () => { if (confirmationAction) act(confirmationAction); };
refresh();
setInterval(() => { if (!document.hidden) refresh(); }, 2400);
