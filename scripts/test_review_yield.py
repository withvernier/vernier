import unittest

from review_yield import repeats, summarize


def snapshot(total, approved, returned):
    return {"first_pass_yield": {
        "total_parts_decided": total,
        "first_pass_approved": approved,
        "returned_first_pass": returned,
    }}


class ReviewYieldTest(unittest.TestCase):
    def test_empty_window(self):
        self.assertEqual(summarize(snapshot(0, 0, 0)), "Нет первых решений за период")

    def test_other_decisions_are_not_returns(self):
        report = summarize(snapshot(3, 1, 1))
        self.assertIn("Принято сразу: 1 (33.3%)", report)
        self.assertIn("Возвращено на доработку: 1 (33.3%)", report)

    def test_invalid_counts(self):
        for counts in [(1, 1, 1), (2, -1, 1), (1, True, 0), (1, 0.5, 0)]:
            with self.subTest(counts=counts), self.assertRaises(ValueError):
                summarize(snapshot(*counts))

    def test_only_repeated_scenarios_count(self):
        reports = [{"scenario_evidence": {"scenario": name}} for name in ("A", "B", "A")]
        self.assertEqual(repeats(reports), "Прогонов: 3. Повторных: 1")
        with self.assertRaises(ValueError):
            repeats([{"scenario_evidence": {"scenario": " "}}])
