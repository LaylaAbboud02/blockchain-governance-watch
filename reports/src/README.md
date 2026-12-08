# Final report source

`../Blockchain_Governance_Watch_Final_Report.pdf` is page 1 (combined cover and
contents) from `report.html`, pages 2–16 of the unchanged Phase 1 report, then
Part II from `report.html`.

Needs: the repository's Go module (`chromedp`), Google Chrome, `pypdf` (build
tool only) and the Carlito font installed (macOS ships `Carlito.ttc`; set
`CARLITO_TTC` otherwise). No font binary is committed. Run from the repository
root:

```bash
go run ./reports/src/build/main.go -out /tmp/bgw-report
```

```bash
python3 -I reports/src/merge.py /tmp/bgw-report
```

The build fails if a page overflows. The merge fails if the Phase 1 report
changed, if pages 2–16 differ from it, if a font is not embedded or if a
bookmark does not resolve. Appendix G is generated from `eval/results/`.
`figures/` holds crops of the Ask page from the real-data rehearsal.
