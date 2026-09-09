/* global GoRunner namespace */
const GoRunner = (() => {
  // ── Helpers ─────────────────────────────────────────────────────────────

  function statusBadge(state) {
    const map = {
      success:        ['bg-emerald-500/10 text-emerald-400 border border-emerald-500/20', '✓ success'],
      failed:         ['bg-rose-500/10 text-rose-400 border border-rose-500/20', '✗ failed'],
      failed_ignored: ['bg-amber-500/10 text-amber-400 border border-amber-500/20', '⚠ failed_ignored'],
      running:        ['bg-indigo-500/10 text-indigo-400 border border-indigo-500/20 animate-pulse', '⟳ running'],
      waiting:        ['bg-slate-500/10 text-slate-400 border border-slate-500/20', '… waiting'],
      skipped:        ['bg-amber-500/10 text-amber-400 border border-amber-500/20', '↷ skipped'],
      disabled:       ['bg-slate-800 text-slate-500 border border-slate-700/50', '— disabled'],
      cancelled:      ['bg-rose-950/40 text-rose-300 border border-rose-900/30', '⊘ cancelled'],
    };
    const [cls, label] = map[state] || ['bg-slate-500/10 text-slate-400 border border-slate-500/20', state];
    return `<span class="inline-flex items-center gap-1.5 px-3 py-1 rounded-full text-xs font-semibold capitalize tracking-wide transition-all ${cls}">${label}</span>`;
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
    if (ms < 60000) return `${(ms/1000).toFixed(1)}s`;
    return `${(ms/60000).toFixed(1)}m`;
  }

  function fmtMs(ms) {
    if (!ms) return '–';
    if (ms < 1000) return `${ms}ms`;
    return `${(ms/1000).toFixed(2)}s`;
  }

  function triggerLabel(type) {
    return { 0: 'ad-hoc', 1: 'one-time', 2: 'recurring' }[type] || type;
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
        tbody.innerHTML = '<tr><td colspan="6" class="p-8 text-center text-slate-500 italic">No runs yet</td></tr>';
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
        const displayId = runId || '–';

        return `
          <tr class="border-b border-slate-900 hover:bg-slate-900/30 transition-colors">
            <td class="px-6 py-4 font-mono text-indigo-400">${displayId}</td>
            <td class="px-6 py-4 font-mono text-slate-300 max-w-xs truncate" title="${configPath}">${configPath}</td>
            <td class="px-6 py-4">${statusBadge(status)}</td>
            <td class="px-6 py-4 text-slate-400">${fmtTime(startedAt)}</td>
            <td class="px-6 py-4 text-slate-300 font-medium">${fmtDuration(startedAt, finishedAt)}</td>
            <td class="px-6 py-4 text-right">
              <a href="/runs/${runId}" class="inline-flex items-center gap-1 text-xs font-semibold text-indigo-400 hover:text-indigo-300 transition-colors group">
                View <span class="group-hover:translate-x-0.5 transition-transform">→</span>
              </a>
            </td>
          </tr>
        `;
      }).join('');

      // Update stats
      const running = runs.filter(r => (r.status || r.status) === 'running').length;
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
          runningEl.classList.add('text-indigo-400');
          runningEl.classList.remove('text-slate-100');
        } else {
          runningEl.classList.remove('text-indigo-400');
          runningEl.classList.add('text-slate-100');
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
        tbody.innerHTML = '<tr><td colspan="5" class="p-8 text-center text-slate-500 italic">No schedules configured</td></tr>';
        return;
      }
      tbody.innerHTML = schedules.map(s => {
        const name = s.name || '';
        const triggerType = s.triggerType !== undefined ? s.triggerType : s.trigger_type;
        const configPath = s.configPath || s.config_path || '–';
        const nextRun = s.nextRun || s.next_run;
        const enabled = s.enabled;

        return `
          <tr class="border-b border-slate-900 hover:bg-slate-900/30 transition-colors">
            <td class="px-6 py-4 font-semibold text-slate-200">${name}</td>
            <td class="px-6 py-4 text-slate-400 capitalize">${triggerLabel(triggerType)}</td>
            <td class="px-6 py-4 font-mono text-slate-400 max-w-xs truncate" title="${configPath}">${configPath}</td>
            <td class="px-6 py-4 text-slate-300 font-medium">${nextRun ? fmtTime(nextRun) : '–'}</td>
            <td class="px-6 py-4">${togglePill(enabled)}</td>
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
        <span class="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs font-semibold bg-emerald-500/10 text-emerald-400 border border-emerald-500/20">
          <span class="w-1.5 h-1.5 rounded-full bg-emerald-400 animate-pulse"></span> Enabled
        </span>
      `;
    }
    return `
      <span class="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs font-semibold bg-slate-800 text-slate-500 border border-slate-700/50">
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
        tbody.innerHTML = '<tr><td colspan="6" class="p-8 text-center text-slate-500 italic">No schedules configured</td></tr>';
        return;
      }
      tbody.innerHTML = schedules.map(s => {
        const name = s.name || '';
        const triggerType = s.triggerType !== undefined ? s.triggerType : s.trigger_type;
        const configPath = s.configPath || s.config_path || '–';
        const cronExpr = s.cronExpr || s.cron_expr;
        const runAt = s.runAt || s.run_at;
        const nextRun = s.nextRun || s.next_run;
        const enabled = s.enabled;

        return `
          <tr class="border-b border-slate-900 hover:bg-slate-900/30 transition-colors">
            <td class="px-6 py-4 font-semibold text-slate-200">${name}</td>
            <td class="px-6 py-4 text-slate-400 capitalize">${triggerLabel(triggerType)}</td>
            <td class="px-6 py-4 font-mono text-slate-400 max-w-xs truncate" title="${configPath}">${configPath}</td>
            <td class="px-6 py-4 font-mono text-indigo-400 text-xs">${cronExpr || (runAt ? fmtTime(runAt) : '–')}</td>
            <td class="px-6 py-4 text-slate-300 font-medium">${nextRun ? fmtTime(nextRun) : '–'}</td>
            <td class="px-6 py-4">${togglePill(enabled)}</td>
          </tr>
        `;
      }).join('');
    } catch (e) {
      console.error('loadSchedulesFull error:', e);
    }
  }

  // ── Run Detail ──────────────────────────────────────────────────────────

  let term = null;
  let fitAddon = null;
  let currentJobSource = null;

  function initRunDetail(runID) {
    // Initialize xterm.js terminal
    term = new Terminal({
      convertEol: true,
      scrollback: 9999999, // unlimited scrollback
      fontFamily: '"JetBrains Mono", "Fira Code", monospace',
      fontSize: 13,
      theme: {
        background: '#020617', // Slate 950
        foreground: '#f8fafc', // Slate 50
        cursor:     '#6366f1', // Indigo 500
        selectionBackground: 'rgba(99, 102, 241, 0.3)',
        black:   '#020617', red:     '#f43f5e',
        green:   '#10b981', yellow:  '#f59e0b',
        blue:    '#6366f1', magenta: '#d946ef',
        cyan:    '#06b6d4', white:   '#f8fafc',
        brightBlack: '#475569',
      },
    });
    fitAddon = new FitAddon.FitAddon();
    term.loadAddon(fitAddon);
    term.open(document.getElementById('terminal-container'));
    fitAddon.fit();
    window.addEventListener('resize', () => fitAddon.fit());

    term.writeln('\x1b[2m  Select a job to view its output\x1b[0m');

    // Load run metadata and set up job state watch
    loadRunDetail(runID);
    watchRunEvents(runID);
  }

  async function loadRunDetail(runID) {
    try {
      const run = await apiFetch(`/api/runs/${runID}`);
      document.getElementById('run-id-display').textContent = runID;
      const badge = document.getElementById('run-status-badge');
      if (badge) badge.innerHTML = statusBadge(run.status || 'waiting');

      renderJobsTable(run.jobs || [], runID);

      // Check if an HTML report exists for each job on the server using UUID sharding (e.g. /reports/ab/cd/uuid_job.html)
      const shard = runID.length >= 4 ? `${runID.substring(0, 2)}/${runID.substring(2, 4)}` : '';
      const jobsList = run.jobs || [];
      jobsList.forEach(j => {
        const jobName = j.jobName || j.job_name || 'unnamed';
        const jobSlug = jobName.replaceAll(' ', '_');
        const reportPath = shard ? `/reports/${shard}/${runID}_${jobSlug}.html` : `/reports/${runID}_${jobSlug}.html`;
        
        fetch(reportPath, { method: 'HEAD' })
          .then(res => {
            if (res.ok) {
              const safeDOMId = jobName.replace(/[^a-zA-Z0-9_-]/g, '_');
              const tr = document.getElementById(`job-row-${safeDOMId}`);
              if (tr) {
                const td = tr.querySelector('td:last-child');
                if (td && !td.querySelector('.report-btn')) {
                  td.insertAdjacentHTML('beforeend', `
                    <a href="${reportPath}" target="_blank" title="View HTML Report" class="report-btn ml-2 inline-flex items-center justify-center px-3 py-1.5 text-xs font-semibold rounded-lg bg-gradient-to-r from-violet-600 to-indigo-600 hover:from-violet-500 hover:to-indigo-500 text-white shadow-lg shadow-indigo-600/20 transition-all active:scale-[0.98]">
                      📊 Report
                    </a>
                  `);
                }
              }
            }
          })
          .catch(err => console.log(`Report check failed for ${jobName}:`, err));
      });
    } catch (e) {
      document.getElementById('run-id-display').textContent = 'Error loading run';
      console.error(e);
    }
  }

  function renderJobsTable(jobs, runID) {
    const tbody = document.getElementById('jobs-body');
    if (!tbody) return;
    if (!jobs.length) {
      tbody.innerHTML = '<tr><td colspan="5" class="p-8 text-center text-slate-500 italic">No jobs yet</td></tr>';
      return;
    }
    tbody.innerHTML = jobs.map(j => {
      const groupName = j.groupName || j.group_name || 'standalone';
      const jobName = j.jobName || j.job_name || 'unnamed';
      const state = j.state || 'waiting';
      const durationMs = j.durationMs !== undefined ? j.durationMs : j.duration_ms;

      const safeDOMId = jobName.replace(/[^a-zA-Z0-9_-]/g, '_');

      return `
        <tr id="job-row-${safeDOMId}" class="border-b border-slate-900 hover:bg-slate-900/30 transition-colors">
          <td class="px-6 py-4 text-slate-400 font-medium text-xs uppercase tracking-wider">${groupName}</td>
          <td class="px-6 py-4 text-slate-200 font-semibold">${jobName}</td>
          <td class="px-6 py-4">${statusBadge(state)}</td>
          <td class="px-6 py-4 text-slate-300 font-mono text-xs">${fmtMs(durationMs)}</td>
          <td class="px-6 py-4 text-right">
            <button class="inline-flex items-center justify-center px-3 py-1.5 text-xs font-semibold rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white shadow-lg shadow-indigo-600/15 transition-all active:scale-[0.98]" onclick="GoRunner.openJobLog('${runID}','${jobName}')">
              Logs
            </button>
          </td>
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

    term.clear();
    term.writeln(`\x1b[1;34m=== ${jobName} ===\x1b[0m`);
    term.writeln('');

    const label = document.getElementById('log-job-label');
    if (label) label.textContent = jobName;
    const liveBadge = document.getElementById('live-badge');

    const url = `/api/logs/${runID}/${encodeURIComponent(jobName)}`;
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

    fitAddon.fit();
  }

  function watchRunEvents(runID) {
    const source = new EventSource(`/api/events/${runID}`);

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
        row.className = 'border-b border-slate-900 hover:bg-slate-900/30 transition-colors';
        tbody.appendChild(row);
      }
      const existingBtn = row.querySelector('.report-btn');
      const reportBtnHtml = existingBtn ? existingBtn.outerHTML : '';

      row.innerHTML = `
        <td class="px-6 py-4 text-slate-400 font-medium text-xs uppercase tracking-wider">${groupName}</td>
        <td class="px-6 py-4 text-slate-200 font-semibold">${jobName}</td>
        <td class="px-6 py-4">${statusBadge(state)}</td>
        <td class="px-6 py-4 text-slate-300 font-mono text-xs">${fmtMs(durationMs)}</td>
        <td class="px-6 py-4 text-right">
          <button class="inline-flex items-center justify-center px-3 py-1.5 text-xs font-semibold rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white shadow-lg shadow-indigo-600/15 transition-all active:scale-[0.98]" onclick="GoRunner.openJobLog('${runID}','${jobName}')">
            Logs
          </button>
          ${reportBtnHtml}
        </td>
      `;
      // Update overall run status badge
      if (state === 'failed') {
        const badge = document.getElementById('run-status-badge');
        if (badge) badge.innerHTML = statusBadge('failed');
      }
    });

    source.addEventListener('close', () => {
      const badge = document.getElementById('run-status-badge');
      if (badge) badge.innerHTML = statusBadge('success');
      source.close();
    });
  }

  // ── Public API ──────────────────────────────────────────────────────────
  return {
    initDashboard,
    initRunDetail,
    initSchedules,
    openJobLog,
    applyJobFilter,
    applyClusterFilter,
    applyDateFilter,
    clearFilters,
    changePageSize,
    nextPage,
    prevPage,
  };
})();
