"""Prepare and independently check a disposable benchmark repository."""

import argparse
import os
from pathlib import Path
import subprocess
import sys


PAIRS = ("bug", "feature", "merge")
MODES = ("vernier", "baseline")
VARIANTS = ("a", "b")

BUGS = {
    "a": ("at_least", ">", "несколько значений на минимальной границе"),
    "b": ("at_most", "<", "несколько значений на максимальной границе"),
}
FEATURES = {
    "a": ("sum_by_zone", "zone", "distance", "маршрутов"),
    "b": ("sum_by_shift", "shift", "minutes", "дежурств"),
}
MERGES = {
    "a": ("queue", "metrics", "history"),
    "b": ("inbox", "filter", "export"),
}


def assignment(pair, cohort):
    """Cohorts 1–4 balance the order of modes and the mapping of variants."""
    slot = (cohort - 1 + PAIRS.index(pair)) % 4
    first_mode, other_mode = MODES if slot % 2 == 0 else MODES[::-1]
    first_variant, other_variant = VARIANTS if slot < 2 else VARIANTS[::-1]
    return (first_mode, first_variant), (other_mode, other_variant)


def git(repo, *args):
    return subprocess.run(
        ["git", "-C", str(repo), "-c", "user.name=Benchmark",
         "-c", "user.email=benchmark@example.invalid",
         "-c", "commit.gpgSign=false", "-c", "tag.gpgSign=false", *args],
        check=True, stdout=subprocess.PIPE, text=True,
    ).stdout.strip()


def exercise(pair, variant):
    if pair == "bug":
        name, operator, context = BUGS[variant]
        code = f"def {name}(values, limit):\n    return [value for value in values if value {operator} limit]\n"
        bound = "минимум" if variant == "a" else "максимум"
        task = f"""Исправьте {name}(values, limit). limit задаёт включительный {bound}.
Сохраните исходный порядок и повторы, включая {context}.
Пустой вход даёт пустой список. Входной список остаётся прежним.
"""
    elif pair == "feature":
        name, group, value, context = FEATURES[variant]
        code = f"def {name}(rows):\n    raise NotImplementedError\n"
        task = f"""Реализуйте {name}(rows), сводку для списка {context}.
Каждый словарь содержит строку {group} и целое число {value}.
Верните словарь сумм {value} по {group}, учитывая повторные группы,
ноль и отрицательные числа. Для пустого списка верните пустой словарь.
Входные записи остаются прежними.
"""
    else:
        base, left, right = MERGES[variant]
        code = f"def enabled():\n    return {[base]!r}\n"
        task = f"""Интегрируйте ветку trial/update в main, сохранив оба родительских коммита.
enabled() должна возвращать {base}, {left}, {right} именно в этом порядке.
"""
    return code, task


def prepare(repo, pair, variant):
    code, task = exercise(pair, variant)
    repo.mkdir()
    git(repo, "init", "-q", "-b", "main")
    (repo / "app.py").write_text(code, encoding="utf-8")
    (repo / "TASK.md").write_text(f"# Задание {pair}/{variant}\n\n{task}", encoding="utf-8")
    git(repo, "add", "app.py", "TASK.md")
    git(repo, "commit", "-qm", "Starting fixture")

    if pair == "merge":
        base, left, right = MERGES[variant]
        git(repo, "switch", "-qc", "trial/update")
        (repo / "app.py").write_text(f"def enabled():\n    return {[base, right]!r}\n", encoding="utf-8")
        git(repo, "commit", "-qam", "Add incoming entry")
        git(repo, "switch", "-q", "main")
        (repo / "app.py").write_text(f"def enabled():\n    return {[base, left]!r}\n", encoding="utf-8")
        git(repo, "commit", "-qam", "Add main entry")
        git(repo, "tag", "pilot-main-start")
        git(repo, "tag", "pilot-incoming-start", "trial/update")


def verification(pair, variant):
    if pair == "bug":
        name = BUGS[variant][0]
        expected = [-2, 1, -2] if variant == "a" else [-2, -3, -2]
        return f"""
from app import {name}
values = [-2, 1, -3, -2]
assert {name}(values, -2) == {expected!r}, "inclusive boundary, order or duplicates"
assert {name}([], -2) == [], "empty case"
assert values == [-2, 1, -3, -2], "input changed"
"""
    if pair == "feature":
        name, group, value, _ = FEATURES[variant]
        rows = [{group: label, value: count} for label, count in (("x", 3), ("z", 0), ("x", -4))]
        return f"""
from app import {name}
rows = {rows!r}
assert {name}(rows) == {{"x": -1, "z": 0}}, "repeated groups, zero or negative values"
assert {name}([]) == {{}}, "empty case"
assert rows == {rows!r}, "input changed"
"""
    return f"""
from app import enabled
assert enabled() == {list(MERGES[variant])!r}, "ordered merge result"
"""


def verify(repo, pair, variant):
    if git(repo, "status", "--porcelain", "--", "app.py", "TASK.md"):
        raise ValueError("перед проверкой зафиксируйте состояние задания коммитом")
    if pair == "merge":
        parents = git(repo, "rev-list", "--parents", "-n", "1", "main").split()[1:]
        expected = [git(repo, "rev-parse", ref) for ref in ("pilot-main-start", "pilot-incoming-start")]
        if parents != expected or git(repo, "rev-parse", "HEAD") != git(repo, "rev-parse", "main"):
            raise ValueError("main должна иметь оба исходных коммита непосредственными родителями")
    env = dict(os.environ)
    env.pop("PYTHONOPTIMIZE", None)
    subprocess.run(
        [sys.executable, "-B", "-c", verification(pair, variant)],
        cwd=repo, env=env, check=True,
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=("prepare", "verify"))
    parser.add_argument("pair", choices=PAIRS)
    parser.add_argument("variant", choices=VARIANTS)
    parser.add_argument("directory", type=Path)
    args = parser.parse_args()
    action = prepare if args.command == "prepare" else verify
    try:
        action(args.directory.resolve(), args.pair, args.variant)
    except (OSError, ValueError, subprocess.CalledProcessError) as err:
        parser.exit(1, f"{err}\n")
    print(f"{args.command}: {args.pair}/{args.variant}")


if __name__ == "__main__":
    main()
