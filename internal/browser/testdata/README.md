# Browser fetcher fixtures

Synthetic files written for this project (not copied from any website). They
imitate a JavaScript-rendered page: `action.html` contains only an empty
`#root` element; `app.js` fetches `action.json` from the same origin and
renders it as `<article id="content">`. The text in `action.json` therefore
appears only in the rendered DOM, never in the initial HTML.
