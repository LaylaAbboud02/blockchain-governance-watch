// Live updates (UI-2): every element with data-live-src is refreshed by
// fetching an HTML fragment from the web service (same origin, session
// cookie) at data-live-interval milliseconds. The fragment is rendered by
// the server's escaped templates; scraped text is never trusted HTML, and
// the Content-Security-Policy runs no inline script.
(function () {
  'use strict';

  var statusEl = document.querySelector('[data-live-status]');

  function setStatus(text, kind) {
    if (!statusEl) { return; }
    statusEl.textContent = text;
    statusEl.className = 'live-status' + (kind ? ' live-' + kind : '');
  }

  function start(el) {
    var src = el.getAttribute('data-live-src');
    var interval = parseInt(el.getAttribute('data-live-interval'), 10) || 4000;
    var stopped = false;

    function schedule() {
      if (!stopped) { window.setTimeout(tick, interval); }
    }

    function stale(text) {
      el.classList.add('stale');
      setStatus(text, 'warn');
    }

    function tick() {
      // Skip a round while the tab is hidden or the user is on a control
      // inside the live area (replacing it would steal keyboard focus).
      if (document.hidden || el.contains(document.activeElement)) {
        schedule();
        return;
      }
      fetch(src, { credentials: 'same-origin', cache: 'no-store', headers: { 'Accept': 'text/html' } })
        .then(function (res) {
          if (res.status === 401) {
            stopped = true;
            el.classList.add('stale');
            setStatus('Session expired: live updates stopped.', 'error');
            var banner = document.getElementById('session-expired');
            if (banner) { banner.hidden = false; }
            return null;
          }
          if (!res.ok) {
            stale('Live updates paused: the server answered HTTP ' + res.status + '. Retrying…');
            return null;
          }
          return res.text();
        })
        .then(function (html) {
          if (html === null || html === undefined) { return; }
          el.innerHTML = html;
          el.classList.remove('stale');
          setStatus('Live · updated ' + new Date().toLocaleTimeString(), 'ok');
        })
        .catch(function () {
          stale('Live updates paused: the web service is not reachable. Retrying…');
        })
        .then(schedule);
    }

    schedule();
  }

  var live = document.querySelectorAll('[data-live-src]');
  for (var i = 0; i < live.length; i++) { start(live[i]); }
})();

// Ask progress (Phase 2): the question page follows its job over
// server-sent events from the web service (same origin, session cookie) and
// reloads once the job has ended, so the final answer is rendered by the
// server's escaped templates. EventSource reconnects by itself with
// Last-Event-ID; nothing is recomputed on reconnection.
(function () {
  'use strict';
  var list = document.querySelector('[data-ask-events]');
  if (!list || !window.EventSource) { return; }
  var labels = {
    queued: 'Queued', started: 'Started', retrieving: 'Searching the sources…', retrieved: 'Sources selected',
    generating: 'Writing a cited answer…', validating: 'Checking the citations…', retrying: 'Retrying after a temporary error…',
    succeeded: 'Done', failed: 'Failed', canceled: 'Canceled'
  };
  var es = new EventSource(list.getAttribute('data-ask-events'));
  function add(text) {
    var li = document.createElement('li');
    li.textContent = text;
    list.appendChild(li);
  }
  Object.keys(labels).forEach(function (kind) {
    es.addEventListener(kind, function (e) {
      var text = labels[kind];
      try {
        var d = JSON.parse(e.data || '{}');
        if (kind === 'retrieved' && d.context_chunks !== undefined) { text += ' (' + d.context_chunks + ' passages)'; }
        if (kind === 'generating' && d.attempt > 1) { text += ' attempt ' + d.attempt; }
      } catch (err) { /* progress text only */ }
      add(text);
      if (kind === 'succeeded' || kind === 'failed' || kind === 'canceled') {
        es.close();
        window.location.reload();
      }
    });
  });
  es.onerror = function () {
    var note = document.querySelector('[data-ask-note]');
    if (note && es.readyState === EventSource.CLOSED) { note.textContent = 'Live progress stopped. Reload the page to see the answer.'; }
  };
})();
