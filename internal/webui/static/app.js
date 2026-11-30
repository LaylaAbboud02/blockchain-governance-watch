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
