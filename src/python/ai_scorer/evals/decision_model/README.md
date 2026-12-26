# Decision Model API benchmark

Isolated offline benchmark for evaluating the Gemini Decisions API as a scorer
ceiling and soft-label teacher. It does not touch the production `ai_scorer` worker,
`docker/prod/stack.yml`, `requirements.txt`, or the existing eval runner/fingerprints.

The benchmark uses the dedicated Decisions API only:
`POST https://generativelanguage.googleapis.com/v1beta/decisions` with a shared job
`input`, model `gemini-decision-2`, and per-preference `noul` (evidence availability)
and `score` (0..5) questions.

## Canonical benchmark command

```bash
python -m src.python.ai_scorer.evals.decision_model.cli benchmark \
  --provider gemini-decision \
  --model gemini-decision-2 \
  --dataset src/python/ai_scorer/evals/data/canonical/v1.json \
  --input-basis full_document \
  --dataset-purpose canonical_eval \
  --output-dir eval-results/decision-model \
  --reference-fixture src/python/ai_scorer/evals/data/canonical/v1.json \
  --pricing-input-per-1m <usd-per-1m> \
  --pricing-output-per-1m <usd-per-1m> \
  --target-preferences-per-job 10 \
  --dry-run
```

Remove `--dry-run` and add `--allow-paid-calls` to execute live paid requests.
Credentials are read from `GEMINI_TOKEN` (fallback `GEMINI_API_KEY`); no keys are
hardcoded or logged. `--base-url` and `--decisions-path` (or
`GEMINI_DECISION_BASE_URL` / `GEMINI_DECISIONS_PATH`) can override the endpoint.
A leading `models/` in `--model` is accepted and stripped automatically.

Optional flags:

- `--control-per-case eval-results/per_case.json` populates extended control metrics.
- `--generative-baseline eval-results/summary_gemini-3.5-flash.json` adds the checked-in
  generative cloud baseline (note `canonical/v1.json` has
  `meta.fixture_model: "gemini-3.5-flash"`).
- `--export-probabilities` (default on) writes `probabilities.jsonl` plus
  `probabilities.jsonl.meta.json`. Use `--no-export-probabilities` to skip it.
- `--na-threshold` (default `0.5`) controls the hierarchical N/A gate:
  `p(na) >= threshold` decodes as `N/A`; below the threshold the numeric score is
  selected by `argmax` over `0..5` only.

Artifacts written to `--output-dir`: `report.json`, `report.md`,
`probabilities.jsonl`, and `probabilities.jsonl.meta.json`.

## Input bases and batching

- `full_document`: fixtures/candidate sets with `description`. The job `input` is sent
  once per `job_fingerprint` with all preference questions batched in one request
  (the canonical suite is 53 cases across 25 job requests and 106 questions).
- `snippets`: training/export JSONL (`train.jsonl`, `val.jsonl`, candidate JSONL)
  evaluated using production-style snippet blocks. Each preference's snippet block is
  included in the shared `input` under a `[group: ...]` label referenced by that
  preference's questions.

## Question formulation and parsing

Each preference creates two Decisions API questions:

- `...__noul`: type `noul` applicability gate using the N/A rule and true/false criteria.
- `...__score`: type `score` with the 0..5 rubric criteria from `scoring_prompt.py`.

Responses are reconstructed into a normalized 7-class distribution:
`[(1 - p_na) * p_score[0..5], p_na]` where `p_available = answer.noul` (fallback
`confidence`) and `p_na = 1 - p_available`. Score probabilities come from
`answer.probabilities`; `score` mean and confidences are persisted as provenance.

Decoding is hierarchical: first gate on `p(na) >= na_threshold` (default `0.5`)
to predict `N/A`; otherwise predict the numeric score as the `argmax` over only
`"0".."5"`. This avoids `na` winning a flat 7-way plurality when the numeric mass
is spread across adjacent scores. The full joint 7-class distribution is always
preserved unchanged in exported artifacts for offline re-decoding/distillation.

## Offline re-scoring

Re-decode an existing `probabilities.jsonl` without new API calls:

```bash
PYTHONPATH=. python3 -m src.python.ai_scorer.evals.decision_model.cli rescore \
  --probabilities eval-results/decision-model-canonical/probabilities.jsonl \
  --dataset src/python/ai_scorer/evals/data/canonical/v1.json \
  --output-dir eval-results/decision-model-canonical-rescored \
  --na-threshold 0.5
```

Writes `rescored_probabilities.jsonl`, `report.json`, and `report.md` with
updated legacy and extended metrics while preserving the original joint
probabilities.

## Metrics

`report.json` includes both legacy `EvalMetrics` (`eval_metrics`) and extended metrics:
exact accuracy, within-one accuracy (over numeric golden cases), macro-F1 over classes
with golden support > 0 with per-class F1 breakdown (class `1` has zero golden support in
`canonical/v1.json`), N/A F1, MAE, numeric coverage, invalid-output rate, P50/P95
latency, token totals from `usage.total_input_tokens` / `usage.total_output_tokens`, and
cost per 1,000 jobs at observed and target preferences/job. USD cost fields are `null`
unless pricing flags are supplied.

## Promotion-set isolation

`--dataset-purpose canonical_eval` marks probability exports as error-analysis and
calibration only. `--dataset-purpose distillation` refuses to run if the input dataset
path or content matches the canonical fixture or overlaps any canonical/confirmed/quarantined
promotion fingerprint, and probability exports refuse to mix the two dataset purposes in
the same output directory.

## Tests

```bash
PYTHONPATH=. python3 -m unittest discover -s src/python/ai_scorer/evals/decision_model/tests -p "test*.py"
```

Tests use mocked HTTP responses and make no live network calls.
