import collections
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

from pilot import FEATURES, MERGES, PAIRS, VARIANTS, assignment, git
from report import render


HERE = Path(__file__).resolve().parent


class BenchmarkReportTest(unittest.TestCase):
    def test_paired_deltas_and_incomplete_attempts(self):
        journal = json.loads((HERE / "demo.json").read_text(encoding="utf-8"))
        report = render(journal)
        self.assertIn("СИНТЕТИЧЕСКИЕ ДАННЫЕ", report)
        self.assertIn("| Длительность, с | 540 | 480 | 60 |", report)
        self.assertIn("| Активное время человека, с | 150 | 205 | -55 |", report)
        self.assertIn("| Вмешательства | 1 | 2 | -1 |", report)
        self.assertIn("| Возвраты | 0 | 1 | -1 |", report)
        self.assertIn("| Токены | 2700 | н/д | н/д |", report)
        self.assertIn("| Дефекты после приёмки | 0 | 1 | -1 |", report)
        self.assertIn("| Длительность, с | 660 | 900 | н/д |", report)
        self.assertIn("| Состояние | не завершено | нет записи | н/д |", report)
        journal["dataset"] = "observed"
        self.assertTrue(render(journal).startswith("# НАБЛЮДАЕМЫЕ ДАННЫЕ"))

    def test_alternates_and_balances_order_and_variants(self):
        for pair in PAIRS:
            orders = [assignment(pair, cohort) for cohort in range(1, 5)]
            first_modes = [first[0] for first, _ in orders]
            self.assertNotEqual(first_modes[0], first_modes[1])
            self.assertEqual(first_modes[:2], first_modes[2:])
            for position in range(2):
                counts = collections.Counter(order[position] for order in orders)
                self.assertEqual(sorted(counts.values()), [1, 1, 1, 1])

    def test_wrong_assignment_is_rejected(self):
        journal = json.loads((HERE / "demo.json").read_text(encoding="utf-8"))
        journal["runs"][0]["attempts"][0]["variant"] = "b"
        with self.assertRaisesRegex(ValueError, "назначенному режиму"):
            render(journal)


class PilotIntegrationTest(unittest.TestCase):
    def invoke(self, command, pair, variant, repo):
        return subprocess.run(
            [sys.executable, "-B", str(HERE / "pilot.py"), command, pair, variant, str(repo)],
            capture_output=True, text=True,
        )

    def test_independent_verification_flags_seeded_failures_and_accepts_fixes(self):
        for pair in PAIRS:
            for variant in VARIANTS:
                with self.subTest(pair=pair, variant=variant), tempfile.TemporaryDirectory() as root:
                    repo = Path(root) / "trial"
                    prepared = self.invoke("prepare", pair, variant, repo)
                    self.assertEqual(prepared.returncode, 0, prepared.stderr)
                    seeded = self.invoke("verify", pair, variant, repo)
                    error = {
                        "bug": "inclusive boundary",
                        "feature": "NotImplementedError",
                        "merge": "непосредственными родителями",
                    }[pair]
                    self.assertNotEqual(seeded.returncode, 0)
                    self.assertIn(error, seeded.stderr)
                    self.finish(repo, pair, variant)
                    fixed = self.invoke("verify", pair, variant, repo)
                    self.assertEqual(fixed.returncode, 0, fixed.stderr)
                    self.assertEqual(git(repo, "status", "--porcelain"), "")

    def finish(self, repo, pair, variant):
        app = repo / "app.py"
        if pair == "bug":
            code = app.read_text(encoding="utf-8")
            code = code.replace(" > ", " >= ").replace(" < ", " <= ")
        elif pair == "feature":
            name, group, value, _ = FEATURES[variant]
            code = f"""def {name}(rows):
    result = {{}}
    for row in rows:
        key = row[{group!r}]
        result[key] = result.get(key, 0) + row[{value!r}]
    return result
"""
        else:
            with self.assertRaises(subprocess.CalledProcessError):
                git(repo, "merge", "--no-commit", "trial/update")
            self.assertEqual(git(repo, "status", "--porcelain"), "UU app.py")
            code = f"def enabled():\n    return {list(MERGES[variant])!r}\n"
        app.write_text(code, encoding="utf-8")
        git(repo, "add", "app.py")
        git(repo, "commit", "-qm", "Complete exercise")
