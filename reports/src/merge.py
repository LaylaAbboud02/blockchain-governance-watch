"""Assembles the final report and checks it (needs pypdf).

Page 1: the new combined cover (first page of part2.pdf).
Pages 2-16: pages 2-16 of the Phase 1 report, unchanged (the Phase 1 file
itself is never modified). Pages 17+: the rest of part2.pdf.

    python3 -I reports/src/merge.py BUILD_DIR
"""

import hashlib
import json
import sys
from pathlib import Path

import pypdf
from pypdf.annotations import Link
from pypdf.generic import Fit

REPORTS = Path(__file__).resolve().parent.parent
PHASE1 = REPORTS / "Blockchain_Governance_Watch_Phase_1_Report.pdf"
FINAL = REPORTS / "Blockchain_Governance_Watch_Final_Report.pdf"
PHASE1_SHA256_PREFIX = "862786ba"


def content_hash(page):
    contents = page.get_contents()
    return hashlib.sha256(contents.get_data() if contents else b"").hexdigest()


def outline_items(reader, items, out, depth=0):
    for item in items:
        if isinstance(item, list):
            outline_items(reader, item, out, depth + 1)
        else:
            out.append((depth, item.title, reader.get_destination_page_number(item)))
    return out


def main(build):
    sha = hashlib.sha256(PHASE1.read_bytes()).hexdigest()
    if not sha.startswith(PHASE1_SHA256_PREFIX):
        sys.exit(f"the Phase 1 report changed: {sha}")
    layout = json.loads((build / "layout.json").read_text())
    phase1 = pypdf.PdfReader(PHASE1)
    part2 = pypdf.PdfReader(build / "part2.pdf")
    if len(phase1.pages) != 16 or len(part2.pages) != layout["pages"]:
        sys.exit(f"unexpected page counts: {len(phase1.pages)}, {len(part2.pages)} (layout {layout['pages']})")

    w = pypdf.PdfWriter()
    w.append(part2, pages=(0, 1), import_outline=False)
    w.append(phase1, pages=(1, 16), import_outline=False)
    w.append(part2, pages=(1, len(part2.pages)), import_outline=False)

    # Bookmarks: the Phase 1 outline under Part I, then Part II. Phase 1 page
    # indexes are unchanged; Part II page index i becomes 15 + i.
    w.add_outline_item("Cover and contents", 0)
    part1 = w.add_outline_item("Part I · Phase 1", 1)
    parents = {-1: part1}
    for depth, title, index in outline_items(phase1, phase1.outline, []):
        parents[depth] = w.add_outline_item(title, max(index, 0), parent=parents.get(depth - 1, part1))
    part2_item = w.add_outline_item("Part II · Phase 2", 16)
    last = part2_item
    for b in layout["bookmarks"]:
        parent = last if b["sub"] else part2_item
        item = w.add_outline_item(b["title"], 15 + b["index"], parent=parent)
        if not b["sub"]:
            last = item

    # Clickable contents on the cover (printed page number n is index n-1).
    width, height = float(w.pages[0].mediabox.width), float(w.pages[0].mediabox.height)
    for link in layout["links"]:
        rect = (link["x0"] * width, height - link["y1"] * height, link["x1"] * width, height - link["y0"] * height)
        annotation = w.add_annotation(0, Link(rect=rect, target_page_index=link["page"] - 1, fit=Fit.fit()))
        # pypdf stores a page number; a link within one document needs the page object.
        annotation["/Dest"][0] = w.pages[link["page"] - 1].indirect_reference

    w.add_metadata({
        "/Title": "Blockchain Governance Watch - Technical Report (Phase 1 and Phase 2)",
        "/Author": "Layla Abboud",
    })
    w.page_mode = "/UseOutlines"
    w.compress_identical_objects()
    with FINAL.open("wb") as f:
        w.write(f)
    check(phase1, layout)


def fonts(page, found):
    res = page.get("/Resources")
    if res is None:
        return found
    res = res.get_object()
    for ref in res.get("/Font", {}).values():
        font = ref.get_object()
        descendants = font.get("/DescendantFonts")
        target = descendants[0].get_object() if descendants else font
        desc = target.get("/FontDescriptor")
        embedded = font.get("/Subtype") == "/Type3" or (
            desc is not None and any(k in desc.get_object() for k in ("/FontFile", "/FontFile2", "/FontFile3")))
        found.setdefault(str(font.get("/BaseFont", font.get("/Subtype"))).split("+")[-1], set()).add(embedded)
    return found


def check(phase1, layout):
    final = pypdf.PdfReader(FINAL)
    problems = []
    expected = 15 + layout["pages"]
    if len(final.pages) != expected:
        problems.append(f"{len(final.pages)} pages, expected {expected}")
    for i in range(1, 16):
        a, b = phase1.pages[i], final.pages[i]
        if content_hash(a) != content_hash(b) or a.extract_text() != b.extract_text():
            problems.append(f"Phase 1 page {i + 1} differs")
    found = {}
    for i, page in enumerate(final.pages):
        fonts(page, found)
        text = page.extract_text()
        if len(text.strip()) < 40:
            problems.append(f"page {i + 1} has almost no text")
        if not text.split() or str(i + 1) not in text.split():
            problems.append(f"page {i + 1}: its page number is not in the text")
    unembedded = sorted(n for n, states in found.items() if False in states)
    if unembedded:
        problems.append(f"fonts not embedded: {unembedded}")
    items = outline_items(final, final.outline, [])
    if any(index is None or index < 0 for _, _, index in items):
        problems.append("a bookmark does not resolve")
    links = [a for a in final.pages[0].get("/Annots", [])]
    print(f"{FINAL.name}: {len(final.pages)} pages, {FINAL.stat().st_size} bytes, "
          f"{len(items)} bookmarks, {len(links)} contents links")
    print("fonts:", ", ".join(sorted(found)))
    if problems:
        sys.exit("CHECK FAILED:\n" + "\n".join(problems))
    print("checks passed: Phase 1 pages 2-16 identical (content streams and text), fonts embedded")


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve())
