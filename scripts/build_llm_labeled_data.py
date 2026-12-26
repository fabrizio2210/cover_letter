"""Build a labeled cross-encoder training set from LLM (assistant) labels.

Reads ``high-score-candidates.json`` (353 unlabeled cases, each with a system
prompt, user prompt and two evidence snippets), applies the assistant's labels
(an ordered list of scores matching the sort by ``(preference_key, case_id)``),
and emits a chat JSONL in the same format as ``training/data/export/train.jsonl``.
"""
from __future__ import annotations

import json
from pathlib import Path

# Ordered labels, aligned to high-score-candidates.json sorted by
# (preference_key, case_id). Scores are 0..5. No N/A (all cases carry evidence).
LABELS = [
    # pref_01_product_delivery (25)
    4, 4, 4, 4, 4, 4, 4, 3, 4, 5, 5, 5, 3, 5, 4, 4, 3, 4, 4, 5, 4, 4, 4, 3, 3,
    # pref_02_incident_response (40)
    5, 4, 4, 5, 4, 4, 5, 4, 5, 4, 4, 4, 4, 5, 4, 4, 5, 5, 5, 3, 4, 4, 4, 4, 4,
    4, 4, 4, 4, 4, 4, 5, 4, 4, 4, 4, 4, 5, 4, 4,
    # pref_03_architecture_ownership (40)
    5, 3, 4, 5, 4, 2, 4, 4, 5, 5, 4, 4, 4, 3, 5, 4, 4, 4, 4, 4, 3, 4, 4, 4, 4,
    4, 4, 4, 2, 5, 4, 5, 4, 5, 5, 3, 4, 4, 3, 4,
    # pref_04_platform_reliability (40)
    4, 4, 4, 4, 4, 4, 4, 4, 4, 5, 4, 4, 4, 4, 4, 3, 4, 4, 4, 4, 4, 4, 4, 4, 4,
    4, 4, 4, 5, 4, 4, 4, 3, 4, 4, 4, 4, 4, 4, 4,
    # pref_05_cross-team_communication (40)
    4, 4, 4, 4, 4, 3, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4,
    4, 4, 4, 4, 4, 4, 4, 3, 4, 4, 4, 5, 4, 4, 4,
    # pref_06_mentorship (40)
    5, 4, 5, 4, 4, 4, 4, 4, 4, 4, 5, 4, 5, 4, 4, 4, 4, 4, 4, 4, 4, 3, 4, 4, 4,
    4, 4, 4, 4, 4, 3, 4, 3, 4, 4, 4, 3, 4, 4, 4,
    # pref_07_api_design (29)
    4, 3, 5, 3, 4, 4, 3, 4, 4, 5, 4, 4, 3, 4, 4, 5, 3, 3, 4, 4, 3, 3, 4, 4, 4,
    5, 4, 4, 4,
    # pref_08_performance_tuning (40)
    4, 2, 4, 4, 4, 4, 4, 3, 3, 4, 3, 4, 4, 4, 4, 3, 3, 4, 4, 4, 3, 4, 3, 4, 4,
    3, 4, 4, 4, 4, 5, 3, 4, 4, 3, 4, 3, 5, 4, 2,
    # pref_09_data_pipelines (19)
    4, 4, 5, 4, 5, 4, 4, 4, 4, 4, 4, 3, 4, 4, 4, 5, 3, 4, 4,
    # pref_10_developer_tooling (40)
    4, 4, 4, 4, 4, 4, 5, 4, 4, 4, 4, 4, 4, 4, 4, 3, 3, 4, 4, 4, 4, 4, 4, 3, 4,
    4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 5, 4, 4, 4, 4,
]


def main() -> int:
    root = Path("src/python/ai_scorer/training/data/proposed")
    candidates_path = root / "high-score-candidates.json"
    out_path = Path("src/python/ai_scorer/training/data/export/train-llm.jsonl")

    candidates = json.loads(candidates_path.read_text(encoding="utf-8"))
    candidates.sort(key=lambda x: (x["preference_key"], x["case_id"]))

    if len(candidates) != len(LABELS):
        raise SystemExit(
            f"label count mismatch: {len(candidates)} cases vs {len(LABELS)} labels"
        )

    rows = []
    for case, label in zip(candidates, LABELS):
        system_prompt = case.get("system_prompt", "")
        user_prompt = case.get("user_prompt", "")
        meta = {
            "case_id": case["case_id"],
            "job_fingerprint": case.get("job_fingerprint", ""),
            "fingerprint_basis": case.get("fingerprint_basis", ""),
            "preference_key": case["preference_key"],
            "preference_guidance": case["preference_guidance"],
            "snippet_count": len(case.get("relevant_snippets") or []),
        }
        rows.append(
            {
                "messages": [
                    {"role": "system", "content": system_prompt},
                    {"role": "user", "content": user_prompt},
                    {"role": "assistant", "content": str(label)},
                ],
                "meta": meta,
            }
        )

    with open(out_path, "w", encoding="utf-8") as handle:
        for row in rows:
            handle.write(json.dumps(row, ensure_ascii=False) + "\n")

    from collections import Counter

    dist = Counter(str(r["messages"][-1]["content"]) for r in rows)
    print(f"wrote {len(rows)} rows to {out_path}")
    print("label distribution:", dict(sorted(dist.items())))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
