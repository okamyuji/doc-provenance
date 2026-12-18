"""CRAP = comp^2 * (1 - cov)^3 + comp per Kotlin function.

comp comes from detekt's CyclomaticComplexMethod report, cov from the Kover
XML report. Exits non-zero when any function scores 15 or more, or when a
measured Kover method has no complexity entry.

Kover's XML carries no line number per method, so methods and detekt findings
cannot be paired by line. They are paired by (source file, name). When a name
is shared (overloads), every method takes the highest complexity among the
same-named findings, which never understates CRAP. Compiler-generated methods
(`$` in the name, `<init>`, `<clinit>`) have no detekt finding and are skipped.
"""
import glob
import os
import re
import sys
import xml.etree.ElementTree as ET

LIMIT = 15
MESSAGE = re.compile(r"The function (\S+) appears .*complexity: (\d+)")
GENERATED = re.compile(r"\$|^<init>$|^<clinit>$")


def complexity_by_function(detekt_xml):
    found = {}
    for file in ET.fromstring(detekt_xml).iter("file"):
        for error in file.iter("error"):
            match = MESSAGE.search(error.get("message", ""))
            if match:
                key = (os.path.basename(file.get("name")), match.group(1))
                found.setdefault(key, []).append((int(error.get("line")), int(match.group(2))))
    return found


def measure(detekt_xml, kover_xml):
    """Returns [(crap, "File.kt:name")]; raises ValueError for an unmeasurable method."""
    complexity = complexity_by_function(detekt_xml)
    rows = []
    for cls in ET.fromstring(kover_xml).iter("class"):
        source = cls.get("sourcefilename")
        for method in cls.iter("method"):
            name = method.get("name")
            if GENERATED.search(name):
                continue
            line = next((c for c in method.iter("counter") if c.get("type") == "LINE"), None)
            if line is None:
                continue
            entries = complexity.get((source, name))
            if not entries:
                raise ValueError(f"{source}:{name} has no detekt complexity entry")
            comp = max(c for _, c in entries)
            covered, missed = int(line.get("covered")), int(line.get("missed"))
            cov = covered / (covered + missed)
            rows.append((comp**2 * (1 - cov) ** 3 + comp, f"{source}:{name}"))
    return rows


def read(path):
    with open(path, encoding="utf-8") as file:
        return file.read()


def main(root):
    rows = []
    for kover_path in sorted(glob.glob(os.path.join(root, "modules", "*", "build", "reports", "kover", "report.xml"))):
        detekt_path = os.path.join(os.path.dirname(os.path.dirname(kover_path)), "detekt", "complexity.xml")
        if not os.path.exists(detekt_path):
            raise SystemExit(f"missing {detekt_path}: run ./gradlew detektComplexity")
        try:
            rows += measure(read(detekt_path), read(kover_path))
        except ValueError as error:
            raise SystemExit(str(error))
    if not rows:
        raise SystemExit("No Kotlin functions measured")
    rows.sort(reverse=True)
    print(f"Kotlin CRAP max: {rows[0][0]:.3f} ({rows[0][1]}, {len(rows)} functions)")
    if rows[0][0] >= LIMIT:
        raise SystemExit("A Kotlin function has CRAP >= 15")


if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) > 1 else ".")
