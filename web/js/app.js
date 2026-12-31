/**
 * CrawlSync Application Bootstrap
 * Event bindings, modal management, control actions, and view routing.
 */

document.addEventListener('DOMContentLoaded', () => {
  // 1. Initialize Dashboard Controller
  const dashboard = new DashboardController(api);
  dashboard.init();

  // 2. Cache Modal & Form Elements
  const modalStart = document.getElementById('modal-start-crawl');
  const formStart = document.getElementById('form-start-crawl');
  const btnCloseStartModal = document.getElementById('btn-close-start-modal');
  const btnCancelStartModal = document.getElementById('btn-cancel-start-modal');

  const modalSettings = document.getElementById('modal-settings');
  const formSettings = document.getElementById('form-settings');
  const btnOpenSettings = document.getElementById('btn-open-settings');
  const btnCloseSettingsModal = document.getElementById('btn-close-settings-modal');
  const btnCancelSettingsModal = document.getElementById('btn-cancel-settings-modal');
  const inputApiBase = document.getElementById('setting-api-base');
  const inputClusterToken = document.getElementById('setting-cluster-token');
  const btnTestConn = document.getElementById('btn-test-connection');
  const testConnResult = document.getElementById('test-connection-result');

  // Sidebar & Layout Elements
  const appContainer = document.getElementById('app-container');
  const btnToggleSidebar = document.getElementById('btn-toggle-sidebar');
  const btnMobileMenu = document.getElementById('btn-mobile-menu');
  const btnCloseSidebarMobile = document.getElementById('btn-close-sidebar-mobile');
  const sidebarBackdrop = document.getElementById('sidebar-backdrop');

  // Populate settings input
  if (inputApiBase) {
    inputApiBase.value = api.baseURL;
  }

  // ==========================================
  // Sidebar Collapse / Expand & Mobile Drawer
  // ==========================================
  const STORAGE_KEY_SIDEBAR_COLLAPSED = 'crawlsync_sidebar_collapsed';

  const setSidebarCollapsed = (collapsed, save = true) => {
    if (!appContainer) return;
    if (collapsed) {
      appContainer.classList.add('sidebar-collapsed');
      if (btnToggleSidebar) {
        btnToggleSidebar.setAttribute('aria-expanded', 'false');
        btnToggleSidebar.setAttribute('aria-label', 'Expand sidebar');
        btnToggleSidebar.setAttribute('title', 'Expand sidebar (Ctrl+B)');
      }
    } else {
      appContainer.classList.remove('sidebar-collapsed');
      if (btnToggleSidebar) {
        btnToggleSidebar.setAttribute('aria-expanded', 'true');
        btnToggleSidebar.setAttribute('aria-label', 'Collapse sidebar');
        btnToggleSidebar.setAttribute('title', 'Collapse sidebar (Ctrl+B)');
      }
    }
    if (save) {
      try {
        localStorage.setItem(STORAGE_KEY_SIDEBAR_COLLAPSED, collapsed ? 'true' : 'false');
      } catch (e) {
        // Ignore localStorage errors
      }
    }
    // Resize Chart.js to accommodate new width
    if (typeof dashboard.onLayoutChange === 'function') {
      setTimeout(() => dashboard.onLayoutChange(), 260);
    }
  };

  // Restore sidebar state from localStorage
  try {
    const savedState = localStorage.getItem(STORAGE_KEY_SIDEBAR_COLLAPSED);
    if (savedState === 'true') {
      setSidebarCollapsed(true, false);
    }
  } catch (e) {
    // Ignore localStorage errors
  }

  // Desktop Toggle Sidebar Button
  if (btnToggleSidebar) {
    btnToggleSidebar.addEventListener('click', () => {
      const isCollapsed = appContainer ? appContainer.classList.contains('sidebar-collapsed') : false;
      setSidebarCollapsed(!isCollapsed, true);
    });
  }

  // Mobile Off-Canvas Drawer Handlers
  const openMobileSidebar = () => {
    if (!appContainer) return;
    appContainer.classList.add('sidebar-mobile-open');
    if (sidebarBackdrop) sidebarBackdrop.classList.add('active');
    if (btnCloseSidebarMobile) btnCloseSidebarMobile.focus();
  };

  const closeMobileSidebar = (restoreFocus = true) => {
    if (!appContainer) return;
    appContainer.classList.remove('sidebar-mobile-open');
    if (sidebarBackdrop) sidebarBackdrop.classList.remove('active');
    if (restoreFocus && btnMobileMenu) btnMobileMenu.focus();
  };

  // Precise transitionend handler for sidebar resizing
  const sidebarEl = document.getElementById('app-sidebar');
  if (sidebarEl) {
    sidebarEl.addEventListener('transitionend', (e) => {
      if (e.propertyName === 'width' && typeof dashboard.onLayoutChange === 'function') {
        dashboard.onLayoutChange();
      }
    });
  }

  if (btnMobileMenu) {
    btnMobileMenu.addEventListener('click', openMobileSidebar);
  }
  if (btnCloseSidebarMobile) {
    btnCloseSidebarMobile.addEventListener('click', () => closeMobileSidebar(true));
  }
  if (sidebarBackdrop) {
    sidebarBackdrop.addEventListener('click', () => closeMobileSidebar(true));
  }

  // ==========================================
  // Navigation & View Switching
  // ==========================================
  const navLinks = document.querySelectorAll('.sidebar-nav-item');
  navLinks.forEach(link => {
    link.addEventListener('click', (e) => {
      e.preventDefault();
      const targetId = link.getAttribute('data-target');
      if (!targetId) return;

      const targetEl = document.getElementById(targetId);
      if (!targetEl || targetEl.hidden) return;

      navLinks.forEach(l => l.classList.remove('active'));
      link.classList.add('active');

      targetEl.scrollIntoView({ behavior: 'smooth', block: 'start' });

      // Close mobile drawer on navigation without hijacking focus
      if (window.innerWidth <= 768 && appContainer && appContainer.classList.contains('sidebar-mobile-open')) {
        closeMobileSidebar(false);
      }
    });
  });

  // ==========================================
  // Crawler Control Actions
  // ==========================================

  // Start Button -> Open Configuration Modal
  if (dashboard.dom.btnStart) {
    dashboard.dom.btnStart.addEventListener('click', () => {
      if (modalStart) {
        modalStart.classList.add('modal-visible');
        const urlInput = document.getElementById('input-crawl-url');
        if (urlInput) urlInput.focus();
      }
    });
  }

  const bindControlAction = (btn, action, onSuccess, fallbackErr, confirmMsg = null) => {
    if (!btn) return;
    btn.addEventListener('click', async () => {
      if (confirmMsg && !window.confirm(confirmMsg)) return;
      try {
        btn.disabled = true;
        const res = await action();
        const { msg, type } = onSuccess(res);
        Components.showToast(msg, type);
        await dashboard.refreshAll();
      } catch (err) {
        Components.showToast(err.message || fallbackErr, 'error');
      } finally {
        dashboard._syncControlButtons();
      }
    });
  };

  bindControlAction(dashboard.dom.btnPause, () => api.pauseCrawl(),
    (res) => ({ msg: res.message || 'Crawl session paused', type: 'warning' }), 'Failed to pause crawl');
  bindControlAction(dashboard.dom.btnResume, () => api.resumeCrawl(),
    (res) => ({ msg: res.message || 'Crawl session resumed', type: 'success' }), 'Failed to resume crawl');
  bindControlAction(dashboard.dom.btnStop, () => api.stopCrawl(),
    (res) => ({ msg: res.message || 'Crawl session stopped', type: 'info' }), 'Failed to stop crawl',
    'Are you sure you want to stop the current crawl session? Active workers will drain and a final shutdown checkpoint will be committed.');
  bindControlAction(dashboard.dom.btnCheckpoint, () => api.createCheckpoint(),
    (res) => ({ msg: `Checkpoint #${res.sequence} saved to disk`, type: 'success' }), 'Failed to create checkpoint');

  // Manual Refresh Button
  if (dashboard.dom.btnRefresh) {
    dashboard.dom.btnRefresh.addEventListener('click', async () => {
      dashboard.dom.btnRefresh.classList.add('rotating');
      await dashboard.refreshAll();
      setTimeout(() => dashboard.dom.btnRefresh.classList.remove('rotating'), 600);
    });
  }

  // ==========================================
  // Start Crawl Modal Form Handling
  // ==========================================
  const closeStartModal = () => {
    if (modalStart) modalStart.classList.remove('modal-visible');
  };

  if (btnCloseStartModal) btnCloseStartModal.addEventListener('click', closeStartModal);
  if (btnCancelStartModal) btnCancelStartModal.addEventListener('click', closeStartModal);

  // Unlimited depth disables the numeric depth input; a resumed crawl keeps its saved limits,
  // so ticking Resume disables every field whose value would be ignored.
  const checkUnlimitedDepth = document.getElementById('input-crawl-max-depth-unlimited');
  const inputMaxDepth = document.getElementById('input-crawl-max-depth');
  const savedConfigFields = [
    'input-crawl-url', 'input-crawl-workers', 'input-crawl-max-pages', 'input-crawl-max-depth-unlimited',
    'input-crawl-domain-delay', 'input-crawl-max-retries', 'input-crawl-same-domain'
  ].map((id) => document.getElementById(id));
  const syncFormFields = () => {
    const resuming = Boolean(document.getElementById('input-crawl-resume')?.checked);
    savedConfigFields.forEach((field) => { if (field) field.disabled = resuming; });
    if (inputMaxDepth) inputMaxDepth.disabled = resuming || Boolean(checkUnlimitedDepth?.checked);
  };

  // Resume checkbox toggles URL requirement
  const checkResume = document.getElementById('input-crawl-resume');
  const inputUrl = document.getElementById('input-crawl-url');
  if (checkResume && inputUrl) {
    checkResume.addEventListener('change', () => {
      if (checkResume.checked) {
        inputUrl.placeholder = 'Uses the saved crawl and its settings';
        inputUrl.required = false;
      } else {
        inputUrl.placeholder = 'https://example.com';
        inputUrl.required = true;
      }
      syncFormFields();
    });
  }

  // Unlimited depth checkbox toggles numeric depth input
  if (checkUnlimitedDepth && inputMaxDepth) {
    checkUnlimitedDepth.addEventListener('change', () => {
      if (checkUnlimitedDepth.checked) {
        inputMaxDepth.required = false;
      } else {
        inputMaxDepth.required = true;
        if (!inputMaxDepth.value) inputMaxDepth.value = '2';
      }
      syncFormFields();
    });
  }

  if (formStart) {
    formStart.addEventListener('submit', async (e) => {
      e.preventDefault();

      const urlVal = inputUrl ? inputUrl.value.trim() : '';
      const workersVal = parseInt(document.getElementById('input-crawl-workers')?.value || '5', 10);
      const maxPagesVal = parseInt(document.getElementById('input-crawl-max-pages')?.value || '10', 10);
      const parsedDepth = parseInt(inputMaxDepth?.value ?? '2', 10);
      const maxDepthVal = (checkUnlimitedDepth && checkUnlimitedDepth.checked)
        ? -1
        : (Number.isNaN(parsedDepth) ? 2 : parsedDepth);
      const timeoutVal = parseInt(document.getElementById('input-crawl-timeout')?.value || '10', 10);
      const parsedDelay = parseInt(document.getElementById('input-crawl-domain-delay')?.value ?? '500', 10);
      const domainDelayVal = Number.isNaN(parsedDelay) ? 500 : parsedDelay;
      const parsedRetries = parseInt(document.getElementById('input-crawl-max-retries')?.value ?? '3', 10);
      const maxRetriesVal = Number.isNaN(parsedRetries) ? 3 : parsedRetries;
      const sameDomainVal = document.getElementById('input-crawl-same-domain')?.checked ?? true;
      const isResume = checkResume ? checkResume.checked : false;
      const retryFailedVal = document.getElementById('input-crawl-retry-failed')?.checked ?? false;

      const payload = {
        timeout_seconds: timeoutVal,
        resume: isResume,
        retry_failed: retryFailedVal
      };

      // When resuming, leave these out so the server uses the values saved in the checkpoint.
      if (!isResume) {
        Object.assign(payload, {
          workers: workersVal,
          max_pages: maxPagesVal,
          max_depth: maxDepthVal,
          domain_delay_ms: domainDelayVal,
          max_retries: maxRetriesVal,
          same_domain: sameDomainVal
        });
        if (urlVal) payload.url = urlVal;
      }

      const submitBtn = document.getElementById('btn-submit-start-crawl');
      if (submitBtn) {
        submitBtn.disabled = true;
        submitBtn.textContent = 'Starting session';
      }

      try {
        const res = await api.startCrawl(payload);
        closeStartModal();
        Components.showToast(`Crawl session ${res.session_id} started`, 'success');
        await dashboard.refreshAll();
      } catch (err) {
        Components.showToast(err.message || 'Failed to start crawl session', 'error');
      } finally {
        if (submitBtn) {
          submitBtn.disabled = false;
          submitBtn.textContent = 'Start session';
        }
      }
    });
  }

  // ==========================================
  // Settings Modal & Drawer
  // ==========================================
  const closeSettingsModal = () => {
    if (modalSettings) modalSettings.classList.remove('modal-visible');
    if (testConnResult) testConnResult.textContent = '';
  };

  if (btnOpenSettings) {
    btnOpenSettings.addEventListener('click', (e) => {
      e.preventDefault();
      if (window.innerWidth <= 768 && appContainer && appContainer.classList.contains('sidebar-mobile-open')) {
        closeMobileSidebar();
      }
      if (modalSettings) {
        if (inputApiBase) inputApiBase.value = api.baseURL;
        if (inputClusterToken) inputClusterToken.value = api.token;
        modalSettings.classList.add('modal-visible');
        if (inputApiBase) inputApiBase.focus();
      }
    });
  }

  if (btnCloseSettingsModal) btnCloseSettingsModal.addEventListener('click', closeSettingsModal);
  if (btnCancelSettingsModal) btnCancelSettingsModal.addEventListener('click', closeSettingsModal);

  // Test Connection Button in Settings
  if (btnTestConn && inputApiBase && testConnResult) {
    btnTestConn.addEventListener('click', async () => {
      btnTestConn.disabled = true;
      testConnResult.textContent = 'Testing connection';
      testConnResult.className = 'test-result-pending';

      const tempBase = inputApiBase.value.trim();
      const originalBase = api.baseURL;
      api.setBaseURL(tempBase);

      try {
        const ok = await api.testConnection();
        if (ok) {
          testConnResult.textContent = 'Connection verified (200 OK)';
          testConnResult.className = 'test-result-success';
        } else {
          testConnResult.textContent = 'Server reachable, but returned non-OK status';
          testConnResult.className = 'test-result-warn';
        }
      } catch (err) {
        testConnResult.textContent = `Connection failed: ${err.message}`;
        testConnResult.className = 'test-result-error';
        api.setBaseURL(originalBase); // Revert on failure
      } finally {
        btnTestConn.disabled = false;
      }
    });
  }

  // Save Settings Form
  if (formSettings) {
    formSettings.addEventListener('submit', async (e) => {
      e.preventDefault();
      if (inputApiBase) {
        const newBase = inputApiBase.value.trim();
        api.setBaseURL(newBase);
        Components.showToast(`API Base URL updated to: ${newBase || 'default'}`, 'info');
      }
      if (inputClusterToken) api.setToken(inputClusterToken.value);
      closeSettingsModal();
      await dashboard.refreshAll();
    });
  }

  // ==========================================
  // URL Explorer Filter & Pagination Event Listeners
  // ==========================================
  if (dashboard.dom.urlFilterStatus) {
    dashboard.dom.urlFilterStatus.addEventListener('change', (e) => {
      dashboard.setFilterStatus(e.target.value);
    });
  }

  if (dashboard.dom.urlFilterDepth) {
    let depthDebounce = null;
    dashboard.dom.urlFilterDepth.addEventListener('input', (e) => {
      clearTimeout(depthDebounce);
      depthDebounce = setTimeout(() => {
        dashboard.setFilterDepth(e.target.value);
      }, 300);
    });
  }

  if (dashboard.dom.urlFilterSort) {
    dashboard.dom.urlFilterSort.addEventListener('change', (e) => {
      dashboard.setFilterSort(e.target.value);
    });
  }

  if (dashboard.dom.urlPageSize) {
    dashboard.dom.urlPageSize.addEventListener('change', (e) => {
      dashboard.setPageSize(e.target.value);
    });
  }

  if (dashboard.dom.btnPagePrev) {
    dashboard.dom.btnPagePrev.addEventListener('click', () => {
      dashboard.prevPage();
    });
  }

  if (dashboard.dom.btnPageNext) {
    dashboard.dom.btnPageNext.addEventListener('click', () => {
      dashboard.nextPage();
    });
  }

  // Keyboard Shortcuts: Ctrl+B to toggle sidebar, Escape to close drawer/modals
  document.addEventListener('keydown', (e) => {
    if ((e.ctrlKey || e.metaKey) && (e.key === 'b' || e.key === 'B')) {
      if (window.innerWidth > 768) {
        e.preventDefault();
        const isCollapsed = appContainer ? appContainer.classList.contains('sidebar-collapsed') : false;
        setSidebarCollapsed(!isCollapsed, true);
      }
    } else if (e.key === 'Escape') {
      if (appContainer && appContainer.classList.contains('sidebar-mobile-open')) {
        closeMobileSidebar(true);
      }
      closeStartModal();
      closeSettingsModal();
    }
  });

  // Start polling loop
  dashboard.startPolling();
});

