(() => {
  const app = window.go?.main?.App;
  const rt = window.runtime;

  const state = {
    peers: [],
    selectedPeerAddr: "",
    selectedPeerName: "",
    pendingItems: [], // { path, name, size, is_dir }
    tasks: new Map(), // session_id -> progress event
    taskOrder: [],    // newest first
    incomingSessionId: "",
  };

  const els = {
    localOsIcon: document.getElementById("local-os-icon"),
    localName: document.getElementById("local-name"),
    localAddr: document.getElementById("local-addr"),
    peerCount: document.getElementById("peer-count"),
    peerList: document.getElementById("peer-list"),
    targetDisplay: document.getElementById("target-display"),
    dropZone: document.getElementById("drop-zone"),
    pendingPanel: document.getElementById("pending-panel"),
    pendingSummary: document.getElementById("pending-summary"),
    pendingList: document.getElementById("pending-list"),
    taskList: document.getElementById("task-list"),
    toastContainer: document.getElementById("toast-container"),

    modalIncoming: document.getElementById("modal-incoming"),
    incSender: document.getElementById("inc-sender"),
    incStats: document.getElementById("inc-stats"),
    incFp: document.getElementById("inc-fp"),
    incFilesList: document.getElementById("inc-files-list"),

    modalManual: document.getElementById("modal-manual"),
    manualIpInput: document.getElementById("manual-ip-input"),

    modalSettings: document.getElementById("modal-settings"),
    cfgDeviceName: document.getElementById("cfg-device-name"),
    cfgSaveDir: document.getElementById("cfg-save-dir"),
    cfgSpeedLimit: document.getElementById("cfg-speed-limit"),
    cfgIface: document.getElementById("cfg-iface"),
    cfgAutoAccept: document.getElementById("cfg-auto-accept"),
  };

  function osIcon(os) {
    const s = (os || "").toLowerCase();
    if (s.includes("win")) return "🪟";
    if (s.includes("linux")) return "🐧";
    if (s.includes("darwin") || s.includes("mac")) return "🍎";
    return "💻";
  }

  function formatBytes(bytes) {
    if (!bytes || bytes <= 0) return "0 B";
    const units = ["B", "KB", "MB", "GB", "TB"];
    let idx = 0;
    let val = bytes;
    while (val >= 1024 && idx < units.length - 1) {
      val /= 1024;
      idx++;
    }
    return `${val.toFixed(idx === 0 ? 0 : 1)} ${units[idx]}`;
  }

  function formatETA(sec) {
    if (!sec || sec <= 0) return "--";
    if (sec < 60) return `${sec}秒`;
    const m = Math.floor(sec / 60);
    const s = sec % 60;
    return `${m}分${s}秒`;
  }

  function showToast(msg, type = "info") {
    const div = document.createElement("div");
    div.className = `toast ${type}`;
    div.textContent = msg;
    els.toastContainer.appendChild(div);
    setTimeout(() => {
      div.remove();
    }, 3600);
  }

  async function refreshLocalInfo() {
    if (!app?.GetLocalInfo) return;
    try {
      const info = await app.GetLocalInfo();
      els.localOsIcon.textContent = osIcon(info.os);
      els.localName.textContent = info.device_name || "本机";
      els.localAddr.textContent = `${info.ip}:${info.port}`;
    } catch (err) {
      console.error(err);
    }
  }

  function renderPeers() {
    els.peerCount.textContent = String(state.peers.length);
    if (state.peers.length === 0) {
      els.peerList.innerHTML = `<div class="empty-peers">暂未发现其他设备，请确保在同一局域网</div>`;
      return;
    }

    els.peerList.innerHTML = "";
    for (const peer of state.peers) {
      const item = document.createElement("div");
      item.className = "peer-item" + (peer.addr === state.selectedPeerAddr ? " selected" : "");
      item.innerHTML = `
        <div class="peer-os">${osIcon(peer.os)}</div>
        <div class="peer-info">
          <div class="peer-name"></div>
          <div class="peer-ip"></div>
        </div>
      `;
      item.querySelector(".peer-name").textContent = peer.device_name || peer.ip;
      item.querySelector(".peer-ip").textContent = peer.addr;
      item.addEventListener("click", () => {
        state.selectedPeerAddr = peer.addr;
        state.selectedPeerName = peer.device_name || peer.ip;
        renderPeers();
        renderTargetBar();
      });
      els.peerList.appendChild(item);
    }
  }

  function renderTargetBar() {
    if (!state.selectedPeerAddr) {
      els.targetDisplay.textContent = "尚未选择目标设备（请在左侧点击设备）";
      els.targetDisplay.classList.add("target-none");
    } else {
      els.targetDisplay.textContent = `准备发送给：${state.selectedPeerName} (${state.selectedPeerAddr})`;
      els.targetDisplay.classList.remove("target-none");
    }
  }

  async function addPendingPaths(paths) {
    if (!paths || paths.length === 0) return;
    let previews = [];
    if (app?.StatPaths) {
      try {
        previews = await app.StatPaths(paths);
      } catch (e) {
        console.error(e);
      }
    }
    if (!previews || previews.length === 0) {
      previews = paths.map((p) => ({
        path: p,
        name: p.split(/[\\/]/).pop() || p,
        size: 0,
        is_dir: false,
      }));
    }

    const existing = new Set(state.pendingItems.map((x) => x.path));
    for (const item of previews) {
      if (!existing.has(item.path)) {
        state.pendingItems.push(item);
        existing.add(item.path);
      }
    }
    renderPending();
  }

  function renderPending() {
    if (state.pendingItems.length === 0) {
      els.pendingPanel.classList.add("hidden");
      return;
    }
    els.pendingPanel.classList.remove("hidden");
    els.pendingSummary.textContent = `待发送清单 (${state.pendingItems.length} 项)`;
    els.pendingList.innerHTML = "";

    state.pendingItems.forEach((item, idx) => {
      const li = document.createElement("li");
      li.className = "pending-item";
      li.innerHTML = `
        <span class="pending-item-name"></span>
        <span class="pending-item-right">
          <span class="pending-item-size"></span>
          <button class="remove-item-btn" title="移除">×</button>
        </span>
      `;
      li.querySelector(".pending-item-name").textContent = (item.is_dir ? "📁 " : "📄 ") + item.name;
      li.querySelector(".pending-item-size").textContent = item.is_dir ? "文件夹" : formatBytes(item.size);
      li.querySelector(".remove-item-btn").addEventListener("click", () => {
        state.pendingItems.splice(idx, 1);
        renderPending();
      });
      els.pendingList.appendChild(li);
    });
  }

  function statusLabel(st) {
    switch (st) {
      case "pending_approval": return "等待对方确认...";
      case "accepted": return "传输中";
      case "completed": return "传输完成";
      case "rejected": return "对方已拒绝";
      case "cancelled": return "已取消";
      case "failed": return "传输失败";
      default: return st;
    }
  }

  function renderTasks() {
    if (state.taskOrder.length === 0) {
      els.taskList.innerHTML = `<div class="empty-tasks">暂无传输任务</div>`;
      return;
    }
    els.taskList.innerHTML = "";

    for (const sid of state.taskOrder) {
      const t = state.tasks.get(sid);
      if (!t) continue;

      const pct = t.total_bytes > 0
        ? Math.min(100, Math.round((t.transferred_bytes / t.total_bytes) * 100))
        : (t.status === "completed" ? 100 : 0);

      const isActive = t.status === "accepted" || t.status === "pending_approval";
      const isDone = t.status === "completed";
      const isError = t.status === "failed" || t.status === "rejected" || t.status === "cancelled";

      const card = document.createElement("div");
      card.className = "task-card";
      card.innerHTML = `
        <div class="task-top">
          <div class="task-title-wrap">
            <span class="task-dir">${t.direction === "send" ? "⬆️" : "⬇️"}</span>
            <span class="task-name"></span>
            <span class="task-peer"></span>
          </div>
          <div class="task-actions"></div>
        </div>
        <div class="progress-track">
          <div class="progress-fill ${isDone ? "done" : ""} ${isError ? "error" : ""}" style="width: ${pct}%"></div>
        </div>
        <div class="task-bottom">
          <span class="task-progress-text"></span>
          <span class="task-speed-text"></span>
        </div>
      `;

      const countText = t.file_count > 1 ? ` 等 ${t.file_count} 个文件` : "";
      card.querySelector(".task-name").textContent = (t.file_name || "文件") + countText;
      card.querySelector(".task-peer").textContent = `(${t.peer_name || ""})`;

      card.querySelector(".task-progress-text").textContent =
        `${statusLabel(t.status)} · ${formatBytes(t.transferred_bytes)} / ${formatBytes(t.total_bytes)} (${pct}%)`;

      card.querySelector(".task-speed-text").textContent = isActive
        ? `${(t.speed_mbps || 0).toFixed(1)} MB/s · 剩余 ${formatETA(t.eta_seconds)}`
        : "";

      const actions = card.querySelector(".task-actions");
      if (isActive) {
        const cancelBtn = document.createElement("button");
        cancelBtn.className = "btn btn-ghost btn-sm";
        cancelBtn.textContent = "取消";
        cancelBtn.addEventListener("click", async () => {
          try {
            await app.CancelTransfer(t.session_id);
          } catch (e) {
            showToast("取消失败: " + e, "error");
          }
        });
        actions.appendChild(cancelBtn);
      } else if (isDone && t.direction === "receive") {
        const openBtn = document.createElement("button");
        openBtn.className = "btn btn-secondary btn-sm";
        openBtn.textContent = "打开所在文件夹";
        openBtn.addEventListener("click", async () => {
          try {
            await app.OpenSaveFolder(t.save_path || "");
          } catch (e) {
            showToast("无法打开文件夹: " + e, "error");
          }
        });
        actions.appendChild(openBtn);
      }

      els.taskList.appendChild(card);
    }
  }

  // 按钮事件绑定
  document.getElementById("theme-toggle").addEventListener("click", () => {
    const cur = document.documentElement.getAttribute("data-theme");
    const next = cur === "dark" ? "light" : "dark";
    document.documentElement.setAttribute("data-theme", next);
  });

  document.getElementById("btn-select-files").addEventListener("click", async () => {
    if (!app?.SelectFiles) return;
    try {
      const paths = await app.SelectFiles();
      if (paths && paths.length > 0) {
        await addPendingPaths(paths);
      }
    } catch (e) {
      showToast("选择文件失败: " + e, "error");
    }
  });

  document.getElementById("btn-select-folder").addEventListener("click", async () => {
    if (!app?.SelectFolder) return;
    try {
      const dir = await app.SelectFolder();
      if (dir) {
        await addPendingPaths([dir]);
      }
    } catch (e) {
      showToast("选择文件夹失败: " + e, "error");
    }
  });

  document.getElementById("btn-clear-pending").addEventListener("click", () => {
    state.pendingItems = [];
    renderPending();
  });

  document.getElementById("btn-start-send").addEventListener("click", async () => {
    if (!state.selectedPeerAddr) {
      showToast("请先在左侧选择目标设备或手动连接 IP", "error");
      return;
    }
    if (state.pendingItems.length === 0) {
      showToast("请先添加要发送的文件或文件夹", "error");
      return;
    }
    const paths = state.pendingItems.map((x) => x.path);
    try {
      await app.SendFiles(state.selectedPeerAddr, paths);
      state.pendingItems = [];
      renderPending();
      showToast("已发起传输请求", "info");
    } catch (e) {
      showToast("发送失败: " + e, "error");
    }
  });

  // 手动连接 IP 弹窗
  document.getElementById("btn-manual-ip").addEventListener("click", () => {
    els.manualIpInput.value = "";
    els.modalManual.classList.remove("hidden");
    els.manualIpInput.focus();
  });
  document.getElementById("btn-manual-cancel").addEventListener("click", () => {
    els.modalManual.classList.add("hidden");
  });
  document.getElementById("btn-manual-confirm").addEventListener("click", async () => {
    const val = els.manualIpInput.value.trim();
    if (!val) {
      showToast("请输入 IP:端口", "error");
      return;
    }
    try {
      const peer = await app.AddManualPeer(val);
      state.selectedPeerAddr = peer.addr;
      state.selectedPeerName = peer.device_name || peer.ip;
      renderTargetBar();
      els.modalManual.classList.add("hidden");
    } catch (e) {
      showToast("添加失败: " + e, "error");
    }
  });

  // 设置弹窗
  document.getElementById("btn-settings").addEventListener("click", async () => {
    try {
      const [cfg, ifaces] = await Promise.all([
        app.GetConfig(),
        app.GetNetworkInterfaces(),
      ]);
      els.cfgDeviceName.value = cfg.device_name || "";
      els.cfgSaveDir.value = cfg.save_dir || "";
      els.cfgSpeedLimit.value = String(cfg.speed_limit_mb ?? 0);
      els.cfgAutoAccept.checked = Boolean(cfg.auto_accept);

      els.cfgIface.innerHTML = `<option value="">自动筛选物理网卡</option>`;
      for (const name of (ifaces || [])) {
        const opt = document.createElement("option");
        opt.value = name;
        opt.textContent = name;
        els.cfgIface.appendChild(opt);
      }
      els.cfgIface.value = cfg.preferred_iface || "";
      els.modalSettings.classList.remove("hidden");
    } catch (e) {
      showToast("读取配置失败: " + e, "error");
    }
  });

  document.getElementById("btn-browse-savedir").addEventListener("click", async () => {
    try {
      const dir = await app.SelectSaveDir();
      if (dir) els.cfgSaveDir.value = dir;
    } catch (e) {
      showToast("选择目录失败: " + e, "error");
    }
  });

  document.getElementById("btn-settings-cancel").addEventListener("click", () => {
    els.modalSettings.classList.add("hidden");
  });

  document.getElementById("btn-settings-save").addEventListener("click", async () => {
    try {
      const cur = await app.GetConfig();
      const updated = {
        ...cur,
        device_name: els.cfgDeviceName.value.trim() || cur.device_name,
        save_dir: els.cfgSaveDir.value.trim() || cur.save_dir,
        speed_limit_mb: Math.max(0, parseInt(els.cfgSpeedLimit.value || "0", 10) || 0),
        preferred_iface: els.cfgIface.value,
        auto_accept: els.cfgAutoAccept.checked,
      };
      await app.SaveConfig(updated);
      els.modalSettings.classList.add("hidden");
      await refreshLocalInfo();
      showToast("设置已保存", "success");
    } catch (e) {
      showToast("保存设置失败: " + e, "error");
    }
  });

  // 传入文件确认弹窗
  document.getElementById("btn-inc-reject").addEventListener("click", async () => {
    if (!state.incomingSessionId) return;
    try {
      await app.RespondIncoming(state.incomingSessionId, false);
    } catch (e) {
      showToast("操作失败: " + e, "error");
    }
    state.incomingSessionId = "";
    els.modalIncoming.classList.add("hidden");
  });

  document.getElementById("btn-inc-accept").addEventListener("click", async () => {
    if (!state.incomingSessionId) return;
    try {
      await app.RespondIncoming(state.incomingSessionId, true);
    } catch (e) {
      showToast("操作失败: " + e, "error");
    }
    state.incomingSessionId = "";
    els.modalIncoming.classList.add("hidden");
  });

  // 拖拽视觉反馈（真实路径由 Wails runtime.OnFileDrop -> files:dropped 提供）
  els.dropZone.addEventListener("dragover", (e) => {
    e.preventDefault();
    els.dropZone.classList.add("drag-over");
  });
  els.dropZone.addEventListener("dragleave", () => {
    els.dropZone.classList.remove("drag-over");
  });
  els.dropZone.addEventListener("drop", (e) => {
    e.preventDefault();
    els.dropZone.classList.remove("drag-over");
  });

  // Wails 实时事件监听
  if (rt?.EventsOn) {
    rt.EventsOn("peers:updated", (peers) => {
      state.peers = peers || [];
      renderPeers();
    });

    rt.EventsOn("files:dropped", async (paths) => {
      await addPendingPaths(paths);
    });

    rt.EventsOn("transfer:incoming", (ev) => {
      if (!ev) return;
      state.incomingSessionId = ev.session_id;
      els.incSender.textContent = ev.sender_name || ev.sender_id;
      els.incStats.textContent = `${ev.file_count} 个文件 · ${formatBytes(ev.total_size)}`;
      els.incFp.textContent = ev.fingerprint || "未知";
      els.incFilesList.innerHTML = "";
      for (const f of (ev.files || []).slice(0, 50)) {
        const li = document.createElement("li");
        li.textContent = `${f.relative_path} (${formatBytes(f.size)})`;
        els.incFilesList.appendChild(li);
      }
      if ((ev.files || []).length > 50) {
        const li = document.createElement("li");
        li.textContent = `... 另有 ${ev.files.length - 50} 个文件`;
        els.incFilesList.appendChild(li);
      }
      els.modalIncoming.classList.remove("hidden");
    });

    rt.EventsOn("transfer:progress", (ev) => {
      if (!ev || !ev.session_id) return;
      const prev = state.tasks.get(ev.session_id);
      if (!prev) {
        state.taskOrder.unshift(ev.session_id);
      }
      state.tasks.set(ev.session_id, ev);
      if (prev && prev.status !== "completed" && ev.status === "completed") {
        showToast(`${ev.file_name || "文件"} 传输完成`, "success");
      }
      renderTasks();
    });

    rt.EventsOn("transfer:error", (ev) => {
      if (!ev || !ev.message) return;
      showToast(ev.message, "error");
    });
  }

  // 初始化加载
  async function init() {
    await refreshLocalInfo();
    if (app?.GetPeers) {
      try {
        state.peers = (await app.GetPeers()) || [];
        renderPeers();
      } catch (e) {
        console.error(e);
      }
    }
    renderTargetBar();
  }

  init();
})();
