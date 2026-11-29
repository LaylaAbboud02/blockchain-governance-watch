// Renders the governance action from the site's data endpoint.
fetch("/api/actions/1")
  .then((r) => r.json())
  .then((a) => {
    const article = document.createElement("article");
    article.id = "content";
    const h1 = document.createElement("h1");
    h1.textContent = a.title;
    const p = document.createElement("p");
    p.textContent = a.summary;
    article.append(h1, p);
    document.getElementById("root").replaceChildren(article);
  });
