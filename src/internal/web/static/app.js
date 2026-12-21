const $ = (s) => document.querySelector(s);
const $$ = (s) => Array.from(document.querySelectorAll(s));

let logLevel = "all";
let histAction = "all";
let currentRunning = false;
let pickerParent = "";

function applyTheme(theme) {
  const isDark = theme === "dark";
  document.documentElement.dataset.theme = isDark ? "dark" : "light";
  const btn = $("#btnThemeToggle");
  if (btn) btn.textContent = isDark ? "☀️ 切换浅色" : "🌙 切换深色";
  try { localStorage.setItem("cyufaststart_theme", isDark ? "dark" : "light"); } catch (_) {}
}

function initTheme() {
  let saved = "light";
  try { saved = localStorage.getItem("cyufaststart_theme") || "light"; } catch (_) {}
  applyTheme(saved);
}

function switchView(v) {
  $$(".fn-nav-item").forEach((b) => b.classList.toggle("active", b.dataset.view === v));
  $$(".fn-view").forEach((el) => el.classList.toggle("active", el.id === `view-${v}`));
  if (v === "folders") refreshFolders();
  if (v === "broken") refreshBroken();
  if (v === "history") refreshHistory();
  if (v === "settings") loadConfig();
}

function toast(msg) {
  const el = $("#toast");
  el.textContent = msg;
  el.classList.remove("hidden");
  clearTimeout(window._toastTimer);
  window._toastTimer = setTimeout(() => el.classList.add("hidden"), 2600);
}

async function api(path, opts = {}) {
  const res = await fetch(path, {
    headers: { "Content-Type": "application/json" },
    ...opts,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

function fmtSize(b) {
  if (!b) return "0 MB";
  if (b >= 1073741824) return (b / 1073741824).toFixed(2) + " GB";
  return (b / 1048576).toFixed(1) + " MB";
}

function esc(s) {
  return String(s || "").replace(/[&<>"']/g, (c) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
  }[c]));
}

async function refreshStatus() {
  try {
    const { version, status } = await api("./api/status");
    $("#verTag").textContent = version;
    currentRunning = status.service_running;
    $("#navFolderCnt").textContent = status.folder_count;
    $("#stFixed").textContent = status.stats.total_fixed;
    $("#stSkipped").textContent = status.stats.total_skipped;
    $("#stQueue").textContent = status.queue_len + status.pending_count;
    const bCnt = status.broken_count || 0;
    $("#stBroken").textContent = bCnt;
    const bPill = $("#navBrokenCnt");
    bPill.textContent = bCnt;
    bPill.classList.toggle("hidden", bCnt === 0);

    $("#sideDot").className = "dot" + (currentRunning ? " on" : "");
    $("#sideStateText").textContent = currentRunning ? "守护运行中" : "已暂停";
    $("#sideWatchMeta").textContent = `已监听 ${status.watched_dirs} 个目录`;

    const btnToggle = $("#btnToggleService");
    btnToggle.textContent = currentRunning ? "暂停守护" : "启动守护";
    btnToggle.className = "fn-btn " + (currentRunning ? "fn-btn-danger" : "fn-btn-primary");

    $("#btnScanAll").classList.toggle("hidden", status.scanning);
    $("#btnStopScan").classList.toggle("hidden", !status.scanning);

    const activeBar = $("#activeBar");
    if (status.current_file || status.scanning) {
      activeBar.classList.remove("hidden");
      if (status.current_file) {
        $("#activeTitle").textContent = `正在无损前置索引（${fmtSize(status.current_size)}，开始于 ${status.current_since}）`;
        $("#activeSub").textContent = status.current_file;
      } else {
        $("#activeTitle").textContent = `正在扫描视频索引（已检 ${status.scan_scanned}，入队 ${status.scan_queued}）`;
        $("#activeSub").textContent = "只读文件头部字节，不会转码或修改本身已优化的视频";
      }
    } else {
      activeBar.classList.add("hidden");
    }
  } catch (e) {
    console.error(e);
  }
}

async function refreshLogs() {
  try {
    const { logs } = await api(`./api/logs?level=${encodeURIComponent(logLevel)}`);
    const box = $("#logList");
    if (!logs || !logs.length) {
      box.innerHTML = '<div class="fn-empty">暂无运行日志</div>';
      return;
    }
    box.innerHTML = logs.map((l) => `
      <div class="log-row">
        <span class="log-t">${esc(l.time)}</span>
        <span class="log-tag ${esc(l.level)}">${esc(l.level.toUpperCase())}</span>
        <span class="log-msg">${esc(l.message)}</span>
      </div>
    `).join("");
  } catch (e) {
    console.error(e);
  }
}

async function refreshFolders() {
  try {
    const { folders } = await api("./api/folders");
    const box = $("#folderList");
    if (!folders || !folders.length) {
      box.innerHTML = '<div class="fn-empty">还没有添加监控文件夹，点击右上角「+ 添加文件夹」选择需要秒播守护的目录</div>';
      return;
    }
    box.innerHTML = folders.map((f) => `
      <div class="fn-row">
        <div class="fn-row-main">
          <div class="fn-row-title">${esc(f.path)}</div>
          <div class="fn-row-sub">${f.recursive ? "包含子文件夹 · 自动监听新建目录" : "仅监控当前目录"} · 添加于 ${esc(f.added_at)}</div>
        </div>
        <div class="fn-actions">
          <button class="fn-btn fn-btn-default fn-btn-sm" onclick="scanOne('${esc(f.id)}')">立即扫描</button>
          <button class="fn-btn fn-btn-danger fn-btn-sm" onclick="delFolder('${esc(f.id)}')">移除</button>
        </div>
      </div>
    `).join("");
  } catch (e) {
    console.error(e);
  }
}

async function refreshBroken() {
  try {
    const { items } = await api("./api/broken");
    const box = $("#brokenList");
    if (!items || !items.length) {
      box.innerHTML = '<div class="fn-empty">当前没有检测到损坏或下载截断的视频文件 🎉</div>';
      return;
    }
    box.innerHTML = items.map((it) => `
      <div class="fn-row">
        <div class="fn-row-main">
          <div class="fn-row-title"><span class="log-tag warn">损坏</span> ${esc(it.path)}</div>
          <div class="fn-row-sub">${esc(it.detected_at)} · 实际 ${fmtSize(it.size_bytes)} · ${esc(it.reason)}</div>
        </div>
        <div class="fn-actions">
          <button class="fn-btn fn-btn-danger fn-btn-sm" onclick="deleteBroken('${esc(it.path)}')">删除文件</button>
        </div>
      </div>
    `).join("");
  } catch (e) { console.error(e); }
}

window.deleteBroken = async (path) => {
  if (!confirm(`确定永久删除损坏文件？\n${path}`)) return;
  try {
    await api("./api/broken", { method: "DELETE", body: JSON.stringify({ path }) });
    toast("已删除损坏文件");
    refreshBroken(); refreshStatus(); refreshLogs();
  } catch (e) { toast(e.message); }
};

async function refreshHistory() {
  try {
    const { items } = await api(`./api/history?action=${encodeURIComponent(histAction)}`);
    const box = $("#historyList");
    if (!items || !items.length) {
      box.innerHTML = '<div class="fn-empty">暂无处理记录</div>';
      return;
    }
    const labelMap = { fixed: ["已修复", "ok"], broken: ["损坏告警", "warn"], error: ["失败", "error"] };
    box.innerHTML = items.map((it) => {
      const [lbl, cls] = labelMap[it.action] || [it.action, "info"];
      const dur = it.elapsed_ms ? ` · 耗时 ${(it.elapsed_ms / 1000).toFixed(1)}s` : "";
      return `
        <div class="fn-row">
          <div class="fn-row-main">
            <div class="fn-row-title"><span class="log-tag ${cls}">${lbl}</span> ${esc(it.path)}</div>
            <div class="fn-row-sub">${esc(it.time)} · ${fmtSize(it.size_bytes)}${dur} · ${esc(it.detail)}</div>
          </div>
        </div>
      `;
    }).join("");
  } catch (e) {
    console.error(e);
  }
}

async function loadConfig() {
  const c = await api("./api/config");
  $("#cfgDebounce").value = c.debounce_seconds;
  $("#cfgMinFree").value = c.min_free_gb;
  $("#cfgExts").value = (c.extensions || []).join(", ");
  $("#cfgExcludes").value = (c.exclude_names || []).join(", ");
}

window.scanOne = async (id) => {
  try {
    await api(`./api/folders/${encodeURIComponent(id)}/scan`, { method: "POST" });
    toast("已开始扫描该文件夹");
    refreshStatus(); refreshLogs();
  } catch (e) { toast(e.message); }
};

window.delFolder = async (id) => {
  if (!confirm("确定移除该监控文件夹？（不会删除任何视频文件）")) return;
  try {
    await api(`./api/folders/${encodeURIComponent(id)}`, { method: "DELETE" });
    toast("已移除监控文件夹");
    refreshFolders(); refreshStatus(); refreshLogs();
  } catch (e) { toast(e.message); }
};

async function browseTo(path) {
  try {
    const data = await api(`./api/fs/browse?path=${encodeURIComponent(path || "/")}`);
    $("#pickerPath").value = data.current;
    pickerParent = data.parent;
    const list = $("#pickerList");
    if (!data.dirs || !data.dirs.length) {
      list.innerHTML = '<div class="fn-empty">该目录下没有可选子文件夹，可直接点击右下角添加当前目录</div>';
      return;
    }
    list.innerHTML = data.dirs.map((d) => `
      <div class="picker-item" onclick="browseTo('${esc(d.path)}')">📁 <span>${esc(d.name)}</span></div>
    `).join("");
  } catch (e) { toast(e.message); }
}
window.browseTo = browseTo;

function bindEvents() {
  $$(".fn-nav-item").forEach((btn) => {
    btn.onclick = () => switchView(btn.dataset.view);
  });

  $("#cardBroken").onclick = () => switchView("broken");
  $("#btnRefreshBroken").onclick = () => { refreshBroken(); refreshStatus(); toast("已重新核对磁盘状态"); };
  $("#btnClearHist").onclick = async () => {
    if (!confirm("确定清空处理记录列表？（不会影响已修复的视频和统计）")) return;
    await api("./api/history/clear", { method: "POST" });
    toast("处理记录已清空");
    refreshHistory();
  };
  $("#btnThemeToggle").onclick = () => {
    const next = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
    applyTheme(next);
  };

  $("#btnToggleService").onclick = async () => {
    try {
      await api(currentRunning ? "./api/service/stop" : "./api/service/start", { method: "POST" });
      toast(currentRunning ? "守护已暂停" : "守护已启动");
      refreshStatus(); refreshLogs();
    } catch (e) { toast(e.message); }
  };

  $("#btnScanAll").onclick = async () => {
    try {
      const r = await api("./api/scan/all", { method: "POST" });
      toast(r.ok ? "已开始扫描全部托管文件夹" : "当前已在扫描或未添加文件夹");
      refreshStatus(); refreshLogs();
    } catch (e) { toast(e.message); }
  };

  $("#btnStopScan").onclick = async () => {
    await api("./api/scan/stop", { method: "POST" });
    toast("正在停止扫描");
    refreshStatus(); refreshLogs();
  };

  $$("#logFilters .fn-chip").forEach((c) => {
    c.onclick = () => {
      $$("#logFilters .fn-chip").forEach((x) => x.classList.remove("active"));
      c.classList.add("active");
      logLevel = c.dataset.level;
      refreshLogs();
    };
  });

  $$("#histFilters .fn-chip").forEach((c) => {
    c.onclick = () => {
      $$("#histFilters .fn-chip").forEach((x) => x.classList.remove("active"));
      c.classList.add("active");
      histAction = c.dataset.act;
      refreshHistory();
    };
  });

  $("#btnOpenPicker").onclick = () => {
    $("#pickerModal").classList.remove("hidden");
    browseTo("/");
  };
  const closePicker = () => $("#pickerModal").classList.add("hidden");
  $("#btnClosePicker").onclick = closePicker;
  $("#btnCancelPicker").onclick = closePicker;
  $("#btnPickerUp").onclick = () => { if (pickerParent) browseTo(pickerParent); };
  $("#pickerPath").onkeydown = (e) => { if (e.key === "Enter") browseTo($("#pickerPath").value); };

  $("#btnConfirmPicker").onclick = async () => {
    const path = $("#pickerPath").value.trim();
    const recursive = $("#pickerRecursive").checked;
    try {
      await api("./api/folders", { method: "POST", body: JSON.stringify({ path, recursive }) });
      closePicker();
      toast("已添加文件夹并开始自动扫描");
      refreshFolders(); refreshStatus(); refreshLogs();
    } catch (e) { toast(e.message); }
  };

  $("#btnSaveConfig").onclick = async () => {
    const splitCSV = (v) => v.split(/[,，\n]/).map((s) => s.trim()).filter(Boolean);
    try {
      await api("./api/config", {
        method: "POST",
        body: JSON.stringify({
          debounce_seconds: parseInt($("#cfgDebounce").value, 10) || 15,
          min_free_gb: parseInt($("#cfgMinFree").value, 10) || 5,
          extensions: splitCSV($("#cfgExts").value),
          exclude_names: splitCSV($("#cfgExcludes").value),
        }),
      });
      toast("设置已保存");
      refreshStatus();
    } catch (e) { toast(e.message); }
  };
}

initTheme();
bindEvents();
refreshStatus();
refreshLogs();
setInterval(() => { refreshStatus(); refreshLogs(); }, 3000);
