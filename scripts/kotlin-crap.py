"""CRAP = comp^2 * (1 - cov)^3 + comp per Kotlin function.

comp comes from detekt's CyclomaticComplexMethod report, cov from the Kover
XML report. Exits non-zero when any function scores 15 or more.
"""
import glob
import os
import re
import sys
import xml.etree.ElementTree as ET

LIMIT = 15
MESSAGE = re.compile(r"The function (\S+) appears .*complexity: (\d+)")

root = sys.argv[1] if len(sys.argv) > 1 else "."
rows = []
for kover_path in sorted(glob.glob(os.path.join(root, "modules", "*", "build", "reports", "kover", "report.xml"))):
    reports = os.path.dirname(kover_path)
    detekt_path = os.path.join(os.path.dirname(reports), "detekt", "complexity.xml")
    if not os.path.exists(detekt_path):
        raise SystemExit(f"missing {detekt_path}: run ./gradlew detektComplexity")

    complexity = {}
    for file in ET.parse(detekt_path).getroot().iter("file"):
        for error in file.iter("error"):
            match = MESSAGE.search(error.get("message", ""))
            if match:
                complexity[(os.path.basename(file.get("name")), match.group(1))] = int(match.group(2))

    for cls in ET.parse(kover_path).getroot().iter("class"):
        source = cls.get("sourcefilename")
        for method in cls.iter("method"):
            line = next((c for c in method.iter("counter") if c.get("type") == "LINE"), None)
            comp = complexity.get((source, method.get("name")))
            if line is None or comp is None:
                continue
            covered, missed = int(line.get("covered")), int(line.get("missed"))
            cov = covered / (covered + missed)
            rows.append((comp**2 * (1 - cov) ** 3 + comp, f"{source}:{method.get('name')}"))

if not rows:
    raise SystemExit("No Kotlin functions measured")
rows.sort(reverse=True)
print(f"Kotlin CRAP max: {rows[0][0]:.3f} ({rows[0][1]}, {len(rows)} functions)")
if rows[0][0] >= LIMIT:
    raise SystemExit("A Kotlin function has CRAP >= 15")
