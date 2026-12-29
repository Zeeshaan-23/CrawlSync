/**
 * CrawlSync UI Components & Formatting Helpers
 * Modular HTML component generators and data formatters.
 */

const Components = {
  /**
   * Escape raw strings to prevent HTML injection (XSS defense).
   * @param {string} str
   * @returns {string}
   */
  escapeHTML(str) {
    if (str === null || str === undefined) return '';
    return String(str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#039;');
  },

  /**
   * Format numbers with commas (e.g. 14,250).
   * @param {number} num
   * @returns {string}
   */
  formatNumber(num) {
    if (num === null || num === undefined || isNaN(num)) return '0';
    return Number(num).toLocaleString('en-US');
  },

  /**
   * Format bytes into B, KB, MB, GB.
   * @param {number} bytes
   * @returns {string}
   */
  formatBytes(bytes) {
    if (!bytes || bytes <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB'];
    const i = Math.floor(Math.log(bytes) / Math.log(1024));
    const val = bytes / Math.pow(1024, i);
    return `${val.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
  },

  /**
   * Format milliseconds into human readable duration (e.g. 35 ms, 2.4s, 1m 12s).
   * @param {number} ms
   * @returns {string}
   */
  formatDuration(ms) {
    if (ms === null || ms === undefined || ms < 0) return '0 ms';
    if (ms < 1000) return `${Math.round(ms)} ms`;
    const sec = ms / 1000;
    if (sec < 60) return `${sec.toFixed(1)}s`;
    const min = Math.floor(sec / 60);
    const remSec = Math.floor(sec % 60);
    return `${min}m ${remSec}s`;
  },

  /**
   * Format ISO timestamp to local readable time.
   * @param {string|Date} dateVal
   * @returns {string}
   */
  formatTime(dateVal) {
    if (!dateVal) return '--:--:--';
    const d = new Date(dateVal);
    if (isNaN(d.getTime())) return '--:--:--';
    return d.toLocaleTimeString('en-US', { hour12: false });
  },

  /**
   * Truncate text with ellipsis.
   * @param {string} text
   * @param {number} maxLen
   * @returns {string}
   */
  truncate(text, maxLen = 45) {
    if (!text) return '';
    return text.length > maxLen ? text.substring(0, maxLen - 3) + '...' : text;
  },

  /**
   * Render Crawler Lifecycle State Badge.
   * @param {string} state 'IDLE' | 'RUNNING' | 'PAUSED' | 'STOPPING' | 'STOPPED' | 'COMPLETED'
   * @param {boolean} [isPaused=false]
   * @returns {string} HTML string
   */
  renderStateBadge(state = 'IDLE', isPaused = false) {
    const norm = (state || 'IDLE').toUpperCase();
    let badgeClass = 'badge-idle';
    let label = 'Idle';

    switch (norm) {
      case 'RUNNING':
        badgeClass = isPaused ? 'badge-paused' : 'badge-running';
        label = isPaused ? 'Paused' : 'Running';
        break;
      case 'PAUSED':
        badgeClass = 'badge-paused';
        label = 'Paused';
        break;
      case 'STOPPING':
        badgeClass = 'badge-stopping';
        label = 'Stopping';
        break;
      case 'STOPPED':
        badgeClass = 'badge-stopped';
        label = 'Stopped';
        break;
      case 'COMPLETED':
        badgeClass = 'badge-completed';
        label = 'Completed';
        break;
      case 'IDLE':
      default:
        badgeClass = 'badge-idle';
        label = 'Idle';
        break;
    }

    return `
      <span class="state-badge ${badgeClass}" title="Crawler state: ${label}">
        <span class="badge-dot"></span>
        <span class="badge-text">${label}</span>
      </span>
    `;
  },

  /**
   * Render URL Status Badge.
   * @param {string} status 'pending' | 'retrying' | 'in_progress' | 'completed' | 'failed'
   * @returns {string} HTML string
   */
  renderURLStatusBadge(status) {
    const s = (status || '').toLowerCase();
    let cls = 'badge-pending';
    let text = s;

    switch (s) {
      case 'completed':
        cls = 'badge-url-completed';
        text = 'Completed';
        break;
      case 'in_progress':
        cls = 'badge-url-in-progress';
        text = 'Crawling';
        break;
      case 'pending':
        cls = 'badge-url-pending';
        text = 'Pending';
        break;
      case 'retrying':
        cls = 'badge-url-retrying';
        text = 'Retrying';
        break;
      case 'failed':
        cls = 'badge-url-failed';
        text = 'Failed';
        break;
      default:
        cls = 'badge-idle';
        text = s || 'Unknown';
    }

    return `<span class="url-status-badge ${cls}">${text}</span>`;
  },

  /**
   * Render HTTP Status Code Badge.
   * @param {number} code
   * @returns {string} HTML string
   */
  renderHTTPCodeBadge(code) {
    if (!code || code === 0) {
      return '<span class="http-code code-na">--</span>';
    }
    let cls = 'code-2xx';
    if (code >= 300 && code < 400) cls = 'code-3xx';
    else if (code >= 400 && code < 500) cls = 'code-4xx';
    else if (code >= 500) cls = 'code-5xx';

    return `<span class="http-code ${cls}">${code}</span>`;
  },

  /**
   * Render Execution Mode Badge (Standalone vs Coordinator).
   * @param {string} mode 'standalone' | 'coordinator'
   * @returns {string} HTML string
   */
  renderModeBadge(mode = 'standalone') {
    const raw = (mode || 'standalone').toLowerCase();
    const isCoordinator = raw === 'coordinator';
    const badgeClass = isCoordinator ? 'badge-completed' : 'badge-idle';
    const label = isCoordinator ? 'Coordinator' : 'Standalone';
    const safeLabel = this.escapeHTML(label);

    return `
      <span class="state-badge ${badgeClass}" title="Execution mode: ${safeLabel}">
        <span class="badge-dot"></span>
        <span class="badge-text">${safeLabel}</span>
      </span>
    `;
  },

  /**
   * Render one website's politeness and retry state as a table row (XSS-safe).
   * @param {Object} host HostStatus
   * @returns {string} HTML string
   */
  renderClusterHostRow(host) {
    const states = {
      ready: ['badge-running', 'Ready', 'The next request can start now'],
      pacing: ['badge-completed', 'Spacing', 'Waiting between requests to stay polite'],
      cooldown: ['badge-paused', 'Cooling down', 'The website asked the crawler to slow down'],
      retry_wait: ['badge-paused', 'Retry wait', 'Only failed URLs are left, waiting to be tried again'],
      idle: ['badge-idle', 'Idle', 'Nothing queued for this website']
    };
    const [badgeClass, label, hint] = states[host.state] || ['badge-idle', 'Unknown', ''];
    const safeHost = this.escapeHTML(host.host || '--');
    const wait = host.wait_ms > 0 ? this.formatDuration(host.wait_ms) : (host.state === 'ready' ? 'Now' : '--');
    const spacing = host.delay_ms > 0 ? this.formatDuration(host.delay_ms) : 'None';
    const source = host.crawl_delay_ms > 0 && host.crawl_delay_ms >= host.delay_ms ? ' (robots.txt)' : '';

    return `
      <tr>
        <td class="cluster-worker-id" title="${safeHost}">${safeHost}</td>
        <td>
          <span class="state-badge ${badgeClass}" title="${hint}">
            <span class="badge-dot"></span>
            <span class="badge-text">${label}</span>
          </span>
        </td>
        <td class="cluster-num-cell">${this.escapeHTML(wait)}</td>
        <td class="cluster-num-cell">${this.escapeHTML(spacing)}${source}</td>
        <td class="cluster-num-cell">${this.formatNumber(host.pending || 0)}</td>
        <td class="cluster-num-cell">${this.formatNumber(host.retrying || 0)}</td>
        <td class="cluster-num-cell">${this.formatNumber(host.active_leases || 0)}</td>
      </tr>
    `;
  },

  /**
   * Render a single distributed Cluster Worker table row (XSS-safe).
   * @param {Object} worker WorkerNodeStatus
   * @returns {string} HTML string
   */
  renderClusterWorkerRow(worker) {
    const safeID = this.escapeHTML(worker && worker.worker_id ? worker.worker_id : '--');
    const rawStatus = worker && worker.status ? String(worker.status).toLowerCase() : 'offline';
    const safeStatus = this.escapeHTML(rawStatus);

    let badgeClass = 'badge-idle';
    let label = safeStatus;
    switch (rawStatus) {
      case 'online':
        badgeClass = 'badge-running';
        label = 'Online';
        break;
      case 'draining':
        badgeClass = 'badge-paused';
        label = 'Draining';
        break;
      case 'stale':
        badgeClass = 'badge-url-failed';
        label = 'Stale';
        break;
      case 'offline':
        badgeClass = 'badge-stopped';
        label = 'Offline';
        break;
      default:
        badgeClass = 'badge-idle';
        label = safeStatus || 'Unknown';
        break;
    }

    const concurrency = this.formatNumber(worker && worker.concurrency ? worker.concurrency : 0);
    const heartbeatAge = this.formatDuration(worker && worker.heartbeat_age_ms !== undefined ? worker.heartbeat_age_ms : 0);
    const activeLeases = this.formatNumber(worker && worker.active_leases ? worker.active_leases : 0);
    const completed = this.formatNumber(worker && worker.completed_count ? worker.completed_count : 0);
    const failed = this.formatNumber(worker && worker.failed_count ? worker.failed_count : 0);

    return `
      <tr>
        <td class="cluster-worker-id" title="${safeID}">${safeID}</td>
        <td>
          <span class="state-badge ${badgeClass}" title="Worker status: ${label}">
            <span class="badge-dot"></span>
            <span class="badge-text">${label}</span>
          </span>
        </td>
        <td class="cluster-num-cell">${concurrency}</td>
        <td class="cluster-num-cell">${this.escapeHTML(heartbeatAge)}</td>
        <td class="cluster-num-cell">${activeLeases}</td>
        <td class="cluster-num-cell">${completed}</td>
        <td class="cluster-num-cell">${failed}</td>
      </tr>
    `;
  },

  /**
   * Render a single Worker Pool Card.
   * @param {Object} worker { id, state, current_url, updated_at }
   * @returns {string} HTML string
   */
  renderWorkerCard(worker) {
    const isDownloading = (worker.state === 'DOWNLOADING');
    const stateBadgeClass = isDownloading ? 'worker-state-active' : 'worker-state-idle';
    const stateText = isDownloading ? 'Downloading' : 'Idle';
    const currentURL = worker.current_url || '';
    const updatedTime = this.formatTime(worker.updated_at);

    return `
      <div class="worker-card ${isDownloading ? 'worker-active' : 'worker-idle'}" id="worker-card-${worker.id}">
        <div class="worker-card-header">
          <div class="worker-id">
            <span>Worker #${worker.id}</span>
          </div>
          <span class="worker-status-pill ${stateBadgeClass}">
            <span class="pulse-dot"></span>
            ${stateText}
          </span>
        </div>
        <div class="worker-card-body">
          <div class="worker-url-label">Current target</div>
          <div class="worker-url ${!currentURL ? 'worker-url-empty' : ''}" title="${this.escapeHTML(currentURL)}">
            ${currentURL ? this.escapeHTML(this.truncate(currentURL, 50)) : 'Waiting for assignment'}
          </div>
        </div>
        <div class="worker-card-footer">
          <span class="worker-updated">Updated ${updatedTime}</span>
        </div>
      </div>
    `;
  },

  /**
   * Render a URL Explorer Table Row.
   * @param {Object} item URLItemResponseDTO
   * @returns {string} HTML string
   */
  renderURLTableRow(item) {
    const rawURL = item.url || item.normalized || '';
    const statusBadge = this.renderURLStatusBadge(item.status);
    const codeBadge = this.renderHTTPCodeBadge(item.status_code);
    const sizeStr = item.size ? this.formatBytes(item.size) : '--';
    const durationStr = item.duration_ms ? `${item.duration_ms} ms` : '--';
    const rawPath = item.saved_path || '';
    const pathTitle = this.escapeHTML(rawPath || '--');
    const pathDisplay = rawPath ? this.escapeHTML(this.truncate(rawPath, 25)) : '--';

    let retryMetaHTML = '';
    if (item.retry_count > 0 || item.next_retry_at) {
      let retryMetaText = `attempt ${item.retry_count || 0}`;
      if (item.next_retry_at && item.status === 'retrying') {
        retryMetaText += ` • next retry ${this.formatTime(item.next_retry_at)}`;
      }
      retryMetaHTML = `<div class="url-retry-meta">${this.escapeHTML(retryMetaText)}</div>`;
    }

    return `
      <tr class="url-table-row status-${this.escapeHTML(item.status)}">
        <td class="col-seq">#${item.sequence}</td>
        <td class="col-url" title="${this.escapeHTML(rawURL)}">
          <a href="${this.escapeHTML(rawURL)}" target="_blank" rel="noopener noreferrer" class="url-link">
            ${this.escapeHTML(this.truncate(rawURL, 65))}
          </a>
          ${item.error_message ? `<div class="url-error" title="${this.escapeHTML(item.error_message)}">${this.escapeHTML(this.truncate(item.error_message, 40))}</div>` : ''}
          ${retryMetaHTML}
        </td>
        <td class="col-status">${statusBadge}</td>
        <td class="col-depth"><span class="depth-badge">d:${item.depth}</span></td>
        <td class="col-code">${codeBadge}</td>
        <td class="col-size">${sizeStr}</td>
        <td class="col-duration">${durationStr}</td>
        <td class="col-path" title="${pathTitle}">${pathDisplay}</td>
      </tr>
    `;
  },

  /**
   * Render Empty State block.
   * @param {string} title
   * @param {string} message
   * @param {string} [actionBtn]
   * @returns {string} HTML string
   */
  renderEmptyState(title, message, actionBtn = '') {
    return `
      <div class="empty-state">
        <div class="empty-state-icon" aria-hidden="true">
          <svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
            <circle cx="11" cy="11" r="8"></circle>
            <line x1="21" y1="21" x2="16.65" y2="16.65"></line>
          </svg>
        </div>
        <h4 class="empty-state-title">${this.escapeHTML(title)}</h4>
        <p class="empty-state-desc">${this.escapeHTML(message)}</p>
        ${actionBtn ? `<div class="empty-state-action">${actionBtn}</div>` : ''}
      </div>
    `;
  },

  /**
   * Render a Floating Toast Notification.
   * @param {string} message
   * @param {'info'|'success'|'warning'|'error'} [type='info']
   * @param {number} [durationMs=4000]
   */
  showToast(message, type = 'info', durationMs = 4000) {
    let container = document.getElementById('toast-container');
    if (!container) {
      container = document.createElement('div');
      container.id = 'toast-container';
      container.className = 'toast-container';
      document.body.appendChild(container);
    }

    const toast = document.createElement('div');
    toast.className = `toast toast-${type} toast-enter`;

    const iconMap = {
      success: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><polyline points="20 6 9 17 4 12"></polyline></svg>',
      error: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><line x1="18" y1="6" x2="6" y2="18"></line><line x1="6" y1="6" x2="18" y2="18"></line></svg>',
      warning: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"></circle><line x1="12" y1="8" x2="12" y2="12"></line><line x1="12" y1="16" x2="12.01" y2="16"></line></svg>',
      info: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"></circle><line x1="12" y1="16" x2="12" y2="12"></line><line x1="12" y1="8" x2="12.01" y2="8"></line></svg>'
    };

    toast.innerHTML = `
      <span class="toast-icon" aria-hidden="true">${iconMap[type] || iconMap.info}</span>
      <span class="toast-msg">${this.escapeHTML(message)}</span>
      <button class="toast-close" aria-label="Close">&times;</button>
    `;

    const closeBtn = toast.querySelector('.toast-close');
    const removeToast = () => {
      toast.classList.remove('toast-enter');
      toast.classList.add('toast-exit');
      setTimeout(() => toast.remove(), 250);
    };

    closeBtn.addEventListener('click', removeToast);
    container.appendChild(toast);

    if (durationMs > 0) {
      setTimeout(removeToast, durationMs);
    }
  }
};

