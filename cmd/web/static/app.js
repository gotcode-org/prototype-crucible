/* global GoRunner namespace */
const GoRunner = (() => {
  // ── Helpers ─────────────────────────────────────────────────────────────

  function escapeHtml(str) {
    return String(str ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function statusBadge(state) {
    const map = {
      success:        ['bg-emerald-500/10 text-emerald-400 border border-emerald-500/30', '✓ success'],
      failed:         ['bg-rose-500/10 text-rose-400 border border-rose-500/30', '✗ failed'],
      failed_ignored: ['bg-amber-500/10 text-amber-400 border border-amber-500/30', '⚠ failed_ignored'],
      running:        ['bg-cyan-500/10 text-cyan-400 border border-cyan-500/30 animate-pulse', '⟳ running'],
      waiting:        ['bg-zinc-800/80 text-zinc-400 border border-zinc-700/70', '… waiting'],
      skipped:        ['bg-amber-500/10 text-amber-400 border border-amber-500/30', '↷ skipped'],
      disabled:       ['bg-zinc-900 text-zinc-500 border border-zinc-800', '— disabled'],
      cancelled:      ['bg-rose-500/10 text-rose-300 border border-rose-500/20', '⊘ cancelled'],
    };
    const [cls, label] = map[state] || ['bg-zinc-800/80 text-zinc-400 border border-zinc-700/70', escapeHtml(state)];
    return `<span class="inline-flex items-center gap-1.5 px-2 py-0.5 rounded text-[10px] font-mono font-semibold uppercase tracking-wide ${cls}">${label}</span>`;
  }

  function fmtTime(isoStr) {
    if (!isoStr) return '–';
    const d = new Date(isoStr);
    return d.toLocaleString(undefined, { dateStyle: 'short', timeStyle: 'medium' });
  }

  // Safe duration parser that works with both ISO strings and protobuf timestamp objects
  function fmtDuration(start, end) {
    if (!start || !end) return '–';
    const startTime = new Date(start).getTime();
    const endTime = new Date(end).getTime();
    if (isNaN(startTime) || isNaN(endTime)) return '–';
    const ms = endTime - startTime;
    if (ms < 1000) return `${ms}ms`;
    if (ms < 60000) return `${(ms / 1000).toFixed(1)}s`;
    return `${(ms / 60000).toFixed(1)}m`;
  }

  function fmtMs(ms) {
    if (!ms) return '–';
    if (ms < 1000) return `${ms}ms`;
    return `${(ms / 1000).toFixed(2)}s`;
  }

  function triggerLabel(type) {
    return { 0: 'ad-hoc', 1: 'one-time', 2: 'recurring' }[type] || escapeHtml(type);
  }

  async function apiFetch(url) {
    const res = await fetch(url);
    if (!res.ok) throw new Error(`${url}: ${res.status}`);
    return res.json();
  }

  // ── Dashboard ──────────────────────────────────────────────────────────

  let activeJobFilter = '';
  let activeClusterFilter = '';
  let activeDateFilter = '';

  let currentPage = 1;
  let pageSize = 10;
  let totalRuns = 0;

  async function initDashboard() {
    const params = new URLSearchParams(window.location.search);
    activeJobFilter = params.get('job') || '';
    activeClusterFilter = params.get('cluster') || '';
    activeDateFilter = params.get('date') || '';

    pageSize = parseInt(params.get('limit')) || 10;
    currentPage = parseInt(params.get('page')) || 1;

    const sizeSelect = document.getElementById('page-size-select');
    if (sizeSelect) sizeSelect.value = pageSize;

    updateFilterUI();

    await Promise.all([loadRuns(), loadSchedules()]);
    // Refresh every 5s
    setInterval(() => Promise.all([loadRuns(), loadSchedules()]), 5000);
  }

  async function loadRuns() {
    try {
      let query = `/api/runs?limit=${pageSize}&offset=${(currentPage - 1) * pageSize}`;
      const params = [];
      if (activeJobFilter) params.push(`job=${encodeURIComponent(activeJobFilter)}`);
      if (activeClusterFilter) params.push(`cluster=${encodeURIComponent(activeClusterFilter)}`);
      if (activeDateFilter) params.push(`date=${encodeURIComponent(activeDateFilter)}`);
      if (params.length > 0) query += '&' + params.join('&');

      const data = await apiFetch(query);
      const runs = data.runs || [];
      totalRuns = data.total || 0;

      const tbody = document.getElementById('runs-body');
      if (!runs.length) {
        tbody.innerHTML = '<tr><td colspan="6" class="px-5 py-10 text-center text-zinc-500 italic">No runs yet</td></tr>';
        updatePaginationUI();
        return;
      }
      tbody.innerHTML = runs.map(r => {
        // Safe property resolution (supports both camelCase and snake_case JSON outputs)
        const runId = r.runId || r.run_id || '';
        const configPath = r.configPath || r.config_path || '–';
        const status = r.status || 'waiting';
        const startedAt = r.startedAt || r.started_at;
        const finishedAt = r.finishedAt || r.finished_at;
        const displayId = escapeHtml(runId || '–');
        const safeConfig = escapeHtml(configPath);

        return `
          <tr class="hover:bg-zinc-800/30 transition-colors">
            <td class="px-5 py-3 text-emerald-400 font-semibold">${displayId}</td>
            <td class="px-5 py-3 text-zinc-300 max-w-xs md:max-w-md xl:max-w-2xl truncate" title="${safeConfig}">${safeConfig}</td>
            <td class="px-5 py-3">${statusBadge(status)}</td>
            <td class="px-5 py-3 text-zinc-400">${fmtTime(startedAt)}</td>
            <td class="px-5 py-3 text-zinc-200 font-medium">${fmtDuration(startedAt, finishedAt)}</td>
            <td class="px-5 py-3 text-right">
              <a href="/runs/${encodeURIComponent(runId)}" class="inline-flex items-center gap-1 px-2.5 py-1 rounded text-[11px] font-mono bg-emerald-500/10 text-emerald-400 border border-emerald-500/30 hover:bg-emerald-500/20 transition-colors group">
                View <span class="group-hover:translate-x-0.5 transition-transform">&rarr;</span>
              </a>
            </td>
          </tr>
        `;
      }).join('');

      // Update stats
      const running = runs.filter(r => r.status === 'running').length;
      const today = runs.filter(r => {
        const startedAt = r.startedAt || r.started_at;
        if (!startedAt) return false;
        const d = new Date(startedAt);
        return d.toDateString() === new Date().toDateString();
      }).length;

      const runningEl = document.getElementById('stat-running');
      if (runningEl) {
        runningEl.textContent = running;
        if (running > 0) {
          runningEl.classList.add('text-cyan-400');
          runningEl.classList.remove('text-zinc-100');
        } else {
          runningEl.classList.remove('text-cyan-400');
          runningEl.classList.add('text-zinc-100');
        }
      }

      const todayEl = document.getElementById('stat-today');
      if (todayEl) todayEl.textContent = today;

      updatePaginationUI();
    } catch (e) {
      console.error('loadRuns error:', e);
    }
  }

  function applyJobFilter(val) {
    activeJobFilter = val ? val.trim() : '';
    activeClusterFilter = ''; // Reset cluster filter for simplicity
    currentPage = 1;
    updateURL();
    updateFilterUI();
    loadRuns();
  }

  function applyClusterFilter(val) {
    activeClusterFilter = val ? val.trim() : '';
    activeJobFilter = ''; // Reset job filter
    activeDateFilter = ''; // Reset date filter
    currentPage = 1;
    updateURL();
    updateFilterUI();
    loadRuns();
  }

  function applyDateFilter(val) {
    activeDateFilter = val ? val.trim() : '';
    activeJobFilter = ''; // Reset job filter
    activeClusterFilter = ''; // Reset cluster filter
    currentPage = 1;
    updateURL();
    updateFilterUI();
    loadRuns();
  }

  function clearFilters() {
    activeJobFilter = '';
    activeClusterFilter = '';
    activeDateFilter = '';
    currentPage = 1;
    updateURL();
    updateFilterUI();
    loadRuns();
  }

  function updateURL() {
    const params = new URLSearchParams();
    if (activeJobFilter) params.set('job', activeJobFilter);
    if (activeClusterFilter) params.set('cluster', activeClusterFilter);
    if (activeDateFilter) params.set('date', activeDateFilter);
    if (currentPage > 1) params.set('page', currentPage);
    if (pageSize !== 10) params.set('limit', pageSize);

    let newURL = window.location.pathname;
    if (params.toString()) {
      newURL += '?' + params.toString();
    }
    window.history.pushState({}, '', newURL);
  }

  function updateFilterUI() {
    const indicator = document.getElementById('active-filter-indicator');
    const text = document.getElementById('active-filter-text');
    const jobInput = document.getElementById('job-filter-input');
    const clusterInput = document.getElementById('cluster-filter-input');
    const dateInput = document.getElementById('date-filter-input');

    if (jobInput) jobInput.value = activeJobFilter;
    if (clusterInput) clusterInput.value = activeClusterFilter;
    if (dateInput) dateInput.value = activeDateFilter;

    if (!indicator || !text) return;

    if (activeJobFilter) {
      text.textContent = `Job: ${activeJobFilter}`;
      indicator.classList.remove('hidden');
    } else if (activeClusterFilter) {
      text.textContent = `Cluster: ${activeClusterFilter}`;
      indicator.classList.remove('hidden');
    } else if (activeDateFilter) {
      text.textContent = `Date: ${activeDateFilter}`;
      indicator.classList.remove('hidden');
    } else {
      text.textContent = '';
      indicator.classList.add('hidden');
    }
  }

  function changePageSize(val) {
    pageSize = parseInt(val) || 10;
    currentPage = 1;
    updateURL();
    loadRuns();
  }

  function nextPage() {
    const totalPages = Math.ceil(totalRuns / pageSize) || 1;
    if (currentPage < totalPages) {
      currentPage++;
      updateURL();
      loadRuns();
    }
  }

  function prevPage() {
    if (currentPage > 1) {
      currentPage--;
      updateURL();
      loadRuns();
    }
  }

  function updatePaginationUI() {
    const totalPages = Math.ceil(totalRuns / pageSize) || 1;
    if (currentPage > totalPages) currentPage = totalPages;
    if (currentPage < 1) currentPage = 1;

    const statusEl = document.getElementById('pagination-status');
    if (statusEl) {
      statusEl.textContent = `Page ${currentPage} of ${totalPages} (${totalRuns} total)`;
    }

    const prevBtn = document.getElementById('prev-page-btn');
    if (prevBtn) {
      prevBtn.disabled = (currentPage <= 1);
    }

    const nextBtn = document.getElementById('next-page-btn');
    if (nextBtn) {
      nextBtn.disabled = (currentPage >= totalPages);
    }
  }

  async function loadSchedules() {
    try {
      const data = await apiFetch('/api/schedules');
      const schedules = data.schedules || [];
      const schedEl = document.getElementById('stat-schedules');
      if (schedEl) schedEl.textContent = schedules.length;

      const tbody = document.getElementById('schedules-body');
      if (!tbody) return;
      if (!schedules.length) {
        tbody.innerHTML = '<tr><td colspan="5" class="px-5 py-10 text-center text-zinc-500 italic">No schedules configured</td></tr>';
        return;
      }
      tbody.innerHTML = schedules.map(s => {
        const name = escapeHtml(s.name || '');
        const triggerType = s.triggerType !== undefined ? s.triggerType : s.trigger_type;
        const configPath = escapeHtml(s.configPath || s.config_path || '–');
        const nextRun = s.nextRun || s.next_run;
        const enabled = s.enabled;

        return `
          <tr class="hover:bg-zinc-800/30 transition-colors">
            <td class="px-5 py-3 font-semibold text-zinc-200">${name}</td>
            <td class="px-5 py-3 text-zinc-400 uppercase text-[11px]">${triggerLabel(triggerType)}</td>
            <td class="px-5 py-3 text-zinc-400 max-w-xs md:max-w-md xl:max-w-2xl truncate" title="${configPath}">${configPath}</td>
            <td class="px-5 py-3 text-zinc-300 font-medium">${nextRun ? fmtTime(nextRun) : '–'}</td>
            <td class="px-5 py-3">${togglePill(enabled)}</td>
          </tr>
        `;
      }).join('');
    } catch (e) {
      console.error('loadSchedules error:', e);
    }
  }

  function togglePill(enabled) {
    if (enabled) {
      return `
        <span class="inline-flex items-center gap-1.5 px-2 py-0.5 rounded text-[10px] font-mono uppercase font-semibold bg-emerald-500/10 text-emerald-400 border border-emerald-500/30">
          <span class="w-1.5 h-1.5 rounded-full bg-emerald-400 animate-pulse"></span> Enabled
        </span>
      `;
    }
    return `
      <span class="inline-flex items-center gap-1.5 px-2 py-0.5 rounded text-[10px] font-mono uppercase font-semibold bg-zinc-900 text-zinc-500 border border-zinc-800">
        Disabled
      </span>
    `;
  }

  // ── Schedules page ─────────────────────────────────────────────────────

  async function initSchedules() {
    await loadSchedulesFull();
    setInterval(loadSchedulesFull, 10000);
  }

  async function loadSchedulesFull() {
    try {
      const data = await apiFetch('/api/schedules');
      const schedules = data.schedules || [];
      const tbody = document.getElementById('schedules-body');
      if (!tbody) return;
      if (!schedules.length) {
        tbody.innerHTML = '<tr><td colspan="6" class="px-5 py-10 text-center text-zinc-500 italic">No schedules configured</td></tr>';
        return;
      }
      tbody.innerHTML = schedules.map(s => {
        const name = escapeHtml(s.name || '');
        const triggerType = s.triggerType !== undefined ? s.triggerType : s.trigger_type;
        const configPath = escapeHtml(s.configPath || s.config_path || '–');
        const cronExpr = s.cronExpr || s.cron_expr;
        const runAt = s.runAt || s.run_at;
        const nextRun = s.nextRun || s.next_run;
        const enabled = s.enabled;

        return `
          <tr class="hover:bg-zinc-800/30 transition-colors">
            <td class="px-5 py-3 font-semibold text-zinc-200">${name}</td>
            <td class="px-5 py-3 text-zinc-400 uppercase text-[11px]">${triggerLabel(triggerType)}</td>
            <td class="px-5 py-3 text-zinc-400 max-w-xs md:max-w-md xl:max-w-2xl truncate" title="${configPath}">${configPath}</td>
            <td class="px-5 py-3 text-cyan-400 text-xs">${cronExpr ? escapeHtml(cronExpr) : (runAt ? fmtTime(runAt) : '–')}</td>
            <td class="px-5 py-3 text-zinc-300 font-medium">${nextRun ? fmtTime(nextRun) : '–'}</td>
            <td class="px-5 py-3">${togglePill(enabled)}</td>
          </tr>
        `;
      }).join('');
    } catch (e) {
      console.error('loadSchedulesFull error:', e);
    }
  }

  // ── Run Detail & Full-Screen Log Window ────────────────────────────────

  let term = null;
  let fitAddon = null;
  let currentJobSource = null;
  let currentJobName = null;
  let isFullscreenLog = false;

  function safeFitTerminal() {
    if (!fitAddon) return;
    requestAnimationFrame(() => {
      try {
        fitAddon.fit();
      } catch (_) {
        // Ignore fit calls while container is transitioning
      }
    });
  }

  function setFullscreenLog(enabled) {
    const panel = document.getElementById('terminal-panel');
    if (!panel) return;

    isFullscreenLog = Boolean(enabled);
    const label = document.getElementById('fullscreen-log-label');
    const iconExpand = document.getElementById('fullscreen-icon-expand');
    const iconCompress = document.getElementById('fullscreen-icon-compress');
    const escHint = document.getElementById('fullscreen-esc-hint');

    if (isFullscreenLog) {
      panel.classList.add('terminal-fullscreen');
      document.body.classList.add('overflow-hidden');
      if (label) label.textContent = 'Exit Full Screen';
      if (iconExpand) iconExpand.classList.add('hidden');
      if (iconCompress) iconCompress.classList.remove('hidden');
      if (escHint) escHint.classList.remove('hidden');
    } else {
      panel.classList.remove('terminal-fullscreen');
      document.body.classList.remove('overflow-hidden');
      if (label) label.textContent = 'Full Screen';
      if (iconExpand) iconExpand.classList.remove('hidden');
      if (iconCompress) iconCompress.classList.add('hidden');
      if (escHint) escHint.classList.add('hidden');
    }

    if (fitAddon) {
      try {
        fitAddon.fit();
      } catch (_) {
        // Ignore fit calls while container is transitioning
      }
    }
    safeFitTerminal();
  }

  function toggleFullscreenLog() {
    setFullscreenLog(!isFullscreenLog);
  }

  function highlightActiveJobRow(jobName) {
    const tbody = document.getElementById('jobs-body');
    if (!tbody) return;
    tbody.querySelectorAll('tr').forEach(tr => {
      tr.classList.remove('bg-emerald-500/5');
    });
    if (!jobName) return;
    const safeDOMId = jobName.replace(/[^a-zA-Z0-9_-]/g, '_');
    const activeRow = document.getElementById(`job-row-${safeDOMId}`);
    if (activeRow) {
      activeRow.classList.add('bg-emerald-500/5');
    }
  }

  function initRunDetail(runID) {
    // Initialize xterm.js terminal with Crucible zinc/emerald theme
    term = new Terminal({
      convertEol: true,
      scrollback: 9999999, // unlimited scrollback
      fontFamily: '"JetBrains Mono", "Fira Code", monospace',
      fontSize: 13,
      theme: {
        background: '#09090b', // Zinc 950
        foreground: '#f4f4f5', // Zinc 100
        cursor:     '#34d399', // Emerald 400
        selectionBackground: 'rgba(16, 185, 129, 0.28)',
        black:   '#09090b', red:     '#fb7185',
        green:   '#34d399', yellow:  '#fbbf24',
        blue:    '#22d3ee', magenta: '#c084fc',
        cyan:    '#22d3ee', white:   '#f4f4f5',
        brightBlack: '#52525b',
      },
    });
    fitAddon = new FitAddon.FitAddon();
    term.loadAddon(fitAddon);

    const container = document.getElementById('terminal-container');
    term.open(container);
    safeFitTerminal();

    window.addEventListener('resize', safeFitTerminal);
    if (typeof ResizeObserver !== 'undefined' && container) {
      const ro = new ResizeObserver(safeFitTerminal);
      ro.observe(container);
    }

    // Delegated click handler for Logs buttons (safe for any job name characters)
    const jobsBody = document.getElementById('jobs-body');
    if (jobsBody) {
      jobsBody.addEventListener('click', (e) => {
        const btn = e.target.closest('button[data-action="open-log"]');
        if (!btn) return;
        const rID = btn.getAttribute('data-run-id');
        const jName = btn.getAttribute('data-job-name');
        if (rID && jName) {
          openJobLog(rID, jName);
        }
      });
    }

    // ESC exits full-screen log mode
    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && isFullscreenLog) {
        setFullscreenLog(false);
      }
    });

    term.writeln('\x1b[2m  Select a job above to stream its output\x1b[0m');

    // Load run metadata and set up job state watch
    loadRunDetail(runID);
    watchRunEvents(runID);
  }

  async function loadRunDetail(runID) {
    try {
      const run = await apiFetch(`/api/runs/${encodeURIComponent(runID)}`);
      document.getElementById('run-id-display').textContent = runID;
      const badge = document.getElementById('run-status-badge');
      if (badge) badge.innerHTML = statusBadge(run.status || 'waiting');

      renderJobsTable(run.jobs || [], runID);
      checkJobReports(run.jobs || [], runID);
      if (currentJobName) {
        highlightActiveJobRow(currentJobName);
      }
    } catch (e) {
      document.getElementById('run-id-display').textContent = 'Error loading run';
      console.error(e);
    }
  }

  function checkJobReports(jobsList, runID) {
    // Check if an HTML report exists for each job on the server using UUID sharding (e.g. /reports/ab/cd/uuid_job.html)
    const shard = runID.length >= 4 ? `${runID.substring(0, 2)}/${runID.substring(2, 4)}` : '';
    jobsList.forEach(j => {
      const jobName = j.jobName || j.job_name || 'unnamed';
      const jobSlug = jobName.replaceAll(' ', '_');
      const reportPath = shard
        ? `/reports/${shard}/${encodeURIComponent(runID)}_${encodeURIComponent(jobSlug)}.html`
        : `/reports/${encodeURIComponent(runID)}_${encodeURIComponent(jobSlug)}.html`;

      fetch(reportPath, { method: 'HEAD' })
        .then(res => {
          if (res.ok) {
            const safeDOMId = jobName.replace(/[^a-zA-Z0-9_-]/g, '_');
            const tr = document.getElementById(`job-row-${safeDOMId}`);
            if (tr) {
              const td = tr.querySelector('td:last-child');
              if (td && !td.querySelector('.report-btn')) {
                td.insertAdjacentHTML('beforeend', `
                  <a href="${reportPath}" target="_blank" title="View HTML Report" class="report-btn ml-2 inline-flex items-center justify-center px-2.5 py-1 text-[11px] font-mono font-semibold rounded bg-purple-500/10 hover:bg-purple-500/20 text-purple-400 border border-purple-500/30 transition-colors">
                    Report &rarr;
                  </a>
                `);
              }
            }
          }
        })
        .catch(err => console.log(`Report check failed for ${jobName}:`, err));
    });
  }

  function renderJobRowCells(runID, groupName, jobName, state, durationMs, reportBtnHtml = '') {
    return `
      <td class="px-5 py-3 text-zinc-400 uppercase text-[11px] tracking-wider">${escapeHtml(groupName)}</td>
      <td class="px-5 py-3 text-zinc-200 font-semibold">${escapeHtml(jobName)}</td>
      <td class="px-5 py-3">${statusBadge(state)}</td>
      <td class="px-5 py-3 text-zinc-300 text-xs">${fmtMs(durationMs)}</td>
      <td class="px-5 py-3 text-right whitespace-nowrap">
        <button
          type="button"
          data-action="open-log"
          data-run-id="${escapeHtml(runID)}"
          data-job-name="${escapeHtml(jobName)}"
          class="inline-flex items-center justify-center px-2.5 py-1 text-[11px] font-mono font-semibold rounded bg-emerald-500/10 hover:bg-emerald-500/20 text-emerald-400 border border-emerald-500/30 transition-colors cursor-pointer"
        >
          &gt;_ Logs
        </button>
        ${reportBtnHtml}
      </td>
    `;
  }

  function renderJobsTable(jobs, runID) {
    const tbody = document.getElementById('jobs-body');
    if (!tbody) return;
    if (!jobs.length) {
      tbody.innerHTML = '<tr><td colspan="5" class="px-5 py-10 text-center text-zinc-500 italic">No jobs yet</td></tr>';
      return;
    }
    tbody.innerHTML = jobs.map(j => {
      const groupName = j.groupName || j.group_name || 'standalone';
      const jobName = j.jobName || j.job_name || 'unnamed';
      const state = j.state || 'waiting';
      const durationMs = j.durationMs !== undefined ? j.durationMs : j.duration_ms;

      const safeDOMId = jobName.replace(/[^a-zA-Z0-9_-]/g, '_');

      return `
        <tr id="job-row-${safeDOMId}" class="hover:bg-zinc-800/30 transition-colors">
          ${renderJobRowCells(runID, groupName, jobName, state, durationMs)}
        </tr>
      `;
    }).join('');
  }

  function openJobLog(runID, jobName) {
    // Close any existing SSE stream
    if (currentJobSource) {
      currentJobSource.close();
      currentJobSource = null;
    }

    currentJobName = jobName;
    highlightActiveJobRow(jobName);
    setFullscreenLog(true);

    term.clear();
    term.writeln(`\x1b[1;32m=== ${jobName} ===\x1b[0m`);
    term.writeln('');

    const label = document.getElementById('log-job-label');
    if (label) label.textContent = jobName;
    const liveBadge = document.getElementById('live-badge');

    const url = `/api/logs/${encodeURIComponent(runID)}/${encodeURIComponent(jobName)}`;
    const source = new EventSource(url);
    currentJobSource = source;

    if (liveBadge) liveBadge.classList.remove('hidden');

    source.addEventListener('log', (e) => {
      const chunk = JSON.parse(e.data);
      if (chunk.stream === 'stderr') {
        // Render stderr in red
        term.writeln(`\x1b[31m${chunk.data}\x1b[0m`);
      } else {
        term.writeln(chunk.data);
      }
    });

    source.addEventListener('close', () => {
      if (liveBadge) liveBadge.classList.add('hidden');
      term.writeln('\x1b[2m\n[stream closed]\x1b[0m');
      source.close();
      currentJobSource = null;
    });

    source.addEventListener('error', () => {
      if (liveBadge) liveBadge.classList.add('hidden');
      term.writeln('\x1b[31m[connection error]\x1b[0m');
      source.close();
      currentJobSource = null;
    });

    safeFitTerminal();
  }

  function watchRunEvents(runID) {
    const source = new EventSource(`/api/events/${encodeURIComponent(runID)}`);

    source.addEventListener('job', (e) => {
      const evt = JSON.parse(e.data);
      const groupName = evt.groupName || evt.group_name || 'standalone';
      const jobName = evt.jobName || evt.job_name || 'unnamed';
      const state = evt.state || 'waiting';
      const durationMs = evt.durationMs !== undefined ? evt.durationMs : evt.duration_ms;

      // Update or insert the row for this job
      const safeDOMId = jobName.replace(/[^a-zA-Z0-9_-]/g, '_');
      const rowID = `job-row-${safeDOMId}`;
      let row = document.getElementById(rowID);
      if (!row) {
        const tbody = document.getElementById('jobs-body');
        if (!tbody) return;
        // Clear "loading" placeholder on first event
        if (tbody.querySelector('.loading') || tbody.innerHTML.includes('italic')) tbody.innerHTML = '';
        row = document.createElement('tr');
        row.id = rowID;
        row.className = 'hover:bg-zinc-800/30 transition-colors';
        tbody.appendChild(row);
      }
      const existingBtn = row.querySelector('.report-btn');
      const reportBtnHtml = existingBtn ? existingBtn.outerHTML : '';

      row.innerHTML = renderJobRowCells(runID, groupName, jobName, state, durationMs, reportBtnHtml);
      if (currentJobName === jobName) {
        row.classList.add('bg-emerald-500/5');
      }

      // Update overall run status badge
      if (state === 'failed') {
        const badge = document.getElementById('run-status-badge');
        if (badge) badge.innerHTML = statusBadge('failed');
      }
    });

    source.addEventListener('close', () => {
      source.close();
      // Refresh final status & HTML report links from server
      apiFetch(`/api/runs/${encodeURIComponent(runID)}`)
        .then(run => {
          const badge = document.getElementById('run-status-badge');
          if (badge) badge.innerHTML = statusBadge(run.status || 'success');
          checkJobReports(run.jobs || [], runID);
        })
        .catch(() => {
          const badge = document.getElementById('run-status-badge');
          if (badge) badge.innerHTML = statusBadge('success');
        });
    });
  }

  // ── Public API ──────────────────────────────────────────────────────────
  return {
    initDashboard,
    initRunDetail,
    initSchedules,
    openJobLog,
    toggleFullscreenLog,
    applyJobFilter,
    applyClusterFilter,
    applyDateFilter,
    clearFilters,
    changePageSize,
    nextPage,
    prevPage,
  };
})();
