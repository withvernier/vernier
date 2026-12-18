"""Render per-pair results from a synthetic or observed benchmark journal."""

import argparse
import json
from pathlib import Path

from pilot import PAIRS, assignment


METRICS = (
    ("elapsed_seconds", "Длительность, с"),
    ("active_seconds", "Активное время человека, с"),
    ("interventions", "Вмешательства"),
    ("returns", "Возвраты"),
    ("tokens", "Токены"),
    ("defects", "Дефекты после приёмки"),
)
OUTCOMES = {"accepted": "принято", "unfinished": "не завершено", "not_started": "нет записи"}
DATASETS = {"synthetic": "СИНТЕТИЧЕСКИЕ ДАННЫЕ", "observed": "НАБЛЮДАЕМЫЕ ДАННЫЕ"}


def metrics(attempt):
    values = {key: attempt.get(key) for key, _ in METRICS}
    for key, value in values.items():
        if value is not None and (type(value) is not int or value < 0):
            raise ValueError(f"{key}: ожидается целое число ≥ 0 или null")
    active, elapsed = values["active_seconds"], values["elapsed_seconds"]
    if active is not None and elapsed is not None and active > elapsed:
        raise ValueError("активное время превышает длительность попытки")
    if attempt["outcome"] != "accepted" and values["defects"] is not None:
        raise ValueError("дефекты после приёмки измеряются только после приёмки")
    return values


def pair_attempts(run, cohort):
    expected = dict(assignment(run["pair"], cohort))
    attempts = {
        mode: {"variant": variant, "outcome": "not_started", **{key: None for key, _ in METRICS}}
        for mode, variant in expected.items()
    }
    recorded = set()
    for entry in run["attempts"]:
        mode, variant = entry["mode"], entry["variant"]
        if mode not in expected or mode in recorded or variant != expected[mode]:
            raise ValueError("попытка должна соответствовать назначенному режиму и варианту")
        if entry["outcome"] not in ("accepted", "unfinished"):
            raise ValueError("outcome должен быть accepted или unfinished")
        attempts[mode] = {"variant": variant, "outcome": entry["outcome"], **metrics(entry)}
        recorded.add(mode)
    return attempts


def visible(value):
    return "н/д" if value is None else str(value)


def render(journal):
    lines = [f"# {DATASETS[journal['dataset']]}", ""]
    seen = set()
    cohorts = {}
    if not journal["runs"]:
        raise ValueError("нужна хотя бы одна запланированная пара")
    for run in journal["runs"]:
        participant, pair, cohort = run["participant"], run["pair"], run["cohort"]
        if not participant or pair not in PAIRS or type(cohort) is not int or cohort < 1:
            raise ValueError("укажите участника, известную пару и положительный номер когорты")
        if (participant, pair) in seen or cohorts.setdefault(participant, cohort) != cohort:
            raise ValueError("участник должен иметь одну попытку на пару и один номер когорты")
        seen.add((participant, pair))
        attempts = pair_attempts(run, cohort)
        vernier, baseline = attempts["vernier"], attempts["baseline"]
        comparable = vernier["outcome"] == baseline["outcome"] == "accepted"
        order = " → ".join(f"{mode}/{variant}" for mode, variant in assignment(pair, cohort))
        lines.extend([
            f"## {participant} · {pair}", "", f"Порядок {order}.", "",
            "| Метрика | Vernier | Базовый процесс | Vernier − база |",
            "| --- | ---: | ---: | ---: |",
            f"| Состояние | {OUTCOMES[vernier['outcome']]} | {OUTCOMES[baseline['outcome']]} | н/д |",
        ])
        for key, label in METRICS:
            left, right = vernier[key], baseline[key]
            delta = left - right if comparable and left is not None and right is not None else None
            lines.append(f"| {label} | {visible(left)} | {visible(right)} | {visible(delta)} |")
        lines.append("")
    return "\n".join(lines)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("journal", type=Path)
    args = parser.parse_args()
    try:
        print(render(json.loads(args.journal.read_text(encoding="utf-8"))))
    except (KeyError, OSError, TypeError, ValueError) as err:
        parser.exit(1, f"Некорректный журнал: {err}\n")


if __name__ == "__main__":
    main()
