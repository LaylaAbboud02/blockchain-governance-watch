// Synthetic Forkcast renderer (tests only). It renders the calls listing or
// one call page into #island with the structure of the real pages rendered
// on 2026-12-01, from window.__CALLS (/_astro/calls.js) and the call's
// artifact files on the same origin.
(function () {
  "use strict";
  var island = document.getElementById("island");
  var calls = window.__CALLS || [];

  function el(tag, attrs, children) {
    var e = document.createElement(tag);
    Object.keys(attrs || {}).forEach(function (k) { e.setAttribute(k, attrs[k]); });
    (children || []).forEach(function (c) {
      e.appendChild(typeof c === "string" ? document.createTextNode(c) : c);
    });
    return e;
  }
  function getText(url) {
    return fetch(url).then(function (r) { return r.ok ? r.text() : null; });
  }
  function getJSON(url) {
    return fetch(url).then(function (r) { return r.ok ? r.json() : null; });
  }
  function hms(t) { return t.slice(0, 8); }

  // An analytics-like request to another origin: blocked by the crawler.
  fetch("https://example.invalid/collect").catch(function () {});

  function card(c) {
    return el("div", {}, [el("a", { href: "/calls/" + c.series + "/" + c.number + "/" }, [
      el("span", {}, [c.series.toUpperCase()]), el("div", {}, [el("span", {}, [c.title])]), el("div", {}, [c.date])
    ])]);
  }
  function section(id, label, list, extra) {
    var s = el("section", { "aria-labelledby": id }, [el("div", {}, [el("h2", { id: id }, [label])])]);
    var body = el("div", {}, list.map(card));
    (extra || []).forEach(function (x) { body.appendChild(x); });
    s.appendChild(body);
    return s;
  }

  function renderListing() {
    var by = function (name) { return calls.filter(function (c) { return c.section === name; }); };
    var external = el("div", {}, [el("a", { href: "https://example.org/pm/issues/1", target: "_blank" }, ["P2P Networking #012"])]);
    island.appendChild(el("div", {}, [
      el("h1", {}, ["Protocol Calendar"]),
      section("today-calls-heading", "Today", by("today")),
      section("future-calls-heading", "Upcoming", by("upcoming"), [external]),
      section("previous-calls-heading", "Previous", by("previous")),
    ]));
  }

  function renderCall(c) {
    var base = "/artifacts/" + c.path + "/";
    var root = el("div", {}, []);
    island.appendChild(root);
    getJSON(base + "config.json").then(function (cfg) {
      var header = el("div", {}, [
        el("h2", {}, [cfg.title]), el("span", {}, ["|"]),
        el("div", {}, [el("span", {}, ["📅"]), el("span", {}, [cfg.date])]), el("span", {}, ["|"]),
        el("div", { title: "Agenda" }, [el("span", {}, ["📌"]), el("span", {}, ["Agenda:"]),
          el("a", { href: cfg.agenda, target: "_blank" }, ["#" + cfg.agenda.split("/").pop()])])
      ]);
      root.insertBefore(el("div", {}, [header]), root.firstChild);
    });
    var transcript = getText(base + "transcript_corrected.vtt").then(function (vtt) {
      var rows = el("div", { id: "call-transcript-content" }, []);
      (vtt || "").split("\n\n").slice(1).forEach(function (cue) {
        var lines = cue.split("\n");
        if (lines.length < 2) { return; }
        var start = lines[0].split(" --> ")[0];
        var i = lines[1].indexOf(": ");
        rows.appendChild(el("div", { "data-timestamp": start }, [
          el("span", {}, [hms(start)]),
          el("div", {}, [el("span", {}, [lines[1].slice(0, i + 1)]), el("span", {}, [lines[1].slice(i + 2)])])
        ]));
      });
      root.appendChild(el("div", {}, [el("div", {}, [el("div", {}, [el("h2", {}, ["Transcript"])]), rows])]));
    });
    getText(base + "chat.txt").then(function (txt) {
      var rows = el("div", { id: "call-chat-content" }, []);
      (txt || "").trim().split("\n").forEach(function (line) {
        var p = line.split("\t");
        rows.appendChild(el("div", { "data-chat-timestamp": p[0] }, [el("div", {}, [
          el("button", {}, [el("span", {}, [p[0]])]),
          el("div", {}, [el("span", {}, [p[1] + ":"]), el("span", {}, [p[2]])])
        ])]));
      });
      root.appendChild(el("div", {}, [el("div", {}, [el("div", {}, [el("h2", {}, ["Chat Logs"])]), rows])]));
    });
    if (!c.summary) { return; }
    // The summary arrives after the transcript (SyntheticArchive.SummaryDelay):
    // a collapsed card whose button reveals #call-summary-content.
    transcript.then(function () { return getJSON(base + "tldr.json"); }).then(function (tldr) {
      var items = 0;
      tldr.highlights.forEach(function (h) { items += h.items.length; });
      var button = el("button", { "aria-expanded": "false", "aria-controls": "call-summary-content" }, [
        el("div", {}, [el("h2", {}, ["Summary"]), el("span", {}, [items + " highlights • " + tldr.action_items.length + " action items"])])
      ]);
      var cardEl = el("div", {}, [button]);
      button.addEventListener("click", function () {
        var open = button.getAttribute("aria-expanded") === "true";
        button.setAttribute("aria-expanded", open ? "false" : "true");
        if (open) { cardEl.removeChild(document.getElementById("call-summary-content")); return; }
        var content = el("div", { id: "call-summary-content" }, []);
        tldr.highlights.forEach(function (h) {
          content.appendChild(el("h3", {}, [h.topic]));
          content.appendChild(el("ul", {}, h.items.map(function (t) { return el("li", {}, [t]); })));
        });
        content.appendChild(el("h3", {}, ["Action items"]));
        content.appendChild(el("ul", {}, tldr.action_items.map(function (t) { return el("li", {}, [t]); })));
        cardEl.appendChild(content);
      });
      root.appendChild(el("div", {}, [cardEl]));
      return getJSON(base + "key_decisions.json");
    }).then(function (kd) {
      if (!kd) { return; }
      root.appendChild(el("div", {}, [el("div", {}, [
        el("div", {}, [el("h2", {}, ["Key Decisions"])]),
        el("ul", {}, kd.decisions.map(function (d) { return el("li", {}, [d.text]); }))
      ])]));
    });
  }

  var path = location.pathname;
  if (path === "/calls/") {
    renderListing();
    return;
  }
  var call = calls.filter(function (c) { return "/calls/" + c.series + "/" + c.number + "/" === path; })[0];
  if (call && call.path) {
    renderCall(call);
  }
})();
