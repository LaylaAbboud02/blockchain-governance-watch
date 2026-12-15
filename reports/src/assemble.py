"""Adds bookmarks, contents links and metadata to the printed report and checks it.

Candidate v2 replaces merge.py: the whole report (cover, Part I, Part II) is
printed from HTML in one pass, so nothing is merged from the Phase 1 PDF.

    python3 -I assemble.py BUILD_DIR OUTPUT_PDF
"""

import json
import sys
from pathlib import Path

import pypdf
from pypdf.annotations import Link
from pypdf.generic import Fit


def main(build, out):
    layout = json.loads((build / "layout.json").read_text())
    reader = pypdf.PdfReader(build / "report.pdf")
    if len(reader.pages) != layout["pages"]:
        sys.exit(f"unexpected page count {len(reader.pages)} (layout {layout['pages']})")

    w = pypdf.PdfWriter()
    w.append(reader, import_outline=False)

    w.add_outline_item("Cover and contents", 0)
    parents = {}
    for part, title in ((1, "Part I · Phase 1"), (2, "Part II · Phase 2")):
        first = next(b for b in layout["bookmarks"] if b["part"] == part)
        parents[part] = w.add_outline_item(title, first["index"])
    last = {}
    for b in layout["bookmarks"]:
        if not b["part"]:
            continue
        if b["sub"]:
            parent = last.get(b["part"], parents[b["part"]])
        else:
            parent = parents[b["part"]]
        item = w.add_outline_item(b["title"], b["index"], parent=parent)
        if not b["sub"]:
            last[b["part"]] = item

    width, height = float(w.pages[0].mediabox.width), float(w.pages[0].mediabox.height)
    for link in layout["links"]:
        rect = (link["x0"] * width, height - link["y1"] * height, link["x1"] * width, height - link["y0"] * height)
        annotation = w.add_annotation(0, Link(rect=rect, target_page_index=link["page"] - 1, fit=Fit.fit()))
        annotation["/Dest"][0] = w.pages[link["page"] - 1].indirect_reference

    w.add_metadata({
        "/Title": "Blockchain Governance Watch - Technical Report (Phase 1 and Phase 2)",
        "/Author": "Layla Abboud",
    })
    w.page_mode = "/UseOutlines"
    w.compress_identical_objects()
    with out.open("wb") as f:
        w.write(f)
    check(out, layout)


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


def outline_items(reader, items, out):
    for item in items:
        if isinstance(item, list):
            outline_items(reader, item, out)
        else:
            out.append((item.title, reader.get_destination_page_number(item)))
    return out


def check(path, layout):
    final = pypdf.PdfReader(path)
    problems = []
    if len(final.pages) != layout["pages"]:
        problems.append(f"{len(final.pages)} pages, expected {layout['pages']}")
    found = {}
    for i, page in enumerate(final.pages):
        fonts(page, found)
        text = page.extract_text()
        if len(text.strip()) < 40:
            problems.append(f"page {i + 1} has almost no text")
        if i > 0 and str(i + 1) not in text.split():
            problems.append(f"page {i + 1}: its page number is not in the text")
    unembedded = sorted(n for n, states in found.items() if False in states)
    if unembedded:
        problems.append(f"fonts not embedded: {unembedded}")
    items = outline_items(final, final.outline, [])
    if any(index is None or index < 0 for _, index in items):
        problems.append("a bookmark does not resolve")
    annots = final.pages[0].get("/Annots", [])
    if len(annots) != len(layout["links"]):
        problems.append(f"{len(annots)} contents links, expected {len(layout['links'])}")
    # Figure numbers must run 1..N once each, in order.
    nums = []
    for f in layout["figures"]:
        digits = [int(t) for t in f.replace("Figures", "").replace("Figure", "").replace(".", "").replace("–", " ").split() if t.isdigit()]
        nums.extend(digits[:1] if len(digits) == 1 else range(digits[0], digits[-1] + 1))
    if nums != list(range(1, len(nums) + 1)):
        problems.append(f"figure numbers are not consecutive: {nums}")
    print(f"{path.name}: {len(final.pages)} pages, {path.stat().st_size} bytes, {len(items)} bookmarks, "
          f"{len(annots)} contents links, figures 1-{len(nums)}")
    print("fonts:", ", ".join(sorted(found)))
    if problems:
        sys.exit("CHECK FAILED:\n" + "\n".join(problems))
    print("checks passed: page count, text and page numbers, fonts embedded, bookmarks resolve, contents links, consecutive figure numbers")


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve())
