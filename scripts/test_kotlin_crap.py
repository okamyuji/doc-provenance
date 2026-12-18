import html
import importlib.util
import os
import unittest

spec = importlib.util.spec_from_file_location("kotlin_crap", os.path.join(os.path.dirname(__file__), "kotlin-crap.py"))
assert spec and spec.loader
crap = importlib.util.module_from_spec(spec)
spec.loader.exec_module(crap)


def detekt(*findings):
    errors = "".join(
        f'<error line="{line}" message="The function {name} appears to be too complex based on '
        f'Cyclomatic Complexity (complexity: {comp}). x"/>'
        for name, line, comp in findings
    )
    return f'<checkstyle><file name="/p/A.kt">{errors}</file></checkstyle>'


def kover(*methods):
    body = "".join(
        f'<method name="{html.escape(name)}" desc="{desc}"><counter type="LINE" missed="{missed}" covered="{covered}"/></method>'
        for name, desc, missed, covered in methods
    )
    return f'<report><class name="A" sourcefilename="A.kt">{body}</class></report>'


class MeasureTest(unittest.TestCase):
    def test_formula(self):
        rows = crap.measure(detekt(("f", 3, 4)), kover(("f", "()V", 1, 1)))
        self.assertAlmostEqual(rows[0][0], 16 * 0.125 + 4)

    def test_overloads_are_each_measured_with_the_worst_complexity(self):
        rows = crap.measure(
            detekt(("f", 3, 5), ("f", 10, 1)),
            kover(("f", "(I)V", 0, 4), ("f", "(II)V", 2, 0)),
        )
        self.assertEqual(len(rows), 2)
        self.assertEqual(sorted(round(r[0]) for r in rows), [5, 30])

    def test_finding_without_line_attribute_is_measured(self):
        report = '<checkstyle><file name="/p/A.kt"><error message="The function f appears x (complexity: 2). x"/></file></checkstyle>'
        rows = crap.measure(report, kover(("f", "()V", 0, 1)))
        self.assertEqual(rows, [(2, "A.kt:f")])

    def test_method_without_complexity_entry_fails(self):
        with self.assertRaisesRegex(ValueError, "A.kt:g has no detekt"):
            crap.measure(detekt(("f", 3, 1)), kover(("g", "()V", 0, 1)))

    def test_compiler_generated_methods_are_skipped(self):
        rows = crap.measure(
            detekt(("f", 3, 1)),
            kover(("f", "()V", 0, 1), ("<init>", "()V", 0, 1), ("<clinit>", "()V", 0, 1), ("f$default", "()V", 0, 1)),
        )
        self.assertEqual(len(rows), 1)


if __name__ == "__main__":
    unittest.main()
