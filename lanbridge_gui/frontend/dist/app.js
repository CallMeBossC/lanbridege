(() => {
  const app = window.go?.main?.App;
  const rt = window.runtime;

  const state = {
    peers: [],
    hasGroup: false,
    groupHash: "",
    inviteActive: false,
    inviteCode: "",
    inviteExpiresAt: 0,
    onlyMine: false,
    isRefreshing: false,
    latestUpdate: null,
    isUpdating: false,
    selectedPeerId: "",
    selectedPeerAddr: "",
    selectedPeerName: "",
    pendingItems: [], // { path, name, size, is_dir }
    tasks: new Map(), // session_id -> progress event
    taskOrder: [],    // newest first
    history: [],      // TransferLogEntry[]
    clipboardHistory: [], // ClipboardEntry[]
    sendMode: "files",
    activeTab: "tasks",
    recentIncoming: new Map(), // peerKey -> { ts, unread, senderAddr }
    incomingSessionId: "",
  };

  const els = {
    localOsIcon: document.getElementById("local-os-icon"),
    localName: document.getElementById("local-name"),
    localAddr: document.getElementById("local-addr"),
    localGroupBadge: document.getElementById("local-group-badge"),
    btnRefreshNetwork: document.getElementById("btn-refresh-network"),
    btnRefreshPeers: document.getElementById("btn-refresh-peers"),
    btnFilterMine: document.getElementById("btn-filter-mine"),
    peerCount: document.getElementById("peer-count"),
    peerList: document.getElementById("peer-list"),
    targetDisplay: document.getElementById("target-display"),
    modeFiles: document.getElementById("mode-files"),
    modeClipboard: document.getElementById("mode-clipboard"),
    fileSendPanel: document.getElementById("file-send-panel"),
    clipboardSendPanel: document.getElementById("clipboard-send-panel"),
    clipInput: document.getElementById("clip-input"),
    btnSendSysClip: document.getElementById("btn-send-sys-clip"),
    btnSendClipText: document.getElementById("btn-send-clip-text"),
    dropZone: document.getElementById("drop-zone"),
    pendingPanel: document.getElementById("pending-panel"),
    pendingSummary: document.getElementById("pending-summary"),
    pendingList: document.getElementById("pending-list"),
    taskList: document.getElementById("task-list"),
    historyList: document.getElementById("history-list"),
    historyCount: document.getElementById("history-count"),
    clipboardList: document.getElementById("clipboard-list"),
    clipboardCount: document.getElementById("clipboard-count"),
    tabTasks: document.getElementById("tab-tasks"),
    tabHistory: document.getElementById("tab-history"),
    tabClipboard: document.getElementById("tab-clipboard"),
    btnClearHistory: document.getElementById("btn-clear-history"),
    toastContainer: document.getElementById("toast-container"),

    modalIncoming: document.getElementById("modal-incoming"),
    incSender: document.getElementById("inc-sender"),
    incTime: document.getElementById("inc-time"),
    incStats: document.getElementById("inc-stats"),
    incFp: document.getElementById("inc-fp"),
    incFilesList: document.getElementById("inc-files-list"),

    modalManual: document.getElementById("modal-manual"),
    manualIpInput: document.getElementById("manual-ip-input"),

    modalSettings: document.getElementById("modal-settings"),
    cfgDeviceName: document.getElementById("cfg-device-name"),
    cfgGroupStatus: document.getElementById("cfg-group-status"),
    btnLeaveGroup: document.getElementById("btn-leave-group"),
    btnCreateInvite: document.getElementById("btn-create-invite"),
    inviteCodeBox: document.getElementById("invite-code-box"),
    inviteCodeValue: document.getElementById("invite-code-value"),
    btnCopyInvite: document.getElementById("btn-copy-invite"),
    inviteCountdown: document.getElementById("invite-countdown"),
    cfgJoinCode: document.getElementById("cfg-join-code"),
    btnJoinGroup: document.getElementById("btn-join-group"),
    cfgSaveDir: document.getElementById("cfg-save-dir"),
    cfgSpeedLimit: document.getElementById("cfg-speed-limit"),
    cfgIface: document.getElementById("cfg-iface"),
    cfgAutoAccept: document.getElementById("cfg-auto-accept"),
    cfgAutoPopup: document.getElementById("cfg-auto-popup"),
    cfgCloseToTray: document.getElementById("cfg-close-to-tray"),
    cfgAutoSyncClipboard: document.getElementById("cfg-auto-sync-clipboard"),
    btnSettingsClose: document.getElementById("btn-settings-close"),
    appVersionBtn: document.getElementById("app-version"),
    cfgCurrentVersion: document.getElementById("cfg-current-version"),
    btnCheckUpdate: document.getElementById("btn-check-update"),
    updateStatusText: document.getElementById("update-status-text"),
    updateAvailableBox: document.getElementById("update-available-box"),
    updateLatestTitle: document.getElementById("update-latest-title"),
    updateNotes: document.getElementById("update-notes"),
    updateProgressWrap: document.getElementById("update-progress-wrap"),
    updateProgressFill: document.getElementById("update-progress-fill"),
    updateProgressText: document.getElementById("update-progress-text"),
    btnOpenRelease: document.getElementById("btn-open-release"),
    btnInstallUpdate: document.getElementById("btn-install-update"),
    modalAlert: document.getElementById("modal-alert"),
    alertTitle: document.getElementById("alert-title"),
    alertMessage: document.getElementById("alert-message"),
    btnAlertOk: document.getElementById("btn-alert-ok"),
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

  function formatDateTime(unixSec) {
    if (!unixSec || unixSec <= 0) return "--";
    const d = new Date(unixSec * 1000);
    const pad = (n) => String(n).padStart(2, "0");
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
  }

  function formatDuration(startSec, endSec) {
    if (!startSec || !endSec || endSec < startSec) return "";
    const diff = endSec - startSec;
    if (diff < 60) return `${diff}秒`;
    const m = Math.floor(diff / 60);
    const s = diff % 60;
    return `${m}分${s}秒`;
  }

  function extractHost(addr) {
    if (!addr) return "";
    const s = String(addr).trim();
    const idx = s.lastIndexOf(":");
    if (idx > 0 && !s.startsWith("[")) return s.slice(0, idx);
    return s;
  }

  function findIncomingMeta(peer) {
    if (!peer) return null;
    if (peer.device_id && state.recentIncoming.has(peer.device_id)) {
      return { key: peer.device_id, meta: state.recentIncoming.get(peer.device_id) };
    }
    const peerIP = peer.ip || extractHost(peer.addr);
    for (const [k, meta] of state.recentIncoming.entries()) {
      if (peerIP && extractHost(meta.senderAddr) === peerIP) {
        return { key: k, meta };
      }
    }
    return null;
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

  function showAlertModal(title, message) {
    if (!els.modalAlert) {
      showToast(message, "error");
      return;
    }
    els.alertTitle.textContent = title || "提示";
    els.alertMessage.textContent = message || "";
    els.modalAlert.classList.remove("hidden");
  }

  function isMissingFileError(err) {
    const s = String(err || "").toLowerCase();
    return s.includes("无法找到") || s.includes("已被删除") || s.includes("no such file") || s.includes("cannot find");
  }

  function formatInviteCountdown(expiresAtSec) {
    if (!expiresAtSec || expiresAtSec <= 0) return "";
    const rem = expiresAtSec - Math.floor(Date.now() / 1000);
    if (rem <= 0) return "口令即将失效";
    const m = Math.floor(rem / 60);
    const s = rem % 60;
    const timeText = m > 0 ? `${m}分${s}秒` : `${s}秒`;
    return `口令剩余 ${timeText}（到期仅口令失效，已加入设备永久有效）`;
  }

  function renderLocalGroupBadge() {
    if (!els.localGroupBadge) return;
    if (state.hasGroup) {
      const prefix = (state.groupHash || "").slice(0, 6);
      els.localGroupBadge.textContent = `🔒 我的分组 #${prefix}`;
      els.localGroupBadge.classList.add("private");
    } else {
      els.localGroupBadge.textContent = "🌐 未加入分组（点击管理）";
      els.localGroupBadge.classList.remove("private");
    }
  }

  function renderGroupSettingsUI() {
    if (els.cfgGroupStatus) {
      if (state.hasGroup) {
        const prefix = (state.groupHash || "").slice(0, 6);
        els.cfgGroupStatus.textContent = `已加入我的分组 #${prefix}（永久有效）`;
        els.cfgGroupStatus.classList.add("active");
        els.btnLeaveGroup?.classList.remove("hidden");
      } else {
        els.cfgGroupStatus.textContent = "当前未加入分组";
        els.cfgGroupStatus.classList.remove("active");
        els.btnLeaveGroup?.classList.add("hidden");
      }
    }
    if (els.inviteCodeBox) {
      const nowSec = Math.floor(Date.now() / 1000);
      if (state.inviteActive && state.inviteCode && state.inviteExpiresAt > nowSec) {
        els.inviteCodeValue.textContent = state.inviteCode;
        els.inviteCountdown.textContent = formatInviteCountdown(state.inviteExpiresAt);
        els.inviteCodeBox.classList.remove("hidden");
      } else {
        els.inviteCodeBox.classList.add("hidden");
      }
    }
  }

  function applyLocalInfo(info) {
    if (!info) return;
    els.localOsIcon.textContent = osIcon(info.os);
    els.localName.textContent = info.device_name || "本机";
    els.localAddr.textContent = `${info.ip}:${info.port}`;
    if (info.version) {
      if (els.appVersionBtn) els.appVersionBtn.textContent = `v${info.version}`;
      if (els.cfgCurrentVersion) els.cfgCurrentVersion.textContent = `当前版本：v${info.version}`;
    }
    state.hasGroup = Boolean(info.has_group);
    state.groupHash = info.group_hash || "";
    renderLocalGroupBadge();
    renderGroupSettingsUI();
    if (els.btnFilterMine) {
      if (state.hasGroup) {
        els.btnFilterMine.classList.remove("hidden");
      } else {
        els.btnFilterMine.classList.add("hidden");
        state.onlyMine = false;
        els.btnFilterMine.classList.remove("active");
      }
    }
  }

  async function refreshLocalInfo() {
    if (!app?.GetLocalInfo) return;
    try {
      const info = await app.GetLocalInfo();
      applyLocalInfo(info);
      renderPeers();
    } catch (err) {
      console.error(err);
    }
  }

  function reconcileSelectedPeer(peers) {
    if (!state.selectedPeerAddr && !state.selectedPeerId) return;
    if (state.selectedPeerId) {
      const byId = (peers || []).find((p) => p.device_id === state.selectedPeerId);
      if (byId) {
        const oldAddr = state.selectedPeerAddr;
        state.selectedPeerAddr = byId.addr;
        state.selectedPeerName = byId.device_name || byId.ip;
        renderTargetBar();
        if (oldAddr && oldAddr !== byId.addr) {
          showToast(`设备 ${state.selectedPeerName} 的 IP 已更新为 ${byId.addr}`, "info");
        }
        return;
      }
    }
    if (state.selectedPeerAddr && !(peers || []).some((p) => p.addr === state.selectedPeerAddr)) {
      state.selectedPeerId = "";
      state.selectedPeerAddr = "";
      state.selectedPeerName = "";
      renderTargetBar();
    }
  }

  function createPeerElement(peer, incomingInfo) {
    const isUnreadIncoming = Boolean(incomingInfo?.meta?.unread);
    const item = document.createElement("div");
    item.className = "peer-item"
      + (peer.is_same_group ? " same-group" : "")
      + (isUnreadIncoming ? " incoming-highlight" : "")
      + (peer.addr === state.selectedPeerAddr ? " selected" : "");
    item.innerHTML = `
      <div class="peer-os">${osIcon(peer.os)}</div>
      <div class="peer-info">
        <div class="peer-name-row">
          <div class="peer-name"></div>
          ${isUnreadIncoming ? '<span class="incoming-badge">📩 发来文件</span>' : ""}
          ${peer.is_same_group ? '<span class="mine-badge">我的</span>' : ""}
        </div>
        <div class="peer-ip"></div>
      </div>
    `;
    item.querySelector(".peer-name").textContent = peer.device_name || peer.ip;
    item.querySelector(".peer-ip").textContent = peer.addr;
    item.addEventListener("click", () => {
      state.selectedPeerId = peer.device_id || "";
      state.selectedPeerAddr = peer.addr;
      state.selectedPeerName = peer.device_name || peer.ip;
      if (incomingInfo?.meta?.unread) {
        incomingInfo.meta.unread = false;
      }
      renderPeers();
      renderTargetBar();
    });
    return item;
  }

  function appendPeerSection(title, peers, withDivider, emptyText) {
    const header = document.createElement("div");
    header.className = "peer-section-title" + (withDivider ? " with-divider" : "");
    header.textContent = `${title} (${peers.length})`;
    els.peerList.appendChild(header);

    if (peers.length === 0 && emptyText) {
      const empty = document.createElement("div");
      empty.className = "peer-section-empty";
      empty.textContent = emptyText;
      els.peerList.appendChild(empty);
      return;
    }
    for (const p of peers) {
      els.peerList.appendChild(createPeerElement(p, findIncomingMeta(p)));
    }
  }

  function renderPeers() {
    const visiblePeers = (state.hasGroup && state.onlyMine)
      ? state.peers.filter((p) => p.is_same_group)
      : state.peers;

    els.peerCount.textContent = String(visiblePeers.length);
    if (visiblePeers.length === 0) {
      const emptyMsg = (state.hasGroup && state.onlyMine)
        ? "暂未发现同分组设备（可关闭「仅看我的」查看全部设备）"
        : "暂未发现其他设备，请确保在同一局域网";
      els.peerList.innerHTML = `<div class="empty-peers">${emptyMsg}</div>`;
      return;
    }

    els.peerList.innerHTML = "";

    const pinnedIncoming = [];
    const restPeers = [];
    for (const peer of visiblePeers) {
      const inc = findIncomingMeta(peer);
      if (inc?.meta?.unread) {
        pinnedIncoming.push({ peer, ts: inc.meta.ts || 0 });
      } else {
        restPeers.push(peer);
      }
    }
    pinnedIncoming.sort((a, b) => b.ts - a.ts);

    let hasRenderedSection = false;
    if (pinnedIncoming.length > 0) {
      appendPeerSection(
        "📩 收到文件传输",
        pinnedIncoming.map((x) => x.peer),
        false,
        ""
      );
      hasRenderedSection = true;
    }

    if (state.hasGroup) {
      const myPeers = restPeers.filter((p) => p.is_same_group);
      const otherPeers = restPeers.filter((p) => !p.is_same_group);
      if (state.onlyMine) {
        appendPeerSection("我的分组", myPeers, hasRenderedSection, "暂无同分组在线设备");
      } else {
        appendPeerSection("我的分组", myPeers, hasRenderedSection, "暂无同分组在线设备");
        if (otherPeers.length > 0) {
          appendPeerSection("其他设备", otherPeers, true, "");
        }
      }
      return;
    }

    if (hasRenderedSection && restPeers.length > 0) {
      appendPeerSection("在线设备", restPeers, true, "");
      return;
    }
    for (const peer of restPeers) {
      els.peerList.appendChild(createPeerElement(peer, findIncomingMeta(peer)));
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
        <div class="task-meta-line">
          <span class="task-route"></span>
          <span class="task-time"></span>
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

      const senderText = t.sender_name || t.sender_addr || (t.direction === "send" ? "本机" : t.peer_name || "未知");
      const receiverText = t.receiver_name || t.receiver_addr || (t.direction === "receive" ? "本机" : t.peer_name || "未知");
      card.querySelector(".task-route").textContent = `${senderText} → ${receiverText}`;
      card.querySelector(".task-time").textContent = t.started_at ? formatDateTime(t.started_at) : "";

      card.querySelector(".task-progress-text").textContent =
        `${statusLabel(t.status)} · ${formatBytes(t.transferred_bytes)} / ${formatBytes(t.total_bytes)} (${pct}%)`;

      card.querySelector(".task-speed-text").textContent = isActive
        ? `${(t.speed_mbps || 0).toFixed(1)} MB/s · 剩余 ${formatETA(t.eta_seconds)}`
        : (isError && t.error_msg ? t.error_msg : "");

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
      } else if (t.can_retry || (isError && t.direction === "send")) {
        const retryBtn = document.createElement("button");
        retryBtn.className = "btn btn-primary btn-sm";
        retryBtn.textContent = "重发";
        retryBtn.addEventListener("click", async () => {
          if (!app?.RetryTransfer) return;
          retryBtn.disabled = true;
          try {
            await app.RetryTransfer(t.session_id);
            showToast("已重新发起发送", "info");
          } catch (e) {
            if (isMissingFileError(e)) {
              showAlertModal("无法找到文件", String(e));
            } else {
              showToast("重发失败: " + e, "error");
            }
          } finally {
            retryBtn.disabled = false;
          }
        });
        actions.appendChild(retryBtn);
      } else if (isDone && t.direction === "receive") {
        const openBtn = document.createElement("button");
        openBtn.className = "btn btn-secondary btn-sm";
        openBtn.textContent = "打开所在文件夹";
        openBtn.addEventListener("click", async () => {
          try {
            await app.OpenSaveFolder(t.save_path || "");
          } catch (e) {
            if (isMissingFileError(e)) {
              showAlertModal("无法找到文件", String(e));
            } else {
              showToast("无法打开文件夹: " + e, "error");
            }
          }
        });
        actions.appendChild(openBtn);
      }

      els.taskList.appendChild(card);
    }
  }

  function switchSendMode(mode) {
    state.sendMode = mode;
    const isClip = mode === "clipboard";
    els.modeFiles?.classList.toggle("active", !isClip);
    els.modeClipboard?.classList.toggle("active", isClip);
    els.fileSendPanel?.classList.toggle("hidden", isClip);
    els.clipboardSendPanel?.classList.toggle("hidden", !isClip);
    if (isClip) {
      els.clipInput?.focus();
    }
  }

  function extractFirstURL(text) {
    if (!text) return "";
    const match = String(text).match(/https?:\/\/[^\s<>"{}|\\^`[\]]+/i);
    if (!match) return "";
    return match[0].replace(/[),.;!?，。；！？、】》」]+$/g, "");
  }

  function switchTasksTab(tab) {
    state.activeTab = tab;
    const isTasks = tab === "tasks";
    const isHistory = tab === "history";
    const isClip = tab === "clipboard";

    els.tabTasks.classList.toggle("active", isTasks);
    els.tabHistory.classList.toggle("active", isHistory);
    els.tabClipboard?.classList.toggle("active", isClip);

    els.taskList.classList.toggle("hidden", !isTasks);
    els.historyList.classList.toggle("hidden", !isHistory);
    els.clipboardList?.classList.toggle("hidden", !isClip);

    if (isHistory) {
      els.btnClearHistory.textContent = "清空日志";
      els.btnClearHistory.classList.toggle("hidden", state.history.length === 0);
    } else if (isClip) {
      els.btnClearHistory.textContent = "清空剪贴板";
      els.btnClearHistory.classList.toggle("hidden", state.clipboardHistory.length === 0);
    } else {
      els.btnClearHistory.classList.add("hidden");
    }
  }

  function renderHistory() {
    els.historyCount.textContent = String(state.history.length);
    els.btnClearHistory.classList.toggle("hidden", state.activeTab !== "history" || state.history.length === 0);

    if (state.history.length === 0) {
      els.historyList.innerHTML = `<div class="empty-tasks">暂无传输日志</div>`;
      return;
    }

    els.historyList.innerHTML = "";
    for (const log of state.history) {
      const card = document.createElement("div");
      card.className = "log-card";

      const isDone = log.status === "completed";
      const isError = log.status === "failed" || log.status === "rejected" || log.status === "cancelled";
      const statusCls = isDone ? "done" : (isError ? "error" : "");

      const files = log.file_names || [];
      let filesSummary = files.length > 0 ? files.slice(0, 2).join("、") : "文件";
      if (log.file_count > 2) {
        filesSummary += ` 等 ${log.file_count} 个文件`;
      } else if (log.file_count > files.length) {
        filesSummary += `（共 ${log.file_count} 个）`;
      }

      const senderLabel = log.sender_name
        ? (log.sender_addr ? `${log.sender_name} (${log.sender_addr})` : log.sender_name)
        : (log.sender_addr || "未知");
      const receiverLabel = log.receiver_name
        ? (log.receiver_addr ? `${log.receiver_name} (${log.receiver_addr})` : log.receiver_name)
        : (log.receiver_addr || "未知");

      const dur = formatDuration(log.started_at, log.finished_at);
      const timeStr = `${formatDateTime(log.started_at)}${dur ? ` · 用时 ${dur}` : ""}`;

      card.innerHTML = `
        <div class="log-top">
          <div class="log-title-wrap">
            <span>${log.direction === "send" ? "⬆️" : "⬇️"}</span>
            <span class="log-files"></span>
          </div>
          <span class="log-status ${statusCls}"></span>
        </div>
        <div class="log-route"></div>
        <div class="log-meta">
          <span class="log-time"></span>
          <span class="log-actions"></span>
        </div>
        ${log.error_msg ? '<div class="log-error"></div>' : ""}
      `;

      card.querySelector(".log-files").textContent = `${filesSummary} · ${formatBytes(log.total_bytes)}`;
      card.querySelector(".log-status").textContent = statusLabel(log.status);
      card.querySelector(".log-route").textContent = `发送方：${senderLabel}  →  接收方：${receiverLabel}`;
      card.querySelector(".log-time").textContent = timeStr;
      if (log.error_msg) {
        card.querySelector(".log-error").textContent = `原因：${log.error_msg}`;
      }
      if (isDone && log.direction === "receive") {
        const openBtn = document.createElement("button");
        openBtn.className = "btn btn-secondary btn-sm";
        openBtn.textContent = "打开所在文件夹";
        openBtn.addEventListener("click", async () => {
          try {
            await app.OpenSaveFolder(log.save_path || "");
          } catch (e) {
            if (isMissingFileError(e)) {
              showAlertModal("无法找到文件", String(e));
            } else {
              showToast("无法打开文件夹: " + e, "error");
            }
          }
        });
        card.querySelector(".log-actions").appendChild(openBtn);
      } else if (isError && log.direction === "send" && (log.source_paths || []).length > 0) {
        const retryBtn = document.createElement("button");
        retryBtn.className = "btn btn-primary btn-sm";
        retryBtn.textContent = "重发";
        retryBtn.addEventListener("click", async () => {
          if (!app?.RetryTransfer) return;
          retryBtn.disabled = true;
          try {
            await app.RetryTransfer(log.id);
            switchTasksTab("tasks");
            showToast("已重新发起发送", "info");
          } catch (e) {
            if (isMissingFileError(e)) {
              showAlertModal("无法找到文件", String(e));
            } else {
              showToast("重发失败: " + e, "error");
            }
          } finally {
            retryBtn.disabled = false;
          }
        });
        card.querySelector(".log-actions").appendChild(retryBtn);
      }

      els.historyList.appendChild(card);
    }
  }

  function renderClipboardHistory() {
    if (els.clipboardCount) {
      els.clipboardCount.textContent = String(state.clipboardHistory.length);
    }
    if (state.activeTab === "clipboard") {
      els.btnClearHistory.textContent = "清空剪贴板";
      els.btnClearHistory.classList.toggle("hidden", state.clipboardHistory.length === 0);
    }
    if (!els.clipboardList) return;

    if (state.clipboardHistory.length === 0) {
      els.clipboardList.innerHTML = `<div class="empty-tasks">暂无剪贴板记录</div>`;
      return;
    }

    els.clipboardList.innerHTML = "";
    for (const item of state.clipboardHistory) {
      const card = document.createElement("div");
      card.className = "clip-card";

      const dirIcon = item.direction === "send" ? "⬆️" : "⬇️";
      const senderLabel = item.sender_name || item.sender_addr || "未知";
      const receiverLabel = item.receiver_name || item.receiver_addr || "未知";
      const urlFound = extractFirstURL(item.text);

      card.innerHTML = `
        <div class="clip-top">
          <div class="clip-route"></div>
          <div class="clip-badges">
            ${item.auto_sync ? '<span class="clip-badge auto-sync">自动同步</span>' : ""}
            ${item.auto_copied ? '<span class="clip-badge auto-copied">已自动复制</span>' : ""}
          </div>
        </div>
        <div class="clip-text-box"></div>
        <div class="clip-bottom">
          <span class="clip-time"></span>
          <div class="clip-card-actions"></div>
        </div>
      `;

      card.querySelector(".clip-route").textContent = `${dirIcon} ${senderLabel} → ${receiverLabel}`;
      card.querySelector(".clip-text-box").textContent = item.text || "";
      card.querySelector(".clip-time").textContent = formatDateTime(item.created_at);

      const actions = card.querySelector(".clip-card-actions");
      const copyBtn = document.createElement("button");
      copyBtn.className = "btn btn-secondary btn-sm";
      copyBtn.textContent = "复制";
      copyBtn.addEventListener("click", async () => {
        try {
          if (app?.CopyTextToClipboard) {
            await app.CopyTextToClipboard(item.text);
          } else {
            await navigator.clipboard.writeText(item.text);
          }
          showToast("已复制到剪贴板", "success");
        } catch (e) {
          showToast("复制失败: " + e, "error");
        }
      });
      actions.appendChild(copyBtn);

      if (urlFound) {
        const openBtn = document.createElement("button");
        openBtn.className = "btn btn-primary btn-sm";
        openBtn.textContent = "打开链接";
        openBtn.addEventListener("click", async () => {
          try {
            if (app?.OpenURL) {
              await app.OpenURL(urlFound);
            }
          } catch (e) {
            showToast("打开链接失败: " + e, "error");
          }
        });
        actions.appendChild(openBtn);
      }

      els.clipboardList.appendChild(card);
    }
  }

  // 按钮事件绑定
  async function refreshNetworkAndPeers() {
    if (!app?.RefreshNetwork || state.isRefreshing) return;
    state.isRefreshing = true;
    const btns = [els.btnRefreshNetwork, els.btnRefreshPeers].filter(Boolean);
    for (const b of btns) {
      b.disabled = true;
      b.classList.add("spinning");
    }
    if (state.peers.length === 0) {
      els.peerList.innerHTML = `<div class="empty-peers">正在重新搜索局域网设备...</div>`;
    }
    try {
      const res = await app.RefreshNetwork();
      if (res?.local) {
        applyLocalInfo(res.local);
      } else {
        await refreshLocalInfo();
      }
      state.peers = res?.peers || (app.GetPeers ? (await app.GetPeers()) || [] : []);
      reconcileSelectedPeer(state.peers);
      renderPeers();
      const ipText = res?.local ? `${res.local.ip}:${res.local.port}` : els.localAddr.textContent;
      showToast(`已刷新 · 本机 ${ipText} · 发现 ${state.peers.length} 台设备`, "success");
    } catch (e) {
      showToast("刷新网络失败: " + e, "error");
      renderPeers();
    } finally {
      state.isRefreshing = false;
      for (const b of btns) {
        b.disabled = false;
        b.classList.remove("spinning");
      }
    }
  }

  els.btnRefreshNetwork?.addEventListener("click", refreshNetworkAndPeers);
  els.btnRefreshPeers?.addEventListener("click", refreshNetworkAndPeers);

  els.modeFiles?.addEventListener("click", () => switchSendMode("files"));
  els.modeClipboard?.addEventListener("click", () => switchSendMode("clipboard"));

  async function handleSendClipText() {
    if (!state.selectedPeerAddr) {
      showToast("请先在左侧选择目标设备或手动连接 IP", "error");
      return;
    }
    const text = (els.clipInput?.value || "").trim();
    if (!text) {
      showToast("请输入要发送的文本或链接", "error");
      return;
    }
    try {
      await app.SendClipboardText(state.selectedPeerAddr, text);
      els.clipInput.value = "";
      showToast("文本已发送", "success");
    } catch (e) {
      showToast("发送失败: " + e, "error");
    }
  }

  els.btnSendClipText?.addEventListener("click", handleSendClipText);
  els.clipInput?.addEventListener("keydown", (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
      e.preventDefault();
      handleSendClipText();
    }
  });

  els.btnSendSysClip?.addEventListener("click", async () => {
    if (!state.selectedPeerAddr) {
      showToast("请先在左侧选择目标设备或手动连接 IP", "error");
      return;
    }
    try {
      await app.SendSystemClipboard(state.selectedPeerAddr);
      showToast("已发送当前系统剪贴板", "success");
    } catch (e) {
      showToast("发送失败: " + e, "error");
    }
  });

  els.tabTasks?.addEventListener("click", () => switchTasksTab("tasks"));
  els.tabHistory?.addEventListener("click", () => switchTasksTab("history"));
  els.tabClipboard?.addEventListener("click", () => switchTasksTab("clipboard"));
  els.btnClearHistory?.addEventListener("click", async () => {
    if (state.activeTab === "clipboard") {
      if (!app?.ClearClipboardHistory) return;
      try {
        await app.ClearClipboardHistory();
        state.clipboardHistory = [];
        renderClipboardHistory();
        showToast("剪贴板记录已清空", "info");
      } catch (e) {
        showToast("清空失败: " + e, "error");
      }
      return;
    }
    if (!app?.ClearTransferHistory) return;
    try {
      await app.ClearTransferHistory();
      state.history = [];
      renderHistory();
      showToast("传输日志已清空", "info");
    } catch (e) {
      showToast("清空日志失败: " + e, "error");
    }
  });

  if (els.btnFilterMine) {
    els.btnFilterMine.addEventListener("click", () => {
      state.onlyMine = !state.onlyMine;
      els.btnFilterMine.classList.toggle("active", state.onlyMine);
      renderPeers();
    });
  }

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
      if (isMissingFileError(e)) {
        showAlertModal("无法找到文件", String(e));
      } else {
        showToast("发送失败: " + e, "error");
      }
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
  async function openSettingsModal() {
    try {
      const [cfg, ifaces, localInfo, invite] = await Promise.all([
        app.GetConfig(),
        app.GetNetworkInterfaces(),
        app.GetLocalInfo(),
        app.GetInviteStatus ? app.GetInviteStatus() : Promise.resolve({ active: false }),
      ]);
      els.cfgDeviceName.value = cfg.device_name || "";
      els.cfgJoinCode.value = "";
      state.hasGroup = Boolean(localInfo?.has_group);
      state.groupHash = localInfo?.group_hash || "";
      state.inviteActive = Boolean(invite?.active);
      state.inviteCode = invite?.code || "";
      state.inviteExpiresAt = Number(invite?.expires_at || 0);
      renderLocalGroupBadge();
      renderGroupSettingsUI();

      els.cfgSaveDir.value = cfg.save_dir || "";
      els.cfgSpeedLimit.value = String(cfg.speed_limit_mb ?? 0);
      els.cfgAutoAccept.checked = Boolean(cfg.auto_accept);
      if (els.cfgAutoPopup) {
        els.cfgAutoPopup.checked = cfg.auto_popup !== false;
      }
      if (els.cfgCloseToTray) {
        els.cfgCloseToTray.checked = cfg.close_to_tray !== false;
      }
      if (els.cfgAutoSyncClipboard) {
        els.cfgAutoSyncClipboard.checked = Boolean(cfg.auto_sync_clipboard);
      }

      els.cfgIface.innerHTML = `<option value="">自动筛选物理网卡</option>`;
      for (const name of (ifaces || [])) {
        const opt = document.createElement("option");
        opt.value = name;
        opt.textContent = name;
        els.cfgIface.appendChild(opt);
      }
      els.cfgIface.value = cfg.preferred_iface || "";
      els.modalSettings.classList.remove("hidden");
      const settingsBody = els.modalSettings.querySelector(".modal-body");
      if (settingsBody) {
        settingsBody.scrollTop = 0;
      }
    } catch (e) {
      showToast("读取配置失败: " + e, "error");
    }
  }

  document.getElementById("btn-settings").addEventListener("click", openSettingsModal);
  els.appVersionBtn?.addEventListener("click", async () => {
    await openSettingsModal();
    els.btnCheckUpdate?.scrollIntoView({ behavior: "smooth", block: "nearest" });
    checkForUpdateUI();
  });

  async function checkForUpdateUI() {
    if (!app?.CheckForUpdate || state.isUpdating) return;
    els.btnCheckUpdate.disabled = true;
    els.btnCheckUpdate.textContent = "检查中...";
    els.updateStatusText.textContent = "正在检查 GitHub 最新版本...";
    els.updateAvailableBox.classList.add("hidden");
    try {
      const info = await app.CheckForUpdate();
      state.latestUpdate = info;
      if (!info.has_update) {
        els.updateStatusText.textContent = `当前已是最新版本 (v${info.current_version})`;
        return;
      }
      els.updateStatusText.textContent = "";
      els.updateLatestTitle.textContent = `发现新版本：v${info.latest_version}` + (info.asset_size > 0 ? ` (${formatBytes(info.asset_size)})` : "");
      els.updateNotes.textContent = info.release_notes || "暂无更新说明";
      els.updateProgressWrap.classList.add("hidden");
      els.updateProgressFill.style.width = "0%";
      els.updateProgressText.textContent = "";
      els.btnInstallUpdate.disabled = !info.asset_url;
      els.btnInstallUpdate.textContent = info.asset_url ? "立即自动更新" : "当前平台无自动更新包";
      els.updateAvailableBox.classList.remove("hidden");
    } catch (e) {
      els.updateStatusText.textContent = `检查更新失败: ${e}`;
    } finally {
      els.btnCheckUpdate.disabled = false;
      els.btnCheckUpdate.textContent = "检查更新";
    }
  }

  els.btnCheckUpdate?.addEventListener("click", checkForUpdateUI);
  els.btnOpenRelease?.addEventListener("click", async () => {
    if (state.latestUpdate?.release_url && app?.OpenURL) {
      try {
        await app.OpenURL(state.latestUpdate.release_url);
      } catch (e) {
        showToast("无法打开链接: " + e, "error");
      }
    }
  });
  els.btnInstallUpdate?.addEventListener("click", async () => {
    const u = state.latestUpdate;
    if (!u?.asset_url || state.isUpdating) return;
    state.isUpdating = true;
    els.btnInstallUpdate.disabled = true;
    els.btnCheckUpdate.disabled = true;
    els.updateProgressWrap.classList.remove("hidden");
    els.updateProgressFill.style.width = "0%";
    els.updateProgressText.textContent = "准备下载更新...";
    try {
      await app.DownloadAndInstallUpdate(u.asset_url, u.asset_name);
    } catch (e) {
      showAlertModal("自动更新失败", String(e));
      els.updateProgressText.textContent = `更新失败: ${e}`;
      els.btnInstallUpdate.disabled = false;
      els.btnCheckUpdate.disabled = false;
      state.isUpdating = false;
    }
  });

  els.btnAlertOk?.addEventListener("click", () => {
    els.modalAlert.classList.add("hidden");
  });
  els.modalAlert?.addEventListener("click", (e) => {
    if (e.target === els.modalAlert) {
      els.modalAlert.classList.add("hidden");
    }
  });
  if (els.localGroupBadge) {
    els.localGroupBadge.addEventListener("click", openSettingsModal);
  }
  els.btnCreateInvite?.addEventListener("click", async () => {
    try {
      const invite = await app.CreateGroupInvite();
      state.inviteActive = Boolean(invite?.active);
      state.inviteCode = invite?.code || "";
      state.inviteExpiresAt = Number(invite?.expires_at || 0);
      await refreshLocalInfo();
      showToast("已生成 10 分钟加入口令", "success");
    } catch (e) {
      showToast("生成口令失败: " + e, "error");
    }
  });

  els.btnCopyInvite?.addEventListener("click", async () => {
    if (!state.inviteCode) return;
    try {
      await navigator.clipboard.writeText(state.inviteCode);
      showToast("已复制加入口令", "success");
    } catch (e) {
      showToast("复制失败，请手动复制", "error");
    }
  });

  els.btnJoinGroup?.addEventListener("click", async () => {
    const code = els.cfgJoinCode.value.trim();
    if (!code) {
      showToast("请输入加入口令", "error");
      return;
    }
    els.btnJoinGroup.disabled = true;
    els.btnJoinGroup.textContent = "加入中...";
    try {
      await app.JoinGroup(code);
      els.cfgJoinCode.value = "";
      state.inviteActive = false;
      state.inviteCode = "";
      state.inviteExpiresAt = 0;
      await refreshLocalInfo();
      if (app?.GetPeers) {
        state.peers = (await app.GetPeers()) || [];
        renderPeers();
      }
      showToast("已永久加入我的分组", "success");
    } catch (e) {
      showToast("加入失败: " + e, "error");
    } finally {
      els.btnJoinGroup.disabled = false;
      els.btnJoinGroup.textContent = "加入分组";
    }
  });

  els.btnLeaveGroup?.addEventListener("click", async () => {
    try {
      await app.LeaveGroup();
      state.inviteActive = false;
      state.inviteCode = "";
      state.inviteExpiresAt = 0;
      await refreshLocalInfo();
      showToast("已退出当前分组", "info");
    } catch (e) {
      showToast("退出失败: " + e, "error");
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

  function closeSettingsModal() {
    if (state.isUpdating) return;
    els.modalSettings.classList.add("hidden");
  }

  document.getElementById("btn-settings-cancel").addEventListener("click", closeSettingsModal);
  els.btnSettingsClose?.addEventListener("click", closeSettingsModal);
  els.modalSettings?.addEventListener("click", (e) => {
    if (e.target === els.modalSettings) {
      closeSettingsModal();
    }
  });
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Escape") return;
    if (els.modalAlert && !els.modalAlert.classList.contains("hidden")) {
      els.modalAlert.classList.add("hidden");
      return;
    }
    if (els.modalManual && !els.modalManual.classList.contains("hidden")) {
      els.modalManual.classList.add("hidden");
      return;
    }
    if (els.modalSettings && !els.modalSettings.classList.contains("hidden")) {
      closeSettingsModal();
    }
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
        auto_popup: Boolean(els.cfgAutoPopup?.checked),
        close_to_tray: Boolean(els.cfgCloseToTray?.checked),
        auto_sync_clipboard: Boolean(els.cfgAutoSyncClipboard?.checked),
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

  // 拖拽视觉反馈（真实路径由 Wails runtime.OnFileDrop 提供，兼容 Windows/macOS/Linux）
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

  if (rt?.OnFileDrop) {
    rt.OnFileDrop(async (_x, _y, paths) => {
      els.dropZone.classList.remove("drag-over");
      if (!paths || paths.length === 0) return;
      if (state.sendMode !== "files") {
        switchSendMode("files");
      }
      await addPendingPaths(paths);
    }, false);
  }

  // Wails 实时事件监听
  if (rt?.EventsOn) {
    rt.EventsOn("peers:updated", (peers) => {
      state.peers = peers || [];
      reconcileSelectedPeer(state.peers);
      renderPeers();
    });

    rt.EventsOn("network:changed", (localInfo) => {
      if (localInfo) {
        applyLocalInfo(localInfo);
        renderPeers();
      } else {
        refreshLocalInfo();
      }
    });

    rt.EventsOn("transfer:incoming", (ev) => {
      if (!ev) return;
      const incKey = ev.sender_id || extractHost(ev.sender_addr) || ev.session_id;
      state.recentIncoming.set(incKey, {
        ts: Date.now(),
        unread: true,
        senderAddr: ev.sender_addr || "",
      });
      renderPeers();
      if (els.peerList) {
        els.peerList.scrollTop = 0;
      }

      const senderLabel = ev.sender_name || ev.sender_id;
      const senderFull = ev.is_same_group ? `${senderLabel}（我的设备）` : senderLabel;
      const sentTimeText = formatDateTime(ev.started_at || Math.floor(Date.now() / 1000));
      showToast(`📩 收到来自 ${senderFull} 的文件（${ev.file_count} 个，${formatBytes(ev.total_size)}）· 发送时间 ${sentTimeText}`, "info");

      if (ev.auto_accepted) {
        return;
      }
      state.incomingSessionId = ev.session_id;
      els.incSender.textContent = senderFull;
      if (els.incTime) {
        els.incTime.textContent = sentTimeText;
      }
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

    rt.EventsOn("history:updated", (entries) => {
      state.history = entries || [];
      renderHistory();
    });

    rt.EventsOn("clipboard:updated", (entries) => {
      state.clipboardHistory = entries || [];
      renderClipboardHistory();
    });

    rt.EventsOn("clipboard:received", (ev) => {
      if (!ev) return;
      const incKey = ev.sender_id || extractHost(ev.sender_addr) || ev.id;
      state.recentIncoming.set(incKey, {
        ts: Date.now(),
        unread: true,
        senderAddr: ev.sender_addr || "",
      });
      renderPeers();
      if (els.peerList) {
        els.peerList.scrollTop = 0;
      }
      const senderLabel = ev.sender_name || ev.sender_addr || "未知设备";
      const senderFull = ev.is_same_group ? `${senderLabel}（我的设备）` : senderLabel;
      if (ev.auto_copied) {
        showToast(`📋 已自动复制来自 ${senderFull} 的剪贴板内容`, "success");
      } else {
        showToast(`📋 收到来自 ${senderFull} 的文本/链接`, "info");
      }
    });

    rt.EventsOn("transfer:progress", (ev) => {
      if (!ev || !ev.session_id) return;
      const prev = state.tasks.get(ev.session_id);
      if (!prev) {
        state.taskOrder.unshift(ev.session_id);
      }
      state.tasks.set(ev.session_id, ev);
      if (prev && prev.status !== "completed" && ev.status === "completed") {
        const timeSuffix = ev.started_at ? ` · ${formatDateTime(ev.started_at)}` : "";
        showToast(`${ev.file_name || "文件"} 传输完成${timeSuffix}`, "success");
      }
      renderTasks();
    });

    rt.EventsOn("transfer:error", (ev) => {
      if (!ev || !ev.message) return;
      showToast(ev.message, "error");
    });

    rt.EventsOn("config:updated", (cfg) => {
      if (!cfg) return;
      if (!els.modalSettings.classList.contains("hidden")) {
        els.cfgAutoAccept.checked = Boolean(cfg.auto_accept);
        if (els.cfgCloseToTray) {
          els.cfgCloseToTray.checked = cfg.close_to_tray !== false;
        }
      }
      showToast(cfg.auto_accept ? "已开启自动接收文件" : "已关闭自动接收文件", "info");
    });

    rt.EventsOn("invite:expired", () => {
      state.inviteActive = false;
      state.inviteCode = "";
      state.inviteExpiresAt = 0;
      renderGroupSettingsUI();
      showToast("加入口令已过 10 分钟有效期（现有分组不受影响）", "info");
    });

    rt.EventsOn("update:progress", (p) => {
      if (!p) return;
      if (els.updateProgressWrap) {
        els.updateProgressWrap.classList.remove("hidden");
        els.updateProgressFill.style.width = `${p.percent || 0}%`;
        els.updateProgressText.textContent = p.message || "";
      }
    });
  }

  setInterval(() => {
    if (state.inviteActive && !els.modalSettings.classList.contains("hidden")) {
      renderGroupSettingsUI();
    }
  }, 1000);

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
    if (app?.GetTransferHistory) {
      try {
        state.history = (await app.GetTransferHistory()) || [];
        renderHistory();
      } catch (e) {
        console.error(e);
      }
    }
    if (app?.GetClipboardHistory) {
      try {
        state.clipboardHistory = (await app.GetClipboardHistory()) || [];
        renderClipboardHistory();
      } catch (e) {
        console.error(e);
      }
    }
    renderTargetBar();
  }

  init();
})();
