package dev.docprovenance.decision

import io.kotest.assertions.fail
import io.kotest.core.spec.style.FunSpec
import io.kotest.matchers.shouldBe

private const val VECTOR_COUNT = 32

private fun resource(name: String): String =
    checkNotNull(DecisionTest::class.java.getResource("/$name")) { "missing test resource $name" }.readText()

class DecisionTest :
    FunSpec({
        test("lean vectors match") {
            val lines = resource("lean.tsv").trim().lines()
            lines.size shouldBe VECTOR_COUNT
            lines.forEach { line ->
                val f = line.split('\t')
                when (f[0]) {
                    "C" -> classify(f[1], f[2], f[3]) shouldBe f[4]
                    "R" -> reusable(f[1] == "true", f[2] == "true", f[3] == "true").toString() shouldBe f[4]
                    else -> fail("unknown vector $line")
                }
            }
        }

        test("unknown evidence does not verify") {
            listOf(
                Triple("unexpected", "matched", "trusted"),
                Triple("valid", "unexpected", "trusted"),
                Triple("valid", "matched", "unexpected"),
            ).forEach { (stage, binding, chain) ->
                classify(stage, binding, chain) shouldBe "indeterminate"
            }
        }
    })
