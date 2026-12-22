#!/usr/bin/env python3
"""Summarize conformance-eval output (E1 to E3) with the Python standard library.

Usage: python3 -I experiments/analysis/analyze.py <run-directory>

Writes report.md, confusion.csv, paired.csv and scaling.csv into the run
directory. Positive class: model-incompatible observation. Inconclusive
decisions are kept outside the binary matrix and reported as coverage.
"""
import csv
import math
import random
import statistics
import sys
from collections import defaultdict
from pathlib import Path


def binom_pmf(k, n, p):
    return math.comb(n, k) * p**k * (1 - p) ** (n - k)


def binom_cdf(k, n, p):
    return sum(binom_pmf(i, n, p) for i in range(0, k + 1))


def clopper_pearson(x, n, alpha=0.05):
    if n == 0:
        return (None, None)

    def solve(f, lo=0.0, hi=1.0):
        for _ in range(100):
            mid = (lo + hi) / 2
            if f(mid):
                hi = mid
            else:
                lo = mid
        return (lo + hi) / 2

    lower = 0.0 if x == 0 else solve(lambda p: 1 - binom_cdf(x - 1, n, p) >= alpha / 2)
    upper = 1.0 if x == n else solve(lambda p: binom_cdf(x, n, p) <= alpha / 2)
    return (lower, upper)


def mcnemar_exact(b, c):
    """Two-sided exact McNemar on discordant counts b and c."""
    n = b + c
    if n == 0:
        return 1.0
    k = min(b, c)
    return min(1.0, 2 * binom_cdf(k, n, 0.5))


def holm(pvalues):
    order = sorted(range(len(pvalues)), key=lambda i: pvalues[i])
    adjusted = [None] * len(pvalues)
    running = 0.0
    m = len(pvalues)
    for rank, i in enumerate(order):
        running = max(running, min(1.0, (m - rank) * pvalues[i]))
        adjusted[i] = running
    return adjusted


def fmt(x, digits=3):
    if x is None:
        return "undefined"
    if isinstance(x, float):
        return f"{x:.{digits}f}"
    return str(x)


def main(run):
    run = Path(run)
    rows = list(csv.DictReader(open(run / "decisions.csv")))
    report = [f"# Conformance experiment report\n\nRun: `{run.name}`\n"]

    # E1
    suite = run / "suite.csv"
    if suite.exists():
        s = list(csv.DictReader(open(suite)))
        bad = [r for r in s if r["agree"] != "true"]
        report.append(
            f"## E1 small-graph correctness\n\n{len(s)} graphs (n <= {max(int(r['n']) for r in s)}), "
            f"{len(bad)} disagreements between the search (with and without local check), "
            f"the enumeration oracle and the ideal-counting oracle. No abstentions are allowed in this suite.\n"
        )

    # Primary profile: offset 0 for timestamp strategies, k = 1 for interval.
    def primary(r):
        if r["strategy"] in ("timestamp", "interval"):
            return r["offset"] == "0" and (r["strategy"] == "timestamp" or r["k"] == "1")
        return True

    groups = defaultdict(list)
    for r in rows:
        if primary(r):
            groups[(r["strategy"], r["class"])].append(r)
        if r["strategy"] in ("timestamp", "interval"):
            key = r["strategy"] + (f" k={r['k']}" if r["k"] else "")
            groups[(key + f" offset={r['offset']}", "all classes")].append(r)
    for r in rows:
        if primary(r):
            groups[(r["strategy"], "all classes")].append(r)

    out = csv.writer(open(run / "confusion.csv", "w", newline=""))
    out.writerow(["strategy", "class", "inputs", "TP", "FP", "FN", "TN", "abstain", "coverage", "FPR", "FPR_lo", "FPR_hi", "FNR", "FNR_lo", "FNR_hi", "risk"])
    report.append("## E2 decisions against the existential label\n\nPositive class: model-incompatible. Primary profile: no clock offset, interval k = 1. Units are base graphs; derived clock variants are listed separately and are not independent.\n")
    report.append("| Strategy | Class | Inputs | TP | FP | FN | TN | Abstain | Coverage | FPR [95% CI] | FNR [95% CI] |\n| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- | --- |")
    for (strategy, cls), rs in sorted(groups.items()):
        tp = sum(r["label"] == "incompatible" and r["verdict"] == "incompatible" for r in rs)
        fp = sum(r["label"] == "compatible" and r["verdict"] == "incompatible" for r in rs)
        fn = sum(r["label"] == "incompatible" and r["verdict"] == "compatible" for r in rs)
        tn = sum(r["label"] == "compatible" and r["verdict"] == "compatible" for r in rs)
        ab = len(rs) - tp - fp - fn - tn
        cov = (len(rs) - ab) / len(rs)
        fpr = fp / (fp + tn) if fp + tn else None
        fnr = fn / (fn + tp) if fn + tp else None
        flo, fhi = clopper_pearson(fp, fp + tn)
        nlo, nhi = clopper_pearson(fn, fn + tp)
        risk = (fp + fn) / (len(rs) - ab) if len(rs) - ab else None
        out.writerow([strategy, cls, len(rs), tp, fp, fn, tn, ab, cov, fpr, flo, fhi, fnr, nlo, nhi, risk])
        report.append(
            f"| {strategy} | {cls} | {len(rs)} | {tp} | {fp} | {fn} | {tn} | {ab} | {cov:.3f} | "
            f"{fmt(fpr)} [{fmt(flo)}, {fmt(fhi)}] | {fmt(fnr)} [{fmt(nlo)}, {fmt(nhi)}] |"
        )

    # Paired comparison with the existential verifier on the primary profile.
    by_unit = defaultdict(dict)
    for r in rows:
        if primary(r):
            by_unit[(r["cell"], r["unit"])][r["strategy"]] = r
    comparators = ["multitrace", "topological", "timestamp", "interval"]
    paired = csv.writer(open(run / "paired.csv", "w", newline=""))
    paired.writerow(["comparator", "eligible_pairs", "excluded_pairs", "existential_only_correct", "comparator_only_correct", "p_exact", "p_holm", "error_diff", "ci_lo", "ci_hi"])
    stats = []
    rng = random.Random(20261222)
    cells = defaultdict(list)
    for key, d in by_unit.items():
        cells[key[0]].append(d)
    for comp in comparators:
        b = c = eligible = excluded = 0
        for d in by_unit.values():
            e, x = d.get("existential"), d.get(comp)
            if not e or not x:
                continue
            if "inconclusive" in (e["verdict"], x["verdict"]):
                excluded += 1
                continue
            eligible += 1
            ec, xc = e["verdict"] == e["label"], x["verdict"] == x["label"]
            b += ec and not xc
            c += xc and not ec

        # Paired stratified cluster bootstrap of the error-rate difference
        # (comparator minus existential) over all inputs, abstain = not wrong.
        def err_diff(units):
            n = sum(1 for d in units if comp in d)
            if n == 0:
                return None
            diff = sum((d[comp]["verdict"] not in (d[comp]["label"], "inconclusive")) - (d["existential"]["verdict"] not in (d["existential"]["label"], "inconclusive")) for d in units if comp in d)
            return diff / n

        point = err_diff([d for ds in cells.values() for d in ds])
        boots = []
        for _ in range(10000):
            sample = []
            for ds in cells.values():
                sample.extend(rng.choice(ds) for _ in ds)
            v = err_diff(sample)
            if v is not None:
                boots.append(v)
        boots.sort()
        lo = boots[int(0.025 * (len(boots) - 1))] if boots else None
        hi = boots[int(0.975 * (len(boots) - 1))] if boots else None
        stats.append([comp, eligible, excluded, b, c, mcnemar_exact(b, c), None, point, lo, hi])
    for row, adj in zip(stats, holm([s[5] for s in stats])):
        row[6] = adj
        paired.writerow(row)
    report.append("\n## E2 paired comparison with the existential verifier\n\nExact two-sided McNemar on jointly decided pairs (Holm over these comparisons; exploratory on synthetic labels, the confirmatory tests are on application labels). Error difference is comparator minus existential over all inputs with a paired stratified cluster bootstrap (10,000 replicates, seed 20261222).\n")
    report.append("| Comparator | Eligible | Excluded | Only existential correct | Only comparator correct | p (Holm) | Error difference [95% CI] |\n| --- | ---: | ---: | ---: | ---: | ---: | --- |")
    for s in stats:
        report.append(f"| {s[0]} | {s[1]} | {s[2]} | {s[3]} | {s[4]} | {fmt(s[6], 4)} | {fmt(s[7])} [{fmt(s[8])}, {fmt(s[9])}] |")

    # E3 scaling.
    timing = run / "timing.csv"
    if timing.exists():
        t = list(csv.DictReader(open(timing)))
        agg = defaultdict(list)
        for r in t:
            agg[(r["strategy"], int(r["w"]), int(r["n"]))].append(r)
        sc = csv.writer(open(run / "scaling.csv", "w", newline=""))
        sc.writerow(["strategy", "w", "n", "units", "median_us", "p95_us", "median_configs", "max_configs", "cutoffs", "coverage"])
        report.append("\n## E3 scaling (core verification time, per-unit medians)\n\n| Strategy | w | n | Units | Median µs | p95 µs | Median configs | Max configs | Cutoffs | Coverage |\n| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |")
        for (strategy, w, n), rs in sorted(agg.items()):
            times = sorted(int(r["median_ns"]) / 1000 for r in rs)
            configs = sorted(int(r["configurations"]) for r in rs)
            cut = sum(r["verdict"] == "inconclusive" and strategy.startswith("existential") for r in rs)
            cov = sum(r["verdict"] != "inconclusive" for r in rs) / len(rs)
            p95 = times[min(len(times) - 1, math.ceil(0.95 * len(times)) - 1)]
            sc.writerow([strategy, w, n, len(rs), statistics.median(times), p95, statistics.median(configs), configs[-1], cut, cov])
            if strategy in ("existential", "existential_nolocal", "multitrace"):
                report.append(f"| {strategy} | {w} | {n} | {len(rs)} | {statistics.median(times):.1f} | {p95:.1f} | {statistics.median(configs):.0f} | {configs[-1]} | {cut} | {cov:.3f} |")

    (run / "report.md").write_text("\n".join(report) + "\n")
    print(run / "report.md")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    main(sys.argv[1])
