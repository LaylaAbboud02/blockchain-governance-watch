# Bitcointalk adapter fixtures

No file here was fetched by the crawler or by any tool of this project: no
request has been sent to bitcointalk.org (see `docs/compliance.md`).

## Sanitized snapshots of the real forum (`snapshot-*.html`)

Saved manually by the user in a browser on **2026-11-29**, as a guest (not
logged in), and provided to the project:

| File | Page |
|---|---|
| `snapshot-board-6.0.html` | `https://bitcointalk.org/index.php?board=6.0` (board 6, listing page 1) |
| `snapshot-board-6.40.html` | `https://bitcointalk.org/index.php?board=6.40` (listing page 2) |
| `snapshot-topic-5595857.html` | `https://bitcointalk.org/index.php?topic=5595857.0` (first page of a board 6 topic, 8 posts, one page) |

The browser saved them as **view-source pages**; the original HTML was
reconstructed from the source lines with an HTML parser, then **sanitized**
before being committed. The markup (tags, classes, IDs, page structure, page
index, dates, counts, board names, topic and message IDs) is kept as served;
the content is not:

- member names become `member1`, `member2`, … (per file), profile IDs `u=1`;
- post text, quotes and code boxes become "Sanitized post text." / "sanitized
  code" (the structure of quotes, code boxes, links and line breaks is kept);
  the first post's first text keeps a `’` and an `é` to exercise decoding;
- signatures, personal texts and avatars become placeholders;
- topic subjects become "Sanitized topic <id>";
- every link or image to another host becomes `https://example.test/link-N`;
- HTML comments are removed.

They are stored **as the forum sends them: windows-1252 bytes** (the pages
declare ISO-8859-1, which browsers and `x/net/html/charset` read as
windows-1252), so the tests exercise the adapter's charset decoding.

Observed on these pages: the page index links the previous page, page 1, up to
50 following pages and the last page (355 pages of 40 topics on 2026-11-29);
child boards appear only on listing page 1; post dates on the topic page are
absolute, but the listing pages show recent times as "Today at …".

## Synthetic fixtures

Written for the project before the snapshots existed, imitating the same
structure; they cover cases the snapshots do not:

| File | Purpose |
|---|---|
| `board-6.html` | Sticky and moved topics, a `PHPSESSID` link, leading zeros, child boards, sorting links, profiles, login/search, an advertisement |
| `topic.html` | A three-page topic (only page 1 is read), a guest post, nested quotes, a code box, smileys, signatures, an edit note, buttons |
| `topic-other-board.html` | A topic whose navigation tree names another board (board 1) |

The paginated forum used to verify 500+ topics is generated in code
(`SyntheticForum` in `synthetic.go`) with the real page index.
