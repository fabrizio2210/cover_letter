# Heuristic careers cross-encoder artifact

Bundled CPU INT8 ONNX model and tokenizer for
`enrichment_heuristic_careers`. Both dev and production images load these
files from `/app/models/heuristic_cross_encoder`; no model is downloaded at
image build or worker startup.

Source: `Xenova/ms-marco-MiniLM-L-6-v2` on Hugging Face (ONNX conversion of
the default `cross-encoder/ms-marco-MiniLM-L-6-v2` model).

- `model.onnx` — `onnx/model_quantized.onnx`
  - SHA-256: `e9d8ebf845c413e981c175bfe49a3bfa9b3dcce2a3ba54875ee5df5a58639fbe`
- `tokenizer.json`
  - SHA-256: `d241a60d5e8f04cc1b2b3e9ef7a4921b27bf526d9f6050ab90f9267a1f9e5c66`

`HEURISTIC_TEST_MODE=1` is reserved for unit tests, where the deterministic
lexical scorer replaces ONNX inference. Dev and production stacks use the
bundled model. `HEURISTIC_SCORE_THRESHOLD` still requires offline calibration;
the dev stack currently uses a provisional `-9.0` threshold for this model's
raw logits.
