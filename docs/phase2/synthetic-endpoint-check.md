# Synthetic endpoint verification (pilot step 1)

This is the procedure for the first real requests. It sends three invented requests, never corpus text, through the application's own client and request builders:
- one embedding request with 2 inputs;
- one extraction request with the strict schema;
- one answer request with the strict schema.

It then checks each request against OpenRouter's own record of the generation. The estimated cost is $0.0012 at most, and the run is capped at `-max-usd 0.01`.

**Gate:** run step B7 only after the project owner has explicitly authorized this step. Everything before it is free and sends nothing to a model.

## A. Preconditions

1. **Account (confirmed by the owner on 2026-12-06):**
   - ZDR enforced as "ZDR only" for all model groups;
   - training disabled, provisional providers disabled, private logging disabled;
   - automatic top-up disabled;
   - a dedicated key with a **$1 credit limit**.
2. **Key storage:** the key is stored only in `.env.phase2` as `OPENROUTER_API_KEY`, following the safe storage instructions. In that file `AI_PROVIDER=mock` and `AI_EXTERNAL_CALLS` stays empty. Real calls are enabled only on the single command in step B7, never in the file.
3. **Code:** the code is at a pushed commit whose CI passed. The ai-worker image is built from that commit.
4. **Commands to avoid:** they print the key. Never run `docker compose config`, `docker inspect` on an ai-worker container, or `env`/`printenv` inside it. Never paste the key into chat or into a command line.

## B. Steps

Run these from the repository root. `compose.sh` refuses to start Phase 2 containers while Phase 1 runs, and it refuses volume removal. The probe commands use `--no-deps`, so they never start the one-shot `migrate` service against bgw_p2. In the rehearsal on 2026-12-06, a run without `--no-deps` started it, and it applied nothing (schema 11).

1. Check the isolated Phase 2 configuration:
   ```bash
   scripts/phase2/compose.sh check
   ```
2. Pause Phase 1. Its containers and volumes are kept.
   ```bash
   scripts/phase2/compose.sh stop-phase1
   ```
3. Build the ai-worker image from this commit (the 2 GB Docker VM builds one image at a time):
   ```bash
   scripts/phase2/compose.sh build ai-worker
   ```
4. Start the stores only. The long-running ai-worker service must **not** be running: check with `scripts/phase2/compose.sh ps`.
   ```bash
   scripts/phase2/compose.sh up -d postgres redis
   ```
5. **Endpoint eligibility.** This uses only OpenRouter's public ZDR list, with no key and no cost.
   ```bash
   scripts/phase2/compose.sh run --rm --no-deps ai-worker probe -eligibility
   ```
   Expect three lines (embed, extract, answer), each ending "strict ZDR, up, parameters accepted". Any other result means stop: nothing is sent.
6. **Dry run.** This shows the exact request bodies and makes no call.
   ```bash
   scripts/phase2/compose.sh run --rm --no-deps ai-worker probe
   ```
   Check each body:
   - `provider` is `{"only":["azure"],"allow_fallbacks":false,"require_parameters":true,"data_collection":"deny","zdr":true,"max_price":{…}}`;
   - the chat bodies have `max_completion_tokens` (2000 for extraction since `extract_v2`, 800 before; 1200 for answers) and no `temperature`;
   - the reasoning efforts are `none` and `low`;
   - `response_format` is a strict `json_schema`;
   - the embedding body has `encoding_format: "float"`;
   - no corpus URL or text appears.
7. **Execute (authorized step).** Real calls are enabled for this one-off container only, with a $1 application budget:
   ```bash
   scripts/phase2/compose.sh run --rm --no-deps -e AI_PROVIDER=openrouter -e AI_EXTERNAL_CALLS=authorized -e AI_BUDGET_USD=1 ai-worker probe -execute -max-usd 0.01 | tee probe-output.txt
   ```
   The probe re-checks eligibility first and fails closed. Afterwards, move `probe-output.txt` into the private pilot folder (`../bgw-phase2-pilot-<date>/`). It contains no key and no corpus text.
8. **Ledger.** This shows 3 settled `ai_usage` rows (embed, extract, answer) whose costs add up to the probe's "actual cost" lines:
   ```bash
   scripts/phase2/compose.sh --profile tools run --rm --no-deps aictl status
   ```
9. **Activity (owner, in the OpenRouter dashboard):** under Activity and under the key's usage, confirm:
   - exactly 3 generations: one embedding and two chat;
   - each served by **Azure**, with the model as requested;
   - costs equal to the probe's lines;
   - no other request on the key.

   Keep screenshots privately.
10. **Stop and restore Phase 1:**
    ```bash
    scripts/phase2/compose.sh stop
    ```
    ```bash
    scripts/phase2/compose.sh start-phase1
    ```

## C. What the probe checks (every line must be PASS)

| Check | Embedding | Extraction / answer |
|---|---|---|
| Request | Accepted under strict routing. A 404 means no endpoint accepts the parameters. | Same |
| Response provider | `Azure`, or empty | `Azure`, or empty |
| Served by | The generation record's `provider_name` is Azure, and every entry in `provider_responses` is in the allow-list. This is how provider identity is verified when the response has no provider field. | Same |
| Model and type | Exactly `openai/text-embedding-3-small`, or the same without the `openai/` prefix, or a dated snapshot of it (`ai.SameModel`, never a longer name such as `…-large`); `api_type` is `embeddings`; not BYOK | Exactly `openai/gpt-6-luna`, unprefixed, or a dated snapshot such as `openai/gpt-6-luna-20260922` (never `openai/gpt-6-luna-pro`); `api_type` is `completions`; not BYOK |
| Output | 2 vectors of **1536** dimensions, distinct; L2 norms reported (≈ 1) | Passes the application's own validators: extraction schema (`extract.Validate`) or answer schema (`rag.Validate`); finish reason `stop` |
| Usage | Input tokens > 0; cost reported | Input, output and reasoning tokens; cost reported |
| Native tokens | The generation's `native_tokens_prompt`/`native_tokens_completion` (billed) equal the response usage. OpenRouter's normalized `tokens_*` are shown but not used. | Same |
| Actual cost | The generation's `total_cost` is at most the list price × native tokens, and equals the cost reported in the response | Same |

After the PASS/FAIL lines the probe prints `=== EVIDENCE (JSON) ===` followed by one record per request:
- the exact request body (synthetic, with no credentials);
- the sanitized response: ID, provider, model, usage and cost, the content for chat, and vector count, dimensions, norms and first values for embeddings;
- any application error;
- OpenRouter's generation record, restricted to routing, model, token, cost and timing fields (no account, key or application identifiers).

A response that was served and billed but then rejected by the application still contributes its usage to the ledger, and its generation record is still verified.

If any line fails, stop, keep the output, and report before anything else runs. Do not retry with relaxed routing.

## D. Limits of the evidence

The probe proves the endpoint policy at the moment of the run (the public ZDR list) and the observed routing (the generation records and Activity). Together with the owner's account settings, these are the three parts of the strict-ZDR check (pilot plan §2).

The probe cannot observe what a provider retains. That rests on the published policies (OpenRouter ZDR, Microsoft Modified Abuse Monitoring for models made available before 2026-11-01).

Eligibility can change without notice, so every paid run re-checks it automatically and fails closed: `aiworker probe -execute`, `aictl index -execute` and `aictl extract-run -execute` with a real provider.
