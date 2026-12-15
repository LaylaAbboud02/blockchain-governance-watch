# Final report source

`../Blockchain_Governance_Watch_Final_Report.pdf` (cover and contents, Part I: Phase 1, Part II: Phase 2) is
printed in one pass from `parts/*.html` with `style.css`. Part I is re-typeset from the Phase 1 report, which is
kept unchanged as `../Blockchain_Governance_Watch_Phase_1_Report.pdf`.

Needs the repository's Go module (`chromedp`), Google Chrome, `pypdf` (build tool only) and the Carlito font
(macOS ships `Carlito.ttc`; set `CARLITO_TTC` otherwise). No font binary is committed. From the repository root:

```bash
go run ./reports/src/build/main.go -repo . -src reports/src -out /tmp/bgw-report
```

```bash
python3 -I reports/src/assemble.py /tmp/bgw-report /tmp/bgw-report/report-final.pdf
```

The build fails if a page overflows or an image or the font does not load. `assemble.py` adds bookmarks, contents
links and metadata, and fails if page numbers, fonts, bookmarks, links or figure numbers are wrong. Appendix G is
generated from `eval/results/`. A rebuild is not byte-identical to the submitted PDF (PDF timestamps); the submitted
file is the one named in the release tag.

- `parts/`: content in order (cover, Part I, Part II).
- `img/`: Part I images (from the Phase 1 report and crops of its original screenshots).
- `figures/`: Part II screenshots; the `graph-explorer-*` crops are frames from the later video recording (11 December 2026).
