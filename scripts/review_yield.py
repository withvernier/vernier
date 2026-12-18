"""Summarize a Vernier optimization snapshot from standard input."""
import json
import sys


def summarize(snapshot):
    stats = snapshot["first_pass_yield"]
    total, approved, returned = (
        stats[key] for key in
        ("total_parts_decided", "first_pass_approved", "returned_first_pass")
    )
    if any(type(n) is not int or n < 0 for n in (total, approved, returned)):
        raise ValueError("expected nonnegative integer counts")
    if approved + returned > total:
        raise ValueError("first decisions exceed total")
    if total == 0:
        return "Нет первых решений за период"
    return (
        f"Первых решений: {total}\n"
        f"Принято сразу: {approved} ({100 * approved / total:.1f}%)\n"
        f"Возвращено на доработку: {returned} ({100 * returned / total:.1f}%)"
    )


def repeats(reports):
    scenarios = set()
    total = 0
    for report in reports:
        scenario = report["scenario_evidence"]["scenario"]
        if not isinstance(scenario, str) or not scenario.strip():
            raise ValueError("missing scenario")
        scenarios.add(scenario.strip())
        total += 1
    return f"Прогонов: {total}. Повторных: {total - len(scenarios)}"


def read_reports(paths):
    for path in paths:
        with open(path, encoding="utf-8") as file:
            yield json.load(file)


if __name__ == "__main__":
    try:
        if len(sys.argv) > 1:
            print(repeats(read_reports(sys.argv[1:])))
        else:
            print(summarize(json.load(sys.stdin)))
    except (OSError, ValueError, KeyError, TypeError):
        sys.exit("Проверьте отчёт first_pass_yield или файлы evaluate со сценарием")
