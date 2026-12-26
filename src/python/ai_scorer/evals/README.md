# AI Scorer Evals

The production scorer and its offline evaluation harness use the Gemini
Decisions API. See `decision_model/README.md` for the canonical benchmark.

This folder retains the canonical fixture schema, extraction helpers, metrics,
and redaction utilities used by offline evaluation and historical datasets.

- `extractor.py`: canonical candidate fixture extractor.
- `schema.py`: canonical fixture schema, validation, and serialization.
- `redaction.py`: deterministic redaction helpers used during extraction.
- `core.py`: validation and regression-threshold helpers.
- `decision_model/`: Gemini Decisions API benchmark, request builder, parser,
  hierarchical decoder, and rescoring tooling.
- `data/canonical/v1.json`: checked-in canonical fixture file.
- `data/canonical_cases.sample.json`: minimal bare-array fixture example.
