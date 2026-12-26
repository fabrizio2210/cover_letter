from pathlib import Path
import re
import unittest


REPO_ROOT = Path(__file__).resolve().parents[1]
CICD = (REPO_ROOT / "CICD.sh").read_text()
PRODUCTION_STACK = (REPO_ROOT / "docker/prod/stack.yml").read_text()
DEV_STACK = (REPO_ROOT / "docker/lib/stack-dev.yml").read_text()
LOCAL_DEV_SCRIPT = (REPO_ROOT / "docker/lib/createLocalDevStack.sh").read_text()
SCORER_REQUIREMENTS = (
    REPO_ROOT / "src/python/ai_scorer/requirements.txt"
).read_text()


class AiScorerPackagingTests(unittest.TestCase):
    def test_no_ollama_runtime_or_fastembed_dependency_remains(self):
        for source_name, content in (
            ("CICD.sh", CICD),
            ("docker/prod/stack.yml", PRODUCTION_STACK),
            ("docker/lib/stack-dev.yml", DEV_STACK),
            ("docker/lib/createLocalDevStack.sh", LOCAL_DEV_SCRIPT),
            ("requirements.txt", SCORER_REQUIREMENTS),
        ):
            with self.subTest(source=source_name):
                self.assertNotRegex(content, r"(?i)\bollama\b")
                self.assertNotRegex(content, r"(?i)fastembed")

        self.assertFalse((REPO_ROOT / "docker/ollama").exists())
        self.assertFalse((REPO_ROOT / "scripts/publish-ollama-model.sh").exists())
        self.assertFalse((REPO_ROOT / "scripts/smoke-ollama-image.sh").exists())

    def test_production_scorer_uses_gemini_secret_and_decisions_env(self):
        scorer_service = re.search(
            r"^  ai-scorer:\n(?P<body>.*?)(?=^  [a-zA-Z0-9_-]+:\n)",
            PRODUCTION_STACK,
            re.MULTILINE | re.DOTALL,
        )
        self.assertIsNotNone(scorer_service)
        body = scorer_service.group("body")
        self.assertIn("COVERLETTER_GEMINI_TOKEN", body)
        self.assertIn("export GEMINI_TOKEN=", body)
        self.assertIn("GEMINI_DECISION_MODEL: \"gemini-decision-2\"", body)
        self.assertIn("AI_SCORER_PARALLELISM: \"1\"", body)
        self.assertIn("AI_SCORER_TEST_MODE: \"0\"", body)
        self.assertNotRegex(body, r"AI_SCORER_OLLAMA_PARALLELISM")
        self.assertNotIn("\n  ollama:\n", PRODUCTION_STACK)

    def test_cicd_builds_and_promotes_ai_scorer(self):
        self.assertIn('build_candidate_image "coverletter-ai-scorer"', CICD)
        self.assertIn('promote_candidate_image "coverletter-ai-scorer"', CICD)
        self.assertNotIn("coverletter-ollama", CICD)

    def test_local_dev_scorer_uses_gemini_token(self):
        self.assertIn("GEMINI_TOKEN: ${GEMINI_TOKEN}", DEV_STACK)
        self.assertNotIn("\n  ollama:\n", DEV_STACK)
        self.assertIn("AI_SCORER_PARALLELISM: 2", DEV_STACK)
        self.assertNotIn("docker/ollama", LOCAL_DEV_SCRIPT)


if __name__ == "__main__":
    unittest.main()
