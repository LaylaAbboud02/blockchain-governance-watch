# BIPs adapter test fixtures

Saved, unmodified HTML pages from bips.dev, used by unit tests instead of the live site (requirement T1-10). Compliance review: [docs/compliance.md](../../../../docs/compliance.md).

Each page was fetched exactly once on 2026-11-26, one request at a time, with the project User-Agent `BlockchainGovernanceWatch/0.1 (+https://github.com/LaylaAbboud02/blockchain-governance-watch)`. All three returned HTTP 200 with no redirects.

| File | Source URL | Fetched (UTC) | Size | BIP licence | Notable structure |
|---|---|---|---|---|---|
| `bip-0009.html` | https://bips.dev/9/ | 2026-11-26T13:37:12Z | 22,195 B | PD (public domain) | 2 tables, code blocks |
| `bip-0173.html` | https://bips.dev/173/ | 2026-11-26T13:37:15Z | 30,123 B | BSD-2-Clause | 2 tables, code blocks |
| `bip-0003.html` | https://bips.dev/3/ | 2026-11-26T13:37:18Z | 69,602 B | BSD-2-Clause | Markdown upstream; headings, lists, code blocks |

Do not edit these files: tests depend on the real markup. To refresh a fixture, get the user's authorization first and update this table.

## Licences

- **BIP text** is owned by the respective BIP authors and licensed as shown in the table (and in each BIP's `License:` header), from the [bitcoin/bips](https://github.com/bitcoin/bips) repository.
- **Page markup and styling** come from [bips.dev](https://github.com/nickmonad/bips.dev), licensed under the MIT License:

  > MIT License
  >
  > Copyright (c) 2024 Nick Miller <nickmonad@pm.me>
  >
  > Permission is hereby granted, free of charge, to any person obtaining a copy of this software and associated documentation files (the "Software"), to deal in the Software without restriction, including without limitation the rights to use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of the Software, and to permit persons to whom the Software is furnished to do so, subject to the following conditions:
  >
  > The above copyright notice and this permission notice shall be included in all copies or substantial portions of the Software.
  >
  > THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
