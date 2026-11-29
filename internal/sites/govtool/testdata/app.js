// A synthetic stand-in for GovTool's 2025 budget proposals archive (see
// ../synthetic.go). It renders the same data-testid attributes as GovTool
// v3.0.0's pages, from JSON files on the same origin; nothing of it is in
// the HTML the server sends.
(function () {
  const root = document.getElementById("root");
  const el = (tag, attrs, ...children) => {
    const e = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) e.setAttribute(k, v);
    e.append(...children);
    return e;
  };

  // Like GovTool's calls to its backend on another host: the crawler's
  // browser blocks them without a request, and the page renders anyway.
  fetch("https://backend.example/misc/network/metrics").catch(() => {});

  // Minimal Markdown: paragraphs, "- " and "1. " lists, [text](href) links.
  function inline(text) {
    const out = [];
    const re = /\[([^\]]+)\]\(([^)]+)\)/g;
    let last = 0, m;
    while ((m = re.exec(text))) {
      out.push(text.slice(last, m.index), el("a", { href: m[2] }, m[1]));
      last = re.lastIndex;
    }
    out.push(text.slice(last));
    return out;
  }
  function markdown(testId, text) {
    const box = el("div", { "data-testid": testId, class: "markdown" });
    for (const para of text.split("\n\n")) {
      const lines = para.split("\n");
      if (lines.every((l) => /^(- |\d+\. )/.test(l))) {
        const list = el(/^\d+\. /.test(lines[0]) ? "ol" : "ul");
        for (const l of lines) list.append(el("li", {}, ...inline(l.replace(/^(- |\d+\. )/, ""))));
        box.append(list);
      } else {
        box.append(el("p", {}, ...inline(para)));
      }
    }
    return box;
  }
  // GovTool's DetailRow: a label, then the answer's Markdown.
  const row = (testId, label, text) => el("div", { class: "detail-row" }, el("p", {}, label), markdown(testId, text));
  const slug = (s) => s.toLowerCase().replace(/[^a-z0-9]+/g, "-");

  function list() {
    fetch("/budget-proposals-2025/list.json").then((r) => r.json()).then((data) => {
      const main = el("main");
      for (const cat of data.categories) {
        const items = data.items.filter((i) => i.category === cat);
        const card = (i, cloned) => el("div",
          { class: cloned ? "slick-slide slick-cloned" : "slick-slide", "data-testid": `budget-discussion-${slug(i.proposal_name)}-card` },
          el("h3", { "data-testid": "budget-discussion-title" }, i.proposal_name),
          el("a", { href: `/budget_discussion/${i.id}`, "data-testid": `budget-discussion-${slug(i.proposal_name)}-view-details-link-wrapper` },
            el("button", {}, "View Details")));
        const track = el("div", { class: "slick-track" });
        items.forEach((i) => track.append(card(i, false)));
        items.slice(0, 2).forEach((i) => track.append(card(i, true))); // the carousel's clones
        main.append(el("section", {}, el("h2", {}, cat),
          el("button", { "data-testid": `${slug(cat)}-show-all-button` }, "Show all"), track));
      }
      root.replaceChildren(main);
    });
  }

  function proposal(id) {
    fetch(`/budget-proposals-2025/${id}.json`).then((r) => r.json()).then((p) => {
      let full = false;
      function render() {
        const header = el("header", {},
          el("h2", { "data-testid": "title-content" }, p.name),
          el("h5", {}, "@" + p.username),
          el("span", { "data-testid": "budget-discussion-type" }, p.category));
        const ownership = el("section", { id: "problem-ownership" },
          row("company-name-content", "Company Name", p.ownership.company_name),
          row("social-handles", "What social handles would you like to be used?", p.ownership.social_handles));
        const answers = el("section");
        p.answers.forEach((a, i) => { if (i === 0 || full) answers.append(row(a[0], a[1], a[2])); });
        const button = el("button", { "data-testid": full ? "show-less-button" : "read-more-button" }, full ? "Show less" : "Read more");
        button.addEventListener("click", () => { full = !full; render(); });
        const comments = el("section", { id: "comments" }, ...p.comments.map((c) =>
          el("div", { "data-testid": `comment-${c.id}-card` }, el("h5", {}, "@" + c.user), markdown(`comment-${c.id}-content`, c.text))));
        root.replaceChildren(el("main", {}, header, ownership, answers, button, comments));
      }
      render();
    });
  }

  const path = location.pathname.replace(/\/$/, "");
  const m = path.match(/^\/budget_discussion\/(\d+)$/);
  if (path === "/budget_discussion") list();
  else if (m) proposal(m[1]);
  else root.replaceChildren(el("p", {}, "Not found"));
})();
